package matchmaking

import (
	"container/list"
	"sync"
	"time"
)

// Pool은 매칭을 기다리는 티켓 대기열이다. Service가 티켓을 넣고 빼며, Engine이 매치를 꺼낸다.
// 매치메이커는 이 인터페이스로만 대기열을 쓴다. 지금 구현은 MemoryPool 하나다.
type Pool interface {
	// Add는 티켓을 그 게임 모드 대기열의 맨 뒤에 넣는다.
	Add(t *Ticket)
	// Remove는 티켓을 대기열에서 뺀다 (취소).
	Remove(t *Ticket)
	// TakeMatch는 모드의 대기 티켓으로 매치 하나를 만들 수 있으면 그 티켓들을 꺼내 돌려준다.
	//   - 대기 인원이 MaxPlayers 이상이면 바로 MaxPlayers명으로 매치
	//   - MinPlayers 이상이고 가장 오래 기다린 티켓이 MaxWait을 넘겼으면 현재 인원으로 매치
	TakeMatch(mode *GameMode, now time.Time) []*Ticket
	// Return은 할당에 실패한 티켓들을 원래 순서 그대로 대기열 맨 앞에 되돌린다.
	Return(tickets []*Ticket)
	// RemoveCreatedBefore는 cutoff 이전에 만든 티켓을 모든 대기열에서 빼서 돌려준다 (만료).
	RemoveCreatedBefore(cutoff time.Time) []*Ticket
	// Len은 게임 모드의 대기 인원이다.
	Len(gameMode string) int
}

// MemoryPool은 프로세스 메모리에 두는 Pool이다. 게임 모드마다 FIFO 큐를 하나씩 둔다.
type MemoryPool struct {
	mu     sync.Mutex
	queues map[string]*list.List // 게임 모드 이름 → *Ticket 목록 (먼저 온 순서)
}

var _ Pool = (*MemoryPool)(nil)

func NewMemoryPool() *MemoryPool {
	return &MemoryPool{queues: make(map[string]*list.List)}
}

// queue는 게임 모드의 큐를 돌려준다. 없으면 만든다. mu를 잡고 호출한다.
func (p *MemoryPool) queue(gameMode string) *list.List {
	q, ok := p.queues[gameMode]
	if !ok {
		q = list.New()
		p.queues[gameMode] = q
	}
	return q
}

func (p *MemoryPool) Add(t *Ticket) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue(t.GameMode).PushBack(t)
}

func (p *MemoryPool) Remove(t *Ticket) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.queue(t.GameMode)
	for e := q.Front(); e != nil; e = e.Next() {
		if e.Value.(*Ticket).ID == t.ID {
			q.Remove(e)
			return
		}
	}
}

func (p *MemoryPool) TakeMatch(mode *GameMode, now time.Time) []*Ticket {
	p.mu.Lock()
	defer p.mu.Unlock()

	q := p.queue(mode.Name)
	count := q.Len()
	if count == 0 {
		return nil
	}

	var take int
	switch {
	case count >= mode.MaxPlayers:
		take = mode.MaxPlayers
	case count >= mode.MinPlayers && now.Sub(q.Front().Value.(*Ticket).CreatedAt) >= mode.MaxWait:
		take = count
	default:
		return nil
	}

	match := make([]*Ticket, 0, take)
	for range take {
		front := q.Front()
		match = append(match, front.Value.(*Ticket))
		q.Remove(front)
	}
	return match
}

func (p *MemoryPool) Return(tickets []*Ticket) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(tickets) - 1; i >= 0; i-- {
		p.queue(tickets[i].GameMode).PushFront(tickets[i])
	}
}

func (p *MemoryPool) RemoveCreatedBefore(cutoff time.Time) []*Ticket {
	p.mu.Lock()
	defer p.mu.Unlock()
	var removed []*Ticket
	for _, q := range p.queues {
		for e := q.Front(); e != nil; {
			next := e.Next()
			if t := e.Value.(*Ticket); t.CreatedAt.Before(cutoff) {
				removed = append(removed, t)
				q.Remove(e)
			}
			e = next
		}
	}
	return removed
}

func (p *MemoryPool) Len(gameMode string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.queue(gameMode).Len()
}
