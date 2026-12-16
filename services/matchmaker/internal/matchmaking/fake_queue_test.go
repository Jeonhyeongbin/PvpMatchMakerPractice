package matchmaking

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// pairMode는 2명이 차면 바로 매치되는 모드다.
var pairMode = &GameMode{Name: testMode, GameModeOptions: GameModeOptions{MinPlayers: 2, MaxPlayers: 2, MaxWait: time.Hour}}

// fakeQueueFixture는 FakeQueue와 그 시계, 플레이어 이름 → 대기열 티켓 ID를 묶는다.
type fakeQueueFixture struct {
	t     *testing.T
	q     *FakeQueue
	clock *fakeClock
	ids   map[string]string
}

func newFakeQueueFixture(t *testing.T) *fakeQueueFixture {
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	return &fakeQueueFixture{t: t, q: &FakeQueue{Clock: clock}, clock: clock, ids: map[string]string{}}
}

// create는 player의 티켓을 생성 시각 created, 수명 1분으로 만든다.
func (f *fakeQueueFixture) create(player, mode string, created time.Time) string {
	f.t.Helper()
	id, err := f.q.Create(context.Background(), NewTicket("", player, mode, created), f.clock.Now().Add(time.Minute))
	if err != nil {
		f.t.Fatalf("create %s: %v", player, err)
	}
	f.ids[player] = id
	return id
}

func (f *fakeQueueFixture) activate(players ...string) {
	f.t.Helper()
	if err := f.q.Activate(context.Background(), f.idsOf(players...)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeQueueFixture) idsOf(players ...string) []string {
	out := make([]string, len(players))
	for i, p := range players {
		out[i] = f.ids[p]
	}
	return out
}

// matches는 Matches를 불러 매치마다 플레이어 이름을 꺼낸다. 돌려받은 티켓 ID가 Create의 ID와 같은지도 확인한다.
func (f *fakeQueueFixture) matches(mode *GameMode) [][]string {
	f.t.Helper()
	got, err := f.q.Matches(context.Background(), mode)
	if err != nil {
		f.t.Fatal(err)
	}
	var out [][]string
	for _, m := range got {
		var players []string
		for _, tk := range m {
			if tk.ID != f.ids[tk.PlayerID] || tk.GameMode != mode.Name {
				f.t.Errorf("ticket = %+v, want ID %s in mode %s", tk, f.ids[tk.PlayerID], mode.Name)
			}
			players = append(players, tk.PlayerID)
		}
		out = append(out, players)
	}
	return out
}

func assertPlayers(t *testing.T, got [][]string, want ...[]string) {
	t.Helper()
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("matches = %v, want %v", got, want)
	}
}

func TestFakeQueueMatchesOnlyActiveTicketsAndDeactivatesThem(t *testing.T) {
	f := newFakeQueueFixture(t)
	t0 := f.clock.Now()
	f.create("a", testMode, t0)
	f.create("b", testMode, t0.Add(time.Second))

	// 만든 직후에는 꺼져 있다.
	assertPlayers(t, f.matches(pairMode))

	f.activate("a", "b")
	assertPlayers(t, f.matches(pairMode), []string{"a", "b"})
	// 매치에 든 티켓은 꺼진다.
	if f.q.IsActive(f.ids["a"]) || f.q.IsActive(f.ids["b"]) {
		t.Fatal("matched tickets are still active")
	}
	assertPlayers(t, f.matches(pairMode))

	// 할당에 실패해 되돌리는 경우: 다시 켜면 다시 매치된다.
	f.activate("a", "b")
	assertPlayers(t, f.matches(pairMode), []string{"a", "b"})
}

func TestFakeQueueOrdersByCreationTime(t *testing.T) {
	f := newFakeQueueFixture(t)
	t0 := f.clock.Now()
	// 대기열에 넣는 순서와 생성 시각 순서를 다르게 한다.
	f.create("c", testMode, t0.Add(2*time.Second))
	f.create("a", testMode, t0)
	f.create("d", testMode, t0.Add(3*time.Second))
	f.create("b", testMode, t0.Add(time.Second))
	f.activate("a", "b", "c", "d")

	assertPlayers(t, f.matches(pairMode), []string{"a", "b"}, []string{"c", "d"})
}

func TestFakeQueueDeactivateRemovesTicketFromPool(t *testing.T) {
	f := newFakeQueueFixture(t)
	t0 := f.clock.Now()
	f.create("a", testMode, t0)
	f.create("b", testMode, t0)
	f.create("c", testMode, t0)
	f.activate("a", "b", "c")

	// 취소하는 경우: 끈 b는 풀에서 빠진다.
	if err := f.q.Deactivate(context.Background(), f.idsOf("b")); err != nil {
		t.Fatal(err)
	}
	assertPlayers(t, f.matches(pairMode), []string{"a", "c"})
}

func TestFakeQueueFiltersByGameMode(t *testing.T) {
	f := newFakeQueueFixture(t)
	t0 := f.clock.Now()
	f.create("a", testMode, t0)
	f.create("x", "other", t0)
	f.create("b", testMode, t0)
	f.activate("a", "x", "b")

	assertPlayers(t, f.matches(pairMode), []string{"a", "b"})
	if !f.q.IsActive(f.ids["x"]) {
		t.Fatal("ticket of another mode was deactivated")
	}
}

func TestFakeQueueDropsExpiredTickets(t *testing.T) {
	f := newFakeQueueFixture(t)
	t0 := f.clock.Now()
	f.create("a", testMode, t0)
	f.create("b", testMode, t0)
	f.activate("a", "b")

	// 수명(1분)이 지나면 지워진다. 다시 켜도 살아나지 않는다.
	f.clock.Advance(time.Minute)
	f.activate("a", "b")
	if f.q.IsActive(f.ids["a"]) {
		t.Fatal("expired ticket is active")
	}
	assertPlayers(t, f.matches(pairMode))
}

func TestFakeQueueIgnoresUnknownIDs(t *testing.T) {
	f := newFakeQueueFixture(t)
	f.create("a", testMode, f.clock.Now())
	if err := f.q.Activate(context.Background(), []string{"no-such-ticket", f.ids["a"]}); err != nil {
		t.Fatal(err)
	}
	if !f.q.IsActive(f.ids["a"]) {
		t.Fatal("known ticket was not activated")
	}
}

func TestFakeQueueReturnsInjectedErrors(t *testing.T) {
	f := newFakeQueueFixture(t)
	f.create("a", testMode, f.clock.Now())
	f.create("b", testMode, f.clock.Now())
	ctx := context.Background()
	boom := errors.New("boom")

	f.q.ActivateErr = boom
	if err := f.q.Activate(ctx, f.idsOf("a", "b")); !errors.Is(err, boom) {
		t.Fatalf("Activate err = %v", err)
	}
	if f.q.IsActive(f.ids["a"]) {
		t.Fatal("failed Activate changed the ticket")
	}
	f.q.ActivateErr = nil
	f.activate("a", "b")

	f.q.DeactivateErr = boom
	if err := f.q.Deactivate(ctx, f.idsOf("a")); !errors.Is(err, boom) {
		t.Fatalf("Deactivate err = %v", err)
	}
	f.q.MatchesErr = boom
	if _, err := f.q.Matches(ctx, pairMode); !errors.Is(err, boom) {
		t.Fatalf("Matches err = %v", err)
	}
	if !f.q.IsActive(f.ids["a"]) || !f.q.IsActive(f.ids["b"]) {
		t.Fatal("failed Deactivate or Matches changed the tickets")
	}
	f.q.CreateErr = boom
	if _, err := f.q.Create(ctx, NewTicket("", "c", testMode, f.clock.Now()), f.clock.Now().Add(time.Minute)); !errors.Is(err, boom) {
		t.Fatalf("Create err = %v", err)
	}
}
