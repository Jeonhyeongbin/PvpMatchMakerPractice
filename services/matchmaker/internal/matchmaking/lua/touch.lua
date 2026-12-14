-- touch.lua: 클라이언트가 살아 있다는 신호(하트비트)를 기록한다. 끝난 티켓은 갱신하지 않는다.
-- KEYS[1]=mm:ticket:{id}
-- ARGV[1]=now(ms)
-- 반환: 1 티켓 있음(갱신 여부와 상관없이) | -1 티켓 없음
local current = redis.call('HGET', KEYS[1], 'status')
if not current then
  return -1
end
if is_active(current) and tonumber(ARGV[1]) > tonumber(redis.call('HGET', KEYS[1], 'lastSeen')) then
  redis.call('HSET', KEYS[1], 'lastSeen', ARGV[1])
end
return 1
