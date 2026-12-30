//go:build integration

// 실행 방법은 store_integration_test.go와 같다.
package record

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// post는 게임 서버처럼 HTTP/JSON으로 결과를 보내고 상태 코드를 돌려준다.
func post(s *Server, matchID, player string) int {
	body := fmt.Sprintf(`{"matchId":%q,"gameMode":"elimination","players":[{"playerId":%q,"won":true,"eliminations":5,"deaths":3,"damageDealt":620,"damageTaken":410}]}`, matchID, player)
	rec := httptest.NewRecorder()
	s.HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/matches", strings.NewReader(body)))
	return rec.Code
}

func TestSavedMatchShowsUpInPlayerStats(t *testing.T) {
	s := NewServer(newTestStore(t), slog.New(slog.DiscardHandler))
	player := "a-" + rand.Text()

	if code := post(s, rand.Text(), player); code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}

	got, err := s.GetPlayerStats(t.Context(), &recordv1.GetPlayerStatsRequest{PlayerId: player})
	if err != nil {
		t.Fatal(err)
	}
	want := &recordv1.GetPlayerStatsResponse{Matches: 1, Wins: 1, Eliminations: 5, Deaths: 3, DamageDealt: 620, DamageTaken: 410}
	if !proto.Equal(got, want) {
		t.Errorf("stats = %v, want %v", got, want)
	}
}
