package matchmaking

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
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

	assertStatus(t, StatusMatched, tickets...)
	matchIDs := map[string]bool{}
	for _, tk := range tickets {
		matchIDs[tk.Snapshot().Assignment.MatchID] = true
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

	assertStatus(t, StatusMatched, tickets[:4]...)
	assertStatus(t, StatusQueued, tickets[4])
}

func TestPartialLobbyWaitsUntilMaxWaitThenMatches(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, maxWait: 10 * time.Second})
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick()
	assertStatus(t, StatusQueued, a, b)
	if n := len(h.allocator.Requests()); n != 0 {
		t.Fatalf("allocated before max wait: %d requests", n)
	}

	h.clock.Advance(10 * time.Second)
	h.tick()

	assertStatus(t, StatusMatched, a, b)
}

func TestBelowMinPlayersNeverMatches(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, maxWait: 10 * time.Second})
	a := h.enqueue("a")

	h.clock.Advance(60 * time.Second)
	h.tick()

	assertStatus(t, StatusQueued, a)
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
	assertStatus(t, StatusQueued, a, b, c)
	if n := len(h.allocator.Requests()); n != 1 {
		t.Fatalf("allocation requests = %d, want 1", n)
	}

	// 백오프 중에는 할당을 다시 시도하지 않는다.
	h.clock.Advance(500 * time.Millisecond)
	h.tick()
	if n := len(h.allocator.Requests()); n != 1 {
		t.Fatalf("retried during backoff: %d requests", n)
	}

	// 백오프가 끝나면 원래 순서(a, b)대로 먼저 매칭된다.
	h.clock.Advance(2 * time.Second)
	h.tick()
	assertStatus(t, StatusMatched, a, b)
	assertStatus(t, StatusQueued, c)
}

func TestRepeatedAllocationErrorsFailTheTicket(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2}) // MaxAllocationErrors = 2
	boom := errors.New("boom")
	h.allocator.Then(boom).Then(boom)
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick()
	assertStatus(t, StatusQueued, a)

	h.clock.Advance(3 * time.Second)
	h.tick()

	assertStatus(t, StatusFailed, a, b)
	if got := a.Snapshot().FailureReason; got != "boom" {
		t.Errorf("failure reason = %q, want %q", got, "boom")
	}

	// 실패한 플레이어는 다시 큐에 들어올 수 있다.
	if _, err := h.svc.Create("a", testMode); err != nil {
		t.Errorf("re-queue after failure: %v", err)
	}
}

// 빈 서버가 없어서 되돌아간 시도는 할당 오류로 세지 않는다.
// 예전에는 할당을 시작할 때마다 횟수를 올려서, 빈 서버 없음 뒤의 첫 오류 한 번에 Failed가 됐다.
func TestNoCapacityDoesNotCountTowardAllocationErrors(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2}) // MaxAllocationErrors = 2
	boom := errors.New("boom")
	h.allocator.Then(allocation.ErrNoCapacity).Then(allocation.ErrNoCapacity).Then(boom).Then(boom)
	a, b := h.enqueue("a"), h.enqueue("b")

	// 빈 서버 없음 두 번, 오류 한 번: 오류가 한 번뿐이라 아직 대기 중이어야 한다.
	for range 3 {
		h.tick()
		h.clock.Advance(3 * time.Second) // 백오프(2초)를 넘긴다
	}
	assertStatus(t, StatusQueued, a, b)

	// 두 번째 오류에서 Failed.
	h.tick()
	assertStatus(t, StatusFailed, a, b)
	if n := len(h.allocator.Requests()); n != 4 {
		t.Errorf("allocation requests = %d, want 4", n)
	}
}

// 할당 호출이 응답 없이 멈춰도 시간 제한이 지나면 틱이 끝나고, 시간 초과는 할당 오류로 센다.
func TestAllocationTimeoutCountsAsAllocationError(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, allocationTimeout: 20 * time.Millisecond})
	h.allocator.Then(errHang).Then(errHang)
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick() // 20ms 뒤 시간 초과로 돌아와야 한다. 멈추면 테스트 전체 제한 시간에 걸린다.
	assertStatus(t, StatusQueued, a, b)

	h.clock.Advance(3 * time.Second)
	h.tick()
	assertStatus(t, StatusFailed, a, b)
	if got := a.Snapshot().FailureReason; !strings.Contains(got, context.DeadlineExceeded.Error()) {
		t.Errorf("failure reason = %q, want it to mention %q", got, context.DeadlineExceeded)
	}
}

// 서비스가 꺼지면서 끊긴 할당은 할당 오류로 세지 않고 플레이어를 대기열로 되돌린다.
func TestShutdownDuringAllocationIsNotCounted(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2}) // MaxAllocationErrors = 2
	boom := errors.New("boom")
	h.allocator.Then(errHang).Then(boom)
	a, b := h.enqueue("a"), h.enqueue("b")

	ctx, stop := context.WithCancel(context.Background())
	go func() {
		<-h.allocator.hanging // 할당 호출이 멈춘 걸 확인하고
		stop()                // 서비스 종료
	}()
	if err := h.engine.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce = %v, want context.Canceled", err)
	}
	assertStatus(t, StatusQueued, a, b)

	// 종료로 끊긴 호출이 세어졌다면 이번 오류가 두 번째라 Failed가 된다.
	h.clock.Advance(3 * time.Second)
	h.tick()
	assertStatus(t, StatusQueued, a, b)
}

func TestQueuedTicketExpiresAfterTimeout(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	a := h.enqueue("a")

	h.clock.Advance(121 * time.Second)
	h.tick()

	assertStatus(t, StatusExpired, a)
	if n := len(h.pool.List(testMode)); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
}

func TestCompletedTicketsArePurgedAfterRetention(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	a := h.enqueue("a")
	h.enqueue("b")
	h.tick()
	if _, ok := h.store.Get(a.ID); !ok {
		t.Fatal("matched ticket should still be queryable")
	}

	h.clock.Advance(301 * time.Second)
	h.tick()

	if _, ok := h.store.Get(a.ID); ok {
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

	got := a.Snapshot().Assignment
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

	aa, ba := a.Snapshot().Assignment, b.Snapshot().Assignment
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
