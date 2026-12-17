package matchmaking

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
)

func TestFullLobbyIsMatchedImmediately(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	var tickets []*Ticket
	for i := 1; i <= 4; i++ {
		tickets = append(tickets, h.enqueue(fmt.Sprintf("p%d", i)))
	}

	h.tick()

	h.assertStatus(StatusMatched, tickets...)
	matchIDs := map[string]bool{}
	for _, tk := range tickets {
		matchIDs[h.get(tk).Snapshot().Assignment.MatchID] = true
	}
	if len(matchIDs) != 1 {
		t.Errorf("players were split across %d matches, want 1", len(matchIDs))
	}
	if n := len(h.allocator.Requests()); n != 1 {
		t.Errorf("allocation requests = %d, want 1", n)
	}
}

func TestExtraPlayersStayQueuedForNextMatch(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	var tickets []*Ticket
	for i := 1; i <= 5; i++ {
		tickets = append(tickets, h.enqueue(fmt.Sprintf("p%d", i)))
	}

	h.tick()

	h.assertStatus(StatusMatched, tickets[:4]...)
	h.assertStatus(StatusQueued, tickets[4])
}

func TestPartialLobbyWaitsUntilMaxWaitThenMatches(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, maxWait: 10 * time.Second})
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick()
	h.assertStatus(StatusQueued, a, b)
	if n := len(h.allocator.Requests()); n != 0 {
		t.Fatalf("allocated before max wait: %d requests", n)
	}

	h.advance(10 * time.Second)
	h.tick()

	h.assertStatus(StatusMatched, a, b)
}

func TestBelowMinPlayersNeverMatches(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, maxWait: 10 * time.Second})
	a := h.enqueue("a")

	h.advance(60 * time.Second)
	h.tick()

	h.assertStatus(StatusQueued, a)
	if n := len(h.allocator.Requests()); n != 0 {
		t.Errorf("allocation requests = %d, want 0", n)
	}
}

func TestNoCapacityReturnsPlayersToFrontInOrderAndBacksOff(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.allocator.Then(allocation.ErrNoCapacity)
	// 세 티켓의 생성 시각은 똑같다. 그래도 만든 순서(a, b, c)가 지켜져야 한다.
	a, b, c := h.enqueue("a"), h.enqueue("b"), h.enqueue("c")

	h.tick()
	h.assertStatus(StatusQueued, a, b, c)
	if n := len(h.allocator.Requests()); n != 1 {
		t.Fatalf("allocation requests = %d, want 1", n)
	}

	// 백오프 중에는 할당을 다시 시도하지 않는다.
	h.advance(500 * time.Millisecond)
	h.tick()
	if n := len(h.allocator.Requests()); n != 1 {
		t.Fatalf("retried during backoff: %d requests", n)
	}

	// 백오프가 끝나면 원래 순서(a, b)대로 먼저 매칭된다.
	h.advance(2 * time.Second)
	h.tick()
	h.assertStatus(StatusMatched, a, b)
	h.assertStatus(StatusQueued, c)
}

// 할당 오류는 몇 번이 나도 플레이어를 대기열로 돌려보낸다. 오류가 그치면 그대로 매칭된다.
func TestAllocationErrorsReturnPlayersToQueue(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	boom := errors.New("boom")
	h.allocator.Then(boom).Then(boom).Then(boom)
	a, b := h.enqueue("a"), h.enqueue("b")

	for range 3 {
		h.tick()
		h.assertStatus(StatusQueued, a, b)
		h.advance(3 * time.Second) // 백오프(2초)를 넘긴다
	}

	h.tick() // 정해 둔 오류가 다 떨어져서 이번에는 할당된다.
	h.assertStatus(StatusMatched, a, b)
	if n := len(h.allocator.Requests()); n != 4 {
		t.Errorf("allocation requests = %d, want 4", n)
	}
}

// 할당 실패가 끝없이 이어지면 QueueTimeout(120초)이 지난 티켓은 매치에 더 나오지 않고, 조회하면 Expired다.
func TestEndlessAllocationErrorsEndInExpiry(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	boom := errors.New("boom")
	for range 100 {
		h.allocator.Then(boom)
	}
	a, b := h.enqueue("a"), h.enqueue("b")

	for elapsed := time.Duration(0); elapsed <= 120*time.Second; elapsed += 3 * time.Second {
		h.tick()
		h.assertStatus(StatusQueued, a, b)
		h.advance(3 * time.Second)
	}

	// 만든 지 123초: 대기열(om-core)이 티켓을 지워서 할당을 시도하지 않는다.
	requests := len(h.allocator.Requests())
	h.tick()
	if n := len(h.allocator.Requests()); n != requests {
		t.Errorf("allocation requests = %d, want %d", n, requests)
	}
	h.assertPolledStatus(StatusExpired, a, b)
}

// 할당 호출이 응답 없이 멈춰도 시간 제한이 지나면 틱이 끝나고, 플레이어는 대기열로 돌아간다.
func TestAllocationTimeoutReturnsPlayersToQueue(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, allocationTimeout: 20 * time.Millisecond})
	h.allocator.Then(errHang)
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick() // 20ms 뒤 시간 초과로 돌아와야 한다. 멈추면 테스트 전체 제한 시간에 걸린다.
	h.assertStatus(StatusQueued, a, b)

	h.advance(3 * time.Second)
	h.tick()
	h.assertStatus(StatusMatched, a, b)
}

// 서비스가 꺼지면서 끊긴 할당은 실패로 보지 않는다. 백오프 없이 플레이어를 대기열로 되돌린다.
func TestShutdownDuringAllocationSkipsBackoff(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.allocator.Then(errHang)
	a, b := h.enqueue("a"), h.enqueue("b")

	ctx, stop := context.WithCancel(context.Background())
	go func() {
		<-h.allocator.hanging // 할당 호출이 멈춘 걸 확인하고
		stop()                // 서비스 종료
	}()
	if err := h.engine.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce = %v, want context.Canceled", err)
	}
	h.assertStatus(StatusQueued, a, b)

	// 시계를 움직이지 않았다. 백오프가 걸렸다면 이번 틱은 할당을 건너뛴다.
	h.tick()
	h.assertStatus(StatusMatched, a, b)
}

// 대기 시간이 지난 티켓은 조회할 때 Expired로 바뀐다. 매칭 루프는 찾아다니지 않는다.
func TestQueuedTicketExpiresWhenPolledAfterTimeout(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	a := h.enqueue("a")

	h.advance(120 * time.Second)
	h.assertPolledStatus(StatusQueued, a) // 딱 120초는 아직이다.

	h.advance(time.Second)
	h.tick()
	h.assertStatus(StatusQueued, a) // 매칭 루프는 바꾸지 않는다.
	h.assertPolledStatus(StatusExpired, a)
	h.assertActive(false, a) // 대기열(om-core)도 같은 때 스스로 지웠다.
}

func TestCompletedTicketsArePurgedAfterRetention(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	a := h.enqueue("a")
	h.enqueue("b")
	h.tick()
	if _, err := h.store.Get(ctx, a.ID); err != nil {
		t.Fatal("matched ticket should still be queryable")
	}

	h.advance(301 * time.Second) // 보관 기간(300초)이 지나면 Redis가 지운다.

	if _, err := h.store.Get(ctx, a.ID); !errors.Is(err, ErrTicketNotFound) {
		t.Error("ticket should be purged after retention")
	}
}

func TestAllocationRequestCarriesSelectorLabelsAndPlayerList(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.enqueue("alice")
	h.enqueue("bob")

	h.tick()

	reqs := h.allocator.Requests()
	if len(reqs) != 1 {
		t.Fatalf("allocation requests = %d, want 1", len(reqs))
	}
	r := reqs[0]
	checks := []struct{ name, got, want string }{
		{"selector fleet", r.Selector["agones.dev/fleet"], "lyra"},
		{"label game mode", r.Labels[GameModeKey], testMode},
		{"label match id", r.Labels[MatchIDKey], r.MatchID},
		{"annotation players", r.Annotations[PlayersAnnotation], "alice,bob"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
}

func TestDirectRoutingReturnsGameServerAddress(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	a := h.enqueue("a")
	h.enqueue("b")

	h.tick()

	got := h.get(a).Snapshot().Assignment
	if got == nil || got.Host != "10.0.0.1" || got.Port != 7001 || got.RoutingToken != "" {
		t.Errorf("assignment = %+v, want 10.0.0.1:7001 without token", got)
	}
}

func TestQuilkinRoutingHidesGameServerAndRegistersUniqueTokens(t *testing.T) {
	router := routing.Quilkin{
		PublicHost: "proxy.example.com", PublicPort: 7777, TokenLength: 16, TokenAnnotation: "quilkin.dev/tokens",
	}
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, router: router})
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick()

	aa, ba := h.get(a).Snapshot().Assignment, h.get(b).Snapshot().Assignment
	if aa.Host != "proxy.example.com" || aa.Port != 7777 {
		t.Errorf("assignment points at %s:%d, want the proxy", aa.Host, aa.Port)
	}
	if aa.RoutingToken == "" || aa.RoutingToken == ba.RoutingToken {
		t.Errorf("tokens must be unique and non-empty: %q, %q", aa.RoutingToken, ba.RoutingToken)
	}
	if raw, err := base64.StdEncoding.DecodeString(aa.RoutingToken); err != nil || len(raw) != 16 {
		t.Errorf("token %q decodes to %d bytes (err %v), want 16", aa.RoutingToken, len(raw), err)
	}

	registered := strings.Split(h.allocator.Requests()[0].Annotations["quilkin.dev/tokens"], ",")
	if want := []string{aa.RoutingToken, ba.RoutingToken}; !slices.Equal(registered, want) {
		t.Errorf("registered tokens = %v, want %v", registered, want)
	}
}

// assertActive는 티켓들이 대기열(om-core)에서 켜져 있는지 확인한다. 켜진 티켓만 매치에 나온다.
func (h *harness) assertActive(want bool, tickets ...*Ticket) {
	h.t.Helper()
	for _, tk := range tickets {
		if got := h.queue.IsActive(tk.ID); got != want {
			h.t.Errorf("ticket %s (%s): active = %v, want %v", tk.ID, tk.PlayerID, got, want)
		}
	}
}

// 대기열은 매치에 넣은 티켓을 끈다. 할당에 실패하면 엔진이 다시 켜야 다음 매치에 나온다.
func TestFailedAllocationReactivatesPlayers(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.allocator.Then(allocation.ErrNoCapacity)
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick()

	h.assertStatus(StatusQueued, a, b)
	h.assertActive(true, a, b)
}

// 첫 매치의 할당이 실패하면 남은 매치는 할당하지 않고 다시 켠다. 백오프가 끝나면 둘 다 할당된다.
func TestRemainingMatchesAreReactivatedWhenAllocationFails(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.allocator.Then(allocation.ErrNoCapacity)
	a, b, c, d := h.enqueue("a"), h.enqueue("b"), h.enqueue("c"), h.enqueue("d")

	h.tick() // 대기열이 [a b] [c d]를 돌려주고 넷 모두 끈다. [a b]의 할당이 실패한다.
	h.assertStatus(StatusQueued, a, b, c, d)
	h.assertActive(true, a, b, c, d)
	if n := len(h.allocator.Requests()); n != 1 {
		t.Fatalf("allocation requests = %d, want 1", n)
	}

	h.advance(3 * time.Second) // 백오프(2초)를 넘긴다
	h.tick()
	h.assertStatus(StatusMatched, a, b, c, d)
	h.assertActive(false, a, b, c, d) // 할당한 티켓은 다시 켜지 않는다.
}

// 매치를 받은 뒤 취소된 티켓이 빠져 인원이 모자라면 이번 틱은 멈춘다.
// 남은 플레이어는 다시 켜고, 걸러진 티켓은 켜지 않는다. 다음 틱에 다시 매칭된다.
func TestShortMatchStopsTickAndReactivatesOthers(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	a, b, c, d := h.enqueue("a"), h.enqueue("b"), h.enqueue("c"), h.enqueue("d")
	// 대기열에서는 켜진 채로, Redis 상태만 Cancelled로 바꿔 "매치에는 들었는데 이미 취소된" 상태를 만든다.
	h.redis.HSet(keyTicket+b.ID, "status", StatusCancelled.String())

	h.tick() // [a b]는 b의 전이가 실패해 a 혼자 남는다. 여기서 멈추고 [c d]는 손대지 않는다.

	h.assertStatus(StatusQueued, a, c, d)
	h.assertActive(true, a, c, d)
	// 다시 켜면 b는 매 틱 매치에 나왔다가 걸러지기를 되풀이한다.
	h.assertActive(false, b)
	if n := len(h.allocator.Requests()); n != 0 {
		t.Fatalf("allocation requests = %d, want 0", n)
	}

	h.tick() // 백오프가 없으므로 바로 다시 매칭된다.
	h.assertStatus(StatusMatched, a, c)
	h.assertStatus(StatusQueued, d)
}

// 할당 중에 서비스가 꺼지면 이번 매치는 되돌리고 남은 매치도 다시 켠다.
func TestShutdownReactivatesRemainingMatches(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.allocator.Then(errHang)
	a, b, c, d := h.enqueue("a"), h.enqueue("b"), h.enqueue("c"), h.enqueue("d")

	ctx, stop := context.WithCancel(context.Background())
	go func() {
		<-h.allocator.hanging // [a b]의 할당 호출이 멈춘 걸 확인하고
		stop()                // 서비스 종료
	}()
	if err := h.engine.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce = %v, want context.Canceled", err)
	}

	h.assertStatus(StatusQueued, a, b, c, d)
	h.assertActive(true, a, b, c, d)
}

// 대기열에서 매치를 받지 못하면 틱이 오류를 돌려주고, 티켓은 그대로 기다린다.
func TestMatchesErrorFailsTickAndLeavesTicketsWaiting(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	a, b := h.enqueue("a"), h.enqueue("b")
	boom := errors.New("om-core unavailable")
	h.queue.MatchesErr = boom

	if err := h.engine.RunOnce(t.Context()); !errors.Is(err, boom) {
		t.Fatalf("RunOnce = %v, want %v", err, boom)
	}
	h.assertStatus(StatusQueued, a, b)
	h.assertActive(true, a, b)
	if n := len(h.allocator.Requests()); n != 0 {
		t.Fatalf("allocation requests = %d, want 0", n)
	}

	h.queue.MatchesErr = nil // 대기열이 돌아오면 그대로 매칭된다.
	h.tick()
	h.assertStatus(StatusMatched, a, b)
}

// hangingQueue는 처음 hangs번의 Matches가 응답 없이 멈추는 대기열이다(om-core가 멈추거나 네트워크가 끊긴 경우).
// ctx가 끝나야 돌아온다. 나머지 메서드는 감싼 FakeQueue가 처리한다.
type hangingQueue struct {
	*FakeQueue
	mu    sync.Mutex
	hangs int
}

func (q *hangingQueue) Matches(ctx context.Context, mode *GameMode) ([][]*Ticket, error) {
	q.mu.Lock()
	hang := q.hangs > 0
	if hang {
		q.hangs--
	}
	q.mu.Unlock()
	if hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return q.FakeQueue.Matches(ctx, mode)
}

// om-core가 응답하지 않아도 시간 제한이 지나면 틱이 끝난다. 티켓은 그대로 기다리다 다음 틱에 매칭된다.
func TestMatchesTimeoutEndsTick(t *testing.T) {
	h := newHarness(t, harnessOpts{
		minPlayers: 2, maxPlayers: 2,
		matchTimeout: 20 * time.Millisecond,
		wrapQueue:    func(q *FakeQueue) Queue { return &hangingQueue{FakeQueue: q, hangs: 1} },
	})
	a, b := h.enqueue("a"), h.enqueue("b")

	// 시간 제한이 없으면 RunOnce가 돌아오지 않는다. 테스트 전체 제한 시간까지 기다리지 않도록 따로 지켜본다.
	errc := make(chan error, 1)
	go func() { errc <- h.engine.RunOnce(context.Background()) }()
	select {
	case err := <-errc:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RunOnce = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunOnce is still blocked: Matches has no time limit")
	}
	h.assertStatus(StatusQueued, a, b)
	h.assertActive(true, a, b)

	h.tick()
	h.assertStatus(StatusMatched, a, b)
}

// 되돌린 티켓을 다시 켜지 못하면 그 티켓은 만료될 때까지 매치에 나오지 않는다. 그래서 오류로 알린다.
func TestReactivateFailureIsReported(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	h.allocator.Then(allocation.ErrNoCapacity)
	a, b := h.enqueue("a"), h.enqueue("b")
	boom := errors.New("om-core unavailable")
	h.queue.ActivateErr = boom

	if err := h.engine.RunOnce(t.Context()); !errors.Is(err, boom) {
		t.Fatalf("RunOnce = %v, want %v", err, boom)
	}
	h.assertStatus(StatusQueued, a, b)
	h.assertActive(false, a, b)
}
