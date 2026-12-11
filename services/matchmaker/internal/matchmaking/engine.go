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
	// 끝난 티켓을 조회용으로 보관하는 시간.
	TicketRetention time.Duration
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
//  1. 오래된 티켓 만료, 보관 기간이 지난 티켓 정리
//  2. 모드별로 매치를 만들 수 있으면 GameServer를 할당하고 결과를 티켓에 기록
type Engine struct {
	modes     *GameModes
	pool      Pool
	match     MatchFunc
	store     *Store
	allocator allocation.Allocator
	router    routing.Router
	opts      Options
	clock     Clock
	metrics   *metrics.Metrics
	log       *slog.Logger

	mu         sync.Mutex
	retryAfter map[string]time.Time
}

func NewEngine(modes *GameModes, pool Pool, store *Store, allocator allocation.Allocator, router routing.Router,
	opts Options, clock Clock, m *metrics.Metrics, log *slog.Logger) *Engine {
	return &Engine{
		modes: modes, pool: pool, match: FIFOMatch, store: store, allocator: allocator, router: router,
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

func (e *Engine) RunOnce(ctx context.Context) error {
	now := e.clock.Now()
	e.expireQueuedTickets(ctx, now)
	e.store.PurgeCompletedBefore(ctx, now.Add(-e.opts.TicketRetention))

	var wg sync.WaitGroup
	for _, m := range e.modes.All() {
		wg.Go(func() { e.processMode(ctx, m) })
	}
	wg.Wait()

	for _, m := range e.modes.All() {
		e.metrics.SetQueueSize(m.Name, len(e.pool.List(m.Name)))
	}
	return ctx.Err()
}

// expireQueuedTickets는 대기 티켓을 두 가지 규칙으로 정리한다. 두 함수 모두 모양이 같다.
//  1. 명단 받기(Pool.List)  2. 조건에 맞는 티켓을 Expired로 바꾸며 고르기  3. 빼기(dropExpired)
//
// 상태를 먼저 Expired로 바꾸므로, 빼기 전에 매칭 루프가 집어 가도 할당을 시작하지 못한다.
func (e *Engine) expireQueuedTickets(ctx context.Context, now time.Time) {
	e.expireOldTickets(ctx, now)
	e.expireIdleTickets(ctx, now)
}

// expireOldTickets는 만든 지 QueueTimeout이 지나도록 매칭되지 않은 티켓을 정리한다.
func (e *Engine) expireOldTickets(ctx context.Context, now time.Time) {
	cutoff := now.Add(-e.opts.QueueTimeout)
	for _, mode := range e.modes.All() {
		var old []*Ticket
		for _, t := range e.pool.List(mode.Name) {
			if !t.CreatedAt.Before(cutoff) {
				continue
			}
			if ok, _, _ := e.store.Transition(ctx, t.ID, StatusQueued, StatusExpired, now); ok {
				old = append(old, t)
			}
		}
		e.dropExpired(mode.Name, old, "waited longer than queue timeout")
	}
}

// expireIdleTickets는 하트비트(GetTicket 폴링)가 IdleTimeout 동안 끊긴 티켓을 정리한다.
// 클라이언트가 죽거나 로그아웃한 플레이어가 매치에 들어가 빈자리가 되는 것을 막는다.
func (e *Engine) expireIdleTickets(ctx context.Context, now time.Time) {
	if e.opts.IdleTimeout <= 0 {
		return
	}
	idleSince := now.Add(-e.opts.IdleTimeout)
	for _, mode := range e.modes.All() {
		var idle []*Ticket
		for _, t := range e.pool.List(mode.Name) {
			if ok, _ := e.store.ExpireIfIdle(ctx, t.ID, idleSince, now); ok {
				idle = append(idle, t)
			}
		}
		e.dropExpired(mode.Name, idle, "client stopped polling")
	}
}

// dropExpired는 이미 Expired로 바꾼 티켓을 대기열에서 빼고 지표에 기록한다. Store에는 보관 기간 동안 남는다.
func (e *Engine) dropExpired(gameMode string, expired []*Ticket, reason string) {
	if len(expired) == 0 {
		return
	}
	e.pool.Remove(expired...)
	for _, t := range expired {
		e.recordCompleted(t, StatusExpired)
	}
	e.log.Info("tickets expired", "game_mode", gameMode, "tickets", len(expired), "reason", reason)
}

func (e *Engine) processMode(ctx context.Context, mode *GameMode) {
	if e.backingOff(mode.Name) {
		return
	}

	// 대기 티켓을 보고 매칭 규칙(MatchFunc)이 고른 매치를 차례로 할당한다.
	// 할당이 실패하면 남은 매치는 대기열에 그대로 두고 다음 틱으로 미룬다.
	matches := e.match(mode, e.pool.List(mode.Name), e.clock.Now())
	for _, chosen := range matches {
		if ctx.Err() != nil {
			return
		}
		// 고른 뒤 빼기 전에 취소·만료된 티켓은 Remove 결과에서 빠진다.
		candidates := e.pool.Remove(chosen...)

		// 꺼낸 직후 취소된 티켓은 할당을 시작하지 못하므로 버린다.
		now := e.clock.Now()
		players := make([]*Ticket, 0, len(candidates))
		for _, t := range candidates {
			if ok, _, _ := e.store.Transition(ctx, t.ID, StatusQueued, StatusAllocating, now); ok {
				players = append(players, t)
			}
		}
		if len(players) < mode.MinPlayers {
			e.returnToQueue(ctx, players)
			return
		}

		if !e.allocateMatch(ctx, mode, players) {
			return
		}
	}
}

// allocateMatch는 매치 하나를 할당하고, 성공하면 true를 돌려준다.
func (e *Engine) allocateMatch(ctx context.Context, mode *GameMode, players []*Ticket) bool {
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
		e.returnToQueue(ctx, players)
		return false
	}

	now := e.clock.Now()
	if err == nil {
		e.metrics.AllocationFinished(mode.Name, resultAllocated, elapsed)
		for _, p := range players {
			ep := e.router.Endpoint(gs, p.ID, route)
			a := Assignment{MatchID: matchID, Host: ep.Host, Port: ep.Port, RoutingToken: ep.Token, GameServerName: gs.Name}
			if ok, _ := e.store.Assign(ctx, p.ID, a, now); ok {
				e.metrics.Matched(mode.Name, now.Sub(p.CreatedAt))
				e.recordCompleted(p, StatusMatched)
			}
		}
		e.clearBackoff(mode.Name)
		e.log.Info("match allocated",
			"match_id", matchID, "game_mode", mode.Name, "players", len(players), "game_server", gs.Name)
		return true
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
	e.returnToQueue(ctx, players)
	e.backOff(mode.Name, now)
	return false
}

// returnToQueue는 할당 중인 티켓을 QUEUED로 되돌리고 대기열에 다시 넣는다.
// 대기열은 생성 순이라, 오래 기다린 이 티켓들은 원래 자리(앞쪽)로 돌아간다.
func (e *Engine) returnToQueue(ctx context.Context, players []*Ticket) {
	now := e.clock.Now()
	for _, p := range players {
		if ok, _, _ := e.store.Transition(ctx, p.ID, StatusAllocating, StatusQueued, now); ok {
			e.pool.Add(p)
		}
	}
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

// recordCompleted는 끝난 티켓을 지표에 기록한다. 티켓 자체는 Store에 남겨 두고,
// 보관 기간이 지나면 PurgeCompletedBefore가 지운다.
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
