//go:build integration

// om-core가 떠 있어야 하는 통합 테스트다. 실행 방법은 서비스 README의 "Open Match 2(om-core)" 절을 본다.
//
//	go test -tags integration ./services/matchmaker/internal/openmatch
//
// om-core 주소는 OM_CORE_ADDR(기본 127.0.0.1:50581)로 바꾼다. MMF는 이 테스트가 127.0.0.1의 빈 포트에 띄우고,
// om-core가 http://127.0.0.1로 접속한다. om-core를 Docker 안에 띄웠다면 OM_MMF_HOST로 주소를 바꾼다.
package openmatch

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
)

// om-core의 활성화·비활성화·만료는 캐시에 반영되기까지 몇 초 걸린다.
const (
	settle      = 3 * time.Second
	waitTimeout = 15 * time.Second
)

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// quickMode는 1명부터 바로 매치되고, 2명이면 꽉 차는 모드다.
var quickMode = matchmaking.GameModeOptions{MinPlayers: 1, MaxPlayers: 2}

// newIntegrationQueue는 MMF를 띄우고 om-core에 연결한 Queue와 이번 실행 전용 게임 모드를 돌려준다.
// memory 모드 om-core는 실행 사이에 티켓이 남으므로, 모드 이름을 실행마다 바꿔 이전 티켓과 섞이지 않게 한다.
// 모드는 opts 하나뿐이고, 돌려주는 GameModes로 서비스와 엔진도 같은 모드를 쓸 수 있다.
func newIntegrationQueue(t *testing.T, opts matchmaking.GameModeOptions) (*Queue, *matchmaking.GameMode, *matchmaking.GameModes) {
	t.Helper()
	name := fmt.Sprintf("it-%d", time.Now().UnixNano())
	modes := matchmaking.NewGameModes(map[string]matchmaking.GameModeOptions{name: opts})
	mode, _ := modes.Get(name)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewMMFServer(NewMMF(modes, matchmaking.FIFOMatch, systemClock{}, metrics.New(prometheus.NewRegistry()), slog.Default()))
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient(envOr("OM_CORE_ADDR", "127.0.0.1:50581"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return NewQueue(conn, envOr("OM_MMF_HOST", "http://127.0.0.1"), lis.Addr().(*net.TCPAddr).Port), mode, modes
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// create는 플레이어 이름마다 티켓을 만들고 플레이어 이름 → om-core가 정한 티켓 ID를 기록한다.
func create(t *testing.T, q *Queue, mode *matchmaking.GameMode, ids map[string]string, names ...string) {
	t.Helper()
	for i, name := range names {
		tk := matchmaking.NewTicket("", name, mode.Name, time.Now().Add(time.Duration(i)*time.Millisecond))
		id, err := q.Create(ctxT(t), tk, time.Now().Add(time.Minute))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		ids[name] = id
	}
}

func ticketIDs(ids map[string]string, names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = ids[n]
	}
	return out
}

// matchNames는 매치마다 플레이어 이름을 순서대로 꺼낸다.
func matchNames(matches [][]*matchmaking.Ticket) [][]string {
	var out [][]string
	for _, m := range matches {
		var names []string
		for _, tk := range m {
			names = append(names, tk.PlayerID)
		}
		out = append(out, names)
	}
	return out
}

// waitMatches는 매치가 나올 때까지 Matches를 되풀이한다. 활성화가 반영되기까지 시간이 걸리기 때문이다.
func waitMatches(t *testing.T, q *Queue, mode *matchmaking.GameMode) [][]*matchmaking.Ticket {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		matches, err := q.Matches(ctxT(t), mode)
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) > 0 {
			return matches
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no match within %v", waitTimeout)
	return nil
}

func assertNoMatches(t *testing.T, q *Queue, mode *matchmaking.GameMode) {
	t.Helper()
	matches, err := q.Matches(ctxT(t), mode)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) > 0 {
		t.Fatalf("matches = %v, want none", matchNames(matches))
	}
}

func assertNames(t *testing.T, got [][]string, want ...[]string) {
	t.Helper()
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("matches = %v, want %v", got, want)
	}
}

func TestQueueActivateMatchAndReactivate(t *testing.T) {
	q, mode, _ := newIntegrationQueue(t, quickMode)
	ids := map[string]string{}
	create(t, q, mode, ids, "a", "b")

	// 만든 직후에는 꺼져 있어 매칭되지 않는다.
	time.Sleep(settle)
	assertNoMatches(t, q, mode)

	// 켜면 생성 순으로 매치된다. 돌려준 티켓의 ID는 Create가 돌려준 om-core 티켓 ID다.
	if err := q.Activate(ctxT(t), ticketIDs(ids, "a", "b")); err != nil {
		t.Fatal(err)
	}
	matches := waitMatches(t, q, mode)
	assertNames(t, matchNames(matches), []string{"a", "b"})
	for _, tk := range matches[0] {
		if tk.ID != ids[tk.PlayerID] || tk.GameMode != mode.Name {
			t.Errorf("ticket = %+v, want ID %s, mode %s", tk, ids[tk.PlayerID], mode.Name)
		}
	}

	// 매치에 든 티켓은 om-core가 껐다.
	time.Sleep(settle)
	assertNoMatches(t, q, mode)

	// 할당에 실패해 되돌리는 경우: 다시 켜면 다시 매치된다.
	if err := q.Activate(ctxT(t), ticketIDs(ids, "a", "b")); err != nil {
		t.Fatal(err)
	}
	assertNames(t, matchNames(waitMatches(t, q, mode)), []string{"a", "b"})
}

func TestQueueDeactivateRemovesTicket(t *testing.T) {
	q, mode, _ := newIntegrationQueue(t, quickMode)
	ids := map[string]string{}
	create(t, q, mode, ids, "c", "d")
	if err := q.Activate(ctxT(t), ticketIDs(ids, "c", "d")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(settle)

	// 취소하는 경우: 끈 d는 풀에서 빠진다.
	if err := q.Deactivate(ctxT(t), ticketIDs(ids, "d")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(settle)
	assertNames(t, matchNames(waitMatches(t, q, mode)), []string{"c"})
}

func TestQueueDropsExpiredTicket(t *testing.T) {
	q, mode, _ := newIntegrationQueue(t, quickMode)
	tk := matchmaking.NewTicket("", "e", mode.Name, time.Now())
	id, err := q.Create(ctxT(t), tk, time.Now().Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Activate(ctxT(t), []string{id}); err != nil {
		t.Fatal(err)
	}

	// 만료 시각이 지나면 om-core가 풀에서 지운다.
	time.Sleep(2*time.Second + settle)
	assertNoMatches(t, q, mode)
}
