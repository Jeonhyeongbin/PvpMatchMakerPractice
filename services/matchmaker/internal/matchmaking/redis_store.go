package matchmaking

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis 키 이름. lua/lib.lua와 lua/try_add.lua 안의 이름과 같아야 한다.
const (
	keyTicket = "mm:ticket:" // Hash: 티켓 필드
	keyPlayer = "mm:player:" // String: 그 플레이어의 가장 최근 티켓 ID
	keyQueue  = "mm:queue:"  // Sorted Set: 게임 모드의 Queued 티켓. 점수는 생성 시각(ms)
	keySeq    = "mm:seq"     // String: 티켓 순번 카운터. 같은 시각 티켓의 순서를 정한다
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
	//go:embed lua/expire_if_idle.lua
	luaExpireIfIdle string
	//go:embed lua/touch.lua
	luaTouch string

	scriptTryAdd       = redis.NewScript(luaLib + luaTryAdd)
	scriptTransition   = redis.NewScript(luaLib + luaTransition)
	scriptAssign       = redis.NewScript(luaLib + luaAssign)
	scriptExpireIfIdle = redis.NewScript(luaLib + luaExpireIfIdle)
	scriptTouch        = redis.NewScript(luaLib + luaTouch)
)

// RedisStore는 티켓과 대기열을 Redis에 두는 저장소다. 메모리 Store와 같은 메서드를 가진다.
//
// 상태를 바꾸는 메서드는 모두 Lua 스크립트 하나로 실행된다. Redis는 스크립트 하나를 끝까지 실행한 뒤에야
// 다른 명령을 받으므로, "상태 확인 → 변경 → 대기열 고치기"가 다른 요청과 섞이지 않는다.
// 대기열은 상태의 색인이다. Queued 티켓만 대기열에 있고, 상태를 바꾸는 스크립트가 대기열도 함께 고친다.
//
// 끝난 티켓은 보관 기간(retention)이 지나면 Redis가 EXPIRE로 지운다.
// 시각은 밀리초로 저장한다. Lua의 숫자는 double이라 나노초를 정확히 담지 못한다.
//
// Get과 Queued가 돌려주는 티켓은 읽은 시점의 사본이다. 바꿔도 Redis에는 반영되지 않는다.
type RedisStore struct {
	rdb       redis.UniversalClient
	retention time.Duration
}

func NewRedisStore(rdb redis.UniversalClient, retention time.Duration) *RedisStore {
	return &RedisStore{rdb: rdb, retention: retention}
}

// retentionSeconds는 EXPIRE에 넘길 보관 기간(초)이다. 0 이하로 내려가지 않게 한다.
func (s *RedisStore) retentionSeconds() int64 {
	return max(int64(s.retention/time.Second), 1)
}

// TryAdd는 플레이어에게 진행 중인 티켓이 없을 때만 티켓을 저장하고 대기열에 넣는다.
// 이미 진행 중인 티켓이 있으면 그 티켓과 false를 돌려준다.
func (s *RedisStore) TryAdd(ctx context.Context, t *Ticket) (existing *Ticket, ok bool, err error) {
	keys := []string{keyPlayer + t.PlayerID, keyTicket + t.ID, keyQueue + t.GameMode, keySeq}
	res, err := scriptTryAdd.Run(ctx, s.rdb, keys, t.ID, t.PlayerID, t.GameMode, t.CreatedAt.UnixMilli()).Slice()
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

// Get은 티켓을 읽어 돌려준다. 없으면 ErrTicketNotFound.
func (s *RedisStore) Get(ctx context.Context, id string) (*Ticket, error) {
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
func (s *RedisStore) Touch(ctx context.Context, id string, now time.Time) error {
	res, err := scriptTouch.Run(ctx, s.rdb, []string{keyTicket + id}, now.UnixMilli()).Int64()
	if err != nil {
		return fmt.Errorf("redis touch ticket %s: %w", id, err)
	}
	if res == -1 {
		return ErrTicketNotFound
	}
	return nil
}

// Transition은 티켓 상태가 from일 때만 to로 바꾸고, 성공 여부와 지금 상태를 돌려준다.
// 대기열도 같은 스크립트 안에서 고친다. 없으면 ErrTicketNotFound.
func (s *RedisStore) Transition(ctx context.Context, id string, from, to Status, now time.Time) (bool, Status, error) {
	res, err := scriptTransition.Run(ctx, s.rdb, []string{keyTicket + id},
		from.String(), to.String(), now.UnixMilli(), s.retentionSeconds()).Slice()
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
func (s *RedisStore) Assign(ctx context.Context, id string, a Assignment, now time.Time) (bool, error) {
	res, err := scriptAssign.Run(ctx, s.rdb, []string{keyTicket + id},
		a.MatchID, a.Host, a.Port, a.RoutingToken, a.GameServerName, now.UnixMilli(), s.retentionSeconds()).Int64()
	if err != nil {
		return false, fmt.Errorf("redis assign ticket %s: %w", id, err)
	}
	if res == -1 {
		return false, ErrTicketNotFound
	}
	return res == 1, nil
}

// ExpireIfIdle은 idleSince 전부터 조회가 없는 대기 티켓을 Expired로 바꾸고 대기열에서 뺀다. 없으면 ErrTicketNotFound.
func (s *RedisStore) ExpireIfIdle(ctx context.Context, id string, idleSince, now time.Time) (bool, error) {
	res, err := scriptExpireIfIdle.Run(ctx, s.rdb, []string{keyTicket + id},
		idleSince.UnixMilli(), now.UnixMilli(), s.retentionSeconds()).Int64()
	if err != nil {
		return false, fmt.Errorf("redis expire idle ticket %s: %w", id, err)
	}
	if res == -1 {
		return false, ErrTicketNotFound
	}
	return res == 1, nil
}

// Queued는 게임 모드의 대기 티켓을 대기열 순서(생성 시각, 같으면 만든 순서)로 돌려준다.
// 대기열에서 ID를 읽은 뒤 티켓을 파이프라인으로 한 번에 읽는다. 두 읽기 사이에 상태가 바뀐 티켓은
// Queued가 아닌 상태로 들어 있을 수 있다. 엔진은 Transition으로 다시 확인하므로 문제없다.
func (s *RedisStore) Queued(ctx context.Context, gameMode string) ([]*Ticket, error) {
	members, err := s.rdb.ZRange(ctx, keyQueue+gameMode, 0, -1).Result()
	if err != nil {
		return nil, fmt.Errorf("redis read %s queue: %w", gameMode, err)
	}
	if len(members) == 0 {
		return nil, nil
	}

	pipe := s.rdb.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, len(members))
	for i, m := range members {
		cmds[i] = pipe.HGetAll(ctx, keyTicket+memberTicketID(m))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, fmt.Errorf("redis read %s queue tickets: %w", gameMode, err)
	}

	out := make([]*Ticket, 0, len(members))
	for _, cmd := range cmds {
		h := cmd.Val()
		if len(h) == 0 {
			continue // 읽는 사이에 지워졌다.
		}
		t, err := ticketFromHash(h)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// PurgeCompletedBefore는 Redis에서는 할 일이 없다. 끝난 티켓은 보관 기간이 지나면 EXPIRE로 지워진다.
// 메모리 Store와 같은 메서드를 갖추려고 둔다. 엔진을 RedisStore로 바꿀 때 지운다.
func (s *RedisStore) PurgeCompletedBefore(context.Context, time.Time) (int, error) { return 0, nil }

// memberTicketID는 대기열 멤버("순번:티켓ID")에서 티켓 ID를 꺼낸다.
func memberTicketID(member string) string {
	_, id, _ := strings.Cut(member, ":")
	return id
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
	seq, err := strconv.ParseUint(h["seq"], 10, 64)
	if err != nil {
		errs = append(errs, fmt.Errorf("field seq: %w", err))
	}
	t.seq = seq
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
