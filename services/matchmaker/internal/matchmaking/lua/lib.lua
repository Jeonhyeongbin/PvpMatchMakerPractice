-- lib.lua: 모든 스크립트 앞에 붙는 공통 함수다. Go가 이 파일과 각 스크립트를 이어 붙여 하나로 실행한다.
--
-- 키 이름은 redis_store.go의 상수와 같아야 한다. 스크립트가 티켓 Hash에서 읽은 값(플레이어, 게임 모드)으로
-- 다른 키 이름을 만들기 때문에 Redis Cluster는 지원하지 않는다(단일 Redis 또는 Sentinel 전제).

local function is_active(status)
  return status == 'Queued' or status == 'Allocating'
end

-- queue_key는 티켓이 속한 게임 모드의 대기열(Sorted Set) 키다.
local function queue_key(ticket_key)
  return 'mm:queue:' .. redis.call('HGET', ticket_key, 'mode')
end

-- complete는 끝난 상태(Matched, Cancelled, Expired, Failed)로 바뀐 티켓에 끝난 시각을 기록하고,
-- 보관 기간이 지나면 Redis가 지우도록 EXPIRE를 건다. 플레이어 키가 아직 이 티켓을 가리키면 함께 건다.
local function complete(ticket_key, now, retention)
  redis.call('HSET', ticket_key, 'completed', now)
  redis.call('EXPIRE', ticket_key, retention)
  local player_key = 'mm:player:' .. redis.call('HGET', ticket_key, 'player')
  if redis.call('GET', player_key) == redis.call('HGET', ticket_key, 'id') then
    redis.call('EXPIRE', player_key, retention)
  end
end
