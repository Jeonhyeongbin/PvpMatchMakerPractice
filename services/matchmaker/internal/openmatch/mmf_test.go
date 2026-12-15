package openmatch

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/googleforgames/open-match2/v2/pkg/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type fixedClock time.Time

func (c fixedClock) Now() time.Time { return time.Time(c) }

// omTicket은 om-core가 풀에 담아 보내는 모양의 티켓을 만든다. om-core 티켓 ID가 곧 우리 티켓 ID다.
func omTicket(name string, created time.Time) *pb.Ticket {
	return &pb.Ticket{
		Id: "om-" + name,
		Attributes: &pb.Ticket_FilterableData{
			StringArgs:   map[string]string{argPlayer: "player-" + name, argMode: "duel"},
			CreationTime: timestamppb.New(created),
		},
	}
}

// duel은 2명이 차면 바로 매치되는 모드다.
var duel = &matchmaking.GameMode{Name: "duel", GameModeOptions: matchmaking.GameModeOptions{MinPlayers: 2, MaxPlayers: 2, MaxWait: time.Hour}}

// matchedIDs는 om-core 매치마다 로스터의 om-core 티켓 ID를 순서대로 꺼낸다.
func matchedIDs(matches []*pb.Match) [][]string {
	var out [][]string
	for _, m := range matches {
		var ids []string
		for _, t := range m.GetRosters()[rosterPlayers].GetTickets() {
			ids = append(ids, t.GetId())
		}
		out = append(out, ids)
	}
	return out
}

func assertMatches(t *testing.T, got []*pb.Match, want [][]string) {
	t.Helper()
	if g := matchedIDs(got); !slices.EqualFunc(g, want, slices.Equal) {
		t.Fatalf("matches = %v, want %v", g, want)
	}
}

func TestMatchPoolOrdersByCreationTime(t *testing.T) {
	// 풀 안의 순서는 정해져 있지 않다. 일부러 섞어 넣는다.
	pool := []*pb.Ticket{
		omTicket("c", t0.Add(2*time.Second)),
		omTicket("a", t0),
		omTicket("d", t0.Add(3*time.Second)),
		omTicket("b", t0.Add(time.Second)),
	}
	got, err := matchPool(duel, pool, t0.Add(time.Minute), matchmaking.FIFOMatch)
	if err != nil {
		t.Fatal(err)
	}
	assertMatches(t, got, [][]string{{"om-a", "om-b"}, {"om-c", "om-d"}})
}

func TestMatchPoolBreaksCreationTimeTiesByTicketID(t *testing.T) {
	pool := []*pb.Ticket{omTicket("b", t0), omTicket("a", t0)}
	got, err := matchPool(duel, pool, t0, matchmaking.FIFOMatch)
	if err != nil {
		t.Fatal(err)
	}
	assertMatches(t, got, [][]string{{"om-a", "om-b"}})
}

func TestMatchPoolSkipsForeignTickets(t *testing.T) {
	foreign := &pb.Ticket{Id: "om-x", Attributes: &pb.Ticket_FilterableData{CreationTime: timestamppb.New(t0)}}
	pool := []*pb.Ticket{omTicket("a", t0), foreign, omTicket("b", t0.Add(time.Second))}

	got, err := matchPool(duel, pool, t0, matchmaking.FIFOMatch)
	if err == nil {
		t.Fatal("want an error naming the skipped ticket")
	}
	assertMatches(t, got, [][]string{{"om-a", "om-b"}})
}

func TestMatchPoolLeavesUnmatchedTicketsOut(t *testing.T) {
	got, err := matchPool(duel, []*pb.Ticket{omTicket("a", t0)}, t0, matchmaking.FIFOMatch)
	if err != nil {
		t.Fatal(err)
	}
	assertMatches(t, got, nil)
}

// startMMF는 FIFOMatch로 매칭하는 MMF를 띄운다.
func startMMF(t *testing.T) pb.MatchMakingFunctionServiceClient {
	t.Helper()
	return startMMFWith(t, matchmaking.FIFOMatch)
}

// startMMFWith는 매칭 규칙 match를 쓰는 MMF를 메모리 연결(bufconn) 위의 gRPC 서버로 띄우고 클라이언트를 돌려준다.
func startMMFWith(t *testing.T, match matchmaking.MatchFunc) pb.MatchMakingFunctionServiceClient {
	t.Helper()
	modes := matchmaking.NewGameModes(map[string]matchmaking.GameModeOptions{duel.Name: duel.GameModeOptions})
	lis := bufconn.Listen(1 << 20)
	srv := NewMMFServer(NewMMF(modes, match, fixedClock(t0), slog.New(slog.DiscardHandler)))
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return pb.NewMatchMakingFunctionServiceClient(conn)
}

// runMMF는 om-core처럼 조각을 보내고(보내는 쪽은 닫지 않는다) MMF가 끝낼 때까지 매치를 받는다.
func runMMF(t *testing.T, client pb.MatchMakingFunctionServiceClient, chunks ...*pb.ChunkedMmfRunRequest) ([]*pb.Match, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := client.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range chunks {
		if err := stream.Send(c); err != nil {
			t.Fatal(err)
		}
	}
	var matches []*pb.Match
	for {
		res, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return matches, nil
		}
		if err != nil {
			return matches, err
		}
		matches = append(matches, res.GetMatch())
	}
}

func chunk(profile string, n int32, tickets ...*pb.Ticket) *pb.ChunkedMmfRunRequest {
	return &pb.ChunkedMmfRunRequest{
		NumChunks: n,
		Profile: &pb.Profile{Name: profile, Pools: map[string]*pb.Pool{profile: {
			Name: profile, Participants: &pb.Roster{Tickets: tickets},
		}}},
	}
}

func TestRunJoinsChunksBeforeMatching(t *testing.T) {
	client := startMMF(t)
	// 두 조각에 나뉜 티켓이 한 풀로 합쳐져야 조각을 넘어 [a b], [c d]가 된다.
	got, err := runMMF(t, client,
		chunk("duel", 2, omTicket("a", t0), omTicket("c", t0.Add(2*time.Second))),
		chunk("duel", 2, omTicket("b", t0.Add(time.Second)), omTicket("d", t0.Add(3*time.Second))),
	)
	if err != nil {
		t.Fatal(err)
	}
	assertMatches(t, got, [][]string{{"om-a", "om-b"}, {"om-c", "om-d"}})
}

func TestRunFindsModeCaseInsensitively(t *testing.T) {
	client := startMMF(t)
	got, err := runMMF(t, client, chunk("DUEL", 1, omTicket("a", t0), omTicket("b", t0)))
	if err != nil {
		t.Fatal(err)
	}
	assertMatches(t, got, [][]string{{"om-a", "om-b"}})
}

func TestRunRejectsUnknownMode(t *testing.T) {
	client := startMMF(t)
	if _, err := runMMF(t, client, chunk("unknown", 1, omTicket("a", t0))); err == nil {
		t.Fatal("want an error for a profile that is not a game mode")
	}
}

func TestRunRecoversFromMatchFuncPanic(t *testing.T) {
	client := startMMFWith(t, func(*matchmaking.GameMode, []*matchmaking.Ticket, time.Time) [][]*matchmaking.Ticket {
		panic("boom")
	})
	// 패닉이 나도 서버는 살아 있어서, 두 번째 호출도 같은 오류로 끝난다.
	for range 2 {
		_, err := runMMF(t, client, chunk("duel", 1, omTicket("a", t0), omTicket("b", t0)))
		if status.Code(err) != codes.Internal {
			t.Fatalf("err = %v, want Internal", err)
		}
	}
}

func TestTicketRoundTrip(t *testing.T) {
	// ID는 om-core가 정하므로, 만들 때는 비워 둔다.
	in := matchmaking.NewTicket("", "kim", "duel", t0.Add(123*time.Millisecond))
	o := toOM(in, t0.Add(2*time.Minute))
	if got := o.GetExpirationTime().AsTime(); !got.Equal(t0.Add(2 * time.Minute)) {
		t.Errorf("expiration = %v", got)
	}
	o.Id = "om-1" // om-core가 정한다.

	out, err := fromOM(o)
	if err != nil {
		t.Fatal(err)
	}
	if out.ID != "om-1" || out.PlayerID != in.PlayerID || out.GameMode != in.GameMode || !out.CreatedAt.Equal(in.CreatedAt) {
		t.Fatalf("round trip = %+v, want ticket om-1/kim/duel at %v", out, in.CreatedAt)
	}
}
