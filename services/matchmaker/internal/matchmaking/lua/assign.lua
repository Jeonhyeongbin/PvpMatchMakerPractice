-- assign.lua: 할당 중인 티켓에 접속 정보를 기록하고 Matched로 바꾼다.
-- KEYS[1]=mm:ticket:{id}
-- ARGV[1]=match  ARGV[2]=host  ARGV[3]=port  ARGV[4]=token  ARGV[5]=gs  ARGV[6]=now(ms)  ARGV[7]=retention(s)
-- 반환: 1 바꿈 | 0 할당 중이 아님 | -1 티켓 없음
local current = redis.call('HGET', KEYS[1], 'status')
if not current then
  return -1
end
if current ~= 'Allocating' then
  return 0
end

redis.call('HSET', KEYS[1], 'status', 'Matched',
  'match', ARGV[1], 'host', ARGV[2], 'port', ARGV[3], 'token', ARGV[4], 'gs', ARGV[5])
complete(KEYS[1], ARGV[6], ARGV[7])
return 1
