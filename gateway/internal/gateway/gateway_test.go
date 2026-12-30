package gateway

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/protoadapt"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// fakeMatchmaker는 매치메이커 gRPC 서버 흉내다. 게이트웨이가 무엇을 넘겼는지 기록하고,
// 테스트가 정해 둔 응답이나 오류를 돌려준다. 게이트웨이는 매치메이커 내부 패키지를 import할 수 없어서
// 생성된 gRPC 인터페이스(계약)만으로 시험한다.
type fakeMatchmaker struct {
	matchmakingv1.UnimplementedMatchmakingServiceServer

	mu         sync.Mutex
	lastCreate *matchmakingv1.CreateTicketRequest
	lastGet    *matchmakingv1.GetTicketRequest
	lastCancel *matchmakingv1.CancelTicketRequest
	lastMD     metadata.MD

	err   error // 모든 호출이 이 오류를 돌려준다
	block bool  // true면 ctx가 끝날 때까지 응답하지 않는다
}

// set은 다음 호출들의 동작을 정한다. 테스트 고루틴과 gRPC 서버 고루틴이 함께 보므로 잠금 안에서 바꾼다.
func (f *fakeMatchmaker) set(err error, block bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err, f.block = err, block
}

// seen은 게이트웨이가 마지막으로 넘긴 요청과 메타데이터를 잠금 안에서 꺼낸다.
func (f *fakeMatchmaker) seen() (create *matchmakingv1.CreateTicketRequest, get *matchmakingv1.GetTicketRequest,
	cancel *matchmakingv1.CancelTicketRequest, md metadata.MD) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastCreate, f.lastGet, f.lastCancel, f.lastMD
}

func (f *fakeMatchmaker) record(ctx context.Context) error {
	f.mu.Lock()
	f.lastMD, _ = metadata.FromIncomingContext(ctx)
	err, block := f.err, f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return status.FromContextError(ctx.Err()).Err()
	}
	return err
}

func (f *fakeMatchmaker) CreateTicket(ctx context.Context, req *matchmakingv1.CreateTicketRequest) (*matchmakingv1.CreateTicketResponse, error) {
	f.mu.Lock()
	f.lastCreate = req
	f.mu.Unlock()
	if err := f.record(ctx); err != nil {
		return nil, err
	}
	return &matchmakingv1.CreateTicketResponse{Ticket: &matchmakingv1.Ticket{
		TicketId: "t-1", PlayerId: req.GetPlayerId(), GameMode: req.GetGameMode(),
		Status: matchmakingv1.TicketStatus_TICKET_STATUS_QUEUED,
	}}, nil
}

func (f *fakeMatchmaker) GetTicket(ctx context.Context, req *matchmakingv1.GetTicketRequest) (*matchmakingv1.GetTicketResponse, error) {
	f.mu.Lock()
	f.lastGet = req
	f.mu.Unlock()
	if err := f.record(ctx); err != nil {
		return nil, err
	}
	return &matchmakingv1.GetTicketResponse{Ticket: &matchmakingv1.Ticket{
		TicketId: req.GetTicketId(),
		Status:   matchmakingv1.TicketStatus_TICKET_STATUS_MATCHED,
		Assignment: &matchmakingv1.Assignment{
			MatchId: "m-1", Host: "10.0.0.1", Port: 7777,
		},
	}}, nil
}

func (f *fakeMatchmaker) CancelTicket(ctx context.Context, req *matchmakingv1.CancelTicketRequest) (*matchmakingv1.CancelTicketResponse, error) {
	f.mu.Lock()
	f.lastCancel = req
	f.mu.Unlock()
	if err := f.record(ctx); err != nil {
		return nil, err
	}
	return &matchmakingv1.CancelTicketResponse{}, nil
}

// fakeRecord는 전적 서비스 흉내다. 저장 요청을 기록하고, 전적은 정해 둔 값을 돌려준다.
type fakeRecord struct {
	recordv1.UnimplementedRecordServiceServer
	saved chan *recordv1.SaveMatchRequest
}

func (f *fakeRecord) SaveMatch(_ context.Context, req *recordv1.SaveMatchRequest) (*recordv1.SaveMatchResponse, error) {
	f.saved <- req
	return &recordv1.SaveMatchResponse{}, nil
}

func (f *fakeRecord) GetPlayerStats(_ context.Context, req *recordv1.GetPlayerStatsRequest) (*recordv1.GetPlayerStatsResponse, error) {
	if req.GetPlayerId() != "p1" {
		return &recordv1.GetPlayerStatsResponse{}, nil
	}
	return &recordv1.GetPlayerStatsResponse{Matches: 2, Wins: 1, Eliminations: 7, Deaths: 4}, nil
}

type fixture struct {
	handler http.Handler
	fake    *fakeMatchmaker
	record  *fakeRecord
	health  *health.Server
}

// serve는 gRPC 서버를 메모리 연결(bufconn)로 띄우고 그 연결을 돌려준다.
func serve(t *testing.T, register func(*grpc.Server)) *grpc.ClientConn {
	t.Helper()
	srv := grpc.NewServer()
	register(srv)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// newFixture는 가짜 매치메이커와 가짜 전적 서비스를 따로 띄우고, 그 앞에 게이트웨이를 붙인다.
func newFixture(t *testing.T, timeout time.Duration) *fixture {
	t.Helper()
	fake := &fakeMatchmaker{}
	hs := health.NewServer()
	hs.SetServingStatus(matchmakingv1.MatchmakingService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	matchmaker := serve(t, func(s *grpc.Server) {
		matchmakingv1.RegisterMatchmakingServiceServer(s, fake)
		healthpb.RegisterHealthServer(s, hs)
	})
	rec := &fakeRecord{saved: make(chan *recordv1.SaveMatchRequest, 1)}
	record := serve(t, func(s *grpc.Server) { recordv1.RegisterRecordServiceServer(s, rec) })

	h, err := New(t.Context(), matchmaker, record, Options{RequestTimeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{handler: h, fake: fake, record: rec, health: hs}
}

func (f *fixture) do(t *testing.T, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("response is not JSON (%d): %s", rec.Code, rec.Body.String())
	}
	return m
}

func TestCreateTicketBecomesGRPCCall(t *testing.T) {
	f := newFixture(t, time.Second)

	rec := f.do(t, http.MethodPost, "/v1/tickets", `{"playerId":"p1","gameMode":"duel"}`, nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got, _, _, _ := f.fake.seen(); got.GetPlayerId() != "p1" || got.GetGameMode() != "duel" {
		t.Errorf("matchmaker received %v, want player p1 mode duel", got)
	}
	ticket := decode(t, rec)["ticket"].(map[string]any)
	if ticket["ticketId"] != "t-1" || ticket["status"] != "TICKET_STATUS_QUEUED" {
		t.Errorf("ticket = %v, want ticketId t-1 and status name", ticket)
	}
}

func TestGetTicketPassesPathParameterAndReturnsAssignment(t *testing.T) {
	f := newFixture(t, time.Second)

	rec := f.do(t, http.MethodGet, "/v1/tickets/abc123", "", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, got, _, _ := f.fake.seen(); got.GetTicketId() != "abc123" {
		t.Errorf("ticket id = %q, want abc123", got.GetTicketId())
	}
	a := decode(t, rec)["ticket"].(map[string]any)["assignment"].(map[string]any)
	if a["host"] != "10.0.0.1" || a["port"] != float64(7777) {
		t.Errorf("assignment = %v, want 10.0.0.1:7777", a)
	}
}

func TestCancelTicketUsesDelete(t *testing.T) {
	f := newFixture(t, time.Second)

	rec := f.do(t, http.MethodDelete, "/v1/tickets/abc123", "", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, _, got, _ := f.fake.seen(); got.GetTicketId() != "abc123" {
		t.Errorf("ticket id = %q, want abc123", got.GetTicketId())
	}
}

func TestSaveMatchReachesRecordService(t *testing.T) {
	f := newFixture(t, time.Second)

	rec := f.do(t, http.MethodPost, "/v1/matches",
		`{"matchId":"m1","gameMode":"duel","players":[{"playerId":"p1","won":true,"eliminations":5,"deaths":3}]}`, nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	want := &recordv1.SaveMatchRequest{MatchId: "m1", GameMode: "duel",
		Players: []*recordv1.PlayerResult{{PlayerId: "p1", Won: true, Eliminations: 5, Deaths: 3}}}
	if got := <-f.record.saved; !proto.Equal(got, want) {
		t.Errorf("record service received %v, want %v", got, want)
	}
}

// 기록이 없는 플레이어도 0이 빠지지 않고 숫자로 나와야 클라이언트가 그대로 보여 줄 수 있다.
func TestGetPlayerStats(t *testing.T) {
	f := newFixture(t, time.Second)
	for player, want := range map[string]map[string]any{
		"p1":     {"matches": 2.0, "wins": 1.0, "eliminations": 7.0, "deaths": 4.0},
		"nobody": {"matches": 0.0, "wins": 0.0, "eliminations": 0.0, "deaths": 0.0},
	} {
		rec := f.do(t, http.MethodGet, "/v1/players/"+player+"/stats", "", nil)
		if got := decode(t, rec); rec.Code != http.StatusOK || !maps.Equal(got, want) {
			t.Errorf("%s: %d %v, want 200 %v", player, rec.Code, got, want)
		}
	}
}

// 매치메이커 README의 오류 규칙표(gRPC 상태 → 게이트웨이 HTTP)를 그대로 확인한다.
func TestGRPCErrorsBecomeHTTPStatus(t *testing.T) {
	cases := []struct {
		code codes.Code
		want int
	}{
		{codes.InvalidArgument, http.StatusBadRequest},
		{codes.AlreadyExists, http.StatusConflict},
		{codes.NotFound, http.StatusNotFound},
		{codes.FailedPrecondition, http.StatusBadRequest},
		{codes.Unavailable, http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		t.Run(c.code.String(), func(t *testing.T) {
			f := newFixture(t, time.Second)
			f.fake.set(status.Error(c.code, "x"), false)

			rec := f.do(t, http.MethodGet, "/v1/tickets/abc", "", nil)

			if rec.Code != c.want {
				t.Errorf("HTTP status = %d, want %d", rec.Code, c.want)
			}
		})
	}
}

// 클라이언트는 409를 받으면 details의 existing_ticket_id로 기존 티켓을 이어서 폴링한다.
func TestAlreadyExistsKeepsExistingTicketID(t *testing.T) {
	f := newFixture(t, time.Second)
	st, _ := status.New(codes.AlreadyExists, "player already has an active ticket").WithDetails(
		protoadapt.MessageV1Of(&errdetails.ErrorInfo{
			Reason: "PLAYER_ALREADY_QUEUED", Domain: "matchmaking.v1",
			Metadata: map[string]string{"existing_ticket_id": "t-old"},
		}))
	f.fake.set(st.Err(), false)

	rec := f.do(t, http.MethodPost, "/v1/tickets", `{"playerId":"p1","gameMode":"duel"}`, nil)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	details := decode(t, rec)["details"].([]any)
	info := details[0].(map[string]any)
	if info["reason"] != "PLAYER_ALREADY_QUEUED" || info["metadata"].(map[string]any)["existing_ticket_id"] != "t-old" {
		t.Errorf("details = %v, want ErrorInfo with existing_ticket_id t-old", details)
	}
}

func TestRequestIDIsForwardedAndEchoed(t *testing.T) {
	f := newFixture(t, time.Second)

	rec := f.do(t, http.MethodGet, "/v1/tickets/abc", "", map[string]string{RequestIDHeader: "req-1"})

	if got := rec.Header().Get(RequestIDHeader); got != "req-1" {
		t.Errorf("response %s = %q, want req-1", RequestIDHeader, got)
	}
	_, _, _, md := f.fake.seen()
	if got := md.Get(RequestIDMetadataKey); len(got) != 1 || got[0] != "req-1" {
		t.Errorf("matchmaker metadata %s = %v, want [req-1]", RequestIDMetadataKey, got)
	}
}

func TestMissingOrBadRequestIDIsReplaced(t *testing.T) {
	for name, sent := range map[string]string{"missing": "", "bad characters": "bad id!", "too long": strings.Repeat("a", 65)} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, time.Second)
			header := map[string]string{}
			if sent != "" {
				header[RequestIDHeader] = sent
			}

			rec := f.do(t, http.MethodGet, "/v1/tickets/abc", "", header)

			got := rec.Header().Get(RequestIDHeader)
			if got == sent || !requestIDPattern.MatchString(got) {
				t.Fatalf("request id = %q, want a new valid id", got)
			}
			_, _, _, seenMD := f.fake.seen()
			if md := seenMD.Get(RequestIDMetadataKey); len(md) != 1 || md[0] != got {
				t.Errorf("matchmaker got %v, want the same new id %q", md, got)
			}
		})
	}
}

// 매치메이커가 응답하지 않아도 게이트웨이는 RequestTimeout 뒤에 504로 끝낸다.
func TestSlowMatchmakerTimesOutWith504(t *testing.T) {
	f := newFixture(t, 50*time.Millisecond)
	f.fake.set(nil, true)

	start := time.Now()
	rec := f.do(t, http.MethodGet, "/v1/tickets/abc", "", nil)

	if rec.Code != http.StatusGatewayTimeout {
		t.Errorf("status = %d, want 504", rec.Code)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v, want about 50ms", elapsed)
	}
}

func TestUnknownRouteIs404(t *testing.T) {
	f := newFixture(t, time.Second)
	if rec := f.do(t, http.MethodGet, "/v1/nothing", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestOpenAPISpecAndDocsPage(t *testing.T) {
	f := newFixture(t, time.Second)

	spec := f.do(t, http.MethodGet, "/openapi.json", "", nil)
	paths, _ := decode(t, spec)["paths"].(map[string]any)
	// 서비스마다 하나씩 본다. 생성 설정이 틀리면 한 서비스의 문서만 남는다.
	for _, p := range []string{"/v1/tickets", "/v1/matches"} {
		if _, ok := paths[p]; !ok {
			t.Errorf("spec paths = %v, want %s", paths, p)
		}
	}

	docs := f.do(t, http.MethodGet, "/docs", "", nil)
	if body := docs.Body.String(); !strings.Contains(body, "swagger-ui") || !strings.Contains(body, "/openapi.json") {
		t.Errorf("docs page does not load Swagger UI with /openapi.json")
	}
}

func TestReadyzFollowsMatchmakerHealth(t *testing.T) {
	f := newFixture(t, time.Second)
	if rec := f.do(t, http.MethodGet, "/readyz", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d while matchmaker is serving, want 200", rec.Code)
	}

	f.health.SetServingStatus(matchmakingv1.MatchmakingService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_NOT_SERVING)
	if rec := f.do(t, http.MethodGet, "/readyz", "", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz = %d while matchmaker is not serving, want 503", rec.Code)
	}
	if rec := f.do(t, http.MethodGet, "/healthz", "", nil); rec.Code != http.StatusOK {
		t.Errorf("healthz = %d, want 200 regardless of matchmaker", rec.Code)
	}
}
