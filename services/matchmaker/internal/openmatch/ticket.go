// Package openmatch는 Open Match 2(om-core)를 매치메이커의 대기열(matchmaking.Queue)로 쓴다.
//
//   - Queue: om-core 클라이언트. 티켓을 만들고 켜고 끄며, 매칭을 요청한다(InvokeMatchmakingFunctions).
//   - MMF: om-core가 부르는 gRPC 서버. 풀에 담겨 온 티켓을 매칭 규칙(matchmaking.MatchFunc)에 넘긴다.
//
// 호출 방향: Queue.Matches → om-core → MMF.Run → om-core → Queue.Matches
package openmatch

import (
	"fmt"
	"time"

	"github.com/googleforgames/open-match2/v2/pkg/pb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
)

// om-core 티켓의 string_args 키. om-core는 mode로 풀을 나누고(Pool 필터),
// 나머지는 매치 결과를 우리 티켓으로 되돌릴 때 쓴다.
const (
	argTicket = "ticket"
	argPlayer = "player"
	argMode   = "mode"
)

// toOM은 우리 티켓을 om-core 티켓으로 바꾼다. ID는 om-core가 정하므로 비워 둔다.
// 생성 시각은 우리 티켓의 것을 그대로 넣는다. MMF가 이 시각으로 먼저 온 순서를 정한다.
func toOM(t *matchmaking.Ticket, expiresAt time.Time) *pb.Ticket {
	return &pb.Ticket{
		ExpirationTime: timestamppb.New(expiresAt),
		Attributes: &pb.Ticket_FilterableData{
			StringArgs:   map[string]string{argTicket: t.ID, argPlayer: t.PlayerID, argMode: t.GameMode},
			CreationTime: timestamppb.New(t.CreatedAt),
		},
	}
}

// fromOM은 om-core 티켓을 우리 티켓으로 되돌린다. 우리 티켓 ID가 없으면 이 매치메이커가 만든 티켓이 아니다.
func fromOM(o *pb.Ticket) (*matchmaking.Ticket, error) {
	args := o.GetAttributes().GetStringArgs()
	id := args[argTicket]
	if id == "" {
		return nil, fmt.Errorf("om-core ticket %s has no %q string arg", o.GetId(), argTicket)
	}
	t := matchmaking.NewTicket(id, args[argPlayer], args[argMode], o.GetAttributes().GetCreationTime().AsTime())
	t.QueueID = o.GetId()
	return t, nil
}
