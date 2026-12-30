//go:build integration

// 실행 방법은 store_integration_test.go와 같다.
package record

import (
	"crypto/rand"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

func TestSavedMatchShowsUpInPlayerStats(t *testing.T) {
	s := NewServer(newTestStore(t), slog.New(slog.DiscardHandler))
	player := "a-" + rand.Text()

	if _, err := s.SaveMatch(t.Context(), &recordv1.SaveMatchRequest{
		MatchId: rand.Text(), GameMode: "elimination",
		Players: []*recordv1.PlayerResult{{PlayerId: player, Won: true, Eliminations: 5, Deaths: 3}},
	}); err != nil {
		t.Fatal(err)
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

	_, err := NewServer(store, slog.New(slog.NewTextHandler(&logs, nil))).
		GetPlayerStats(t.Context(), &recordv1.GetPlayerStatsRequest{PlayerId: "a"})
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "internal error" {
		t.Errorf("err = %v, want Internal: internal error", err)
	}
	if !strings.Contains(logs.String(), "closed pool") {
		t.Errorf("log should say why it failed, got %q", logs.String())
	}
}
