package matchmaking

import (
	"sync"
	"sync/atomic"
	"time"
)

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

// Ticket은 매칭 티켓이다. 상태 전이는 모두 Try* 메서드로만 일어나며 원자적이다.
// 예를 들어 플레이어 취소와 매칭 엔진의 할당 시작이 동시에 일어나도 하나만 성공한다.
type Ticket struct {
	ID        string
	PlayerID  string
	GameMode  string
	CreatedAt time.Time
	// seq는 이 프로세스에서 만든 순서 번호다. 생성 시각이 똑같은 티켓끼리 순서를 정할 때 쓴다.
	// 만들 때 한 번 정하고 바꾸지 않으므로 잠금 없이 읽어도 된다.
	seq uint64

	mu          sync.Mutex
	status      Status
	completedAt time.Time
	// lastSeen은 클라이언트가 이 티켓을 마지막으로 조회한 시각이다. 하트비트 역할을 한다.
	lastSeen      time.Time
	assignment    *Assignment
	failureReason string
}

// ticketSeq는 티켓 순서 번호를 나눠 주는 카운터다. 여러 고루틴이 동시에 티켓을 만들어도
// atomic이라 번호가 겹치지 않는다.
var ticketSeq atomic.Uint64

func NewTicket(id, playerID, gameMode string, createdAt time.Time) *Ticket {
	return &Ticket{
		ID: id, PlayerID: playerID, GameMode: gameMode, CreatedAt: createdAt,
		seq: ticketSeq.Add(1), lastSeen: createdAt,
	}
}

// queuedBefore는 대기열에서 t가 other보다 앞에 서야 하는지 알려준다.
// 먼저 만든 티켓이 앞이고, 생성 시각이 똑같으면 먼저 번호를 받은 티켓이 앞이다.
func (t *Ticket) queuedBefore(other *Ticket) bool {
	if !t.CreatedAt.Equal(other.CreatedAt) {
		return t.CreatedAt.Before(other.CreatedAt)
	}
	return t.seq < other.seq
}

// Touch는 클라이언트가 살아 있다는 신호(하트비트)를 기록한다.
// 끝난 티켓은 더 기다릴 일이 없으므로 갱신하지 않는다.
func (t *Ticket) Touch(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status.Active() && now.After(t.lastSeen) {
		t.lastSeen = now
	}
}

// LastSeen은 마지막 하트비트 시각을 돌려준다. 하트비트가 없었으면 생성 시각이다.
func (t *Ticket) LastSeen() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastSeen
}

func (t *Ticket) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// CompletedAt은 끝난 상태가 된 시각을 돌려준다. 아직 활성 상태면 false.
func (t *Ticket) CompletedAt() (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.completedAt, !t.completedAt.IsZero()
}

func (t *Ticket) IsActive() bool { return t.Status().Active() }

// TryBeginAllocation은 Queued → Allocating 전이를 시도한다.
func (t *Ticket) TryBeginAllocation() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusQueued {
		return false
	}
	t.status = StatusAllocating
	return true
}

// TryReturnToQueue는 할당이 실패했을 때 Allocating → Queued로 되돌린다.
func (t *Ticket) TryReturnToQueue() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusAllocating {
		return false
	}
	t.status = StatusQueued
	return true
}

func (t *Ticket) TryAssign(a Assignment, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusAllocating {
		return false
	}
	t.assignment = &a
	t.complete(StatusMatched, now)
	return true
}

func (t *Ticket) TryFail(reason string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusAllocating {
		return false
	}
	t.failureReason = reason
	t.complete(StatusFailed, now)
	return true
}

// TryCancel은 큐에서 기다리는 티켓만 취소한다. 이미 할당 중이면 실패한다.
func (t *Ticket) TryCancel(now time.Time) bool { return t.tryCompleteFromQueued(StatusCancelled, now) }

func (t *Ticket) TryExpire(now time.Time) bool { return t.tryCompleteFromQueued(StatusExpired, now) }

// TryExpireIfIdle은 idleSince 전부터 하트비트가 없는 대기 티켓을 Expired로 바꾼다.
// 확인과 전이를 한 잠금 안에서 하므로, 그 사이에 들어온 조회(Touch)를 놓치지 않는다.
func (t *Ticket) TryExpireIfIdle(idleSince, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusQueued || !t.lastSeen.Before(idleSince) {
		return false
	}
	t.complete(StatusExpired, now)
	return true
}

func (t *Ticket) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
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

// tryTransition은 상태가 from일 때만 to로 바꾼다. 성공 여부와 지금 상태를 돌려준다.
// 실패하면 바꾸지 않은 지금 상태를 돌려주므로, 부른 쪽이 "이미 그 상태였는지"를 알 수 있다.
// Store.Transition이 쓴다. Redis 구현에서는 같은 일을 Lua 스크립트가 한다.
func (t *Ticket) tryTransition(from, to Status, now time.Time) (bool, Status) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != from {
		return false, t.status
	}
	t.status = to
	if !to.Active() { // Cancelled, Expired처럼 끝난 상태로 가면 끝난 시각을 기록한다.
		t.completedAt = now
	}
	return true, to
}

func (t *Ticket) tryCompleteFromQueued(to Status, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusQueued {
		return false
	}
	t.complete(to, now)
	return true
}

func (t *Ticket) complete(to Status, now time.Time) {
	t.status = to
	t.completedAt = now
}
