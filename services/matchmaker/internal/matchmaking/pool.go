package matchmaking

import (
	"container/list"
	"sync"
)

// Pool은 매칭을 기다리는 티켓 대기열이다. 넣기(Add), 빼기(Remove), 보기(List)만 한다.
// 누구를 매칭하고 누구를 만료할지는 Pool이 정하지 않는다. Engine이 List로 명단을 보고 골라서 Remove로 뺀다.
// 이렇게 작게 두면 Open Match 2(CreateTicket·ActivateTickets / DeactivateTickets / 풀 조회)나
// Redis 구현으로 바꿀 때 만들 기능이 적다. 지금 구현은 MemoryPool 하나다.
type Pool interface {
	// Add는 티켓을 대기열에 넣는다. 대기열은 항상 생성 순(오래된 것이 앞, 시각이 같으면 먼저 만든 것이 앞)이라,
	// 할당에 실패해 되돌아온 티켓도 그냥 Add하면 원래 자리로 들어간다.
	Add(t *Ticket)
	// Remove는 티켓들을 대기열에서 빼고, 실제로 대기열에 있어서 뺀 것만 주어진 순서대로 돌려준다.
	// 이미 취소되거나 만료되어 빠진 티켓은 결과에 없다. 결과가 필요 없으면 무시해도 된다.
	Remove(tickets ...*Ticket) []*Ticket
	// List는 게임 모드의 대기 티켓을 오래된 순으로 복사해 돌려준다. 대기열은 바꾸지 않는다.
	List(gameMode string) []*Ticket
}

// MemoryPool은 프로세스 메모리에 두는 Pool이다. 게임 모드마다 생성 순 목록을 하나씩 둔다.
type MemoryPool struct {
	mu     sync.Mutex
	queues map[string]*list.List // 게임 모드 이름 → *Ticket 목록 (오래된 것이 앞)
}

var _ Pool = (*MemoryPool)(nil)

func NewMemoryPool() *MemoryPool {
	return &MemoryPool{queues: make(map[string]*list.List)}
}

// queue는 게임 모드의 목록을 돌려준다. 없으면 만든다. mu를 잡고 호출한다.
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
	q := p.queue(t.GameMode)
	// 새 티켓은 대개 가장 늦게 만든 것이라 뒤에서부터 자리를 찾는다. 보통 첫 칸에서 끝난다.
	// 나보다 앞에 서야 할 티켓을 만나면 그 바로 뒤에 선다.
	for e := q.Back(); e != nil; e = e.Prev() {
		if e.Value.(*Ticket).queuedBefore(t) {
			q.InsertAfter(t, e)
			return
		}
	}
	q.PushFront(t)
}

func (p *MemoryPool) Remove(tickets ...*Ticket) []*Ticket {
	p.mu.Lock()
	defer p.mu.Unlock()

	// 티켓마다 목록을 처음부터 찾지 않도록, 게임 모드별로 한 번씩만 훑는다.
	wanted := make(map[string]map[string]bool) // 게임 모드 → 뺄 티켓 ID 집합
	for _, t := range tickets {
		if wanted[t.GameMode] == nil {
			wanted[t.GameMode] = make(map[string]bool)
		}
		wanted[t.GameMode][t.ID] = true
	}
	removed := make(map[string]bool, len(tickets))
	for gameMode, ids := range wanted {
		q := p.queue(gameMode)
		for e := q.Front(); e != nil; {
			next := e.Next() // 지운 노드에서는 Next를 쓸 수 없으니 먼저 잡아 둔다.
			if id := e.Value.(*Ticket).ID; ids[id] {
				removed[id] = true
				q.Remove(e)
			}
			e = next
		}
	}

	out := make([]*Ticket, 0, len(removed))
	for _, t := range tickets {
		if removed[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

func (p *MemoryPool) List(gameMode string) []*Ticket {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.queue(gameMode)
	out := make([]*Ticket, 0, q.Len())
	for e := q.Front(); e != nil; e = e.Next() {
		out = append(out, e.Value.(*Ticket))
	}
	return out
}
