package matchmaking

import (
	"sync"
	"time"
)

// Store는 인메모리 티켓 저장소다. 플레이어당 활성 티켓은 하나만 허용한다.
// 단일 인스턴스 전제이며, 수평 확장(M3)에서는 Redis 구현으로 바꾼다.
//
// 잠금 순서: Store.mu를 잡은 채 Ticket의 잠금을 잡을 수 있지만, 반대 방향은 없다.
type Store struct {
	mu             sync.Mutex
	tickets        map[string]*Ticket
	activeByPlayer map[string]*Ticket
}

func NewStore() *Store {
	return &Store{
		tickets:        make(map[string]*Ticket),
		activeByPlayer: make(map[string]*Ticket),
	}
}

// TryAdd는 플레이어에게 활성 티켓이 없을 때만 티켓을 저장한다.
// 이미 활성 티켓이 있으면 그 티켓과 false를 돌려준다.
func (s *Store) TryAdd(t *Ticket) (existing *Ticket, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, found := s.activeByPlayer[t.PlayerID]; found && current.IsActive() {
		return current, false
	}
	s.activeByPlayer[t.PlayerID] = t
	s.tickets[t.ID] = t
	return nil, true
}

func (s *Store) Get(id string) (*Ticket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	return t, ok
}

func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tickets)
}

// Release는 티켓이 끝난 상태가 되면 호출해 플레이어가 다시 큐에 들어올 수 있게 한다.
func (s *Store) Release(t *Ticket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseLocked(t)
}

// PurgeCompletedBefore는 보관 기간이 지난 끝난 티켓을 지우고 지운 개수를 돌려준다.
func (s *Store) PurgeCompletedBefore(cutoff time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, t := range s.tickets {
		if at, done := t.CompletedAt(); done && at.Before(cutoff) {
			delete(s.tickets, id)
			s.releaseLocked(t)
			removed++
		}
	}
	return removed
}

func (s *Store) releaseLocked(t *Ticket) {
	if current, ok := s.activeByPlayer[t.PlayerID]; ok && current == t {
		delete(s.activeByPlayer, t.PlayerID)
	}
}
