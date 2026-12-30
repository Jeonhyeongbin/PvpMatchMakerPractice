package record

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// 잘못된 요청은 저장소까지 가지 않는다. 저장소 없이(nil) 부르므로, 거르지 못하면 패닉으로 드러난다.
func TestSaveMatchRejectsInvalidRequests(t *testing.T) {
	a := &recordv1.PlayerResult{PlayerId: "a"}
	cases := map[string]*recordv1.SaveMatchRequest{
		"no match id":     {GameMode: "elimination", Players: []*recordv1.PlayerResult{a}},
		"no game mode":    {MatchId: "m", Players: []*recordv1.PlayerResult{a}},
		"no players":      {MatchId: "m", GameMode: "elimination"},
		"bad player id":   {MatchId: "m", GameMode: "elimination", Players: []*recordv1.PlayerResult{{PlayerId: "a,b"}}},
		"duplicate":       {MatchId: "m", GameMode: "elimination", Players: []*recordv1.PlayerResult{a, a}},
		"negative kills":  {MatchId: "m", GameMode: "elimination", Players: []*recordv1.PlayerResult{{PlayerId: "a", Eliminations: -1}}},
		"negative deaths": {MatchId: "m", GameMode: "elimination", Players: []*recordv1.PlayerResult{{PlayerId: "a", Deaths: -1}}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NewServer(nil, nil).SaveMatch(t.Context(), req)
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("code = %v (%v), want InvalidArgument", got, err)
			}
		})
	}
}

func TestHTTPHandlerRejectsBadRequests(t *testing.T) {
	h := NewServer(nil, nil).HTTPHandler()
	for name, body := range map[string]string{
		"not json":      `{`,
		"unknown field": `{"matchID":"m"}`,
		"no players":    `{"matchId":"m","gameMode":"elimination"}`,
		"too big":       `{"matchId":"` + strings.Repeat("m", maxBodyBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/matches", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d (%s), want 400", rec.Code, rec.Body)
			}
		})
	}
}

func TestGetPlayerStatsRejectsInvalidPlayerID(t *testing.T) {
	_, err := NewServer(nil, nil).GetPlayerStats(t.Context(), &recordv1.GetPlayerStatsRequest{PlayerId: "a,b"})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("code = %v (%v), want InvalidArgument", got, err)
	}
}
