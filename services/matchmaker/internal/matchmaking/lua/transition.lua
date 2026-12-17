-- transition.lua: 티켓 상태가 from일 때만 to로 바꾼다. 끝난 상태로 바뀌면 끝난 시각과 보관 기간을 건다.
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
if not is_active(ARGV[2]) then
  complete(KEYS[1], ARGV[3], ARGV[4])
end
return {1, ARGV[2]}
