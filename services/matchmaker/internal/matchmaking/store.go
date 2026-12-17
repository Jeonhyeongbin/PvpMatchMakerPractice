package matchmaking

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis 키 이름. lua/lib.lua와 lua/try_add.lua 안의 이름과 같아야 한다.
// 대기열(누가 기다리는지, 누구와 매칭할지)은 om-core가 맡으므로 Redis에는 두지 않는다.
const (
	keyTicket = "mm:ticket:" // Hash: 티켓 필드
	keyPlayer = "mm:player:" // String: 그 플레이어의 가장 최근 티켓 ID
)

// Lua 스크립트. 각 스크립트 앞에 공통 함수(lib.lua)를 붙여 하나로 실행한다.
// redis.NewScript는 내용의 SHA1만 미리 계산한다. Run은 EVALSHA로 보내고,
// Redis에 아직 없으면(NOSCRIPT) 스크립트 전체를 EVAL로 보낸다.
var (
	//go:embed lua/lib.lua
	luaLib string
	//go:embed lua/try_add.lua
	luaTryAdd string
	//go:embed lua/transition.lua
	luaTransition string
	//go:embed lua/assign.lua
	luaAssign string
	//go:embed lua/touch.lua
	luaTouch string

	scriptTryAdd     = redis.NewScript(luaLib + luaTryAdd)
	scriptTransition = redis.NewScript(luaLib + luaTransition)
	scriptAssign     = redis.NewScript(luaLib + luaAssign)
	scriptTouch      = redis.NewScript(luaLib + luaTouch)
)

// Store는 티켓 상태(상태, 접속 정보, 마지막 조회 시각)를 Redis에 두는 저장소다.
// 여러 매치메이커 인스턴스가 같은 Redis를 함께 쓸 수 있다.
//
// 상태를 바꾸는 메서드는 모두 Lua 스크립트 하나로 실행된다. Redis는 스크립트 하나를 끝까지 실행한 뒤에야
// 다른 명령을 받으므로, "상태 확인 → 변경"이 다른 요청과 섞이지 않는다.
//
// 대기 티켓에는 만들 때 수명(queueTimeout + 보관 기간)을 건다. 끝난 상태가 되면 보관 기간으로 다시 건다.
// 그래서 끝난 티켓은 보관 기간이 지나면, 아무도 조회하지 않아 대기 상태로 남은 티켓(클라이언트가 사라졌다)이나
// 할당 중에 갇힌 티켓은 처음 수명이 지나면 Redis가 EXPIRE로 지운다.
// 시각은 밀리초로 저장한다. Lua의 숫자는 double이라 나노초를 정확히 담지 못한다.
//
// Get이 돌려주는 티켓은 읽은 시점의 사본이다. 바꿔도 Redis에는 반영되지 않는다.
type Store struct {
	rdb          redis.UniversalClient
	queueTimeout time.Duration
	retention    time.Duration
}

// NewStore는 Store를 만든다. queueTimeout은 대기 티켓의 수명, retention은 끝난 티켓의 보관 기간이다.
func NewStore(rdb redis.UniversalClient, queueTimeout, retention time.Duration) *Store {
	return &Store{rdb: rdb, queueTimeout: queueTimeout, retention: retention}
}

// seconds는 EXPIRE에 넘길 초다. 0 이하로 내려가지 않게 한다.
func seconds(d time.Duration) int64 {
	return max(int64(d/time.Second), 1)
}

// TryAdd는 플레이어에게 진행 중인 티켓이 없을 때만 티켓을 저장한다.
// 티켓과 플레이어 키에는 대기 티켓의 수명(queueTimeout + 보관 기간)을 건다.
// 이미 진행 중인 티켓이 있으면 그 티켓과 false를 돌려준다.
func (s *Store) TryAdd(ctx context.Context, t *Ticket) (existing *Ticket, ok bool, err error) {
	keys := []string{keyPlayer + t.PlayerID, keyTicket + t.ID}
	res, err := scriptTryAdd.Run(ctx, s.rdb, keys, t.ID, t.PlayerID, t.GameMode, t.CreatedAt.UnixMilli(),
		seconds(s.queueTimeout+s.retention)).Slice()
	if err != nil {
		return nil, false, fmt.Errorf("redis try add ticket %s: %w", t.ID, err)
	}
	if res[0].(int64) == 0 {
		existing, err := s.Get(ctx, res[1].(string))
		if err != nil {
			return nil, false, fmt.Errorf("redis get active ticket of player %s: %w", t.PlayerID, err)
		}
		return existing, false, nil
	}
	return nil, true, nil
}

// ActiveTicket은 플레이어의 진행 중인(Queued, Allocating) 티켓을 돌려준다. 없으면 nil이다.
// 읽기만 하므로 원자적이지 않다. 읽은 바로 뒤에 다른 요청이 티켓을 만들 수 있으므로,
// "진행 중인 티켓은 하나"라는 규칙의 최종 판단은 TryAdd가 한다.
func (s *Store) ActiveTicket(ctx context.Context, playerID string) (*Ticket, error) {
	id, err := s.rdb.Get(ctx, keyPlayer+playerID).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("redis get ticket of player %s: %w", playerID, err)
	}
	t, err := s.Get(ctx, id)
	if errors.Is(err, ErrTicketNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !t.Status().Active() {
		return nil, nil
	}
	return t, nil
}

// Get은 티켓을 읽어 돌려준다. 없으면 ErrTicketNotFound.
func (s *Store) Get(ctx context.Context, id string) (*Ticket, error) {
	h, err := s.rdb.HGetAll(ctx, keyTicket+id).Result()
	if err != nil {
		return nil, fmt.Errorf("redis get ticket %s: %w", id, err)
	}
	if len(h) == 0 {
		return nil, ErrTicketNotFound
	}
	return ticketFromHash(h)
}

// Touch는 티켓의 하트비트(마지막 조회 시각)를 기록한다. 끝난 티켓은 갱신하지 않는다. 없으면 ErrTicketNotFound.
func (s *Store) Touch(ctx context.Context, id string, now time.Time) error {
	res, err := scriptTouch.Run(ctx, s.rdb, []string{keyTicket + id}, now.UnixMilli()).Int64()
	if err != nil {
		return fmt.Errorf("redis touch ticket %s: %w", id, err)
	}
	if res == -1 {
		return ErrTicketNotFound
	}
	return nil
}

// Transition은 티켓 상태가 from일 때만 to로 바꾸고, 성공 여부와 지금 상태를 돌려준다. 없으면 ErrTicketNotFound.
func (s *Store) Transition(ctx context.Context, id string, from, to Status, now time.Time) (bool, Status, error) {
	res, err := scriptTransition.Run(ctx, s.rdb, []string{keyTicket + id},
		from.String(), to.String(), now.UnixMilli(), seconds(s.retention)).Slice()
	if err != nil {
		return false, 0, fmt.Errorf("redis transition ticket %s: %w", id, err)
	}
	switch res[0].(int64) {
	case -1:
		return false, 0, ErrTicketNotFound
	case 0:
		current, err := parseStatus(res[1].(string))
		return false, current, err
	default:
		return true, to, nil
	}
}

// Assign은 할당 중인 티켓에 접속 정보를 기록하고 Matched로 바꾼다. 없으면 ErrTicketNotFound.
func (s *Store) Assign(ctx context.Context, id string, a Assignment, now time.Time) (bool, error) {
	res, err := scriptAssign.Run(ctx, s.rdb, []string{keyTicket + id},
		a.MatchID, a.Host, a.Port, a.RoutingToken, a.GameServerName, now.UnixMilli(), seconds(s.retention)).Int64()
	if err != nil {
		return false, fmt.Errorf("redis assign ticket %s: %w", id, err)
	}
	if res == -1 {
		return false, ErrTicketNotFound
	}
	return res == 1, nil
}

// ticketFromHash는 Redis Hash를 Ticket으로 바꾼다.
func ticketFromHash(h map[string]string) (*Ticket, error) {
	var errs []error
	millis := func(field string) time.Time {
		v, ok := h[field]
		if !ok {
			return time.Time{}
		}
		ms, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("field %s: %w", field, err))
		}
		return time.UnixMilli(ms).UTC()
	}

	t := &Ticket{
		ID:        h["id"],
		PlayerID:  h["player"],
		GameMode:  h["mode"],
		CreatedAt: millis("created"),
	}
	var err error
	t.status, err = parseStatus(h["status"])
	if err != nil {
		errs = append(errs, err)
	}
	t.lastSeen = millis("lastSeen")
	t.completedAt = millis("completed")
	t.failureReason = h["reason"]
	if t.status == StatusMatched {
		port, err := strconv.Atoi(h["port"])
		if err != nil {
			errs = append(errs, fmt.Errorf("field port: %w", err))
		}
		t.assignment = &Assignment{
			MatchID: h["match"], Host: h["host"], Port: port, RoutingToken: h["token"], GameServerName: h["gs"],
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("decode ticket %s: %w", h["id"], err)
	}
	return t, nil
}

// parseStatus는 상태 이름("Queued" 등)을 Status로 바꾼다.
func parseStatus(name string) (Status, error) {
	for i, n := range statusNames {
		if n == name {
			return Status(i), nil
		}
	}
	return 0, fmt.Errorf("unknown ticket status %q", name)
}
