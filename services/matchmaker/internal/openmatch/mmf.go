package openmatch

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"time"

	"github.com/googleforgames/open-match2/v2/pkg/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
)

// MMF는 om-core가 부르는 매칭 함수 서버다(MatchMakingFunctionService).
// Queue.Matches가 게임 모드 이름을 Profile 이름으로 보내므로, 그 이름으로 모드 설정을 찾는다.
type MMF struct {
	pb.UnimplementedMatchMakingFunctionServiceServer

	modes   *matchmaking.GameModes
	match   matchmaking.MatchFunc
	clock   matchmaking.Clock
	metrics *metrics.Metrics
	log     *slog.Logger
}

func NewMMF(modes *matchmaking.GameModes, match matchmaking.MatchFunc, clock matchmaking.Clock,
	m *metrics.Metrics, log *slog.Logger) *MMF {
	return &MMF{modes: modes, match: match, clock: clock, metrics: m, log: log}
}

// NewMMFServer는 MMF를 등록한 gRPC 서버를 만든다. om-core가 이 서버의 Run을 부른다.
func NewMMFServer(mmf *MMF) *grpc.Server {
	s := grpc.NewServer(grpc.StreamInterceptor(recoverStream(mmf.log)))
	pb.RegisterMatchMakingFunctionServiceServer(s, mmf)
	return s
}

// recoverStream은 스트림 핸들러(Run)의 패닉을 Internal 오류로 바꾼다.
// 매칭 규칙에서 패닉이 나도 매치메이커 프로세스는 살아 있고, 그 호출만 실패한다.
func recoverStream(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("mmf handler panicked", "method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return handler(srv, ss)
	}
}

// Run은 om-core가 보낸 Profile을 받아 매치를 돌려준다.
//
// 풀의 티켓 수를 대기 인원 지표로 기록한다. 풀은 om-core에서 켜진 그 모드의 티켓, 곧 대기 중인 티켓이다.
// 매칭 루프가 틱마다 모드별로 om-core에 매치를 요청하므로, 풀이 비어 있어도 틱마다 불린다.
//
// 풀이 크면 Profile이 여러 조각(chunk)으로 나뉘어 온다. 조각마다 Profile 전체가 들어 있고 풀의 티켓만 나뉜다.
// om-core는 조각을 다 보낸 뒤에도 보내는 쪽을 닫지 않으므로, EOF를 기다리지 않고 NumChunks개를 받으면 멈춘다.
func (m *MMF) Run(stream pb.MatchMakingFunctionService_RunServer) error {
	var profile *pb.Profile
	var pool []*pb.Ticket
	for received := int32(0); ; {
		req, err := stream.Recv()
		if err != nil {
			return fmt.Errorf("receive profile chunk: %w", err)
		}
		profile = req.GetProfile()
		for _, p := range profile.GetPools() {
			pool = append(pool, p.GetParticipants().GetTickets()...)
		}
		received++
		if received >= req.GetNumChunks() {
			break
		}
	}

	mode, ok := m.modes.Get(profile.GetName())
	if !ok {
		return fmt.Errorf("profile %q is not a configured game mode", profile.GetName())
	}
	m.metrics.SetQueueSize(mode.Name, len(pool))
	matches, err := matchPool(mode, pool, m.clock.Now(), m.match)
	if err != nil {
		// 우리 티켓이 아닌 것은 빼고 나머지로 매칭했다. 기록만 하고 계속한다.
		m.log.Warn("skipped om-core tickets", "game_mode", mode.Name, "err", err)
	}
	for _, match := range matches {
		if err := stream.Send(&pb.StreamedMmfResponse{Match: match}); err != nil {
			return fmt.Errorf("send match: %w", err)
		}
	}
	return nil
}

// matchPool은 풀의 om-core 티켓을 우리 티켓으로 바꿔 매칭 규칙에 넘기고, 고른 매치를 om-core 매치로 돌려준다.
//
// 풀 안의 순서는 정해져 있지 않아서 생성 시각으로 정렬한다. 생성 시각이 같으면 티켓 ID로 정한다.
// 할당에 실패해 다시 켜진 티켓도 생성 시각은 그대로라, 대기열의 원래 자리로 돌아간다.
// 우리 티켓으로 바꿀 수 없는 티켓은 빼고, 그 이유를 오류로 함께 돌려준다.
func matchPool(mode *matchmaking.GameMode, pool []*pb.Ticket, now time.Time, match matchmaking.MatchFunc) ([]*pb.Match, error) {
	waiting := make([]*matchmaking.Ticket, 0, len(pool))
	byID := make(map[string]*pb.Ticket, len(pool))
	var errs []error
	for _, o := range pool {
		t, err := fromOM(o)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		waiting = append(waiting, t)
		byID[t.ID] = o
	}
	slices.SortFunc(waiting, func(a, b *matchmaking.Ticket) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})

	chosen := match(mode, waiting, now)
	out := make([]*pb.Match, 0, len(chosen))
	for i, players := range chosen {
		roster := make([]*pb.Ticket, len(players))
		for j, p := range players {
			roster[j] = byID[p.ID]
		}
		out = append(out, &pb.Match{
			// om-core가 로그와 지표에만 쓰는 ID다. 할당에 쓰는 매치 ID는 엔진이 따로 만든다.
			Id:      fmt.Sprintf("%s-%d-%d", mode.Name, now.UnixMilli(), i),
			Rosters: map[string]*pb.Roster{rosterPlayers: {Name: rosterPlayers, Tickets: roster}},
		})
	}
	return out, errors.Join(errs...)
}

// rosterPlayers는 매치의 Roster 이름이다. 팀 구분이 없어서 하나만 쓴다.
const rosterPlayers = "players"
