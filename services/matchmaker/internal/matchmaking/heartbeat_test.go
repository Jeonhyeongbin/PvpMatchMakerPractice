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

	h.advance(9 * time.Second)
	h.tick()
	h.assertStatus(StatusQueued, a)

	h.advance(2 * time.Second)
	h.tick()
	h.assertStatus(StatusExpired, a)
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
	// 대기열(om-core)에서도 꺼서 매치에 나오지 않게 한다. 대기열 쪽 티켓은 만든 지 120초가 지나야 지워진다.
	h.assertActive(false, a)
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
		h.advance(5 * time.Second)
		if _, err := h.svc.Get(ctx, a.ID); err != nil {
			t.Fatalf("Get: %v", err)
		}
		h.tick()
	}
	h.assertStatus(StatusQueued, a)
}

func TestIdlePlayerIsNotMatched(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, idleTimeout: 10 * time.Second})
	gone := h.enqueue("gone")
	h.advance(11 * time.Second)

	// "gone"은 11초 동안 조회하지 않았다. 같은 틱에 두 명이 새로 들어와도 "gone"은 매치에 끼지 않는다.
	// 만료하면서 대기열에서도 끄기 때문이다. 켜져 있으면 가장 오래 기다린 "gone"이 b와 묶였다가
	// 전이에서 걸러지고, 이번 틱에는 아무도 매칭되지 않는다.
	b := h.enqueue("b")
	c := h.enqueue("c")
	h.tick()

	h.assertStatus(StatusExpired, gone)
	h.assertStatus(StatusMatched, b, c)
	if n := len(h.allocator.requests); n != 1 {
		t.Errorf("allocations = %d, want 1", n)
	}
}

func TestZeroIdleTimeoutDisablesHeartbeat(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	a := h.enqueue("a")

	h.advance(60 * time.Second)
	h.tick()
	h.assertStatus(StatusQueued, a)
}
