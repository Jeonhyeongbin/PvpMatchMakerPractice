package matchmaking

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
)

const testMode = "elimination"

// fakeClock은 테스트가 직접 움직이는 시계다.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// errHang을 Then에 넣으면 그 호출은 응답 없이 멈춘다. ctx가 끝나야 ctx.Err()로 돌아온다.
// Kubernetes API가 멈춘 상황을 흉내 낸다.
var errHang = errors.New("hang until ctx is done")

// scriptedAllocator는 미리 정해 둔 오류를 순서대로 돌려주고, 받은 요청을 기록한다.
// 정해 둔 결과가 없으면 gs-N(10.0.0.1:700N)을 할당한다.
type scriptedAllocator struct {
	mu       sync.Mutex
	scripted []error
	count    int
	requests []allocation.Request
	// hanging은 errHang 호출이 멈추기 시작할 때마다 신호를 하나 보낸다.
	hanging chan struct{}
}

func (a *scriptedAllocator) Then(err error) *scriptedAllocator {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.scripted = append(a.scripted, err)
	return a
}

func (a *scriptedAllocator) Allocate(ctx context.Context, req allocation.Request) (allocation.GameServer, error) {
	a.mu.Lock()
	a.requests = append(a.requests, req)
	if len(a.scripted) > 0 {
		err := a.scripted[0]
		a.scripted = a.scripted[1:]
		a.mu.Unlock()
		if errors.Is(err, errHang) {
			a.hanging <- struct{}{}
			<-ctx.Done()
			return allocation.GameServer{}, ctx.Err()
		}
		return allocation.GameServer{}, err
	}
	a.count++
	gs := allocation.GameServer{
		Name: fmt.Sprintf("gs-%d", a.count), Address: "10.0.0.1", Port: 7000 + a.count, NodeName: "node-a",
	}
	a.mu.Unlock()
	return gs, nil
}

func (a *scriptedAllocator) Requests() []allocation.Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]allocation.Request(nil), a.requests...)
}

// harness는 엔진과 그 의존성을 한 번에 구성한다.
type harness struct {
	t         *testing.T
	clock     *fakeClock
	allocator *scriptedAllocator
	store     *Store
	redis     *miniredis.Miniredis
	queue     *FakeQueue
	modes     *GameModes
	svc       *Service
	engine    *Engine
}

type harnessOpts struct {
	minPlayers, maxPlayers int
	maxWait                time.Duration
	// 0이면 하트비트 만료를 끈다. 다른 테스트가 폴링을 신경 쓰지 않도록 기본은 꺼 둔다.
	idleTimeout time.Duration
	// 0이면 10초. 시간 초과 테스트에서만 짧게 줄인다.
	allocationTimeout time.Duration
	// 0이면 5초. om-core 응답 없음 테스트에서만 짧게 줄인다.
	matchTimeout time.Duration
	// nil이 아니면 엔진이 FakeQueue 대신 이 함수가 돌려준 대기열을 쓴다(서비스는 그대로 FakeQueue).
	wrapQueue func(*FakeQueue) Queue
	router    routing.Router
}

func newHarness(t *testing.T, o harnessOpts) *harness {
	t.Helper()
	if o.minPlayers == 0 {
		o.minPlayers = 2
	}
	if o.maxPlayers == 0 {
		o.maxPlayers = 4
	}
	if o.maxWait == 0 {
		o.maxWait = 10 * time.Second
	}
	if o.router == nil {
		o.router = routing.Direct{}
	}
	if o.allocationTimeout == 0 {
		o.allocationTimeout = 10 * time.Second
	}
	if o.matchTimeout == 0 {
		o.matchTimeout = 5 * time.Second
	}

	opts := Options{
		TickInterval:      500 * time.Millisecond,
		QueueTimeout:      testQueueTimeout,
		IdleTimeout:       o.idleTimeout,
		AllocationTimeout: o.allocationTimeout,
		MatchTimeout:      o.matchTimeout,
		NoCapacityBackoff: 2 * time.Second,
		GameModes: map[string]GameModeOptions{
			testMode: {
				MinPlayers:    o.minPlayers,
				MaxPlayers:    o.maxPlayers,
				MaxWait:       o.maxWait,
				FleetSelector: map[string]string{"agones.dev/fleet": "lyra"},
			},
		},
	}

	h := &harness{
		t:         t,
		clock:     &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		allocator: &scriptedAllocator{hanging: make(chan struct{}, 8)},
		modes:     NewGameModes(opts.GameModes),
	}
	h.store, h.redis = newTestStore(t)
	h.queue = &FakeQueue{Clock: h.clock}
	m := metrics.New(prometheus.NewRegistry())
	log := slog.New(slog.DiscardHandler)
	h.svc = NewService(h.store, h.queue, h.modes, opts.QueueTimeout, h.clock, m, log)
	var engineQueue Queue = h.queue
	if o.wrapQueue != nil {
		engineQueue = o.wrapQueue(h.queue)
	}
	h.engine = NewEngine(h.modes, h.store, engineQueue, h.allocator, o.router, opts, h.clock, m, log)
	return h
}

func (h *harness) enqueue(playerID string) *Ticket {
	h.t.Helper()
	t, err := h.svc.Create(h.t.Context(), playerID, testMode)
	if err != nil {
		h.t.Fatalf("create ticket for %s: %v", playerID, err)
	}
	return t
}

// advance는 엔진의 가짜 시계와 Redis(miniredis)의 시간을 함께 돌린다.
// 엔진은 가짜 시계를 보고, 끝난 티켓의 보관 기간(EXPIRE)은 Redis 시간으로 흐르기 때문이다.
func (h *harness) advance(d time.Duration) {
	h.clock.Advance(d)
	h.redis.FastForward(d)
}

// get은 티켓을 Store에서 다시 읽는다. 받아 둔 티켓은 그때의 사본이라 이후의 변화가 보이지 않는다.
func (h *harness) get(tk *Ticket) *Ticket {
	h.t.Helper()
	return getTicket(h.t, h.store, tk.ID)
}

func (h *harness) tick() {
	h.t.Helper()
	if err := h.engine.RunOnce(context.Background()); err != nil {
		h.t.Fatalf("RunOnce: %v", err)
	}
}

// assertPolledStatus는 클라이언트처럼 Service.Get으로 조회해 상태를 확인한다.
// 조회는 하트비트로 기록되고, 대기 시간이 지난 티켓을 Expired로 바꾼다.
func (h *harness) assertPolledStatus(want Status, tickets ...*Ticket) {
	h.t.Helper()
	for _, tk := range tickets {
		got, err := h.svc.Get(h.t.Context(), tk.ID)
		if err != nil {
			h.t.Fatalf("Get(%s): %v", tk.ID, err)
		}
		if got.Status() != want {
			h.t.Errorf("ticket %s (%s): polled status = %s, want %s", tk.ID, tk.PlayerID, got.Status(), want)
		}
	}
}

// assertStatus는 티켓들의 지금 상태를 Store에서 다시 읽어 확인한다.
func (h *harness) assertStatus(want Status, tickets ...*Ticket) {
	h.t.Helper()
	for _, tk := range tickets {
		if got := h.get(tk).Status(); got != want {
			h.t.Errorf("ticket %s (%s): status = %s, want %s", tk.ID, tk.PlayerID, got, want)
		}
	}
}
