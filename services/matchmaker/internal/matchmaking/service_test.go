package matchmaking

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestUnknownGameModeIsRejected(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	if _, err := h.svc.Create(ctx, "a", "battle-royale"); !errors.Is(err, ErrUnknownGameMode) {
		t.Errorf("err = %v, want ErrUnknownGameMode", err)
	}
}

func TestGameModeLookupIsCaseInsensitive(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	tk, err := h.svc.Create(ctx, "a", "ELIMINATION")
	if err != nil {
		t.Fatal(err)
	}
	if tk.GameMode != testMode {
		t.Errorf("game mode = %q, want normalized %q", tk.GameMode, testMode)
	}
}

func TestPlayerCannotHoldTwoActiveTickets(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	first := h.enqueue("a")

	_, err := h.svc.Create(ctx, "a", testMode)

	var queued *AlreadyQueuedError
	if !errors.As(err, &queued) {
		t.Fatalf("err = %v, want AlreadyQueuedError", err)
	}
	if queued.Existing == nil || queued.Existing.ID != first.ID {
		t.Errorf("existing ticket = %s, want %s", queued.Existing.ID, first.ID)
	}
}

func TestCancelRemovesTicketFromQueueAndFreesPlayer(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	tk := h.enqueue("a")

	if err := h.svc.Cancel(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	h.assertStatus(StatusCancelled, tk)
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
	if _, err := h.svc.Create(ctx, "a", testMode); err != nil {
		t.Errorf("re-queue after cancel: %v", err)
	}
}

func TestCancelIsIdempotent(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 4})
	a := h.enqueue("a")

	if err := h.svc.Cancel(ctx, a.ID); err != nil {
		t.Fatalf("first cancel: %v", err)
	}
	// 응답이 사라져 클라이언트가 같은 취소를 다시 보낸 상황.
	if err := h.svc.Cancel(ctx, a.ID); err != nil {
		t.Errorf("second cancel = %v, want success", err)
	}
	h.assertStatus(StatusCancelled, a)
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
}

func TestMatchedTicketCannotBeCancelled(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 2})
	a := h.enqueue("a")
	h.enqueue("b")
	h.tick()

	if err := h.svc.Cancel(ctx, a.ID); !errors.Is(err, ErrNotCancellable) {
		t.Errorf("err = %v, want ErrNotCancellable", err)
	}
}

func TestCancelUnknownTicketReturnsNotFound(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	if err := h.svc.Cancel(ctx, "nope"); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("err = %v, want ErrTicketNotFound", err)
	}
}

func TestTicketCancelledWhileTakenFromQueueIsDroppedFromMatch(t *testing.T) {
	h := newHarness(t, harnessOpts{minPlayers: 2, maxPlayers: 3})
	a, b, c := h.enqueue("a"), h.enqueue("b"), h.enqueue("c")

	// 엔진이 대기열을 읽은 직후, 할당을 시작하기 전에 취소되는 경합을 흉내낸다.
	// 정상 취소는 대기열에서도 빼므로, Redis의 상태 필드만 직접 바꿔 "읽은 명단에는 있는데 이미 취소된" 상태를 만든다.
	// 엔진은 c까지 세 명으로 매치를 고르지만, Queued → Allocating 전이가 실패해 c를 빼고 할당한다.
	h.redis.HSet(keyTicket+c.ID, "status", StatusCancelled.String())

	h.tick()

	h.assertStatus(StatusMatched, a, b)
	h.assertStatus(StatusCancelled, c)
	if got := h.allocator.Requests()[0].Annotations[PlayersAnnotation]; got != "a,b" {
		t.Errorf("players annotation = %q, want %q", got, "a,b")
	}
}

// 같은 플레이어가 동시에 티켓을 여러 번 요청해도 하나만 만들어진다.
func TestConcurrentCreateForSamePlayerCreatesOneTicket(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	var created atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, err := h.svc.Create(ctx, "same-player", testMode); err == nil {
				created.Add(1)
			}
		})
	}
	wg.Wait()

	if n := created.Load(); n != 1 {
		t.Errorf("created %d tickets, want 1", n)
	}
	if n := h.queueLen(); n != 1 {
		t.Errorf("queue length = %d, want 1", n)
	}
}

// 취소와 할당 시작이 동시에 일어나도 둘 중 하나만 성공한다.
func TestCancelAndBeginAllocationRaceHasOneWinner(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	for i := range 200 {
		tk := h.enqueue(fmt.Sprintf("p%d", i))
		var cancelled, allocating bool
		var wg sync.WaitGroup
		now := h.clock.Now()
		wg.Go(func() { cancelled, _, _ = h.store.Transition(ctx, tk.ID, StatusQueued, StatusCancelled, now) })
		wg.Go(func() { allocating, _, _ = h.store.Transition(ctx, tk.ID, StatusQueued, StatusAllocating, now) })
		wg.Wait()

		if cancelled == allocating {
			t.Fatalf("iteration %d: cancelled=%v allocating=%v, want exactly one winner", i, cancelled, allocating)
		}
	}
}
