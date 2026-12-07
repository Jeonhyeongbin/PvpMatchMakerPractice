package matchmaking

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// waitingSince는 start부터 1초 간격으로 만든 대기 티켓 n장을 돌려준다. ID는 t1, t2, ...
func waitingSince(start time.Time, n int) []*Ticket {
	out := make([]*Ticket, n)
	for i := range n {
		id := fmt.Sprintf("t%d", i+1)
		out[i] = NewTicket(id, "p"+id, testMode, start.Add(time.Duration(i)*time.Second))
	}
	return out
}

// matchIDs는 매치마다 티켓 ID 목록으로 바꿔 비교하기 쉽게 한다.
func matchIDs(matches [][]*Ticket) [][]string {
	out := make([][]string, len(matches))
	for i, m := range matches {
		for _, t := range m {
			out[i] = append(out[i], t.ID)
		}
	}
	return out
}

func TestFIFOMatch(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mode := &GameMode{Name: testMode, GameModeOptions: GameModeOptions{MinPlayers: 2, MaxPlayers: 4, MaxWait: 20 * time.Second}}

	tests := []struct {
		name    string
		waiting int           // 대기 인원
		elapsed time.Duration // 첫 티켓을 만든 뒤 지난 시간
		want    [][]string
	}{
		{"대기 없음", 0, time.Hour, nil},
		{"최소 인원 미만은 오래 기다려도 매치 안 함", 1, time.Hour, nil},
		{"최소 인원이어도 최대 대기 전이면 기다림", 2, 19 * time.Second, nil},
		{"최소 인원이고 최대 대기를 넘기면 매치", 2, 20 * time.Second, [][]string{{"t1", "t2"}}},
		{"최대 인원이 차면 바로 매치", 4, 0, [][]string{{"t1", "t2", "t3", "t4"}}},
		{"최대 인원을 넘으면 남은 인원은 기다림", 5, 0, [][]string{{"t1", "t2", "t3", "t4"}}},
		{"최대 인원 두 묶음", 8, 0, [][]string{{"t1", "t2", "t3", "t4"}, {"t5", "t6", "t7", "t8"}}},
		// 남은 무리의 대기 시간은 남은 무리의 맨 앞(t5) 기준이다. t5는 첫 티켓보다 4초 늦게 왔다.
		{"남은 인원은 자기 맨 앞 기준으로 최대 대기 판단 (아직)", 6, 23 * time.Second, [][]string{{"t1", "t2", "t3", "t4"}}},
		{"남은 인원은 자기 맨 앞 기준으로 최대 대기 판단 (넘김)", 6, 24 * time.Second, [][]string{{"t1", "t2", "t3", "t4"}, {"t5", "t6"}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			waiting := waitingSince(start, tc.waiting)
			before := slices.Clone(waiting)

			got := matchIDs(FIFOMatch(mode, waiting, start.Add(tc.elapsed)))

			if !slices.EqualFunc(got, tc.want, slices.Equal[[]string]) {
				t.Errorf("matches = %v, want %v", got, tc.want)
			}
			if !slices.Equal(waiting, before) {
				t.Error("FIFOMatch must not modify its input")
			}
		})
	}
}

// 매치 슬라이스에 append해도 뒤에 있는 대기 티켓을 덮어쓰지 않아야 한다.
func TestFIFOMatchResultsDoNotShareCapacity(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mode := &GameMode{Name: testMode, GameModeOptions: GameModeOptions{MinPlayers: 2, MaxPlayers: 2}}
	waiting := waitingSince(start, 3)

	matches := FIFOMatch(mode, waiting, start)
	_ = append(matches[0], NewTicket("intruder", "x", testMode, start))

	if waiting[2].ID != "t3" {
		t.Errorf("waiting[2] = %s, want t3 (overwritten by append)", waiting[2].ID)
	}
}
