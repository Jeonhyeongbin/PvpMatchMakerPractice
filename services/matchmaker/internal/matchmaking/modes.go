package matchmaking

import (
	"sort"
	"strings"
	"time"
)

// GameModeOptions는 게임 모드 하나의 매칭 규칙과 할당 대상이다.
type GameModeOptions struct {
	MinPlayers int
	MaxPlayers int
	// 가장 오래 기다린 티켓이 이 시간을 넘기면 MinPlayers 이상일 때 바로 매치를 만든다.
	MaxWait time.Duration
	// GameServerAllocation selector의 matchLabels. 모드별로 다른 Fleet을 고를 때 쓴다.
	FleetSelector map[string]string
}

// GameMode는 설정된 게임 모드 하나다. Name은 설정에 적힌 이름 그대로다.
type GameMode struct {
	Name string
	GameModeOptions
}

// GameModes는 설정된 게임 모드 목록이다. 설정만 담고, 대기 티켓은 Queue가 갖는다.
// 이름은 대소문자를 구분하지 않고 찾는다.
type GameModes struct {
	byName map[string]*GameMode
	all    []*GameMode // 이름순. 순회 순서를 고정한다.
}

func NewGameModes(modes map[string]GameModeOptions) *GameModes {
	g := &GameModes{byName: make(map[string]*GameMode, len(modes))}
	for name, opts := range modes {
		m := &GameMode{Name: name, GameModeOptions: opts}
		g.byName[strings.ToLower(name)] = m
		g.all = append(g.all, m)
	}
	sort.Slice(g.all, func(i, j int) bool { return g.all[i].Name < g.all[j].Name })
	return g
}

func (g *GameModes) All() []*GameMode { return g.all }

func (g *GameModes) Get(name string) (*GameMode, bool) {
	m, ok := g.byName[strings.ToLower(name)]
	return m, ok
}
