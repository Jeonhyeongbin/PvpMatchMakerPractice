-- 전적 서비스의 테이블. 서비스가 시작할 때마다 실행하므로 이미 있으면 그대로 둔다.

-- 끝난 매치. match_id는 매치메이커가 할당할 때 만든 값이다.
CREATE TABLE IF NOT EXISTS matches (
    match_id  text        PRIMARY KEY,
    game_mode text        NOT NULL,
    ended_at  timestamptz NOT NULL DEFAULT now()
);

-- 매치에 참가한 플레이어의 결과. 한 매치에 플레이어마다 한 줄이다.
-- 전적은 플레이어로 찾으므로 기본 키에서 player_id를 앞에 둔다(따로 인덱스를 만들지 않아도 된다).
CREATE TABLE IF NOT EXISTS match_players (
    player_id    text    NOT NULL,
    match_id     text    NOT NULL REFERENCES matches,
    won          boolean NOT NULL,
    eliminations integer NOT NULL,
    deaths       integer NOT NULL,
    PRIMARY KEY (player_id, match_id)
);
