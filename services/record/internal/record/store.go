// Package record는 끝난 매치의 결과를 PostgreSQL에 저장하고, 플레이어의 전적을 계산한다.
package record

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Match는 끝난 매치 하나의 결과다.
type Match struct {
	ID       string
	GameMode string
	Players  []PlayerResult
}

// PlayerResult는 매치 하나에서 플레이어 한 명이 낸 결과다.
type PlayerResult struct {
	PlayerID     string
	Won          bool
	Eliminations int
	Deaths       int
	DamageDealt  int
	DamageTaken  int
}

// Stats는 플레이어의 모든 매치를 더한 전적이다.
type Stats struct {
	Matches      int
	Wins         int
	Eliminations int
	Deaths       int
	DamageDealt  int
	DamageTaken  int
}

// Store는 매치 결과를 PostgreSQL에 둔다.
type Store struct {
	db *pgxpool.Pool
}

// NewStore는 테이블이 없으면 만들고 Store를 돌려준다.
func NewStore(ctx context.Context, db *pgxpool.Pool) (*Store, error) {
	if _, err := db.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("create record tables: %w", err)
	}
	return &Store{db: db}, nil
}

// Save는 매치 결과를 저장한다. 이미 저장한 매치면 아무것도 바꾸지 않고 성공한다.
// 게임 서버가 응답을 받지 못해 같은 결과를 다시 보내도 전적은 한 번만 오른다.
//
// 매치와 플레이어 결과는 트랜잭션 하나로 저장한다. 도중에 실패하면 모두 취소되므로,
// 매치만 저장되어 다시 보낸 결과가 "이미 저장함"으로 버려지는 일이 없다.
func (s *Store) Save(ctx context.Context, m Match) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// 같은 매치가 동시에 오면 뒤에 온 쪽은 여기서 앞의 트랜잭션이 끝나기를 기다린다.
		tag, err := tx.Exec(ctx,
			`INSERT INTO matches (match_id, game_mode) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
			m.ID, m.GameMode)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // 이미 저장한 매치
		}
		for _, p := range m.Players {
			if _, err := tx.Exec(ctx,
				`INSERT INTO match_players (player_id, match_id, won, eliminations, deaths, damage_dealt, damage_taken)
				 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				p.PlayerID, m.ID, p.Won, p.Eliminations, p.Deaths, p.DamageDealt, p.DamageTaken); err != nil {
				return fmt.Errorf("player %s: %w", p.PlayerID, err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save match %s: %w", m.ID, err)
	}
	return nil
}

// Stats는 플레이어의 전적을 돌려준다. 기록이 없는 플레이어는 모두 0이다.
func (s *Store) Stats(ctx context.Context, playerID string) (Stats, error) {
	var st Stats
	err := s.db.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE won),
		       coalesce(sum(eliminations), 0),
		       coalesce(sum(deaths), 0),
		       coalesce(sum(damage_dealt), 0),
		       coalesce(sum(damage_taken), 0)
		FROM match_players
		WHERE player_id = $1`, playerID).
		Scan(&st.Matches, &st.Wins, &st.Eliminations, &st.Deaths, &st.DamageDealt, &st.DamageTaken)
	if err != nil {
		return Stats{}, fmt.Errorf("stats of player %s: %w", playerID, err)
	}
	return st, nil
}
