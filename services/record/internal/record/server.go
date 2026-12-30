package record

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// 매치메이커가 받는 플레이어 ID와 같은 규칙이다.
var playerIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Server는 record.v1 gRPC API를 Store에 연결한다. 입력을 검증하고, 저장소 오류를 gRPC 상태로 바꾼다.
type Server struct {
	recordv1.UnimplementedRecordServiceServer
	store *Store
	log   *slog.Logger
}

func NewServer(store *Store, log *slog.Logger) *Server { return &Server{store: store, log: log} }

func (s *Server) SaveMatch(ctx context.Context, req *recordv1.SaveMatchRequest) (*recordv1.SaveMatchResponse, error) {
	if err := validate(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	m := Match{ID: req.GetMatchId(), GameMode: req.GetGameMode()}
	for _, p := range req.GetPlayers() {
		m.Players = append(m.Players, PlayerResult{
			PlayerID:     p.GetPlayerId(),
			Won:          p.GetWon(),
			Eliminations: int(p.GetEliminations()),
			Deaths:       int(p.GetDeaths()),
			DamageDealt:  int(p.GetDamageDealt()),
			DamageTaken:  int(p.GetDamageTaken()),
		})
	}
	if err := s.store.Save(ctx, m); err != nil {
		return nil, s.internal(ctx, err)
	}
	s.log.Info("match saved", "match_id", m.ID, "players", len(m.Players))
	return &recordv1.SaveMatchResponse{}, nil
}

func (s *Server) GetPlayerStats(ctx context.Context, req *recordv1.GetPlayerStatsRequest) (*recordv1.GetPlayerStatsResponse, error) {
	if !playerIDPattern.MatchString(req.GetPlayerId()) {
		return nil, status.Errorf(codes.InvalidArgument, "invalid player_id %q", req.GetPlayerId())
	}
	st, err := s.store.Stats(ctx, req.GetPlayerId())
	if err != nil {
		return nil, s.internal(ctx, err)
	}
	return &recordv1.GetPlayerStatsResponse{
		Matches:      int32(st.Matches),
		Wins:         int32(st.Wins),
		Eliminations: int32(st.Eliminations),
		Deaths:       int32(st.Deaths),
		DamageDealt:  int32(st.DamageDealt),
		DamageTaken:  int32(st.DamageTaken),
	}, nil
}

// validate는 저장할 수 없는 결과를 찾는다. 여기서 거르지 않으면 DB 오류(INTERNAL)가 되어,
// 보낸 쪽이 고쳐야 할 요청인지 다시 보내면 되는 요청인지 구분하지 못한다.
func validate(req *recordv1.SaveMatchRequest) error {
	switch {
	case req.GetMatchId() == "":
		return fmt.Errorf("match_id is required")
	case req.GetGameMode() == "":
		return fmt.Errorf("game_mode is required")
	case len(req.GetPlayers()) == 0:
		return fmt.Errorf("players is required")
	}
	seen := map[string]bool{}
	for _, p := range req.GetPlayers() {
		id := p.GetPlayerId()
		switch {
		case !playerIDPattern.MatchString(id):
			return fmt.Errorf("invalid player_id %q", id)
		case seen[id]:
			return fmt.Errorf("player %s appears twice", id)
		case min(p.GetEliminations(), p.GetDeaths(), p.GetDamageDealt(), p.GetDamageTaken()) < 0:
			return fmt.Errorf("player %s has a negative score", id)
		}
		seen[id] = true
	}
	return nil
}

// internal은 저장소 오류를 로그에 남기고, 부른 쪽에는 자세한 내용을 감춘 INTERNAL을 돌려준다.
// request_id는 게이트웨이가 붙인 값이라 게이트웨이 로그와 이어 볼 수 있다.
func (s *Server) internal(ctx context.Context, err error) error {
	id := strings.Join(metadata.ValueFromIncomingContext(ctx, "x-request-id"), ",")
	s.log.Error("record store failed", "err", err, "request_id", id)
	return status.Error(codes.Internal, "internal error")
}
