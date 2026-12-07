package matchmaking

import (
	"slices"
	"testing"
	"time"
)

// poolIDs는 게임 모드 대기열의 티켓 ID를 앞에서부터 돌려준다.
func poolIDs(p Pool) []string { return matchIDs([][]*Ticket{p.List(testMode)})[0] }

func TestMemoryPoolKeepsCreationOrder(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tickets := waitingSince(start, 3) // t1, t2, t3 순으로 1초씩 늦게 만든 티켓
	t1, t2, t3 := tickets[0], tickets[1], tickets[2]
	p := NewMemoryPool()

	// 넣는 순서와 상관없이 오래된 것이 앞에 선다.
	p.Add(t3)
	p.Add(t1)
	p.Add(t2)
	if got, want := poolIDs(p), []string{"t1", "t2", "t3"}; !slices.Equal(got, want) {
		t.Fatalf("after Add = %v, want %v", got, want)
	}

	// 할당에 실패해 되돌아온 t1, t2는 다시 Add만 해도 원래 자리(t3 앞)로 들어간다.
	p.Remove(t1, t2)
	p.Add(t1)
	p.Add(t2)
	if got, want := poolIDs(p), []string{"t1", "t2", "t3"}; !slices.Equal(got, want) {
		t.Errorf("after re-Add = %v, want %v", got, want)
	}
}

func TestMemoryPoolKeepsCreationOrderForSameTimestamp(t *testing.T) {
	// 실제 서비스에서도 동시에 들어온 요청은 생성 시각이 똑같을 수 있다.
	same := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := NewTicket("a", "pa", testMode, same)
	b := NewTicket("b", "pb", testMode, same)
	c := NewTicket("c", "pc", testMode, same)
	p := NewMemoryPool()
	p.Add(a)
	p.Add(b)
	p.Add(c)

	// a, b가 할당에 실패해 되돌아와도 c보다 앞에 선다.
	p.Remove(a, b)
	p.Add(b)
	p.Add(a)
	if got, want := poolIDs(p), []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("pool = %v, want %v", got, want)
	}
}

func TestMemoryPoolRemoveReturnsOnlyTicketsStillQueued(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := NewMemoryPool()
	tickets := waitingSince(start, 4)
	for _, tk := range tickets {
		p.Add(tk)
	}

	chosen := p.List(testMode)[:3] // 매칭 규칙이 t1, t2, t3를 고름
	p.Remove(tickets[1])           // 빼기 전에 t2가 취소됨

	got := matchIDs([][]*Ticket{p.Remove(chosen...)})[0]
	if want := []string{"t1", "t3"}; !slices.Equal(got, want) {
		t.Errorf("removed = %v, want %v", got, want)
	}
	if left := poolIDs(p); !slices.Equal(left, []string{"t4"}) {
		t.Errorf("left in pool = %v, want [t4]", left)
	}
}

func TestMemoryPoolListReturnsCopy(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := NewMemoryPool()
	for _, tk := range waitingSince(start, 2) {
		p.Add(tk)
	}

	listed := p.List(testMode)
	listed[0] = nil // 받은 슬라이스를 고쳐도 대기열은 그대로다.
	if got := poolIDs(p); !slices.Equal(got, []string{"t1", "t2"}) {
		t.Errorf("pool = %v, want [t1 t2]", got)
	}
}
