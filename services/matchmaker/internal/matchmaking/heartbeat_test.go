package matchmaking

import (
	"testing"
	"time"
)

// 하트비트 테스트: 클라이언트는 GetTicket(Service.Get)을 폴링하고,
// 폴링이 idleTimeout 이상 끊긴 대기 티켓은 매칭 루프가 Expired로 정리한다.

func TestIdleTicketExpiresWhenPollingStops(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, idleTimeout: 10 * time.Second})
	a := h.enqueue("a")

	h.clock.Advance(9 * time.Second)
	h.tick()
	assertStatus(t, StatusQueued, a)

	h.clock.Advance(2 * time.Second)
	h.tick()
	assertStatus(t, StatusExpired, a)
	if n := len(h.pool.List(testMode)); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
	// 만료되면 활성 티켓이 풀려서, 다시 접속한 플레이어가 새 티켓을 만들 수 있다.
	if _, err := h.svc.Create(ctx, "a", testMode); err != nil {
		t.Errorf("re-queue after idle expiry: %v", err)
	}
}

func TestPollingKeepsTicketQueued(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4, idleTimeout: 10 * time.Second})
	a := h.enqueue("a")

	// 5초마다 조회하면 30초가 지나도 살아 있다.
	for range 6 {
		h.clock.Advance(5 * time.Second)
		if _, err := h.svc.Get(ctx, a.ID); err != nil {
			t.Fatalf("Get: %v", err)
		}
		h.tick()
	}
	assertStatus(t, StatusQueued, a)
}

func TestIdlePlayerIsNotMatched(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, idleTimeout: 10 * time.Second})
	gone := h.enqueue("gone")
	h.clock.Advance(11 * time.Second)

	// "gone"은 11초 동안 조회하지 않았다. 같은 틱에 두 명이 새로 들어와도 "gone"은 매치에 끼지 않는다.
	b := h.enqueue("b")
	c := h.enqueue("c")
	h.tick()

	assertStatus(t, StatusExpired, gone)
	assertStatus(t, StatusMatched, b, c)
	if n := len(h.allocator.requests); n != 1 {
		t.Errorf("allocations = %d, want 1", n)
	}
}

func TestZeroIdleTimeoutDisablesHeartbeat(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	a := h.enqueue("a")

	h.clock.Advance(60 * time.Second)
	h.tick()
	assertStatus(t, StatusQueued, a)
}

func TestTouchIgnoresFinishedTicket(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	tk := NewTicket("t1", "p1", testMode, start)
	s.TryAdd(ctx, tk)
	s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start.Add(time.Second))

	s.Touch(ctx, "t1", start.Add(5*time.Second))
	if got := tk.LastSeen(); !got.Equal(start) {
		t.Errorf("LastSeen = %v, want %v (finished tickets do not record heartbeats)", got, start)
	}
	if ok, _ := s.ExpireIfIdle(ctx, "t1", start.Add(time.Hour), start.Add(time.Hour)); ok {
		t.Error("ExpireIfIdle succeeded on a cancelled ticket")
	}
}
