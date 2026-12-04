package matchmaking

import (
	"container/list"
	"sort"
	"strings"
	"sync"
	"time"
)

// GameModeOptions는 게임 모드 하나의 매칭 규칙이다.
type GameModeOptions struct {
	MinPlayers int
	MaxPlayers int
	// 가장 오래 기다린 티켓이 이 시간을 넘기면 MinPlayers 이상일 때 바로 매치를 만든다.
	MaxWait time.Duration
	// GameServerAllocation selector의 matchLabels. 모드별로 다른 Fleet을 고를 때 쓴다.
	FleetSelector map[string]string
}

// Queue는 게임 모드 하나의 대기열이다. 먼저 들어온 티켓이 먼저 매칭된다(FIFO).
type Queue struct {
	GameMode string
	Options  GameModeOptions

	mu      sync.Mutex
	tickets *list.List // *Ticket
}

func NewQueue(gameMode string, opts GameModeOptions) *Queue {
	return &Queue{GameMode: gameMode, Options: opts, tickets: list.New()}
}

func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.tickets.Len()
}

func (q *Queue) Enqueue(t *Ticket) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.tickets.PushBack(t)
}

func (q *Queue) Remove(ticketID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for e := q.tickets.Front(); e != nil; e = e.Next() {
		if e.Value.(*Ticket).ID == ticketID {
			q.tickets.Remove(e)
			return true
		}
	}
	return false
}

// TakeMatch는 매치를 만들 수 있으면 해당 티켓들을 큐에서 꺼내 돌려준다.
//   - 대기 인원이 MaxPlayers 이상이면 바로 MaxPlayers명으로 매치
//   - MinPlayers 이상이고 가장 오래 기다린 티켓이 MaxWait을 넘겼으면 현재 인원으로 매치
func (q *Queue) TakeMatch(now time.Time) []*Ticket {
	q.mu.Lock()
	defer q.mu.Unlock()

	count := q.tickets.Len()
	if count == 0 {
		return nil
	}

	var take int
	switch {
	case count >= q.Options.MaxPlayers:
		take = q.Options.MaxPlayers
	case count >= q.Options.MinPlayers && now.Sub(q.tickets.Front().Value.(*Ticket).CreatedAt) >= q.Options.MaxWait:
		take = count
	default:
		return nil
	}

	match := make([]*Ticket, 0, take)
	for range take {
		front := q.tickets.Front()
		match = append(match, front.Value.(*Ticket))
		q.tickets.Remove(front)
	}
	return match
}

// ReturnToFront는 할당에 실패한 티켓들을 원래 순서 그대로 큐 맨 앞에 되돌린다.
func (q *Queue) ReturnToFront(tickets []*Ticket) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := len(tickets) - 1; i >= 0; i-- {
		q.tickets.PushFront(tickets[i])
	}
}

// RemoveCreatedBefore는 cutoff 이전에 만든 티켓을 큐에서 빼서 돌려준다.
func (q *Queue) RemoveCreatedBefore(cutoff time.Time) []*Ticket {
	q.mu.Lock()
	defer q.mu.Unlock()
	var removed []*Ticket
	for e := q.tickets.Front(); e != nil; {
		next := e.Next()
		if t := e.Value.(*Ticket); t.CreatedAt.Before(cutoff) {
			removed = append(removed, t)
			q.tickets.Remove(e)
		}
		e = next
	}
	return removed
}

// Queues는 설정된 모든 게임 모드의 큐 목록이다. 모드 이름은 대소문자를 구분하지 않는다.
type Queues struct {
	byName map[string]*Queue
	all    []*Queue // 이름순. 순회 순서를 고정한다.
}

func NewQueues(modes map[string]GameModeOptions) *Queues {
	qs := &Queues{byName: make(map[string]*Queue, len(modes))}
	for name, opts := range modes {
		q := NewQueue(name, opts)
		qs.byName[strings.ToLower(name)] = q
		qs.all = append(qs.all, q)
	}
	sort.Slice(qs.all, func(i, j int) bool { return qs.all[i].GameMode < qs.all[j].GameMode })
	return qs
}

func (qs *Queues) All() []*Queue { return qs.all }

func (qs *Queues) Get(gameMode string) (*Queue, bool) {
	q, ok := qs.byName[strings.ToLower(gameMode)]
	return q, ok
}
