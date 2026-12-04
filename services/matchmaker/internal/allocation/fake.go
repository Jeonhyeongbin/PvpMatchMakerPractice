package allocation

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
)

// Fake는 Kubernetes 없이 매칭 흐름을 시험하기 위한 할당기다.
// 로컬에서 띄운 Lyra 데디서버(예: 127.0.0.1:7777)에 바로 붙이는 용도로도 쓴다.
type Fake struct {
	Address string
	Port    int
	// 할당할 수 있는 서버 수. 0이면 무제한. NoCapacity 흐름을 로컬에서 시험할 때 쓴다.
	Capacity int
	Log      *slog.Logger

	mu        sync.Mutex
	allocated int
}

func (f *Fake) Allocate(_ context.Context, req Request) (GameServer, error) {
	f.mu.Lock()
	if f.Capacity > 0 && f.allocated >= f.Capacity {
		f.mu.Unlock()
		return GameServer{}, ErrNoCapacity
	}
	f.allocated++
	index := f.allocated
	f.mu.Unlock()

	gs := GameServer{Name: fmt.Sprintf("fake-%s-%d", req.GameMode, index), Address: f.Address, Port: f.Port}
	if f.Log != nil {
		f.Log.Info("fake allocation", "game_server", gs.Name, "match_id", req.MatchID)
	}
	return gs, nil
}
