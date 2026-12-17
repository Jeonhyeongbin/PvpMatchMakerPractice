package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
)

// apiFixture는 실제 gRPC 서버를 메모리 연결(bufconn)로 띄우고 Fake 할당기로 매칭까지 돌린다.
// 매칭 루프는 자동으로 돌지 않고 tick()으로 직접 돌린다.
type apiFixture struct {
	client matchmakingv1.MatchmakingServiceClient
	health healthpb.HealthClient
	engine *matchmaking.Engine
	reg    *prometheus.Registry
}

func newAPIFixture(t *testing.T) *apiFixture {
	t.Helper()
	modes := map[string]matchmaking.GameModeOptions{
		"duel":        {MinPlayers: 2, MaxPlayers: 2, MaxWait: 20 * time.Second},
		"elimination": {MinPlayers: 2, MaxPlayers: 8, MaxWait: 20 * time.Second},
	}
	opts := matchmaking.Options{
		TickInterval: time.Second, QueueTimeout: time.Minute,
		AllocationTimeout: time.Second, MatchTimeout: time.Second, NoCapacityBackoff: time.Second, GameModes: modes,
	}
	log := slog.New(slog.DiscardHandler)
	reg := prometheus.NewRegistry()
	m := metrics.New(reg)
	// 테스트마다 가짜 Redis(miniredis)를 띄운다.
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := matchmaking.NewStore(rdb, opts.QueueTimeout, time.Minute)
	gameModes := matchmaking.NewGameModes(modes)
	// 서비스가 만든 티켓을 엔진이 매칭하려면 같은 대기열을 써야 한다.
	queue := &matchmaking.FakeQueue{}
	svc := matchmaking.NewService(store, queue, gameModes, opts.QueueTimeout, matchmaking.SystemClock, m, log)
	engine := matchmaking.NewEngine(gameModes, store, queue, &allocation.Fake{Address: "192.168.0.10", Port: 7777},
		routing.Direct{}, opts, matchmaking.SystemClock, m, log)

	srv, _ := NewGRPCServer(svc, log)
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

	return &apiFixture{
		client: matchmakingv1.NewMatchmakingServiceClient(conn),
		health: healthpb.NewHealthClient(conn),
		engine: engine,
		reg:    reg,
	}
}

func (f *apiFixture) createTicket(t *testing.T, playerID, gameMode string) *matchmakingv1.Ticket {
	t.Helper()
	res, err := f.client.CreateTicket(t.Context(), &matchmakingv1.CreateTicketRequest{PlayerId: playerID, GameMode: gameMode})
	if err != nil {
		t.Fatalf("CreateTicket(%s, %s): %v", playerID, gameMode, err)
	}
	return res.GetTicket()
}

func (f *apiFixture) getTicket(t *testing.T, id string) *matchmakingv1.Ticket {
	t.Helper()
	res, err := f.client.GetTicket(t.Context(), &matchmakingv1.GetTicketRequest{TicketId: id})
	if err != nil {
		t.Fatalf("GetTicket(%s): %v", id, err)
	}
	return res.GetTicket()
}

func TestTwoPlayersGetTheSameGameServer(t *testing.T) {
	f := newAPIFixture(t)
	t1 := f.createTicket(t, "api-p1", "duel")
	t2 := f.createTicket(t, "api-p2", "duel")
	if t1.GetStatus() != matchmakingv1.TicketStatus_TICKET_STATUS_QUEUED {
		t.Fatalf("new ticket status = %v, want QUEUED", t1.GetStatus())
	}

	if err := f.engine.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	r1, r2 := f.getTicket(t, t1.GetTicketId()), f.getTicket(t, t2.GetTicketId())
	if r1.GetStatus() != matchmakingv1.TicketStatus_TICKET_STATUS_MATCHED {
		t.Fatalf("status = %v, want MATCHED", r1.GetStatus())
	}
	a := r1.GetAssignment()
	if a.GetHost() != "192.168.0.10" || a.GetPort() != 7777 {
		t.Errorf("assignment = %s:%d, want 192.168.0.10:7777", a.GetHost(), a.GetPort())
	}
	if a.GetMatchId() != r2.GetAssignment().GetMatchId() {
		t.Error("players should share one match")
	}
}

func TestDuplicateTicketReturnsAlreadyExistsWithExistingID(t *testing.T) {
	f := newAPIFixture(t)
	first := f.createTicket(t, "api-dup", "elimination")

	_, err := f.client.CreateTicket(t.Context(), &matchmakingv1.CreateTicketRequest{PlayerId: "api-dup", GameMode: "elimination"})

	st := status.Convert(err)
	if st.Code() != codes.AlreadyExists {
		t.Fatalf("code = %v, want AlreadyExists", st.Code())
	}
	var existing string
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			existing = info.GetMetadata()["existing_ticket_id"]
		}
	}
	if existing != first.GetTicketId() {
		t.Errorf("existing_ticket_id = %q, want %q", existing, first.GetTicketId())
	}
}

func TestInvalidRequestsReturnInvalidArgument(t *testing.T) {
	f := newAPIFixture(t)
	cases := map[string]*matchmakingv1.CreateTicketRequest{
		"missing player":    {GameMode: "elimination"},
		"comma in player":   {PlayerId: "has,comma", GameMode: "elimination"},
		"player too long":   {PlayerId: strings.Repeat("x", 65), GameMode: "elimination"},
		"missing mode":      {PlayerId: "ok-player"},
		"unknown game mode": {PlayerId: "ok-player", GameMode: "unknown-mode"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.client.CreateTicket(t.Context(), req)
			st := status.Convert(err)
			if st.Code() != codes.InvalidArgument {
				t.Fatalf("code = %v, want InvalidArgument", st.Code())
			}
			hasFieldViolation := false
			for _, d := range st.Details() {
				if br, ok := d.(*errdetails.BadRequest); ok && len(br.GetFieldViolations()) > 0 {
					hasFieldViolation = true
				}
			}
			if !hasFieldViolation {
				t.Error("missing google.rpc.BadRequest field violations")
			}
		})
	}
}

func TestCancelThenGetShowsCancelled(t *testing.T) {
	f := newAPIFixture(t)
	tk := f.createTicket(t, "api-cancel", "elimination")

	if _, err := f.client.CancelTicket(t.Context(), &matchmakingv1.CancelTicketRequest{TicketId: tk.GetTicketId()}); err != nil {
		t.Fatal(err)
	}

	if got := f.getTicket(t, tk.GetTicketId()).GetStatus(); got != matchmakingv1.TicketStatus_TICKET_STATUS_CANCELLED {
		t.Errorf("status = %v, want CANCELLED", got)
	}
	// 취소는 멱등하다. 응답이 사라져 재시도한 두 번째 취소도 성공한다.
	if _, err := f.client.CancelTicket(t.Context(), &matchmakingv1.CancelTicketRequest{TicketId: tk.GetTicketId()}); err != nil {
		t.Errorf("second cancel: %v, want success", err)
	}
}

func TestUnknownTicketReturnsNotFound(t *testing.T) {
	f := newAPIFixture(t)
	_, err := f.client.GetTicket(t.Context(), &matchmakingv1.GetTicketRequest{TicketId: "nope"})
	if code := status.Code(err); code != codes.NotFound {
		t.Errorf("code = %v, want NotFound", code)
	}
}

// failingService는 Get만 저장소 오류를 낸다. 나머지 메서드는 임베딩한 인터페이스 값(nil)이라 부르면 패닉한다.
type failingService struct {
	ticketService
	err error
}

func (f failingService) Get(context.Context, string) (*matchmaking.Ticket, error) { return nil, f.err }

// 저장소 오류는 NotFound가 아니라 Internal이어야 한다. NotFound를 받은 클라이언트는 폴링을 멈추기 때문이다.
func TestGetTicketStorageErrorIsInternalNotNotFound(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want codes.Code
	}{
		{name: "없는 티켓", err: fmt.Errorf("get ticket: %w", matchmaking.ErrTicketNotFound), want: codes.NotFound},
		{name: "저장소 오류", err: errors.New("get ticket: connection refused"), want: codes.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := New(failingService{err: tt.err})
			_, err := m.GetTicket(t.Context(), &matchmakingv1.GetTicketRequest{TicketId: "t1"})
			if code := status.Code(err); code != tt.want {
				t.Errorf("code = %v, want %v", code, tt.want)
			}
		})
	}
}

func TestListGameModes(t *testing.T) {
	f := newAPIFixture(t)
	res, err := f.client.ListGameModes(t.Context(), &matchmakingv1.ListGameModesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	modes := res.GetGameModes()
	if len(modes) != 2 || modes[0].GetName() != "duel" || modes[0].GetMaxWaitSeconds() != 20 {
		t.Errorf("game modes = %v", modes)
	}
}

func TestHealthAndMetricsRespond(t *testing.T) {
	f := newAPIFixture(t)
	f.createTicket(t, "api-metrics", "elimination")

	hc, err := f.health.Check(t.Context(), &healthpb.HealthCheckRequest{Service: matchmakingv1.MatchmakingService_ServiceDesc.ServiceName})
	if err != nil || hc.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Errorf("grpc health = %v (err %v), want SERVING", hc.GetStatus(), err)
	}

	h := NewHTTPHandler(f.reg)
	for path, want := range map[string]string{
		"/healthz": "ok",
		"/metrics": `matchmaker_tickets_created_total{game_mode="elimination"} 1`,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body, _ := io.ReadAll(rec.Body)
		if rec.Code != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("GET %s = %d, body missing %q", path, rec.Code, want)
		}
	}
}
