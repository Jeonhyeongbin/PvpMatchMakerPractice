//go:build integration

// 실제 om-core 위에서 티켓 서비스(Service)와 매칭 루프(Engine)를 함께 돌려 보는 통합 테스트다.
// om-core가 떠 있어야 한다. 실행 방법은 서비스 README의 "Open Match 2(om-core) 통합 테스트" 절을 본다.
//
//	go test -tags integration ./services/matchmaker/internal/openmatch
//
// om-core 주소는 OM_CORE_ADDR(기본 127.0.0.1:50581)로 바꾼다. MMF는 이 테스트가 127.0.0.1의 빈 포트에 띄우고,
// om-core가 http://127.0.0.1로 접속한다. om-core를 Docker 안에 띄웠다면 OM_MMF_HOST로 주소를 바꾼다.
//
// 서비스·엔진 단위 테스트는 FakeQueue를 쓴다. om-core의 실제 동작(매치에 넣은 티켓을 스스로 끈다,
// 켜고 끄는 일이 몇 초 늦게 반영된다)과 엔진이 맞추는 일(틱 끝에서 다시 켜기, 상태 전이로 거르기)이
// 함께 맞물리는지는 여기서 본다. Redis는 miniredis로 대신한다.
package openmatch

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
)

// om-core의 활성화·비활성화·만료는 캐시에 반영되기까지 몇 초 걸린다.
const waitTimeout = 15 * time.Second

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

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

// duoMode는 2명이 모이면 바로 매치되고, 1명으로는 매치되지 않는 모드다.
var duoMode = matchmaking.GameModeOptions{MinPlayers: 2, MaxPlayers: 2, MaxWait: time.Minute}

// flowAllocator는 처음 fails번은 빈 서버가 없다고 답하고, 그다음부터는 127.0.0.1:7777을 할당한다.
type flowAllocator struct {
	mu    sync.Mutex
	fails int
	calls int
}

func (a *flowAllocator) Allocate(_ context.Context, _ allocation.Request) (allocation.GameServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.calls <= a.fails {
		return allocation.GameServer{}, allocation.ErrNoCapacity
	}
	return allocation.GameServer{Name: fmt.Sprintf("gs-%d", a.calls), Address: "127.0.0.1", Port: 7777}, nil
}

func (a *flowAllocator) Calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

// flow는 실제 om-core에 붙인 서비스와 매칭 루프다.
type flow struct {
	t      *testing.T
	mode   *matchmaking.GameMode
	svc    *matchmaking.Service
	engine *matchmaking.Engine
	alloc  *flowAllocator
}

// newFlow는 main.go처럼 Store, om-core Queue, 서비스, 엔진을 연결한다.
// 할당기는 처음 allocFails번 실패한다. 하트비트 만료는 끈다(IdleTimeout 0).
func newFlow(t *testing.T, opts matchmaking.GameModeOptions, queueTimeout time.Duration, allocFails int) *flow {
	t.Helper()
	q, mode, modes := newIntegrationQueue(t, opts)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	store := matchmaking.NewStore(rdb, queueTimeout, 5*time.Minute)

	engineOpts := matchmaking.Options{
		QueueTimeout:      queueTimeout,
		AllocationTimeout: 10 * time.Second,
		MatchTimeout:      5 * time.Second,
		NoCapacityBackoff: 200 * time.Millisecond,
	}
	m := metrics.New(prometheus.NewRegistry())
	log := slog.Default()
	alloc := &flowAllocator{fails: allocFails}
	return &flow{
		t:      t,
		mode:   mode,
		svc:    matchmaking.NewService(store, q, modes, queueTimeout, matchmaking.SystemClock, m, log),
		engine: matchmaking.NewEngine(modes, store, q, alloc, routing.Direct{}, engineOpts, matchmaking.SystemClock, m, log),
		alloc:  alloc,
	}
}

// create는 플레이어마다 서비스로 티켓을 만들고 티켓 ID를 순서대로 돌려준다.
func (f *flow) create(players ...string) []string {
	f.t.Helper()
	ids := make([]string, len(players))
	for i, p := range players {
		tk, err := f.svc.Create(ctxT(f.t), p, f.mode.Name)
		if err != nil {
			f.t.Fatalf("create %s: %v", p, err)
		}
		ids[i] = tk.ID
	}
	return ids
}

func (f *flow) ticket(id string) matchmaking.Snapshot {
	f.t.Helper()
	tk, err := f.svc.Get(ctxT(f.t), id)
	if err != nil {
		f.t.Fatalf("get %s: %v", id, err)
	}
	return tk.Snapshot()
}

// all은 티켓이 모두 want 상태인지 묻는 함수를 돌려준다.
func (f *flow) all(want matchmaking.Status, ids ...string) func() bool {
	return func() bool {
		for _, id := range ids {
			if f.ticket(id).Status != want {
				return false
			}
		}
		return true
	}
}

func (f *flow) assertStatus(want matchmaking.Status, ids ...string) {
	f.t.Helper()
	for _, id := range ids {
		if got := f.ticket(id).Status; got != want {
			f.t.Fatalf("ticket %s status = %v, want %v", id, got, want)
		}
	}
}

// runUntil은 done이 참이 될 때까지 매칭 루프를 0.2초마다 한 번씩 돌린다.
// om-core의 켜기·끄기는 몇 초 늦게 반영되므로 몇 틱이 걸릴 수 있다.
func (f *flow) runUntil(what string, done func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		if err := f.engine.RunOnce(ctxT(f.t)); err != nil {
			f.t.Fatalf("tick: %v", err)
		}
		if done() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	f.t.Fatalf("%s: not within %v", what, waitTimeout)
}

// assertSameMatch는 티켓들이 같은 매치에 들어 Direct 라우팅으로 할당기의 주소를 받았는지 본다.
func (f *flow) assertSameMatch(ids ...string) {
	f.t.Helper()
	first := f.ticket(ids[0]).Assignment
	if first == nil || first.MatchID == "" {
		f.t.Fatalf("ticket %s has no assignment", ids[0])
	}
	for _, id := range ids {
		a := f.ticket(id).Assignment
		if a == nil || a.MatchID != first.MatchID {
			f.t.Fatalf("ticket %s assignment = %+v, want match %s", id, a, first.MatchID)
		}
		if a.Host != "127.0.0.1" || a.Port != 7777 {
			f.t.Fatalf("ticket %s endpoint = %s:%d, want 127.0.0.1:7777", id, a.Host, a.Port)
		}
	}
}

// 서비스로 만든 티켓이 om-core에서 켜지고, 매칭 루프가 om-core(→ MMF)에서 매치를 받아 할당한다.
func TestFlowCreateMatchAndAllocate(t *testing.T) {
	f := newFlow(t, duoMode, time.Minute, 0)
	ids := f.create("a", "b")
	f.assertStatus(matchmaking.StatusQueued, ids...)

	f.runUntil("both matched", f.all(matchmaking.StatusMatched, ids...))
	f.assertSameMatch(ids...)
}

// 취소한 티켓은 om-core에서 꺼져 매치에 들지 않는다. 끄는 일이 늦게 반영돼 매치에 나오더라도
// Queued → Allocating 전이에서 걸러지고, 같은 매치의 다른 티켓은 다시 켜져 다음에 매칭된다.
func TestFlowCancelledTicketIsNotMatched(t *testing.T) {
	f := newFlow(t, duoMode, time.Minute, 0)
	ids := f.create("a", "b", "c")
	if err := f.svc.Cancel(ctxT(t), ids[1]); err != nil {
		t.Fatal(err)
	}

	f.runUntil("a and c matched", f.all(matchmaking.StatusMatched, ids[0], ids[2]))
	f.assertSameMatch(ids[0], ids[2])
	f.assertStatus(matchmaking.StatusCancelled, ids[1])
}

// 할당에 실패한 티켓은 Queued로 돌아가고, 엔진이 om-core에서 다시 켜서 다음 시도에 다시 매치된다.
// om-core는 매치에 넣은 티켓을 스스로 끄므로, 다시 켜지 않으면 queueTimeout까지 매치에 나오지 않는다.
func TestFlowFailedAllocationIsMatchedAgain(t *testing.T) {
	f := newFlow(t, duoMode, time.Minute, 1)
	ids := f.create("a", "b")

	f.runUntil("first allocation attempt", func() bool { return f.alloc.Calls() >= 1 })
	f.assertStatus(matchmaking.StatusQueued, ids...)

	f.runUntil("both matched", f.all(matchmaking.StatusMatched, ids...))
	f.assertSameMatch(ids...)
	if got := f.alloc.Calls(); got != 2 {
		t.Fatalf("allocation calls = %d, want 2 (one failure, then the same two players)", got)
	}
}

// 매치를 이루지 못한 티켓은 queueTimeout이 지나면 Expired가 된다.
// om-core에는 티켓을 읽는 API가 없어서, 엔진이 om-core에서 끈 것까지는 여기서 보지 않는다.
func TestFlowUnmatchedTicketExpires(t *testing.T) {
	f := newFlow(t, duoMode, 3*time.Second, 0)
	ids := f.create("a")

	f.runUntil("expired", f.all(matchmaking.StatusExpired, ids...))
	if got := f.alloc.Calls(); got != 0 {
		t.Fatalf("allocation calls = %d, want 0", got)
	}
}
