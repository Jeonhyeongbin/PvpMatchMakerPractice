package matchmaking

import (
	"sync"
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

	mu            sync.Mutex
	status        Status
	completedAt   time.Time
	attempts      int
	assignment    *Assignment
	failureReason string
}

func NewTicket(id, playerID, gameMode string, createdAt time.Time) *Ticket {
	return &Ticket{ID: id, PlayerID: playerID, GameMode: gameMode, CreatedAt: createdAt}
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

func (t *Ticket) AllocationAttempts() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.attempts
}

func (t *Ticket) IsActive() bool { return t.Status().Active() }

// TryBeginAllocation은 Queued → Allocating 전이를 시도하고 할당 시도 횟수를 올린다.
func (t *Ticket) TryBeginAllocation() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusQueued {
		return false
	}
	t.status = StatusAllocating
	t.attempts++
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
