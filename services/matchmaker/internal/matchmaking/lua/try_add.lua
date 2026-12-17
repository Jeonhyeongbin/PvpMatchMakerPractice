-- try_add.lua: 플레이어에게 진행 중인 티켓이 없을 때만 새 티켓을 저장한다.
-- KEYS[1]=mm:player:{player}  KEYS[2]=mm:ticket:{id}
-- ARGV[1]=id  ARGV[2]=player  ARGV[3]=mode  ARGV[4]=created(ms)  ARGV[5]=ttl(s)
-- 반환: {1} 저장함 | {0, 진행 중인 티켓 ID} 거절
local current = redis.call('GET', KEYS[1])
if current then
  local status = redis.call('HGET', 'mm:ticket:' .. current, 'status')
  if status and is_active(status) then
    return {0, current}
  end
end

redis.call('HSET', KEYS[2],
  'id', ARGV[1], 'player', ARGV[2], 'mode', ARGV[3], 'status', 'Queued',
  'created', ARGV[4], 'lastSeen', ARGV[4])
-- 대기 티켓의 수명(ttl)을 건다. 끝난 상태가 되면 complete가 보관 기간으로 다시 건다.
-- SET의 EX는 이전 티켓 때 걸린 수명도 바꾼다.
redis.call('EXPIRE', KEYS[2], ARGV[5])
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[5])
return {1}
