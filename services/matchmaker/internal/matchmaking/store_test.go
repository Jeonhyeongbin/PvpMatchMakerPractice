package matchmaking

import (
	"testing"
	"time"
)

func TestStoreKeepsFinishedTicketButAllowsNewOne(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	old := NewTicket("old", "kim", testMode, start)
	if _, ok := s.TryAdd(old); !ok {
		t.Fatal("first ticket rejected")
	}

	// 진행 중인 티켓이 있으면 같은 플레이어의 새 티켓은 거절된다.
	if existing, ok := s.TryAdd(NewTicket("dup", "kim", testMode, start)); ok || existing != old {
		t.Fatalf("duplicate accepted (existing = %v, ok = %v)", existing, ok)
	}

	// 끝난 티켓은 결과 조회를 위해 남아 있지만, 새 티켓을 막지는 않는다.
	old.TryExpire(start.Add(time.Second))
	if _, ok := s.Get("old"); !ok {
		t.Error("finished ticket should stay queryable during retention")
	}
	if _, ok := s.TryAdd(NewTicket("new", "kim", testMode, start.Add(2*time.Second))); !ok {
		t.Error("new ticket rejected although the previous one finished")
	}
}

func TestStorePurgeRemovesFromBothMapsButKeepsNewerTicket(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStore()
	old := NewTicket("old", "kim", testMode, start)
	s.TryAdd(old)
	old.TryExpire(start.Add(time.Second))

	// kim이 새 티켓을 만든 뒤 옛 티켓의 보관 기간이 끝난다.
	newer := NewTicket("new", "kim", testMode, start.Add(2*time.Second))
	s.TryAdd(newer)
	if n := s.PurgeCompletedBefore(start.Add(time.Hour)); n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}

	if _, ok := s.Get("old"); ok {
		t.Error("old ticket should be purged")
	}
	// byPlayerID의 kim 칸에는 새 티켓이 그대로 있어야 한다. 그래서 중복 티켓은 여전히 거절된다.
	if existing, ok := s.TryAdd(NewTicket("dup", "kim", testMode, start)); ok || existing != newer {
		t.Errorf("purge removed the newer ticket's player entry (existing = %v, ok = %v)", existing, ok)
	}
}
