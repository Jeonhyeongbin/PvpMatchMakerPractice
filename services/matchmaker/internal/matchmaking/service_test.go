package matchmaking

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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
	h.assertActive(false, tk)
	if _, err := h.svc.Create(ctx, "a", testMode); err != nil {
		t.Errorf("re-queue after cancel: %v", err)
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
	h.assertActive(false, c) // 다시 켜면 매 틱 매치에 나왔다가 걸러지기를 되풀이한다.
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
}

// 아래는 서비스와 대기열(Queue)의 연결을 본다. 하네스의 대기열은 FakeQueue라 ID가 fq-1, fq-2, ... 순서로 나온다.

// 진행 중인 티켓이 있는 플레이어의 요청은 대기열에 티켓을 만들기 전에 거절한다.
// 대기열에는 지우는 기능이 없어서, 만들었다면 거절할 때마다 꺼진 티켓이 queueTimeout까지 하나씩 남는다.
func TestRejectedCreateDoesNotCreateQueueTicket(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	first := h.enqueue("a") // fq-1

	for range 5 {
		var queued *AlreadyQueuedError
		if _, err := h.svc.Create(ctx, "a", testMode); !errors.As(err, &queued) {
			t.Fatalf("err = %v, want AlreadyQueuedError", err)
		}
		if queued.Existing == nil || queued.Existing.ID != first.ID {
			t.Fatalf("existing ticket = %v, want %s", queued.Existing, first.ID)
		}
	}
	if !h.queue.IsActive(first.ID) {
		t.Error("first ticket was deactivated")
	}
	// FakeQueue는 만든 순서대로 ID를 붙인다. 거절된 요청이 대기열에 티켓을 만들었다면 fq-7이 나온다.
	if b := h.enqueue("b"); b.ID != "fq-2" {
		t.Errorf("next queue ticket ID = %q, want fq-2 (rejected creates made queue tickets)", b.ID)
	}
}

func TestActivateFailureFailsTicketAndFreesPlayer(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, harnessOpts{})
	boom := errors.New("om-core unavailable")
	h.queue.ActivateErr = boom

	if _, err := h.svc.Create(ctx, "a", testMode); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	// 켜지 못한 티켓(fq-1)은 매칭될 수 없으므로 Failed로 끝난다.
	if got := getTicket(t, h.store, "fq-1").Status(); got != StatusFailed {
		t.Errorf("status = %s, want Failed", got)
	}
	// 끝난 티켓이라 같은 플레이어가 다시 참가할 수 있다.
	h.queue.ActivateErr = nil
	retry := h.enqueue("a")
	if !h.queue.IsActive(retry.ID) {
		t.Error("retried ticket is not active")
	}
}
