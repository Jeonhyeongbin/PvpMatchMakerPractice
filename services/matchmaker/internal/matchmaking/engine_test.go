package matchmaking

import (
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
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2}) // MaxAllocationAttempts = 2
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
