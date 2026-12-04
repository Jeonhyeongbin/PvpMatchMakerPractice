// Package allocation은 매치에 쓸 게임 서버를 받아 오는 할당기를 정의한다.
package allocation

import (
	"context"
	"errors"
)

// ErrNoCapacity는 조건에 맞는 Ready 상태 게임 서버가 없다는 뜻이다. Fleet이 늘어나기를 기다려야 한다.
// 그 밖의 오류(API 실패, 경합 등)는 재시도할 수 있는 실패로 본다.
var ErrNoCapacity = errors.New("no ready game server")

// Request는 할당 요청 하나다.
type Request struct {
	MatchID  string
	GameMode string
	// GameServer를 고를 matchLabels.
	Selector map[string]string
	// 할당된 GameServer에 붙일 라벨.
	Labels map[string]string
	// 할당된 GameServer에 붙일 어노테이션 (Quilkin 토큰, 플레이어 목록 등).
	Annotations map[string]string
}

// GameServer는 할당받은 게임 서버다.
type GameServer struct {
	Name     string
	Address  string
	Port     int
	NodeName string
}

type Allocator interface {
	Allocate(ctx context.Context, req Request) (GameServer, error)
}
