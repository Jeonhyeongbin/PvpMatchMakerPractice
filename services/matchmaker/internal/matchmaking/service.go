package matchmaking

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
)

var (
	ErrUnknownGameMode = errors.New("unknown game mode")
	ErrTicketNotFound  = errors.New("ticket not found")
	// ErrNotCancellable은 이미 할당 중이거나 매칭·만료·실패로 끝난 티켓을 취소하려 했다는 뜻이다.
	// 이미 취소된 티켓을 다시 취소하는 것은 오류가 아니다 (Cancel 참고).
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
func (s *Service) Create(ctx context.Context, playerID, gameMode string) (*Ticket, error) {
	mode, ok := s.modes.Get(gameMode)
	if !ok {
		return nil, ErrUnknownGameMode
	}

	t := NewTicket(newID(), playerID, mode.Name, s.clock.Now())
	existing, added, err := s.store.TryAdd(ctx, t)
	if err != nil {
		return nil, fmt.Errorf("save ticket: %w", err)
	}
	if !added {
		return nil, &AlreadyQueuedError{Existing: existing}
	}

	if err := s.pool.Add(ctx, t); err != nil {
		// 저장은 됐는데 대기열에 없으면 매칭도 만료도 되지 않고, 그 플레이어는 새 티켓도 만들 수 없다.
		// 끝난 상태(Failed)로 바꿔 막힘을 푼다. 이것마저 실패하면 함께 돌려준다.
		_, _, failErr := s.store.Transition(ctx, t.ID, StatusQueued, StatusFailed, s.clock.Now())
		return nil, errors.Join(fmt.Errorf("enqueue ticket: %w", err), failErr)
	}
	s.metrics.TicketCreated(mode.Name)
	return t, nil
}

// Get은 티켓을 찾아 돌려준다. 클라이언트는 매칭 결과를 이 조회로 폴링하므로,
// 조회 자체를 "아직 기다리고 있다"는 하트비트로 기록한다.
// 없으면 ErrTicketNotFound, 저장소 오류는 감싸서 돌려준다.
func (s *Service) Get(ctx context.Context, ticketID string) (*Ticket, error) {
	t, err := s.store.Get(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("get ticket: %w", err)
	}
	if err := s.store.Touch(ctx, t.ID, s.clock.Now()); err != nil {
		return nil, fmt.Errorf("record heartbeat: %w", err)
	}
	return t, nil
}

// Cancel은 대기 중인 티켓을 취소한다. 멱등하다: 이미 취소된 티켓을 다시 취소해도 성공한다.
// 응답이 사라져 클라이언트가 취소를 재시도해도 "이미 취소됨"과 "매칭이 먼저 시작되어 취소 불가"를
// 응답만 보고 구분할 수 있게 하려는 것이다.
func (s *Service) Cancel(ctx context.Context, ticketID string) error {
	t, err := s.store.Get(ctx, ticketID)
	if err != nil {
		return fmt.Errorf("get ticket: %w", err)
	}
	// 실패했을 때 t.Status()를 다시 묻지 않고 Transition이 돌려준 지금 상태를 본다.
	// Redis 구현에서는 t가 Get 시점의 사본이라 그 뒤의 변화를 모르기 때문이다.
	ok, current, err := s.store.Transition(ctx, t.ID, StatusQueued, StatusCancelled, s.clock.Now())
	if err != nil {
		return fmt.Errorf("cancel ticket: %w", err)
	}
	if !ok {
		if current == StatusCancelled {
			// 앞선 요청이 이미 취소했다. 대기열 정리와 지표 기록은 그 요청이 한 번만 했다.
			return nil
		}
		return ErrNotCancellable
	}
	// 취소는 이미 Store에 기록됐다. 대기열에서 빼지 못해도 엔진이 나중에 꺼냈을 때
	// Queued → Allocating 전이가 실패해 버리므로, 오류는 무시하고 성공으로 응답한다.
	_, _ = s.pool.Remove(ctx, t)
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
