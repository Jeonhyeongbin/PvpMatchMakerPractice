package openmatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/googleforgames/open-match2/v2/pkg/pb"
	"google.golang.org/grpc"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
)

// Queue는 om-core를 matchmaking.Queue로 쓴다.
type Queue struct {
	om  pb.OpenMatchServiceClient
	mmf *pb.MatchmakingFunctionSpec
}

var _ matchmaking.Queue = (*Queue)(nil)

// NewQueue는 om-core에 연결된 conn으로 Queue를 만든다.
// mmfHost와 mmfPort는 om-core가 MMF에 접속할 주소다. om-core가 "host:port"를 URL로 읽으므로
// mmfHost에는 스킴이 있어야 한다(예: http://127.0.0.1). 스킴이 없으면 host를 스킴으로 읽어 버린다.
func NewQueue(conn grpc.ClientConnInterface, mmfHost string, mmfPort int) *Queue {
	return &Queue{
		om:  pb.NewOpenMatchServiceClient(conn),
		mmf: &pb.MatchmakingFunctionSpec{Name: "matchmaker", Host: mmfHost, Port: int32(mmfPort), Type: pb.MatchmakingFunctionSpec_GRPC},
	}
}

func (q *Queue) Create(ctx context.Context, t *matchmaking.Ticket, expiresAt time.Time) (string, error) {
	res, err := q.om.CreateTicket(ctx, &pb.CreateTicketRequest{Ticket: toOM(t, expiresAt)})
	if err != nil {
		return "", fmt.Errorf("om-core CreateTicket: %w", err)
	}
	return res.GetTicketId(), nil
}

func (q *Queue) Activate(ctx context.Context, ticketIDs []string) error {
	if len(ticketIDs) == 0 {
		return nil
	}
	if _, err := q.om.ActivateTickets(ctx, &pb.ActivateTicketsRequest{TicketIds: ticketIDs}); err != nil {
		return fmt.Errorf("om-core ActivateTickets: %w", err)
	}
	return nil
}

func (q *Queue) Deactivate(ctx context.Context, ticketIDs []string) error {
	if len(ticketIDs) == 0 {
		return nil
	}
	if _, err := q.om.DeactivateTickets(ctx, &pb.DeactivateTicketsRequest{TicketIds: ticketIDs}); err != nil {
		return fmt.Errorf("om-core DeactivateTickets: %w", err)
	}
	return nil
}

// Matches는 게임 모드 하나를 Pool 하나로 만들어 매칭을 요청한다. Profile 이름도 게임 모드 이름이라,
// MMF가 이 이름으로 모드 설정을 찾는다. om-core는 돌려준 매치의 티켓을 끈다.
func (q *Queue) Matches(ctx context.Context, mode *matchmaking.GameMode) ([][]*matchmaking.Ticket, error) {
	stream, err := q.om.InvokeMatchmakingFunctions(ctx, &pb.MmfRequest{
		Profile: &pb.Profile{
			Name: mode.Name,
			Pools: map[string]*pb.Pool{mode.Name: {
				Name:                mode.Name,
				StringEqualsFilters: []*pb.Pool_StringEqualsFilter{{StringArg: argMode, Value: mode.Name}},
			}},
		},
		Mmfs: []*pb.MatchmakingFunctionSpec{q.mmf},
	})
	if err != nil {
		return nil, fmt.Errorf("om-core InvokeMatchmakingFunctions %s: %w", mode.Name, err)
	}

	var matches [][]*matchmaking.Ticket
	var errs []error
	for {
		res, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// 이미 받은 매치의 티켓은 om-core가 껐다. 버리지 않고 함께 돌려준다.
			errs = append(errs, fmt.Errorf("om-core InvokeMatchmakingFunctions %s: %w", mode.Name, err))
			break
		}
		var players []*matchmaking.Ticket
		for _, r := range res.GetMatch().GetRosters() {
			for _, o := range r.GetTickets() {
				t, err := fromOM(o)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				players = append(players, t)
			}
		}
		if len(players) > 0 {
			matches = append(matches, players)
		}
	}
	return matches, errors.Join(errs...)
}
