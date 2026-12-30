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

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// post는 게임 서버처럼 HTTP/JSON으로 결과를 보내고 상태 코드를 돌려준다.
func post(s *Server, matchID, player string) int {
	body := fmt.Sprintf(`{"matchId":%q,"gameMode":"elimination","players":[{"playerId":%q,"won":true,"eliminations":5,"deaths":3}]}`, matchID, player)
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
	want := &recordv1.GetPlayerStatsResponse{Matches: 1, Wins: 1, Eliminations: 5, Deaths: 3}
	if !proto.Equal(got, want) {
		t.Errorf("stats = %v, want %v", got, want)
	}
}

// DB가 끊기면 INTERNAL로 답하고, 자세한 이유는 응답이 아니라 로그에만 남긴다.
func TestStoreErrorsAreHiddenFromCallers(t *testing.T) {
	var logs strings.Builder
	store := newTestStore(t)
	store.db.Close()

	s := NewServer(store, slog.New(slog.NewTextHandler(&logs, nil)))
	if code := post(s, "m", "a"); code != http.StatusInternalServerError {
		t.Errorf("save status = %d, want 500", code)
	}
	_, err := s.GetPlayerStats(t.Context(), &recordv1.GetPlayerStatsRequest{PlayerId: "a"})
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "internal error" {
		t.Errorf("err = %v, want Internal: internal error", err)
	}
	if !strings.Contains(logs.String(), "closed pool") {
		t.Errorf("log should say why it failed, got %q", logs.String())
	}
}
