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

// 할당 오류는 몇 번이 나도 플레이어를 대기열로 돌려보낸다. 오류가 그치면 그대로 매칭된다.
func TestAllocationErrorsReturnPlayersToQueue(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	boom := errors.New("boom")
	h.allocator.Then(boom).Then(boom).Then(boom)
	a, b := h.enqueue("a"), h.enqueue("b")

	for range 3 {
		h.tick()
		assertStatus(t, StatusQueued, a, b)
		h.clock.Advance(3 * time.Second) // 백오프(2초)를 넘긴다
	}

	h.tick() // 정해 둔 오류가 다 떨어져서 이번에는 할당된다.
	assertStatus(t, StatusMatched, a, b)
	if n := len(h.allocator.Requests()); n != 4 {
		t.Errorf("allocation requests = %d, want 4", n)
	}
}

// 할당 실패가 끝없이 이어지면 QueueTimeout(120초)이 지난 티켓이 Expired로 끝난다.
func TestEndlessAllocationErrorsEndInExpiry(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	boom := errors.New("boom")
	for range 100 {
		h.allocator.Then(boom)
	}
	a, b := h.enqueue("a"), h.enqueue("b")

	for elapsed := time.Duration(0); elapsed <= 120*time.Second; elapsed += 3 * time.Second {
		h.tick()
		assertStatus(t, StatusQueued, a, b)
		h.clock.Advance(3 * time.Second)
	}

	h.tick() // 만든 지 123초: 할당 시도 전에 만료된다.
	assertStatus(t, StatusExpired, a, b)
}

// 할당 호출이 응답 없이 멈춰도 시간 제한이 지나면 틱이 끝나고, 플레이어는 대기열로 돌아간다.
func TestAllocationTimeoutReturnsPlayersToQueue(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, allocationTimeout: 20 * time.Millisecond})
	h.allocator.Then(errHang)
	a, b := h.enqueue("a"), h.enqueue("b")

	h.tick() // 20ms 뒤 시간 초과로 돌아와야 한다. 멈추면 테스트 전체 제한 시간에 걸린다.
	assertStatus(t, StatusQueued, a, b)

	h.clock.Advance(3 * time.Second)
	h.tick()
	assertStatus(t, StatusMatched, a, b)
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
	assertStatus(t, StatusQueued, a, b)

	// 시계를 움직이지 않았다. 백오프가 걸렸다면 이번 틱은 할당을 건너뛴다.
	h.tick()
	assertStatus(t, StatusMatched, a, b)
}

func TestQueuedTicketExpiresAfterTimeout(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	a := h.enqueue("a")

	h.clock.Advance(121 * time.Second)
	h.tick()

	assertStatus(t, StatusExpired, a)
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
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

	h.clock.Advance(301 * time.Second)
	h.tick()

	if _, err := h.store.Get(ctx, a.ID); !errors.Is(err, ErrTicketNotFound) {
		t.Error("ticket should be purged after retention")
	}
}

// addGhost는 취소된 티켓이 대기열에 남은 상태를 만든다. returnToQueue가 상태를 Queued로 되돌린 뒤
// 대기열에 넣기 전에 취소가 끼어든 경우와 같은 결과다. 보관 기간이 지나 Store에서 지워질 때까지 시계를 돌린다.
func addGhost(h *harness) *Ticket {
	h.t.Helper()
	ctx := h.t.Context()
	ghost := h.enqueue("ghost")
	if err := h.svc.Cancel(ctx, ghost.ID); err != nil {
		h.t.Fatal(err)
	}
	if err := h.pool.Add(ctx, ghost); err != nil {
		h.t.Fatal(err)
	}
	h.clock.Advance(301 * time.Second)
	h.tick() // 보관 기간이 지난 ghost를 Store에서 지운다. 대기열에는 남는다.
	if _, err := h.store.Get(ctx, ghost.ID); !errors.Is(err, ErrTicketNotFound) {
		h.t.Fatal("ghost should be purged from store")
	}
	return ghost
}

func TestTicketMissingFromStoreDoesNotBlockMode(t *testing.T) {
	// idleTimeout을 켜서 두 만료 규칙(오래됨, 조회 끊김)이 모두 ghost를 만나게 한다.
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, idleTimeout: 30 * time.Second})
	addGhost(h)

	b, c := h.enqueue("b"), h.enqueue("c")
	h.clock.Advance(11 * time.Second) // MaxWait(10s)이 지나 b, c 두 명으로 매치
	h.tick()                          // 오류가 나면 tick이 테스트를 실패시킨다

	assertStatus(t, StatusMatched, b, c)
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0 (ghost should be removed)", n)
	}
}

// QueueTimeout이 보관 기간보다 길면 만료 단계보다 매칭 단계가 먼저 ghost를 만난다.
// processMode를 직접 불러 그 경로를 확인한다.
func TestProcessModeSkipsTicketMissingFromStore(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	addGhost(h)

	b, c := h.enqueue("b"), h.enqueue("c")
	mode, _ := h.modes.Get(testMode)
	if err := h.engine.processMode(ctx, mode); err != nil {
		t.Fatalf("processMode: %v", err)
	}

	assertStatus(t, StatusMatched, b, c)
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0 (ghost should be dropped)", n)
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
