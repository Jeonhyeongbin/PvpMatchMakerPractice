package matchmaking

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

const testRetention = 300 * time.Second

// newTestRedisStore는 테스트마다 새 가짜 Redis(miniredis)를 띄우고 그 위의 RedisStore를 돌려준다.
// miniredis는 같은 프로세스 안에서 도는 Redis 흉내라 Docker가 필요 없고, 테스트가 끝나면 알아서 닫힌다.
func newTestRedisStore(t *testing.T) (*RedisStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	return NewRedisStore(rdb, testRetention), mr
}

// getTicket은 Redis에서 티켓을 다시 읽는다. RedisStore가 돌려주는 티켓은 사본이라,
// 바뀐 상태를 보려면 매번 다시 읽어야 한다.
func getTicket(t *testing.T, s *RedisStore, id string) *Ticket {
	t.Helper()
	tk, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return tk
}

func assertRedisStatus(t *testing.T, s *RedisStore, want Status, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if got := getTicket(t, s, id).Status(); got != want {
			t.Errorf("ticket %s: status = %s, want %s", id, got, want)
		}
	}
}

// redisQueueIDs는 게임 모드 대기열의 티켓 ID를 앞에서부터 돌려준다.
func redisQueueIDs(t *testing.T, s *RedisStore) []string {
	t.Helper()
	queued, err := s.Queued(t.Context(), testMode)
	if err != nil {
		t.Fatalf("Queued: %v", err)
	}
	return matchIDs([][]*Ticket{queued})[0]
}

// assertRedisQueueMatchesStatus는 Redis 안의 모든 티켓에 대해 "Queued ⇔ 대기열에 있음"이 성립하는지 확인한다.
// 대기열에 티켓 Hash가 없는 멤버가 남아 있지 않은지도 본다.
func assertRedisQueueMatchesStatus(t *testing.T, mr *miniredis.Miniredis) {
	t.Helper()
	queueKey := keyQueue + testMode
	inQueue := map[string]bool{}
	if mr.Exists(queueKey) {
		members, err := mr.ZMembers(queueKey)
		if err != nil {
			t.Fatalf("ZMembers: %v", err)
		}
		for _, m := range members {
			inQueue[memberTicketID(m)] = true
		}
	}
	tickets := map[string]bool{}
	for _, key := range mr.Keys() {
		id, ok := strings.CutPrefix(key, keyTicket)
		if !ok {
			continue
		}
		tickets[id] = true
		queued := mr.HGet(key, "status") == "Queued"
		if queued != inQueue[id] {
			t.Errorf("ticket %s: status = %s, in queue = %v", id, mr.HGet(key, "status"), inQueue[id])
		}
	}
	for id := range inQueue {
		if !tickets[id] {
			t.Errorf("queue holds %s but the ticket does not exist", id)
		}
	}
}

func TestRedisStoreRoundTrip(t *testing.T) {
	ctx := t.Context()
	s, _ := newTestRedisStore(t)
	created := time.Date(2026, 1, 1, 0, 0, 0, 123_000_000, time.UTC)
	if _, ok, err := s.TryAdd(ctx, NewTicket("t1", "kim", testMode, created)); err != nil || !ok {
		t.Fatalf("TryAdd = (%v, %v), want ok", ok, err)
	}

	got := getTicket(t, s, "t1")
	want := Snapshot{ID: "t1", PlayerID: "kim", GameMode: testMode, Status: StatusQueued, CreatedAt: created}
	if snap := got.Snapshot(); snap != want {
		t.Errorf("snapshot = %+v, want %+v", snap, want)
	}
	if !got.LastSeen().Equal(created) {
		t.Errorf("lastSeen = %v, want %v", got.LastSeen(), created)
	}
	if _, done := got.CompletedAt(); done {
		t.Error("queued ticket should have no completion time")
	}
	if _, err := s.Get(ctx, "missing"); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("Get(missing) err = %v, want ErrTicketNotFound", err)
	}
}

func TestRedisStoreKeepsFinishedTicketButAllowsNewOne(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestRedisStore(t)
	s.TryAdd(ctx, NewTicket("old", "kim", testMode, start))

	// 진행 중인 티켓이 있으면 같은 플레이어의 새 티켓은 거절되고, 진행 중인 티켓을 돌려준다.
	existing, ok, err := s.TryAdd(ctx, NewTicket("dup", "kim", testMode, start))
	if err != nil || ok || existing == nil || existing.ID != "old" {
		t.Fatalf("duplicate: existing = %v, ok = %v, err = %v; want old ticket, false", existing, ok, err)
	}
	if _, err := s.Get(ctx, "dup"); !errors.Is(err, ErrTicketNotFound) {
		t.Error("rejected ticket was stored")
	}

	// 끝난 티켓은 결과 조회를 위해 남아 있지만, 새 티켓을 막지는 않는다.
	s.Transition(ctx, "old", StatusQueued, StatusExpired, start.Add(time.Second))
	assertRedisStatus(t, s, StatusExpired, "old")
	if _, ok, _ := s.TryAdd(ctx, NewTicket("new", "kim", testMode, start.Add(2*time.Second))); !ok {
		t.Error("new ticket rejected although the previous one finished")
	}
}

func TestRedisStoreTransition(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := start.Add(time.Second)

	tests := []struct {
		name        string
		allocating  bool // true면 먼저 할당을 시작해 둔다
		repeat      bool // true면 같은 전이를 한 번 먼저 해 둔다
		id          string
		wantOK      bool
		wantCurrent Status
		wantErr     error
	}{
		{name: "대기 중 티켓 취소", id: "t1", wantOK: true, wantCurrent: StatusCancelled},
		{name: "이미 취소된 티켓을 다시 취소", repeat: true, id: "t1", wantOK: false, wantCurrent: StatusCancelled},
		{name: "할당 중 티켓 취소", allocating: true, id: "t1", wantOK: false, wantCurrent: StatusAllocating},
		{name: "없는 티켓", id: "missing", wantOK: false, wantErr: ErrTicketNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestRedisStore(t)
			s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
			if tt.allocating {
				s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)
			}
			if tt.repeat {
				s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start)
			}

			ok, current, err := s.Transition(ctx, tt.id, StatusQueued, StatusCancelled, later)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if ok != tt.wantOK {
				t.Errorf("ok = %v, want %v", ok, tt.wantOK)
			}
			if err != nil {
				return
			}
			if current != tt.wantCurrent {
				t.Errorf("current = %s, want %s", current, tt.wantCurrent)
			}
			assertRedisStatus(t, s, tt.wantCurrent, "t1")
		})
	}
}

func TestRedisStoreTransitionRecordsCompletionTimeOnlyForFinishedStates(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestRedisStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

	s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start.Add(time.Second))
	if _, done := getTicket(t, s, "t1").CompletedAt(); done {
		t.Error("Allocating is active; completedAt should stay empty")
	}
	if ttl := mr.TTL(keyTicket + "t1"); ttl != 0 {
		t.Errorf("active ticket TTL = %v, want none", ttl)
	}

	s.Transition(ctx, "t1", StatusAllocating, StatusQueued, start.Add(2*time.Second))
	s.Transition(ctx, "t1", StatusQueued, StatusExpired, start.Add(3*time.Second))
	if at, done := getTicket(t, s, "t1").CompletedAt(); !done || !at.Equal(start.Add(3*time.Second)) {
		t.Errorf("completedAt = %v (done = %v), want %v", at, done, start.Add(3*time.Second))
	}
	if ttl := mr.TTL(keyTicket + "t1"); ttl != testRetention {
		t.Errorf("finished ticket TTL = %v, want %v", ttl, testRetention)
	}
}

func TestRedisStoreTouch(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestRedisStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

	s.Touch(ctx, "t1", start.Add(5*time.Second))
	s.Touch(ctx, "t1", start.Add(3*time.Second)) // 늦게 도착한 옛 시각은 무시한다.
	if got := getTicket(t, s, "t1").LastSeen(); !got.Equal(start.Add(5 * time.Second)) {
		t.Errorf("lastSeen = %v, want %v", got, start.Add(5*time.Second))
	}

	// 끝난 티켓은 갱신하지 않는다.
	s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start.Add(6*time.Second))
	s.Touch(ctx, "t1", start.Add(9*time.Second))
	if got := getTicket(t, s, "t1").LastSeen(); !got.Equal(start.Add(5 * time.Second)) {
		t.Errorf("finished ticket lastSeen = %v, want unchanged %v", got, start.Add(5*time.Second))
	}

	if err := s.Touch(ctx, "missing", start); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("Touch(missing) err = %v, want ErrTicketNotFound", err)
	}
}

func TestRedisStoreAssign(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := Assignment{MatchID: "m1", Host: "10.0.0.1", Port: 7001, RoutingToken: "dG9rZW4=", GameServerName: "gs-1"}

	t.Run("할당 중인 티켓은 Matched가 되고 주소가 기록된다", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
		s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)

		if ok, err := s.Assign(ctx, "t1", a, start.Add(time.Second)); !ok || err != nil {
			t.Fatalf("Assign = (%v, %v), want true", ok, err)
		}
		snap := getTicket(t, s, "t1").Snapshot()
		if snap.Status != StatusMatched || snap.Assignment == nil || *snap.Assignment != a {
			t.Errorf("snapshot = %+v, want Matched with %+v", snap, a)
		}
	})

	t.Run("대기 중인 티켓은 바뀌지 않는다", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

		if ok, _ := s.Assign(ctx, "t1", a, start.Add(time.Second)); ok {
			t.Fatal("Assign = true, want false")
		}
		if snap := getTicket(t, s, "t1").Snapshot(); snap.Status != StatusQueued || snap.Assignment != nil {
			t.Errorf("snapshot = %+v, want Queued without assignment", snap)
		}
	})

	t.Run("없는 티켓", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		if _, err := s.Assign(ctx, "missing", a, start); !errors.Is(err, ErrTicketNotFound) {
			t.Errorf("err = %v, want ErrTicketNotFound", err)
		}
	})
}

func TestRedisStoreExpireIfIdle(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := start.Add(60 * time.Second)
	idleSince := now.Add(-30 * time.Second) // 30초 넘게 조회가 없으면 만료

	t.Run("조회가 오래 끊긴 티켓은 Expired", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

		if ok, _ := s.ExpireIfIdle(ctx, "t1", idleSince, now); !ok {
			t.Fatal("ExpireIfIdle = false, want true")
		}
		assertRedisStatus(t, s, StatusExpired, "t1")
	})

	t.Run("방금 조회한 티켓은 그대로", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
		s.Touch(ctx, "t1", now.Add(-time.Second))

		if ok, _ := s.ExpireIfIdle(ctx, "t1", idleSince, now); ok {
			t.Fatal("ExpireIfIdle = true, want false")
		}
		assertRedisStatus(t, s, StatusQueued, "t1")
	})

	t.Run("할당 중인 티켓은 그대로", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
		s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)

		if ok, _ := s.ExpireIfIdle(ctx, "t1", idleSince, now); ok {
			t.Fatal("ExpireIfIdle = true, want false")
		}
		assertRedisStatus(t, s, StatusAllocating, "t1")
	})

	t.Run("없는 티켓", func(t *testing.T) {
		s, _ := newTestRedisStore(t)
		if _, err := s.ExpireIfIdle(ctx, "missing", idleSince, now); !errors.Is(err, ErrTicketNotFound) {
			t.Errorf("err = %v, want ErrTicketNotFound", err)
		}
	})
}

// 끝난 티켓은 보관 기간이 지나면 Redis가 지운다. 메모리 Store의 PurgeCompletedBefore가 하던 일이다.
func TestRedisStoreRetentionRemovesFinishedTicketButKeepsNewerOne(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestRedisStore(t)
	s.TryAdd(ctx, NewTicket("old", "kim", testMode, start))
	s.Transition(ctx, "old", StatusQueued, StatusExpired, start.Add(time.Second))

	// 보관 기간 안에는 결과를 조회할 수 있다.
	mr.FastForward(testRetention - time.Second)
	assertRedisStatus(t, s, StatusExpired, "old")

	// kim이 새 티켓을 만든 뒤 옛 티켓의 보관 기간이 끝난다.
	s.TryAdd(ctx, NewTicket("new", "kim", testMode, start.Add(2*time.Second)))
	mr.FastForward(2 * time.Second)

	if _, err := s.Get(ctx, "old"); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("old ticket after retention: err = %v, want ErrTicketNotFound", err)
	}
	// 플레이어 키는 새 티켓을 가리키고, 옛 티켓 때 걸린 EXPIRE도 풀려 있어야 한다. 그래서 중복 티켓은 여전히 거절된다.
	if existing, ok, _ := s.TryAdd(ctx, NewTicket("dup", "kim", testMode, start)); ok || existing == nil || existing.ID != "new" {
		t.Errorf("duplicate after retention: existing = %v, ok = %v; want new ticket, false", existing, ok)
	}
}

func TestRedisStoreFinishedPlayerKeyExpiresWithTicket(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestRedisStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
	s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start)

	mr.FastForward(testRetention + time.Second)
	if mr.Exists(keyPlayer + "kim") {
		t.Error("player key of a finished ticket should expire with the ticket")
	}
}

func TestRedisStoreQueueKeepsCreationOrder(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tickets := waitingSince(start, 3) // t1, t2, t3 순으로 1초씩 늦게 만든 티켓
	s, mr := newTestRedisStore(t)

	// 넣는 순서와 상관없이 오래된 것이 앞에 선다.
	for _, i := range []int{2, 0, 1} {
		s.TryAdd(ctx, tickets[i])
	}
	if got, want := redisQueueIDs(t, s), []string{"t1", "t2", "t3"}; !slices.Equal(got, want) {
		t.Fatalf("after TryAdd = %v, want %v", got, want)
	}

	// 할당을 시작하면 빠지고, 실패해 Queued로 되돌아오면 원래 자리(t3 앞)로 들어간다.
	s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)
	s.Transition(ctx, "t2", StatusQueued, StatusAllocating, start)
	if got, want := redisQueueIDs(t, s), []string{"t3"}; !slices.Equal(got, want) {
		t.Fatalf("after begin allocation = %v, want %v", got, want)
	}
	s.Transition(ctx, "t2", StatusAllocating, StatusQueued, start)
	s.Transition(ctx, "t1", StatusAllocating, StatusQueued, start)
	if got, want := redisQueueIDs(t, s), []string{"t1", "t2", "t3"}; !slices.Equal(got, want) {
		t.Errorf("after return to queue = %v, want %v", got, want)
	}
	assertRedisQueueMatchesStatus(t, mr)
}

func TestRedisStoreQueueKeepsCreationOrderForSameTimestamp(t *testing.T) {
	ctx := t.Context()
	same := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestRedisStore(t)
	// ID 문자열 순(a < b < c)과 만든 순서가 다르게 해서, 순번으로 정렬되는지 본다.
	for _, id := range []string{"c", "a", "b"} {
		s.TryAdd(ctx, NewTicket(id, "p"+id, testMode, same))
	}

	// c, a가 할당에 실패해 a, c 순으로 되돌아와도 b보다 앞에, 만든 순서대로 선다.
	s.Transition(ctx, "c", StatusQueued, StatusAllocating, same)
	s.Transition(ctx, "a", StatusQueued, StatusAllocating, same)
	s.Transition(ctx, "a", StatusAllocating, StatusQueued, same)
	s.Transition(ctx, "c", StatusAllocating, StatusQueued, same)
	if got, want := redisQueueIDs(t, s), []string{"c", "a", "b"}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

// 상태가 Queued에서 나가면 대기열에서 빠지고, Queued로 들어오면 대기열에 들어간다.
// 조건이 맞지 않아 상태가 바뀌지 않으면 대기열도 그대로다.
func TestRedisStoreQueueFollowsStatus(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := start.Add(time.Minute)
	a := Assignment{MatchID: "m1", Host: "10.0.0.1", Port: 7777}

	tests := []struct {
		name string
		act  func(t *testing.T, s *RedisStore) // t1에 할 일
		want []string
	}{
		{name: "취소하면 빠진다", want: []string{"t2"}, act: func(t *testing.T, s *RedisStore) {
			s.Transition(t.Context(), "t1", StatusQueued, StatusCancelled, later)
		}},
		{name: "만료하면 빠진다", want: []string{"t2"}, act: func(t *testing.T, s *RedisStore) {
			s.Transition(t.Context(), "t1", StatusQueued, StatusExpired, later)
		}},
		{name: "조회가 끊겨 만료하면 빠진다", want: []string{"t2"}, act: func(t *testing.T, s *RedisStore) {
			s.Touch(t.Context(), "t2", later) // t2는 조회가 있어 남는다
			s.ExpireIfIdle(t.Context(), "t1", later, later)
			s.ExpireIfIdle(t.Context(), "t2", later, later)
		}},
		{name: "할당을 시작하면 빠진다", want: []string{"t2"}, act: func(t *testing.T, s *RedisStore) {
			s.Transition(t.Context(), "t1", StatusQueued, StatusAllocating, later)
		}},
		{name: "할당에 실패해 되돌리면 원래 자리로 들어간다", want: []string{"t1", "t2"}, act: func(t *testing.T, s *RedisStore) {
			s.Transition(t.Context(), "t1", StatusQueued, StatusAllocating, later)
			s.Transition(t.Context(), "t1", StatusAllocating, StatusQueued, later)
		}},
		{name: "할당에 성공하면 다시 들어가지 않는다", want: []string{"t2"}, act: func(t *testing.T, s *RedisStore) {
			s.Transition(t.Context(), "t1", StatusQueued, StatusAllocating, later)
			s.Assign(t.Context(), "t1", a, later)
		}},
		{name: "조건이 맞지 않는 전이는 대기열을 바꾸지 않는다", want: []string{"t1", "t2"}, act: func(t *testing.T, s *RedisStore) {
			if ok, _, _ := s.Transition(t.Context(), "t1", StatusAllocating, StatusQueued, later); ok {
				t.Fatal("transition from wrong status succeeded")
			}
		}},
		{name: "거절된 중복 티켓은 대기열에 들어가지 않는다", want: []string{"t1", "t2"}, act: func(t *testing.T, s *RedisStore) {
			if _, ok, _ := s.TryAdd(t.Context(), NewTicket("dup", "pt1", testMode, later)); ok {
				t.Fatal("duplicate ticket accepted")
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, mr := newTestRedisStore(t)
			for _, tk := range waitingSince(start, 2) {
				s.TryAdd(t.Context(), tk)
			}
			tt.act(t, s)
			if got := redisQueueIDs(t, s); !slices.Equal(got, tt.want) {
				t.Errorf("queue = %v, want %v", got, tt.want)
			}
			assertRedisQueueMatchesStatus(t, mr)
		})
	}
}

func TestRedisStoreQueuedIsPerMode(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestRedisStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
	s.TryAdd(ctx, NewTicket("t2", "lee", "other", start))

	if got := redisQueueIDs(t, s); !slices.Equal(got, []string{"t1"}) {
		t.Errorf("%s queue = %v, want [t1]", testMode, got)
	}
	if got, _ := s.Queued(ctx, "no-such-mode"); len(got) != 0 {
		t.Errorf("unknown mode queue = %v, want empty", got)
	}
}

// 플레이어 취소(Queued → Cancelled)와 엔진의 할당 시작(Queued → Allocating)이 동시에 일어나도 하나만 성공한다.
func TestRedisStoreCancelAndAllocateRaceHasOneWinner(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestRedisStore(t)
	for i := range 200 {
		id := fmt.Sprintf("t%d", i)
		s.TryAdd(ctx, NewTicket(id, "p"+id, testMode, start))

		var wins atomic.Int32
		var wg sync.WaitGroup
		for _, to := range []Status{StatusCancelled, StatusAllocating} {
			wg.Go(func() {
				if ok, _, err := s.Transition(ctx, id, StatusQueued, to, start); err != nil {
					t.Errorf("Transition: %v", err)
				} else if ok {
					wins.Add(1)
				}
			})
		}
		wg.Wait()
		if n := wins.Load(); n != 1 {
			t.Fatalf("%s: %d transitions succeeded, want 1", id, n)
		}
	}
	assertRedisQueueMatchesStatus(t, mr)
}

// 할당 실패로 되돌리기(Allocating → Queued)와 취소(Queued → Cancelled)가 동시에 일어나도
// 상태와 대기열이 어긋나지 않는다. 대기열을 따로 고치던 구조에서는 취소된 티켓이 대기열에 남을 수 있었다.
func TestRedisStoreQueueStaysInStepWhenCancelRacesRequeue(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestRedisStore(t)
	for i := range 200 {
		id := fmt.Sprintf("t%d", i)
		s.TryAdd(ctx, NewTicket(id, "p"+id, testMode, start))
		s.Transition(ctx, id, StatusQueued, StatusAllocating, start)

		var wg sync.WaitGroup
		wg.Go(func() { s.Transition(ctx, id, StatusAllocating, StatusQueued, start) })
		wg.Go(func() { s.Transition(ctx, id, StatusQueued, StatusCancelled, start) })
		wg.Wait()
	}
	assertRedisQueueMatchesStatus(t, mr)
}
