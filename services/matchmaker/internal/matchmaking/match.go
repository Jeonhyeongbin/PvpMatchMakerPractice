package matchmaking

import "time"

// MatchFunc는 게임 모드 하나의 대기 티켓을 보고 만들 수 있는 매치들을 돌려준다.
// waiting은 먼저 온 순서이고, 돌려주는 매치도 먼저 꺼낼 순서다.
//
// 대기열을 바꾸지 않는 순수 함수다. 같은 입력이면 항상 같은 결과를 낸다.
// Open Match 2의 MMF(Matchmaking Function)에 해당하며, 나중에 별도 gRPC 서버로 옮길 수 있다.
type MatchFunc func(mode *GameMode, waiting []*Ticket, now time.Time) [][]*Ticket

// FIFOMatch는 먼저 온 순서대로 매치를 만든다.
//   - 대기 인원이 MaxPlayers 이상이면 앞에서부터 MaxPlayers명씩 묶는다.
//   - 남은 인원이 MinPlayers 이상이고, 그중 가장 오래 기다린 티켓이 MaxWait을 넘겼으면 남은 인원을 모두 묶는다.
//   - 그 밖의 티켓은 다음 틱까지 기다린다.
func FIFOMatch(mode *GameMode, waiting []*Ticket, now time.Time) [][]*Ticket {
	if mode.MaxPlayers < 1 {
		return nil
	}

	var matches [][]*Ticket
	rest := waiting
	for len(rest) >= mode.MaxPlayers {
		// 세 번째 값(용량)을 MaxPlayers로 막아서, 받는 쪽이 append해도 뒤 티켓을 덮어쓰지 않게 한다.
		matches = append(matches, rest[:mode.MaxPlayers:mode.MaxPlayers])
		rest = rest[mode.MaxPlayers:]
	}

	if len(rest) > 0 && len(rest) >= mode.MinPlayers && now.Sub(rest[0].CreatedAt) >= mode.MaxWait {
		matches = append(matches, rest)
	}
	return matches
}
