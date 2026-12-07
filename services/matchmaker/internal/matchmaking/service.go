package matchmaking

import (
	"errors"
	"sort"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
)

var (
	ErrUnknownGameMode = errors.New("unknown game mode")
	ErrTicketNotFound  = errors.New("ticket not found")
	// ErrNotCancellable은 이미 할당 중이거나 끝난 티켓을 취소하려 했다는 뜻이다.
	ErrNotCancellable = errors.New("ticket is already allocating or completed")
)

// AlreadyQueuedError는 플레이어에게 활성 티켓이 이미 있을 때 돌려준다.
type AlreadyQueuedError struct{ Existing *Ticket }

func (e *AlreadyQueuedError) Error() string { return "player already has an active ticket" }

// GameModeInfo는 클라이언트에 보여줄 게임 모드 정보다.
type GameModeInfo struct {
	Name string
	GameModeOptions
}

// Service는 티켓 생성·조회·취소를 맡는다. 매칭 자체는 Engine이 한다.
type Service struct {
	store   *Store
	modes   *GameModes
	pool    Pool
	clock   Clock
	metrics *metrics.Metrics
}

func NewService(store *Store, modes *GameModes, pool Pool, clock Clock, m *metrics.Metrics) *Service {
	return &Service{store: store, modes: modes, pool: pool, clock: clock, metrics: m}
}

// Create는 티켓을 만들어 대기열에 넣는다. 게임 모드 이름은 설정에 적힌 이름으로 정규화한다.
func (s *Service) Create(playerID, gameMode string) (*Ticket, error) {
	mode, ok := s.modes.Get(gameMode)
	if !ok {
		return nil, ErrUnknownGameMode
	}

	t := NewTicket(newID(), playerID, mode.Name, s.clock.Now())
	if existing, ok := s.store.TryAdd(t); !ok {
		return nil, &AlreadyQueuedError{Existing: existing}
	}

	s.pool.Add(t)
	s.metrics.TicketCreated(mode.Name)
	return t, nil
}

// Get은 티켓을 찾아 돌려준다. 클라이언트는 매칭 결과를 이 조회로 폴링하므로,
// 조회 자체를 "아직 기다리고 있다"는 하트비트로 기록한다.
func (s *Service) Get(ticketID string) (*Ticket, error) {
	t, ok := s.store.Get(ticketID)
	if !ok {
		return nil, ErrTicketNotFound
	}
	t.Touch(s.clock.Now())
	return t, nil
}

func (s *Service) Cancel(ticketID string) error {
	t, ok := s.store.Get(ticketID)
	if !ok {
		return ErrTicketNotFound
	}
	if !t.TryCancel(s.clock.Now()) {
		return ErrNotCancellable
	}
	s.pool.Remove(t)
	s.store.Release(t)
	s.metrics.TicketCompleted(t.GameMode, StatusCancelled.String())
	return nil
}

// GameModes는 설정된 게임 모드를 이름순으로 돌려준다.
func (s *Service) GameModes() []GameModeInfo {
	out := make([]GameModeInfo, 0, len(s.modes.All()))
	for _, m := range s.modes.All() {
		out = append(out, GameModeInfo{Name: m.Name, GameModeOptions: m.GameModeOptions})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
