package matchmaking

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

const (
	testQueueTimeout = 120 * time.Second
	testRetention    = 300 * time.Second
)

// newTestStore는 테스트마다 새 가짜 Redis(miniredis)를 띄우고 그 위의 Store를 돌려준다.
// miniredis는 같은 프로세스 안에서 도는 Redis 흉내라 Docker가 필요 없고, 테스트가 끝나면 알아서 닫힌다.
func newTestStore(t *testing.T) (*Store, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	return NewStore(rdb, testQueueTimeout, testRetention), mr
}

// getTicket은 Redis에서 티켓을 다시 읽는다. Store가 돌려주는 티켓은 사본이라,
// 바뀐 상태를 보려면 매번 다시 읽어야 한다.
func getTicket(t *testing.T, s *Store, id string) *Ticket {
	t.Helper()
	tk, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return tk
}

func assertStoredStatus(t *testing.T, s *Store, want Status, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if got := getTicket(t, s, id).Status(); got != want {
			t.Errorf("ticket %s: status = %s, want %s", id, got, want)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	ctx := t.Context()
	s, _ := newTestStore(t)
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

func TestStoreKeepsFinishedTicketButAllowsNewOne(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestStore(t)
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
	assertStoredStatus(t, s, StatusExpired, "old")
	if _, ok, _ := s.TryAdd(ctx, NewTicket("new", "kim", testMode, start.Add(2*time.Second))); !ok {
		t.Error("new ticket rejected although the previous one finished")
	}
}

// ActiveTicket은 진행 중인(Queued, Allocating) 티켓만 돌려준다. 없거나 끝났으면 nil이다.
func TestStoreActiveTicket(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestStore(t)
	activeID := func() string {
		t.Helper()
		tk, err := s.ActiveTicket(ctx, "kim")
		if err != nil {
			t.Fatalf("ActiveTicket: %v", err)
		}
		if tk == nil {
			return ""
		}
		return tk.ID
	}

	if id := activeID(); id != "" {
		t.Errorf("no ticket yet: active = %q, want none", id)
	}
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
	if id := activeID(); id != "t1" {
		t.Errorf("queued: active = %q, want t1", id)
	}
	s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start)
	if id := activeID(); id != "t1" {
		t.Errorf("allocating: active = %q, want t1", id)
	}
	s.Transition(ctx, "t1", StatusAllocating, StatusQueued, start)
	s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start)
	if id := activeID(); id != "" {
		t.Errorf("cancelled: active = %q, want none", id)
	}

	// 플레이어 키는 남았는데 티켓이 지워진 경우도 없음으로 본다.
	s.TryAdd(ctx, NewTicket("t2", "kim", testMode, start))
	mr.Del(keyTicket + "t2")
	if id := activeID(); id != "" {
		t.Errorf("ticket key gone: active = %q, want none", id)
	}
}

func TestStoreTransition(t *testing.T) {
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
			s, _ := newTestStore(t)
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
			assertStoredStatus(t, s, tt.wantCurrent, "t1")
		})
	}
}

func TestStoreTransitionRecordsCompletionTimeOnlyForFinishedStates(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

	s.Transition(ctx, "t1", StatusQueued, StatusAllocating, start.Add(time.Second))
	if _, done := getTicket(t, s, "t1").CompletedAt(); done {
		t.Error("Allocating is active; completedAt should stay empty")
	}
	// 진행 중인 티켓은 만들 때 건 대기 티켓 수명을 그대로 가진다.
	if ttl := mr.TTL(keyTicket + "t1"); ttl != testQueueTimeout+testRetention {
		t.Errorf("active ticket TTL = %v, want %v", ttl, testQueueTimeout+testRetention)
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

func TestStoreTouch(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestStore(t)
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

func TestStoreAssign(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := Assignment{MatchID: "m1", Host: "10.0.0.1", Port: 7001, RoutingToken: "dG9rZW4=", GameServerName: "gs-1"}

	t.Run("할당 중인 티켓은 Matched가 되고 주소가 기록된다", func(t *testing.T) {
		s, _ := newTestStore(t)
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
		s, _ := newTestStore(t)
		s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

		if ok, _ := s.Assign(ctx, "t1", a, start.Add(time.Second)); ok {
			t.Fatal("Assign = true, want false")
		}
		if snap := getTicket(t, s, "t1").Snapshot(); snap.Status != StatusQueued || snap.Assignment != nil {
			t.Errorf("snapshot = %+v, want Queued without assignment", snap)
		}
	})

	t.Run("없는 티켓", func(t *testing.T) {
		s, _ := newTestStore(t)
		if _, err := s.Assign(ctx, "missing", a, start); !errors.Is(err, ErrTicketNotFound) {
			t.Errorf("err = %v, want ErrTicketNotFound", err)
		}
	})
}

// 끝난 티켓은 보관 기간이 지나면 Redis가 지운다.
func TestStoreRetentionRemovesFinishedTicketButKeepsNewerOne(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestStore(t)
	s.TryAdd(ctx, NewTicket("old", "kim", testMode, start))
	s.Transition(ctx, "old", StatusQueued, StatusExpired, start.Add(time.Second))

	// 보관 기간 안에는 결과를 조회할 수 있다.
	mr.FastForward(testRetention - time.Second)
	assertStoredStatus(t, s, StatusExpired, "old")

	// kim이 새 티켓을 만든 뒤 옛 티켓의 보관 기간이 끝난다.
	s.TryAdd(ctx, NewTicket("new", "kim", testMode, start.Add(2*time.Second)))
	mr.FastForward(2 * time.Second)

	if _, err := s.Get(ctx, "old"); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("old ticket after retention: err = %v, want ErrTicketNotFound", err)
	}
	// 플레이어 키는 새 티켓을 가리키고, 옛 티켓 때 걸린 수명은 새 티켓의 수명으로 바뀌어 있어야 한다.
	// 그래서 중복 티켓은 여전히 거절된다.
	if existing, ok, _ := s.TryAdd(ctx, NewTicket("dup", "kim", testMode, start)); ok || existing == nil || existing.ID != "new" {
		t.Errorf("duplicate after retention: existing = %v, ok = %v; want new ticket, false", existing, ok)
	}
}

func TestStoreFinishedPlayerKeyExpiresWithTicket(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))
	s.Transition(ctx, "t1", StatusQueued, StatusCancelled, start)

	mr.FastForward(testRetention + time.Second)
	if mr.Exists(keyPlayer + "kim") {
		t.Error("player key of a finished ticket should expire with the ticket")
	}
}

// 플레이어 취소(Queued → Cancelled)와 엔진의 할당 시작(Queued → Allocating)이 동시에 일어나도 하나만 성공한다.
func TestStoreCancelAndAllocateRaceHasOneWinner(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _ := newTestStore(t)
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
}

// 아무도 조회하지 않아 대기 상태로 남은 티켓은 queueTimeout + 보관 기간이 지나면 Redis가 지운다.
func TestStoreWaitingTicketIsRemovedAfterQueueTimeoutAndRetention(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, mr := newTestStore(t)
	s.TryAdd(ctx, NewTicket("t1", "kim", testMode, start))

	mr.FastForward(testQueueTimeout + testRetention - time.Second)
	assertStoredStatus(t, s, StatusQueued, "t1")

	mr.FastForward(time.Second)
	if _, err := s.Get(ctx, "t1"); !errors.Is(err, ErrTicketNotFound) {
		t.Errorf("waiting ticket after its lifetime: err = %v, want ErrTicketNotFound", err)
	}
	if mr.Exists(keyPlayer + "kim") {
		t.Error("player key still exists; want it removed with the ticket")
	}
}
