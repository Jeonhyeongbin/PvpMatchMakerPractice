package matchmaking

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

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
	store *Store
	queue Queue
	modes *GameModes
	// 대기열 티켓의 수명. 이 시간이 지나면 대기열이 티켓을 스스로 지운다.
	queueTimeout time.Duration
	clock        Clock
	metrics      *metrics.Metrics
	log          *slog.Logger
}

func NewService(store *Store, queue Queue, modes *GameModes, queueTimeout time.Duration,
	clock Clock, m *metrics.Metrics, log *slog.Logger) *Service {
	return &Service{store: store, queue: queue, modes: modes, queueTimeout: queueTimeout,
		clock: clock, metrics: m, log: log}
}

// Create는 티켓을 만든다. 게임 모드 이름은 설정에 적힌 이름으로 정규화한다.
//  1. 플레이어에게 진행 중인 티켓이 있으면 대기열을 부르지 않고 바로 거절한다.
//  2. 대기열에 꺼진 티켓을 만들고, 대기열이 정한 ID를 티켓 ID로 쓴다.
//  3. 그 ID로 Store에 저장한다. 1과 3 사이에 같은 플레이어의 다른 요청이 티켓을 만들었으면 여기서 거절된다.
//  4. 마지막에 대기열 티켓을 켠다.
//
// 켜는 일을 맨 끝에 두어서, Store에 없거나 거절된 티켓이 대기열에서 매칭되는 일이 없다.
// 3에서 끝나면 대기열 티켓은 꺼진 채로 남았다가 수명이 지나 지워진다(대기열에는 지우는 기능이 없다).
// 1이 없으면 클라이언트가 CreateTicket을 되풀이할 때마다 이런 티켓이 하나씩 쌓인다.
// 1은 읽기만 하는 검사라 동시에 온 요청은 둘 다 지나갈 수 있고, 그때만 3이 거절한다.
func (s *Service) Create(ctx context.Context, playerID, gameMode string) (*Ticket, error) {
	mode, ok := s.modes.Get(gameMode)
	if !ok {
		return nil, ErrUnknownGameMode
	}

	now := s.clock.Now()
	// 플레이어에게 진행 중인 티켓이 있으면 om-core를 부르지 않고 바로 거절한다.
	active, err := s.store.ActiveTicket(ctx, playerID)
	if err != nil {
		return nil, fmt.Errorf("check active ticket: %w", err)
	}
	// 단, 대기 시간(queueTimeout)이 지난 티켓은 거절하지 않고 넘어간다. Redis에는 아직 Queued로
	// 남아 있지만 om-core에서는 이미 지워진 티켓이다. 아래 TryAdd 다음에 Expired로 바꾸고 새 티켓을 저장한다.
	if active != nil && !s.timedOut(active, now) {
		return nil, &AlreadyQueuedError{Existing: active}
	}

	id, err := s.queue.Create(ctx, NewTicket("", playerID, mode.Name, now), now.Add(s.queueTimeout))
	if err != nil {
		return nil, fmt.Errorf("create queue ticket: %w", err)
	}

	t := NewTicket(id, playerID, mode.Name, now)
	existing, added, err := s.store.TryAdd(ctx, t)
	if err == nil && !added && s.timedOut(existing, now) {
		// 진행 중인 티켓이 대기 시간을 넘겼다. 만료하고 한 번 더 저장해 본다.
		// 그사이 수명이 다해 지워졌어도 다시 저장하면 된다.
		if err = s.expireTimedOut(ctx, existing, now); err == nil || errors.Is(err, ErrTicketNotFound) {
			existing, added, err = s.store.TryAdd(ctx, t)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("save ticket: %w", err)
	}
	if !added {
		return nil, &AlreadyQueuedError{Existing: existing}
	}

	if err := s.queue.Activate(ctx, []string{id}); err != nil {
		// 켜지 못한 티켓은 매칭될 수 없으므로 Failed로 끝낸다. 그래야 플레이어가 다시 참가할 수 있다.
		// 클라이언트는 이 티켓 ID를 받지 못하고 오류만 받는다.
		if _, current, terr := s.store.Transition(ctx, id, StatusQueued, StatusFailed, s.clock.Now()); terr != nil {
			s.log.Error("fail unactivated ticket", "ticket", id, "err", terr)
		} else if current != StatusFailed {
			// 그사이 다른 요청이 상태를 바꿨다(예: 취소). 그 상태를 그대로 둔다.
			s.log.Warn("unactivated ticket changed before it was failed", "ticket", id, "status", current.String())
		}
		return nil, fmt.Errorf("activate queue ticket: %w", err)
	}
	s.metrics.TicketCreated(mode.Name)
	return t, nil
}

// Get은 티켓을 찾아 돌려준다. 클라이언트는 매칭 결과를 이 조회로 폴링하므로,
// 조회 자체를 "아직 기다리고 있다"는 하트비트로 기록한다.
// 대기 시간(queueTimeout)이 지난 대기 티켓은 이때 Expired로 바꿔 돌려준다.
// 없으면 ErrTicketNotFound, 저장소 오류는 감싸서 돌려준다.
func (s *Service) Get(ctx context.Context, ticketID string) (*Ticket, error) {
	t, err := s.store.Get(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("get ticket: %w", err)
	}
	now := s.clock.Now()
	if s.timedOut(t, now) {
		if err := s.expireTimedOut(ctx, t, now); err != nil {
			return nil, err
		}
		// 바꾼 상태(또는 그사이 다른 요청이 바꾼 상태)를 돌려주려고 다시 읽는다.
		if t, err = s.store.Get(ctx, ticketID); err != nil {
			return nil, fmt.Errorf("get ticket: %w", err)
		}
	}
	if err := s.store.Touch(ctx, t.ID, now); err != nil {
		return nil, fmt.Errorf("record heartbeat: %w", err)
	}
	return t, nil
}

// timedOut은 대기 티켓이 만든 지 queueTimeout을 넘겼는지 알려 준다.
func (s *Service) timedOut(t *Ticket, now time.Time) bool {
	return t.Status() == StatusQueued && now.Sub(t.CreatedAt) > s.queueTimeout
}

// expireTimedOut은 대기 시간이 지난 티켓을 Expired로 바꾼다.
// 대기 티켓 목록을 따로 두지 않으므로, 티켓을 읽을 때(조회, 같은 플레이어의 새 티켓) 검사한다.
// 아무도 읽지 않는 티켓은 Store가 건 수명이 지나면 Redis가 지운다.
// om-core 티켓은 같은 때(만든 시각 + queueTimeout) om-core가 스스로 지우므로 끄지 않는다.
// 그사이 다른 요청이 상태를 바꿨으면 그대로 둔다.
func (s *Service) expireTimedOut(ctx context.Context, t *Ticket, now time.Time) error {
	ok, _, err := s.store.Transition(ctx, t.ID, StatusQueued, StatusExpired, now)
	if err != nil {
		return fmt.Errorf("expire timed out ticket: %w", err)
	}
	if ok {
		s.metrics.TicketCompleted(t.GameMode, StatusExpired.String())
		s.log.Info("ticket expired", "ticket", t.ID, "game_mode", t.GameMode, "reason", "waited longer than queue timeout")
	}
	return nil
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
			// 앞선 요청이 이미 취소했다. 지표 기록은 그 요청이 한 번만 했다.
			return nil
		}
		return ErrNotCancellable
	}
	s.metrics.TicketCompleted(t.GameMode, StatusCancelled.String())

	// 대기열 티켓도 끈다. 실패해도 취소는 성공이다. 상태의 기준은 Store이고,
	// 꺼지지 않은 티켓이 매치에 나와도 엔진의 Queued → Allocating 전이가 Cancelled를 보고 거른다.
	if err := s.queue.Deactivate(ctx, []string{t.ID}); err != nil {
		s.log.Warn("deactivate cancelled ticket", "ticket", t.ID, "err", err)
	}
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
