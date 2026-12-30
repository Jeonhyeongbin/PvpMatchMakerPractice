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
