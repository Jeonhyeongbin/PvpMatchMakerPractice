//go:build integration

// 실제 PostgreSQL에 저장하고 읽는 통합 테스트다. Store는 하는 일이 거의 SQL이라 가짜 DB로는 확인할 것이 없다.
//
//	docker run -d --rm --name record-pg -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1:55432:5432 postgres:18-alpine
//	go test -tags integration ./services/record/...
//
// 다른 주소의 DB를 쓰려면 RECORD_TEST_DB에 접속 문자열을 넣는다. 매번 새 ID를 쓰므로 DB를 비우지 않아도 된다.
package record

import (
	"cmp"
	"context"
	"crypto/rand"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, cmp.Or(os.Getenv("RECORD_TEST_DB"), "postgres://postgres@127.0.0.1:55432/postgres"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	s, err := NewStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func save(t *testing.T, s *Store, m Match) {
	t.Helper()
	if err := s.Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}

func wantStats(t *testing.T, s *Store, playerID string, want Stats) {
	t.Helper()
	got, err := s.Stats(t.Context(), playerID)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("stats = %+v, want %+v", got, want)
	}
}

func TestStatsAddUpEveryMatch(t *testing.T) {
	s := newTestStore(t)
	a, b := "a-"+rand.Text(), "b-"+rand.Text()

	save(t, s, Match{ID: rand.Text(), GameMode: "elimination", Players: []PlayerResult{
		{PlayerID: a, Won: true, Eliminations: 5, Deaths: 3, DamageDealt: 620, DamageTaken: 410},
		{PlayerID: b, Won: false, Eliminations: 3, Deaths: 5, DamageDealt: 410, DamageTaken: 620},
	}})
	save(t, s, Match{ID: rand.Text(), GameMode: "elimination", Players: []PlayerResult{
		{PlayerID: a, Won: false, Eliminations: 1, Deaths: 4, DamageDealt: 150, DamageTaken: 400},
	}})

	wantStats(t, s, a, Stats{Matches: 2, Wins: 1, Eliminations: 6, Deaths: 7, DamageDealt: 770, DamageTaken: 810})
	wantStats(t, s, b, Stats{Matches: 1, Wins: 0, Eliminations: 3, Deaths: 5, DamageDealt: 410, DamageTaken: 620})
}

// 게임 서버가 같은 결과를 동시에 여러 번 보내도 한 번만 센다.
func TestSaveCountsTheSameMatchOnce(t *testing.T) {
	s := newTestStore(t)
	player := "a-" + rand.Text()
	m := Match{ID: rand.Text(), GameMode: "elimination", Players: []PlayerResult{
		{PlayerID: player, Won: true, Eliminations: 5, Deaths: 3},
	}}

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := s.Save(t.Context(), m); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	wantStats(t, s, player, Stats{Matches: 1, Wins: 1, Eliminations: 5, Deaths: 3})
}

// 저장하다 실패하면 아무것도 남지 않아서, 같은 매치를 다시 보내면 저장된다.
func TestSaveKeepsNothingWhenItFails(t *testing.T) {
	s := newTestStore(t)
	player := "a-" + rand.Text()
	result := PlayerResult{PlayerID: player, Won: true, Eliminations: 5, Deaths: 3}
	m := Match{ID: rand.Text(), GameMode: "elimination", Players: []PlayerResult{result, result}}

	if err := s.Save(t.Context(), m); err == nil {
		t.Fatal("saving the same player twice in one match should fail")
	}
	wantStats(t, s, player, Stats{})

	m.Players = m.Players[:1]
	save(t, s, m)
	wantStats(t, s, player, Stats{Matches: 1, Wins: 1, Eliminations: 5, Deaths: 3})
}
