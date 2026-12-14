-- expire_if_idle.lua: idleSince 전부터 조회(하트비트)가 없는 대기 티켓을 Expired로 바꾸고 대기열에서 뺀다.
-- 상태와 마지막 조회 시각을 한 스크립트 안에서 확인하므로, 그 사이에 들어온 조회를 놓치지 않는다.
-- KEYS[1]=mm:ticket:{id}
-- ARGV[1]=idleSince(ms)  ARGV[2]=now(ms)  ARGV[3]=retention(s)
-- 반환: 1 만료함 | 0 대상 아님 | -1 티켓 없음
local current = redis.call('HGET', KEYS[1], 'status')
if not current then
  return -1
end
if current ~= 'Queued' then
  return 0
end
if tonumber(redis.call('HGET', KEYS[1], 'lastSeen')) >= tonumber(ARGV[1]) then
  return 0
end

redis.call('HSET', KEYS[1], 'status', 'Expired')
redis.call('ZREM', queue_key(KEYS[1]), redis.call('HGET', KEYS[1], 'member'))
complete(KEYS[1], ARGV[2], ARGV[3])
return 1
