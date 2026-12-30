package matchmaking

import (
	"testing"
	"time"
)

// 하트비트 테스트: 클라이언트는 GetTicket(Service.Get)을 폴링하고,
// 폴링이 idleTimeout 이상 끊긴 대기 티켓은 매칭 루프가 매치에서 꺼낼 때 Expired로 정리한다.

func TestIdleTicketExpiresWhenMatched(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, idleTimeout: 10 * time.Second})
	a := h.enqueue("a")

	// 혼자서는 매치가 만들어지지 않으므로, 조회가 끊겨도 아직 Queued다.
	h.advance(11 * time.Second)
	h.tick()
	h.assertStatus(StatusQueued, a)

	// b가 들어와 [a b] 매치가 나오면, 11초 동안 조회하지 않은 a는 꺼내지 않고 만료한다.
	b := h.enqueue("b")
	h.tick()
	h.assertStatus(StatusExpired, a)
	h.assertStatus(StatusQueued, b)
	if n := len(h.allocator.Requests()); n != 0 {
		t.Errorf("allocation requests = %d, want 0", n)
	}
	// a는 다시 켜지 않는다. b는 다음 매칭을 기다리도록 다시 켠다.
	h.assertActive(false, a)
	h.assertActive(true, b)
	// 만료되면 활성 티켓이 풀려서, 다시 접속한 플레이어가 새 티켓을 만들 수 있다.
	if _, err := h.svc.Create(ctx, "a", testMode); err != nil {
		t.Errorf("re-queue after idle expiry: %v", err)
	}
}

func TestPollingKeepsTicketMatchable(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2, idleTimeout: 10 * time.Second})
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

	b := h.enqueue("b")
	h.tick()
	h.assertStatus(StatusMatched, a, b)
}
