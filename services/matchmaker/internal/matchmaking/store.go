package matchmaking

import (
	"context"
	"sync"
	"time"
)

// Store는 인메모리 티켓 저장소다. 같은 티켓을 두 가지 키로 빠르게 찾도록 맵을 두 개 둔다.
// 두 맵은 같은 *Ticket을 가리킬 뿐이라 티켓이 두 벌로 복사되지는 않는다 (DB의 기본 키와 색인).
// 단일 인스턴스 전제이며, 수평 확장(M3)에서는 Redis 구현으로 바꾼다.
//
// 끝난 티켓도 TicketRetention 동안 두 맵에 그대로 남는다. 클라이언트가 GetTicket으로 결과를
// 받아 가야 하기 때문이다. 보관 기간이 지나면 PurgeCompletedBefore가 두 맵에서 함께 지운다.
//
// 잠금 순서: Store.mu를 잡은 채 Ticket의 잠금을 잡을 수 있지만, 반대 방향은 없다.
//
// 메서드는 모두 ctx를 받고 error를 돌려준다. 메모리 구현은 ctx를 쓰지 않고, 오류는
// ErrTicketNotFound만 낸다. Redis 구현에서는 ctx로 호출을 끊고, 네트워크 오류도 돌려준다.
type Store struct {
	mu         sync.Mutex
	byTicketID map[string]*Ticket // 티켓 ID → 티켓. GetTicket, CancelTicket이 쓴다.
	byPlayerID map[string]*Ticket // 플레이어 ID → 그 플레이어의 가장 최근 티켓 하나. 중복 티켓 검사에 쓴다.
}

func NewStore() *Store {
	return &Store{
		byTicketID: make(map[string]*Ticket),
		byPlayerID: make(map[string]*Ticket),
	}
}

// TryAdd는 플레이어에게 진행 중인 티켓이 없을 때만 티켓을 저장한다.
// 이미 진행 중인 티켓이 있으면 그 티켓과 false를 돌려준다.
// 플레이어의 이전 티켓이 끝난 상태로 남아 있으면 새 티켓으로 덮어쓴다.
func (s *Store) TryAdd(_ context.Context, t *Ticket) (existing *Ticket, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, found := s.byPlayerID[t.PlayerID]; found && current.IsActive() {
		return current, false, nil
	}
	s.byPlayerID[t.PlayerID] = t
	s.byTicketID[t.ID] = t
	return nil, true, nil
}

// Get은 티켓을 찾아 돌려준다. 없으면 ErrTicketNotFound.
func (s *Store) Get(_ context.Context, id string) (*Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.byTicketID[id]
	if !ok {
		return nil, ErrTicketNotFound
	}
	return t, nil
}

// Touch는 티켓의 하트비트(마지막 조회 시각)를 기록한다. 없으면 ErrTicketNotFound.
func (s *Store) Touch(ctx context.Context, id string, now time.Time) error {
	t, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	t.touch(now)
	return nil
}

// Transition은 티켓 상태가 from일 때만 to로 바꾸고, 성공 여부와 지금 상태를 돌려준다.
// 티켓을 받아 간 쪽이 직접 바꾸지 않고 이 메서드를 거치게 해서, Redis 구현으로 바꿔 끼울 수 있게 한다.
// 없으면 ErrTicketNotFound.
func (s *Store) Transition(ctx context.Context, id string, from, to Status, now time.Time) (bool, Status, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return false, 0, err
	}
	ok, current := t.tryTransition(from, to, now)
	return ok, current, nil
}

// Assign은 할당 중인 티켓에 접속 정보를 기록하고 Matched로 바꾼다. 없으면 ErrTicketNotFound.
// 주소와 상태를 한 번에 바꿔야 해서 Transition과 따로 둔다.
func (s *Store) Assign(ctx context.Context, id string, a Assignment, now time.Time) (bool, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return false, err
	}
	return t.tryAssign(a, now), nil
}

// ExpireIfIdle은 idleSince 전부터 조회(하트비트)가 없는 대기 티켓을 Expired로 바꾼다. 없으면 ErrTicketNotFound.
// 상태와 마지막 조회 시각을 한 번에 확인해야 해서 Transition과 따로 둔다.
func (s *Store) ExpireIfIdle(ctx context.Context, id string, idleSince, now time.Time) (bool, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return false, err
	}
	return t.tryExpireIfIdle(idleSince, now), nil
}

// PurgeCompletedBefore는 cutoff 전에 끝난 티켓을 두 맵에서 함께 지우고 지운 개수를 돌려준다.
func (s *Store) PurgeCompletedBefore(_ context.Context, cutoff time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, t := range s.byTicketID {
		if at, done := t.CompletedAt(); done && at.Before(cutoff) {
			delete(s.byTicketID, id)
			// 플레이어가 그사이 새 티켓을 만들었다면 byPlayerID에는 새 티켓이 들어 있다.
			// 지우려는 티켓이 그대로 들어 있을 때만 지운다.
			if s.byPlayerID[t.PlayerID] == t {
				delete(s.byPlayerID, t.PlayerID)
			}
			removed++
		}
	}
	return removed, nil
}
