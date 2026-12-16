package matchmaking

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"
)

// FakeQueue는 om-core 없이 서비스와 엔진을 시험하기 위한 대기열(Queue)이다.
// om-core 내부를 흉내 내지 않고, Queue 인터페이스가 약속한 동작만 지킨다.
//   - 티켓 ID는 만든 순서대로 붙인 "fq-1", "fq-2", ...이다.
//   - 만든 티켓은 꺼져 있고, Activate로 켠다. 모르는 ID는 무시한다.
//   - Matches는 그 모드의 켜진 티켓을 생성 시각 순으로 Match에 넘기고, 매치에 든 티켓을 끈다.
//   - expiresAt이 지난 티켓은 지운다.
//
// om-core와 달리 켜고 끄는 일이 바로 반영된다.
// 설정 필드(Match, Clock, ...Err)는 다른 고루틴이 FakeQueue를 쓰는 동안 바꾸지 않는다.
type FakeQueue struct {
	// 매칭 규칙. nil이면 FIFOMatch. om-core에서는 MMF가 부르는 규칙이다.
	Match MatchFunc
	// 만료와 매칭 규칙에 쓰는 현재 시각. nil이면 SystemClock.
	Clock Clock
	// 실패를 흉내 낼 때 쓴다. nil이 아니면 그 메서드가 이 오류를 돌려주고 아무것도 바꾸지 않는다.
	CreateErr     error
	ActivateErr   error
	DeactivateErr error
	MatchesErr    error

	mu      sync.Mutex
	tickets map[string]*fakeQueueTicket
	seq     int // 만든 순서. 티켓 ID에 쓰고, 생성 시각이 같은 티켓의 순서도 정한다.
}

var _ Queue = (*FakeQueue)(nil)

type fakeQueueTicket struct {
	player    string
	mode      string
	createdAt time.Time
	expiresAt time.Time
	active    bool
	seq       int
}

func (f *FakeQueue) Create(_ context.Context, t *Ticket, expiresAt time.Time) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CreateErr != nil {
		return "", f.CreateErr
	}
	if f.tickets == nil {
		f.tickets = make(map[string]*fakeQueueTicket)
	}
	f.seq++
	id := fmt.Sprintf("fq-%d", f.seq)
	f.tickets[id] = &fakeQueueTicket{
		player: t.PlayerID, mode: t.GameMode, createdAt: t.CreatedAt, expiresAt: expiresAt, seq: f.seq,
	}
	return id, nil
}

func (f *FakeQueue) Activate(_ context.Context, ticketIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ActivateErr != nil {
		return f.ActivateErr
	}
	f.setActive(ticketIDs, true)
	return nil
}

func (f *FakeQueue) Deactivate(_ context.Context, ticketIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.DeactivateErr != nil {
		return f.DeactivateErr
	}
	f.setActive(ticketIDs, false)
	return nil
}

// setActive는 티켓을 켜거나 끈다. 모르는 ID와 만료된 티켓은 건너뛴다. f.mu를 잡고 부른다.
func (f *FakeQueue) setActive(ticketIDs []string, active bool) {
	f.dropExpired()
	for _, id := range ticketIDs {
		if t, ok := f.tickets[id]; ok {
			t.active = active
		}
	}
}

func (f *FakeQueue) Matches(_ context.Context, mode *GameMode) ([][]*Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MatchesErr != nil {
		return nil, f.MatchesErr
	}
	f.dropExpired()

	// om-core의 Pool 필터(mode == 모드 이름)와 같다.
	type entry struct {
		id string
		t  *fakeQueueTicket
	}
	var pool []entry
	for id, t := range f.tickets {
		if t.active && t.mode == mode.Name {
			pool = append(pool, entry{id, t})
		}
	}
	// 맵 순서는 정해져 있지 않다. MMF처럼 생성 시각으로 정렬하고, 같으면 만든 순서로 정한다.
	slices.SortFunc(pool, func(a, b entry) int {
		return cmp.Or(a.t.createdAt.Compare(b.t.createdAt), cmp.Compare(a.t.seq, b.t.seq))
	})
	waiting := make([]*Ticket, len(pool))
	for i, e := range pool {
		waiting[i] = NewTicket(e.id, e.t.player, e.t.mode, e.t.createdAt)
	}

	match := f.Match
	if match == nil {
		match = FIFOMatch
	}
	matches := match(mode, waiting, f.now())
	// om-core는 매치에 든 티켓을 스스로 끈다.
	for _, players := range matches {
		for _, p := range players {
			if t, ok := f.tickets[p.ID]; ok {
				t.active = false
			}
		}
	}
	return matches, nil
}

// IsActive는 티켓이 켜져 있는지 알려 준다. 테스트에서 확인할 때 쓴다.
func (f *FakeQueue) IsActive(ticketID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropExpired()
	t, ok := f.tickets[ticketID]
	return ok && t.active
}

// dropExpired는 만료 시각이 지난 티켓을 지운다. f.mu를 잡고 부른다.
func (f *FakeQueue) dropExpired() {
	now := f.now()
	for id, t := range f.tickets {
		if !now.Before(t.expiresAt) {
			delete(f.tickets, id)
		}
	}
}

func (f *FakeQueue) now() time.Time {
	if f.Clock == nil {
		return SystemClock.Now()
	}
	return f.Clock.Now()
}
