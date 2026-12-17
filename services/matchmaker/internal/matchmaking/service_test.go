package matchmaking

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

// 대기 시간이 지났는데 조회하지 않아 Queued로 남은 티켓은, 같은 플레이어가 다시 참가할 때 만료하고 새 티켓을 만든다.
func TestCreateReplacesTimedOutTicket(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	old := h.enqueue("a")

	h.advance(121 * time.Second)
	h.assertStatus(StatusQueued, old)

	tk, err := h.svc.Create(ctx, "a", testMode)
	if err != nil {
		t.Fatalf("re-queue after queue timeout: %v", err)
	}
	h.assertStatus(StatusExpired, old)
	h.assertStatus(StatusQueued, tk)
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

// 아래는 서비스와 대기열(Queue)의 연결을 본다. 하네스의 대기열은 FakeQueue라 ID가 fq-1, fq-2, ... 순서로 나온다.

func TestCreateUsesQueueTicketIDAndActivatesIt(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tk := h.enqueue("a")

	if tk.ID != "fq-1" {
		t.Errorf("ticket ID = %q, want the queue's ID fq-1", tk.ID)
	}
	h.assertStatus(StatusQueued, tk)
	if !h.queue.IsActive(tk.ID) {
		t.Error("queue ticket is not active")
	}
}

func TestRejectedCreateLeavesQueueTicketInactive(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	first := h.enqueue("a") // fq-1

	var queued *AlreadyQueuedError
	if _, err := h.svc.Create(ctx, "a", testMode); !errors.As(err, &queued) {
		t.Fatalf("err = %v, want AlreadyQueuedError", err)
	}
	// 두 번째 요청이 대기열에 만든 fq-2는 켜지지 않고 Store에도 없다. 켜졌다면 a가 대기열에 두 번 선다.
	if h.queue.IsActive("fq-2") {
		t.Error("rejected ticket fq-2 is active in the queue")
	}
	if _, err := h.store.Get(ctx, "fq-2"); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("Get(fq-2) err = %v, want ErrTicketNotFound", err)
	}
	if !h.queue.IsActive(first.ID) {
		t.Error("first ticket was deactivated")
	}
}

func TestCreateFailsWhenQueueCreateFails(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	boom := errors.New("om-core unavailable")
	h.queue.CreateErr = boom

	if _, err := h.svc.Create(ctx, "a", testMode); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	// Store에는 아무것도 저장되지 않았으므로 같은 플레이어가 바로 다시 참가할 수 있다.
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
	h.queue.CreateErr = nil
	h.enqueue("a")
}

func TestActivateFailureFailsTicketAndFreesPlayer(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	boom := errors.New("om-core unavailable")
	h.queue.ActivateErr = boom

	if _, err := h.svc.Create(ctx, "a", testMode); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	// 켜지 못한 티켓(fq-1)은 매칭될 수 없으므로 Failed로 끝나고 Redis 대기열에서도 빠진다.
	if got := getTicket(t, h.store, "fq-1").Status(); got != StatusFailed {
		t.Errorf("status = %s, want Failed", got)
	}
	if n := h.queueLen(); n != 0 {
		t.Errorf("queue length = %d, want 0", n)
	}
	// 끝난 티켓이라 같은 플레이어가 다시 참가할 수 있다.
	h.queue.ActivateErr = nil
	retry := h.enqueue("a")
	if !h.queue.IsActive(retry.ID) {
		t.Error("retried ticket is not active")
	}
}

func TestCancelDeactivatesQueueTicket(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	tk := h.enqueue("a")

	if err := h.svc.Cancel(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if h.queue.IsActive(tk.ID) {
		t.Error("cancelled ticket is still active in the queue")
	}
}

func TestCancelSucceedsWhenDeactivateFails(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	tk := h.enqueue("a")
	h.queue.DeactivateErr = errors.New("om-core unavailable")

	if err := h.svc.Cancel(ctx, tk.ID); err != nil {
		t.Fatalf("Cancel err = %v, want nil", err)
	}
	h.assertStatus(StatusCancelled, tk)
	// 대기열 티켓은 켜진 채로 남는다. 매치에 나와도 엔진의 Queued → Allocating 전이가 Cancelled를 보고 거른다.
	if !h.queue.IsActive(tk.ID) {
		t.Error("queue ticket was deactivated although Deactivate failed")
	}
}
