package matchmaking

import (
	"context"
	"time"
)

// Queue는 매칭 대기열이다. 구현은 Open Match 2의 om-core(openmatch 패키지)다.
//
// 티켓 ID는 대기열이 정한다. Create가 돌려준 ID를 그대로 티켓 ID(Ticket.ID)로 쓴다.
// 대기열에는 매칭에 필요한 것(플레이어, 게임 모드, 생성 시각)만 들어간다.
// 티켓 상태와 접속 정보의 기준은 Store(Redis)다. 대기열 쪽 티켓은 켜짐/꺼짐만 바뀐다.
//   - 만든 직후에는 꺼져 있다. Activate로 켜야 매칭 대상이 된다.
//   - Matches가 매치에 넣은 티켓은 대기열이 스스로 끈다. 할당하지 못해 되돌릴 때는 다시 켠다.
//   - 켜고 끄는 일은 바로 반영되지 않을 수 있다. 그래서 Matches가 돌려준 티켓도
//     Store의 상태 전이(Queued → Allocating)로 한 번 더 걸러야 한다.
type Queue interface {
	// Create는 티켓을 대기열에 만들고 대기열이 정한 티켓 ID를 돌려준다. t.ID는 쓰지 않는다.
	// 만든 티켓은 꺼져 있다. expiresAt이 지나면 대기열이 티켓을 스스로 지운다.
	Create(ctx context.Context, t *Ticket, expiresAt time.Time) (id string, err error)
	// Activate는 티켓을 켠다. 켜진 티켓만 매칭 대상이 된다.
	Activate(ctx context.Context, ticketIDs []string) error
	// Deactivate는 티켓을 끈다. 취소하거나 만료할 때 쓴다.
	Deactivate(ctx context.Context, ticketIDs []string) error
	// Matches는 게임 모드 하나의 켜진 티켓으로 매치를 만든다. 매치에 든 티켓은 꺼진다.
	// 돌려주는 티켓에는 ID, PlayerID, GameMode, CreatedAt만 들어 있다.
	// 오류가 나도 그 전에 받은 매치는 함께 돌려준다. 이미 꺼졌으므로 버리면 다시 켤 기회가 없다.
	Matches(ctx context.Context, mode *GameMode) ([][]*Ticket, error)
}
