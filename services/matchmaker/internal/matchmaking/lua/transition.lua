-- transition.lua: 티켓 상태가 from일 때만 to로 바꾼다. 대기열도 같은 스크립트 안에서 함께 고친다.
-- Queued에서 나가면 대기열에서 빼고, Queued로 들어오면 원래 자리(생성 시각, 순번)로 넣는다.
-- KEYS[1]=mm:ticket:{id}
-- ARGV[1]=from  ARGV[2]=to  ARGV[3]=now(ms)  ARGV[4]=retention(s)
-- 반환: {1, to} 바꿈 | {0, 지금 상태} 조건이 맞지 않음 | {-1, ''} 티켓 없음
local current = redis.call('HGET', KEYS[1], 'status')
if not current then
  return {-1, ''}
end
if current ~= ARGV[1] then
  return {0, current}
end

redis.call('HSET', KEYS[1], 'status', ARGV[2])
local member = redis.call('HGET', KEYS[1], 'member')
if ARGV[1] == 'Queued' then
  redis.call('ZREM', queue_key(KEYS[1]), member)
end
if ARGV[2] == 'Queued' then
  redis.call('ZADD', queue_key(KEYS[1]), redis.call('HGET', KEYS[1], 'created'), member)
end
if not is_active(ARGV[2]) then
  complete(KEYS[1], ARGV[3], ARGV[4])
end
return {1, ARGV[2]}
