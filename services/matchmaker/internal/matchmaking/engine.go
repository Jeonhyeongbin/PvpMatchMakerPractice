package matchmaking

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
)

// GameServer에 붙이는 라벨·어노테이션 키.
const (
	MatchIDKey        = "matchmaker/match-id"
	GameModeKey       = "matchmaker/game-mode"
	PlayersAnnotation = "matchmaker/players"
)

// cleanupTimeout은 서비스 종료 중(ctx 취소)에도 끝내야 하는 정리 작업의 시간 제한이다.
// 할당이 끊긴 플레이어를 대기열로 되돌리거나, 할당하지 못한 티켓을 om-core에서 다시 켤 때 쓴다.
const cleanupTimeout = 2 * time.Second

// 할당 결과 지표의 result 라벨 값.
const (
	resultAllocated  = "Allocated"
	resultNoCapacity = "NoCapacity"
	resultError      = "Error"
	resultTimeout    = "Timeout"
)

// Options는 매칭 루프 전체에 적용되는 설정이다.
type Options struct {
	// 매칭 루프 주기.
	TickInterval time.Duration
	// 큐에서 이 시간 이상 매칭되지 않은 티켓은 Expired.
	QueueTimeout time.Duration
	// 클라이언트가 이 시간 동안 티켓을 조회하지 않으면 떠난 것으로 보고 Expired. 0이면 끈다.
	IdleTimeout time.Duration
	// Agones 할당 호출 한 번을 기다리는 최대 시간. 넘으면 실패로 보고 플레이어를 대기열로 돌려보낸다.
	// 이 제한이 없으면 Kubernetes API가 멈췄을 때 매칭 루프 전체가 함께 멈춘다.
	AllocationTimeout time.Duration
	// 할당에 성공하지 못했을 때(빈 서버 없음, 오류, 시간 초과 모두) 그 모드의 할당 재시도를 미루는 시간.
	NoCapacityBackoff time.Duration
	GameModes         map[string]GameModeOptions
}

// Clock은 테스트에서 시간을 직접 움직일 수 있게 하는 시계다.
type Clock interface{ Now() time.Time }

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// SystemClock은 실제 시계다.
var SystemClock Clock = systemClock{}

// Engine은 매칭 루프 한 번(RunOnce)의 로직이다. 테스트에서 직접 호출할 수 있도록 주기 실행(Run)과 나눴다.
//  1. 오래 기다린 대기 티켓 만료
//  2. 모드별로 om-core(Queue)에서 매치를 받아 GameServer를 할당하고 결과를 티켓에 기록
//
// 티켓 상태의 기준은 Store(Redis)이고, 매치는 Queue(om-core)가 매칭 규칙(MMF)으로 만든다.
// om-core에서 켜진 티켓이 Redis에서 Queued인 티켓과 같도록 둘을 맞춘다.
//   - Queue가 매치에 넣은 티켓은 om-core가 스스로 끈다. 엔진은 Queued → Allocating 전이로 한 번 더 거른다.
//   - 할당하지 못한 티켓은 Queued로 되돌리고, 틱 끝에서 om-core에서 한 번에 다시 켠다(processMode).
//   - 오래 기다려 만료한 티켓은 om-core에서 끈다. 조회가 끊긴 티켓은 매치에서 꺼낼 때 만료한다(이미 꺼져 있다).
//   - Redis를 먼저 바꾸고 om-core에 반영한다.
//
// Redis 대기열(Store.Queued)은 매칭 순서에는 쓰지 않고, 오래 기다린 티켓을 찾을 때만 쓴다.
// 끝난 티켓은 보관 기간이 지나면 Redis가 지운다.
type Engine struct {
	modes     *GameModes
	store     *Store
	queue     Queue
	allocator allocation.Allocator
	router    routing.Router
	opts      Options
	clock     Clock
	metrics   *metrics.Metrics
	log       *slog.Logger

	mu         sync.Mutex
	retryAfter map[string]time.Time
}

func NewEngine(modes *GameModes, store *Store, queue Queue, allocator allocation.Allocator, router routing.Router,
	opts Options, clock Clock, m *metrics.Metrics, log *slog.Logger) *Engine {
	return &Engine{
		modes: modes, store: store, queue: queue, allocator: allocator, router: router,
		opts: opts, clock: clock, metrics: m, log: log,
		retryAfter: make(map[string]time.Time),
	}
}

// Run은 ctx가 끝날 때까지 TickInterval마다 RunOnce를 실행한다.
func (e *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(e.opts.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.safeRunOnce(ctx)
		}
	}
}

// safeRunOnce는 한 틱의 실패(패닉 포함)로 매칭 루프 전체가 멈추지 않게 한다.
func (e *Engine) safeRunOnce(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			e.log.Error("matchmaking tick panicked", "panic", r)
		}
	}()
	if err := e.RunOnce(ctx); err != nil && ctx.Err() == nil {
		e.log.Error("matchmaking tick failed", "err", err)
	}
}

// RunOnce는 매칭 루프 한 번을 돈다. 단계마다 난 저장소 오류를 모아 하나로 돌려준다.
// 한 단계가 실패해도 다른 단계와 다른 모드는 계속 돈다.
func (e *Engine) RunOnce(ctx context.Context) error {
	now := e.clock.Now()
	expireErr := e.expireOldTickets(ctx, now)

	// 모드마다 고루틴이 자기 칸에만 쓰므로 잠금이 필요 없다.
	modes := e.modes.All()
	modeErrs := make([]error, len(modes))
	var wg sync.WaitGroup
	for i, m := range modes {
		wg.Go(func() { modeErrs[i] = e.processMode(ctx, m) })
	}
	wg.Wait()

	// 대기 인원 지표는 MMF가 om-core에서 받은 풀의 크기로 기록한다.
	// errors.Join은 nil을 건너뛴다. 모두 nil이면 nil이다.
	return errors.Join(expireErr, errors.Join(modeErrs...), ctx.Err())
}

// expireOldTickets는 만든 지 QueueTimeout이 지나도록 매칭되지 않은 티켓을 정리한다.
//  1. 대기열 읽기(Store.Queued)  2. 조건에 맞는 티켓을 Expired로 바꾸기  3. 마무리(om-core에서 끄기, 지표·로그)
//
// Expired로 바꾸는 스크립트가 Redis 대기열에서도 빼고, om-core 티켓은 finishExpired가 끈다.
// 읽은 뒤 그사이 매칭되거나 취소된 티켓은 전이가 실패해 건너뛴다. 이런 티켓은 끄지 않는다.
//
// om-core에는 대기 티켓을 읽는 API가 없어서, 만료할 티켓은 Redis 대기열에서 찾는다.
//
// 저장소 오류가 나면 그 자리에서 멈춘다. 저장소가 이상하면 다음 호출도 실패할 가능성이 크기 때문이다.
// 오류 전에 Expired로 바꾼 티켓은 마무리하고, 나머지는 다음 틱에 다시 검사한다.
func (e *Engine) expireOldTickets(ctx context.Context, now time.Time) error {
	const reason = "waited longer than queue timeout"
	cutoff := now.Add(-e.opts.QueueTimeout)
	for _, mode := range e.modes.All() {
		waiting, err := e.store.Queued(ctx, mode.Name)
		if err != nil {
			return fmt.Errorf("read %s queue: %w", mode.Name, err)
		}
		var old []*Ticket
		for _, t := range waiting {
			if !t.CreatedAt.Before(cutoff) {
				continue
			}
			ok, _, err := e.store.Transition(ctx, t.ID, StatusQueued, StatusExpired, now)
			if errors.Is(err, ErrTicketNotFound) {
				continue // 읽은 뒤 지워졌다.
			}
			if err != nil {
				e.finishExpired(ctx, mode.Name, old, reason)
				return fmt.Errorf("expire old ticket %s: %w", t.ID, err)
			}
			if ok {
				old = append(old, t)
			}
		}
		e.finishExpired(ctx, mode.Name, old, reason)
	}
	return nil
}

// finishExpired는 Expired로 바꾼 티켓을 om-core에서 끄고 지표와 로그에 남긴다.
//
// 오래 기다려 만료된 티켓은 om-core도 같은 때(만든 시각 + QueueTimeout) 스스로 지운다.
// 끄지 못해 매치에 한 번 나와도 전이에서 걸러지므로, 오류로 돌려주지 않고 경고만 남긴다.
func (e *Engine) finishExpired(ctx context.Context, gameMode string, expired []*Ticket, reason string) {
	if len(expired) == 0 {
		return
	}
	ids := make([]string, len(expired))
	for i, t := range expired {
		ids[i] = t.ID
		e.recordCompleted(t, StatusExpired)
	}
	if err := e.queue.Deactivate(ctx, ids); err != nil {
		e.log.Warn("could not deactivate expired tickets", "game_mode", gameMode, "tickets", len(ids), "err", err)
	}
	e.log.Info("tickets expired", "game_mode", gameMode, "tickets", len(expired), "reason", reason)
}

// processMode는 한 게임 모드의 매치를 om-core에서 받아 할당한다.
//  1. 매치 받기: 받은 티켓은 om-core에서 꺼진다.
//  2. 할당: 다시 켜지 않을 티켓(할당한 티켓, 전이에서 걸러진 티켓)을 done에 적는다.
//  3. 다시 켜기: done에 없는 티켓을 한 번에 켠다. 켜지 않으면 Redis에서는 Queued인데
//     om-core에서 꺼져 있어서, QueueTimeout이 지나 만료될 때까지 매치에 나오지 않는다.
//
// 3은 2에서 Redis를 다 바꾼 뒤에 하므로 "Redis를 먼저 바꾸고 om-core에 반영한다"는 순서가 지켜진다.
func (e *Engine) processMode(ctx context.Context, mode *GameMode) error {
	if e.backingOff(mode.Name) {
		return nil
	}
	// 오류가 나도 그 전에 받은 매치는 함께 온다. 이미 꺼졌으므로 할당하거나 다시 켠다.
	matches, err := e.queue.Matches(ctx, mode)
	if err != nil {
		err = fmt.Errorf("get %s matches: %w", mode.Name, err)
	}
	done := make(map[string]bool)
	err = errors.Join(err, e.allocateMatches(ctx, mode, matches, done))
	return errors.Join(err, e.reactivate(ctx, matches, done))
}

// allocateMatches는 매치를 차례로 할당한다. 할당에 실패하면 남은 매치는 두고 멈춘다.
// 다시 켜지 않을 티켓을 done에 적는다. 나머지는 processMode가 다시 켠다.
//   - 할당한 티켓
//   - 전이에서 걸러진 티켓: 매치를 만든 뒤 취소·만료돼 이미 Queued가 아니다. 다시 켜면 매 틱 매치에
//     나왔다가 걸러지기를 om-core가 지울 때까지 되풀이한다.
//   - 조회가 끊겨 꺼내기 전에 만료한 티켓(expireIfIdle)
//
// 저장소 오류가 나면 멈춘다.
func (e *Engine) allocateMatches(ctx context.Context, mode *GameMode, matches [][]*Ticket, done map[string]bool) error {
	for _, chosen := range matches {
		if ctx.Err() != nil {
			return nil
		}
		// Queued → Allocating 전이가 티켓을 Redis 대기열에서 꺼낸다. 매치를 만든 뒤 취소·만료된 티켓은
		// 전이가 실패하므로 매치에서 빠진다. om-core는 켜고 끄는 일이 늦게 반영될 수도 있다.
		now := e.clock.Now()
		players := make([]*Ticket, 0, len(chosen))
		for _, t := range chosen {
			expired, err := e.expireIfIdle(ctx, t, now)
			if err != nil {
				return errors.Join(
					fmt.Errorf("check heartbeat of ticket %s: %w", t.ID, err),
					e.returnToQueue(ctx, players))
			}
			if expired {
				done[t.ID] = true
				continue
			}
			ok, _, err := e.store.Transition(ctx, t.ID, StatusQueued, StatusAllocating, now)
			if errors.Is(err, ErrTicketNotFound) {
				done[t.ID] = true // 끝난 지 오래돼 지워졌다.
				continue
			}
			if err != nil {
				// 이미 Allocating으로 바꾼 티켓만 Queued로 되돌린다.
				return errors.Join(
					fmt.Errorf("begin allocation for ticket %s: %w", t.ID, err),
					e.returnToQueue(ctx, players))
			}
			if !ok {
				done[t.ID] = true
				continue
			}
			players = append(players, t)
		}
		if len(players) < mode.MinPlayers {
			return e.returnToQueue(ctx, players)
		}

		allocated, err := e.allocateMatch(ctx, mode, players)
		if allocated {
			for _, p := range players {
				done[p.ID] = true
			}
		}
		if !allocated || err != nil {
			return err
		}
	}
	return nil
}

// expireIfIdle은 하트비트(GetTicket 폴링)가 IdleTimeout 동안 끊긴 대기 티켓을 Expired로 바꾸고 true를 돌려준다.
// 매치에서 티켓을 꺼내기 직전에 불러, 클라이언트가 죽거나 로그아웃한 플레이어로 서버를 할당하지 않게 한다.
// om-core는 매치에 넣은 티켓을 이미 껐으므로 따로 끄지 않는다.
// 같은 매치의 다른 플레이어가 MinPlayers보다 적게 남으면 그 매치는 깨지고, 남은 플레이어는 다음 매칭을 기다린다.
//
// t는 om-core에서 온 티켓이라 lastSeen이 생성 시각이다. 진짜 마지막 조회 시각은 Redis에 있으므로 다시 읽는다.
// 읽은 뒤 바꾸기 전에 조회가 들어오면 방금 조회한 티켓을 만료할 수 있다. 30초 동안 조회가 없다가 하필 그 순간에
// 조회한 경우뿐이고, 그래도 플레이어가 다시 참가하면 되므로 받아들인다.
//
// 티켓이 없으면 false를 돌려준다. 뒤이은 전이가 같은 오류를 보고 매치에서 뺀다.
func (e *Engine) expireIfIdle(ctx context.Context, t *Ticket, now time.Time) (bool, error) {
	if e.opts.IdleTimeout <= 0 {
		return false, nil
	}
	cur, err := e.store.Get(ctx, t.ID)
	if errors.Is(err, ErrTicketNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if cur.Status() != StatusQueued || !cur.LastSeen().Before(now.Add(-e.opts.IdleTimeout)) {
		return false, nil
	}
	// 그사이 취소됐으면 전이가 실패해 false다. 뒤이은 Queued → Allocating 전이도 실패해 매치에서 빠진다.
	expired, _, err := e.store.Transition(ctx, t.ID, StatusQueued, StatusExpired, now)
	if errors.Is(err, ErrTicketNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if expired {
		e.recordCompleted(t, StatusExpired)
		e.log.Info("ticket expired", "ticket", t.ID, "game_mode", t.GameMode, "reason", "client stopped polling")
	}
	return expired, nil
}

// allocateMatch는 매치 하나를 할당하고, 성공하면 true를 돌려준다.
// 오류는 저장소 오류만 돌려준다. 할당 실패는 오류가 아니라 false다(대기열로 돌려보내고 백오프).
func (e *Engine) allocateMatch(ctx context.Context, mode *GameMode, players []*Ticket) (bool, error) {
	matchID := newID()
	ticketIDs := make([]string, len(players))
	playerIDs := make([]string, len(players))
	for i, p := range players {
		ticketIDs[i] = p.ID
		playerIDs[i] = p.PlayerID
	}
	route := e.router.Prepare(ticketIDs)

	annotations := make(map[string]string, len(route.Annotations)+2)
	for k, v := range route.Annotations {
		annotations[k] = v
	}
	annotations[MatchIDKey] = matchID
	annotations[PlayersAnnotation] = strings.Join(playerIDs, ",")

	req := allocation.Request{
		MatchID:     matchID,
		GameMode:    mode.Name,
		Selector:    mode.FleetSelector,
		Labels:      map[string]string{MatchIDKey: matchID, GameModeKey: mode.Name},
		Annotations: annotations,
	}

	// 요청에는 시간 제한이 걸린 자식 ctx를 넘기고, 끊긴 이유는 부모 ctx로 가린다.
	// 부모(ctx)가 끝났으면 서비스 종료, 부모는 살아 있는데 자식만 끝났으면 시간 초과다.
	allocCtx, cancel := context.WithTimeout(ctx, e.opts.AllocationTimeout)
	defer cancel()

	start := time.Now()
	gs, err := e.allocator.Allocate(allocCtx, req)
	elapsed := time.Since(start)

	if err != nil && ctx.Err() != nil {
		// 종료 중에 끊긴 호출은 실패로 보지 않는다. 지표도 백오프도 없이 대기열로만 돌려보낸다.
		// ctx는 이미 취소됐으므로 그대로 쓰면 되돌리기마저 실패해 티켓이 Allocating에 갇힌다.
		// 취소는 물려받지 않고 시간 제한만 건 ctx로 정리한다.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if err := e.returnToQueue(cleanupCtx, players); err != nil {
			// 종료 중에는 safeRunOnce가 오류 로그를 남기지 않으므로 여기서 남긴다.
			e.log.Error("could not return players to queue during shutdown", "game_mode", mode.Name, "err", err)
		}
		return false, nil
	}

	now := e.clock.Now()
	if err == nil {
		e.metrics.AllocationFinished(mode.Name, resultAllocated, elapsed)
		// 서버는 이미 할당됐으므로 한 명의 기록이 실패해도 나머지는 계속 기록한다.
		// 기록에 실패한 티켓은 Allocating에 남는다. 되돌릴 방법이 없어 오류로 알리기만 한다.
		var errs []error
		for _, p := range players {
			ep := e.router.Endpoint(gs, p.ID, route)
			a := Assignment{MatchID: matchID, Host: ep.Host, Port: ep.Port, RoutingToken: ep.Token, GameServerName: gs.Name}
			ok, err := e.store.Assign(ctx, p.ID, a, now)
			if err != nil {
				errs = append(errs, fmt.Errorf("record assignment for ticket %s (match %s): %w", p.ID, matchID, err))
				continue
			}
			if ok {
				e.metrics.Matched(mode.Name, now.Sub(p.CreatedAt))
				e.recordCompleted(p, StatusMatched)
			}
		}
		e.clearBackoff(mode.Name)
		e.log.Info("match allocated",
			"match_id", matchID, "game_mode", mode.Name, "players", len(players), "game_server", gs.Name)
		return true, errors.Join(errs...)
	}

	// 할당에 성공하지 못하면 이유(빈 서버 없음, API 오류, 시간 초과, 경합)와 상관없이
	// 플레이어를 대기열의 원래 자리로 돌려보내고 이 모드를 잠시 쉰다.
	// 같은 실패가 계속되면 QueueTimeout이 지난 티켓부터 expireOldTickets가 Expired로 정리한다.
	// 이유는 지표와 로그에만 남긴다.
	result := resultError
	switch {
	case errors.Is(err, allocation.ErrNoCapacity):
		result = resultNoCapacity
	case errors.Is(err, context.DeadlineExceeded):
		result = resultTimeout
	}
	e.metrics.AllocationFinished(mode.Name, result, elapsed)
	e.log.Warn("allocation did not succeed; players returned to queue",
		"game_mode", mode.Name, "result", result, "players", len(players), "err", err)
	e.backOff(mode.Name, now)
	return false, e.returnToQueue(ctx, players)
}

// returnToQueue는 할당 중인 티켓을 Queued로 되돌린다. 전이가 티켓을 Redis 대기열에 다시 넣는다.
// om-core에서 다시 켜는 일은 processMode가 끝에서 한다.
// 한 명이 실패해도 나머지는 계속 되돌린다. 실패한 티켓은 Allocating에 남으므로 오류로 알린다.
func (e *Engine) returnToQueue(ctx context.Context, players []*Ticket) error {
	now := e.clock.Now()
	var errs []error
	for _, p := range players {
		if _, _, err := e.store.Transition(ctx, p.ID, StatusAllocating, StatusQueued, now); err != nil {
			errs = append(errs, fmt.Errorf("return ticket %s to queue: %w", p.ID, err))
		}
	}
	return errors.Join(errs...)
}

// reactivate는 매치로 받은 티켓 가운데 done에 없는 티켓을 om-core에서 다시 켠다.
// 할당하지 못한 티켓은 Redis에서 Queued이거나(손대지 않았거나 되돌렸다) Allocating이다(되돌리기 실패).
// Allocating인 티켓은 매치에 한 번 나왔다가 전이에서 걸러지고, 그다음부터는 done에 들어가 켜지지 않는다.
// 켜지 못하면 그 티켓들은 만료될 때까지 매치에 나오지 않으므로 오류로 알린다.
//
// 종료 중(ctx 취소)에도 끝나도록 취소는 물려받지 않고 시간 제한만 건 ctx로 켠다.
func (e *Engine) reactivate(ctx context.Context, matches [][]*Ticket, done map[string]bool) error {
	var ids []string
	for _, players := range matches {
		for _, t := range players {
			if !done[t.ID] {
				ids = append(ids, t.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := e.queue.Activate(cleanupCtx, ids); err != nil {
		err = fmt.Errorf("reactivate %d unallocated tickets: %w", len(ids), err)
		if ctx.Err() != nil {
			// 종료 중에는 safeRunOnce가 오류 로그를 남기지 않으므로 여기서 남긴다.
			e.log.Error("could not reactivate tickets during shutdown", "err", err)
		}
		return err
	}
	return nil
}

func (e *Engine) backingOff(gameMode string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	until, ok := e.retryAfter[gameMode]
	return ok && e.clock.Now().Before(until)
}

func (e *Engine) backOff(gameMode string, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.retryAfter[gameMode] = now.Add(e.opts.NoCapacityBackoff)
}

func (e *Engine) clearBackoff(gameMode string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.retryAfter, gameMode)
}

// recordCompleted는 끝난 티켓을 지표에 기록한다. 티켓 자체는 보관 기간 동안 Store에 남는다.
func (e *Engine) recordCompleted(t *Ticket, status Status) {
	e.metrics.TicketCompleted(t.GameMode, status.String())
}

// newID는 32자리 16진수 무작위 ID를 만든다.
func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Validate는 설정이 매칭 루프를 돌릴 수 있는 값인지 확인한다.
func (o Options) Validate() error {
	if o.TickInterval <= 0 {
		return errors.New("tickInterval must be positive")
	}
	if o.IdleTimeout < 0 {
		return errors.New("idleTimeout must not be negative")
	}
	if o.AllocationTimeout <= 0 {
		return errors.New("allocationTimeout must be positive")
	}
	if len(o.GameModes) == 0 {
		return errors.New("at least one game mode is required")
	}
	seen := make(map[string]string, len(o.GameModes))
	for name, m := range o.GameModes {
		if prev, dup := seen[strings.ToLower(name)]; dup {
			return fmt.Errorf("game modes %q and %q differ only in case", prev, name)
		}
		seen[strings.ToLower(name)] = name
		if m.MinPlayers < 1 || m.MaxPlayers < m.MinPlayers {
			return fmt.Errorf("game mode %q needs minPlayers >= 1 and maxPlayers >= minPlayers", name)
		}
	}
	return nil
}
