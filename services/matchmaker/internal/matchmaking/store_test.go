package matchmaking

import (
	"errors"
	"testing"
	"time"
)

func TestStoreKeepsFinishedTicketButAllowsNewOne(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	old := NewTicket("old", "kim", testMode, start)
	if _, ok, _ := s.TryAdd(ctx, old); !ok {
		t.Fatal("first ticket rejected")
	}

	// 진행 중인 티켓이 있으면 같은 플레이어의 새 티켓은 거절된다.
	if existing, ok, _ := s.TryAdd(ctx, NewTicket("dup", "kim", testMode, start)); ok || existing != old {
		t.Fatalf("duplicate accepted (existing = %v, ok = %v)", existing, ok)
	}

	// 끝난 티켓은 결과 조회를 위해 남아 있지만, 새 티켓을 막지는 않는다.
	s.Transition(ctx, "old", StatusQueued, StatusExpired, start.Add(time.Second))
	if _, err := s.Get(ctx, "old"); err != nil {
		t.Error("finished ticket should stay queryable during retention")
	}
	if _, ok, _ := s.TryAdd(ctx, NewTicket("new", "kim", testMode, start.Add(2*time.Second))); !ok {
		t.Error("new ticket rejected although the previous one finished")
	}
}

func TestStoreTransition(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := start.Add(time.Second)

	tests := []struct {
		name        string
		allocating  bool // true면 먼저 할당을 시작해 둔다
		repeat      bool // true면 같은 전이를 한 번 먼저 해 둔다
		id          string
		wantOK      bool
		wantCurrent Status
		wantErr     error
	}{
		{name: "대기 중 티켓 취소", id: "t1", wantOK: true, wantCurrent: StatusCancelled},
		{name: "이미 취소된 티켓을 다시 취소", repeat: true, id: "t1", wantOK: false, wantCurrent: StatusCancelled},
		{name: "할당 중 티켓 취소", allocating: true, id: "t1", wantOK: false, wantCurrent: StatusAllocating},
		{name: "없는 티켓", id: "missing", wantOK: false, wantErr: ErrTicketNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewStore()
			tk := NewTicket("t1", "kim", testMode, start)
			s.TryAdd(ctx, tk)
			if tt.allocating {
				s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)
			}
			if tt.repeat {
				s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start)
			}

			ok, current, err := s.Transition(ctx, tt.id, StatusQueued, StatusCancelled, later)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if ok != tt.wantOK {
				t.Errorf("ok = %v, want %v", ok, tt.wantOK)
			}
			if err != nil {
				return // 오류가 나면 상태 값에는 의미가 없다.
			}
			if current != tt.wantCurrent {
				t.Errorf("current = %s, want %s", current, tt.wantCurrent)
			}
			if got := tk.Status(); got != tt.wantCurrent {
				t.Errorf("stored status = %s, want %s", got, tt.wantCurrent)
			}
		})
	}
}

func TestStoreTransitionRecordsCompletionTimeOnlyForFinishedStates(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	tk := NewTicket("t1", "kim", testMode, start)
	s.TryAdd(ctx, tk)

	s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start.Add(time.Second))
	if _, done := tk.CompletedAt(); done {
		t.Error("Allocating is active; completedAt should stay empty")
	}
	s.Transition(ctx, "t1", StatusAllocating, StatusQueued, start.Add(2*time.Second))
	s.Transition(ctx, "t1", StatusQueued, StatusExpired, start.Add(3*time.Second))
	if at, done := tk.CompletedAt(); !done || !at.Equal(start.Add(3*time.Second)) {
		t.Errorf("completedAt = %v (done = %v), want %v", at, done, start.Add(3*time.Second))
	}
}

func TestStoreTouchUpdatesLastSeen(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	tk := NewTicket("t1", "kim", testMode, start)
	s.TryAdd(ctx, tk)

	s.Touch(ctx, "t1", start.Add(5*time.Second))
	if got := tk.LastSeen(); !got.Equal(start.Add(5 * time.Second)) {
		t.Errorf("lastSeen = %v, want %v", got, start.Add(5*time.Second))
	}
	if err := s.Touch(ctx, "missing", start); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("Touch(missing) err = %v, want ErrTicketNotFound", err)
	}
}

func TestStoreAssign(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := Assignment{MatchID: "m1", Host: "10.0.0.1", Port: 7001, GameServerName: "gs-1"}

	t.Run("할당 중인 티켓은 Matched가 되고 주소가 기록된다", func(t *testing.T) {
		s := NewStore()
		tk := NewTicket("t1", "kim", testMode, start)
		s.TryAdd(ctx, tk)
		s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)

		if ok, _ := s.Assign(ctx, "t1", a, start.Add(time.Second)); !ok {
			t.Fatal("Assign = false, want true")
		}
		snap := tk.Snapshot()
		if snap.Status != StatusMatched || snap.Assignment == nil || *snap.Assignment != a {
			t.Errorf("snapshot = %+v, want Matched with %+v", snap, a)
		}
	})

	t.Run("대기 중인 티켓은 바뀌지 않는다", func(t *testing.T) {
		s := NewStore()
		tk := NewTicket("t1", "kim", testMode, start)
		s.TryAdd(ctx, tk)

		if ok, _ := s.Assign(ctx, "t1", a, start.Add(time.Second)); ok {
			t.Fatal("Assign = true, want false")
		}
		if snap := tk.Snapshot(); snap.Status != StatusQueued || snap.Assignment != nil {
			t.Errorf("snapshot = %+v, want Queued without assignment", snap)
		}
	})
}

func TestStoreExpireIfIdle(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := start.Add(60 * time.Second)
	idleSince := now.Add(-30 * time.Second) // 30초 넘게 조회가 없으면 만료

	t.Run("조회가 오래 끊긴 티켓은 Expired", func(t *testing.T) {
		s := NewStore()
		tk := NewTicket("t1", "kim", testMode, start) // 마지막 조회 = 생성 시각(60초 전)
		s.TryAdd(ctx, tk)

		if ok, _ := s.ExpireIfIdle(ctx, "t1", idleSince, now); !ok {
			t.Fatal("ExpireIfIdle = false, want true")
		}
		assertStatus(t, StatusExpired, tk)
	})

	t.Run("방금 조회한 티켓은 그대로", func(t *testing.T) {
		s := NewStore()
		tk := NewTicket("t1", "kim", testMode, start)
		s.TryAdd(ctx, tk)
		s.Touch(ctx, "t1", now.Add(-time.Second)) // 1초 전에 조회

		if ok, _ := s.ExpireIfIdle(ctx, "t1", idleSince, now); ok {
			t.Fatal("ExpireIfIdle = true, want false")
		}
		assertStatus(t, StatusQueued, tk)
	})
}

func TestStorePurgeRemovesFromBothMapsButKeepsNewerTicket(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	old := NewTicket("old", "kim", testMode, start)
	s.TryAdd(ctx, old)
	s.Transition(ctx, "old", StatusQueued, StatusExpired, start.Add(time.Second))

	// kim이 새 티켓을 만든 뒤 옛 티켓의 보관 기간이 끝난다.
	newer := NewTicket("new", "kim", testMode, start.Add(2*time.Second))
	s.TryAdd(ctx, newer)
	if n, _ := s.PurgeCompletedBefore(ctx, start.Add(time.Hour)); n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}

	if _, err := s.Get(ctx, "old"); !errors.Is(err, ErrTicketNotFound) {
		t.Error("old ticket should be purged")
	}
	// byPlayerID의 kim 칸에는 새 티켓이 그대로 있어야 한다. 그래서 중복 티켓은 여전히 거절된다.
	if existing, ok, _ := s.TryAdd(ctx, NewTicket("dup", "kim", testMode, start)); ok || existing != newer {
		t.Errorf("purge removed the newer ticket's player entry (existing = %v, ok = %v)", existing, ok)
	}
}
