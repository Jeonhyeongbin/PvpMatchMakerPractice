package matchmaking

import "time"

// Status는 티켓의 상태다. Queued와 Allocating만 활성 상태이고 나머지는 끝난 상태다.
type Status int

const (
	StatusQueued Status = iota
	StatusAllocating
	StatusMatched
	StatusFailed
	StatusCancelled
	StatusExpired
)

var statusNames = [...]string{"Queued", "Allocating", "Matched", "Failed", "Cancelled", "Expired"}

func (s Status) String() string {
	if s < 0 || int(s) >= len(statusNames) {
		return "Unknown"
	}
	return statusNames[s]
}

// Active는 큐에 있거나 할당 중인지 알려준다. 활성 티켓이 있는 플레이어는 새 티켓을 만들 수 없다.
func (s Status) Active() bool { return s == StatusQueued || s == StatusAllocating }

// Assignment는 클라이언트가 게임 서버에 접속하는 데 필요한 정보다.
type Assignment struct {
	MatchID string
	Host    string
	Port    int
	// Quilkin 모드에서 클라이언트가 모든 UDP 패킷 끝에 붙여야 하는 토큰(base64). Direct 모드에서는 비어 있다.
	RoutingToken   string
	GameServerName string
}

// Snapshot은 한 시점의 티켓 상태를 복사한 값이다.
type Snapshot struct {
	ID            string
	PlayerID      string
	GameMode      string
	Status        Status
	CreatedAt     time.Time
	Assignment    *Assignment
	FailureReason string
}

// Ticket은 매칭 티켓이다. Store에서 읽은 시점의 사본이라, 바꿔도 Redis에는 반영되지 않는다.
// 상태는 Store의 메서드(Transition, Assign, ExpireIfIdle, Touch)로만 바꾼다.
// 소문자 필드는 Store가 Redis에서 읽어 채우고, 바깥 코드는 아래 메서드로 읽기만 한다.
type Ticket struct {
	ID        string
	PlayerID  string
	GameMode  string
	CreatedAt time.Time
	// QueueID는 대기열(om-core) 쪽 티켓 ID다. 켜고 끌 때 쓴다.
	QueueID string

	status      Status
	completedAt time.Time
	// lastSeen은 클라이언트가 이 티켓을 마지막으로 조회한 시각이다. 하트비트 역할을 한다.
	lastSeen      time.Time
	assignment    *Assignment
	failureReason string
}

// NewTicket은 저장하기 전의 새 티켓을 만든다. 상태는 Queued로 시작한다.
func NewTicket(id, playerID, gameMode string, createdAt time.Time) *Ticket {
	return &Ticket{ID: id, PlayerID: playerID, GameMode: gameMode, CreatedAt: createdAt, lastSeen: createdAt}
}

func (t *Ticket) Status() Status { return t.status }

// LastSeen은 마지막 하트비트 시각을 돌려준다. 하트비트가 없었으면 생성 시각이다.
func (t *Ticket) LastSeen() time.Time { return t.lastSeen }

// CompletedAt은 끝난 상태가 된 시각을 돌려준다. 아직 활성 상태면 false.
func (t *Ticket) CompletedAt() (time.Time, bool) { return t.completedAt, !t.completedAt.IsZero() }

func (t *Ticket) Snapshot() Snapshot {
	s := Snapshot{
		ID:            t.ID,
		PlayerID:      t.PlayerID,
		GameMode:      t.GameMode,
		Status:        t.status,
		CreatedAt:     t.CreatedAt,
		FailureReason: t.failureReason,
	}
	if t.assignment != nil {
		a := *t.assignment
		s.Assignment = &a
	}
	return s
}
