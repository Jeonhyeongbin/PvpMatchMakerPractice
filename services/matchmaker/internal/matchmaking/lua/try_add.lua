-- try_add.lua: 플레이어에게 진행 중인 티켓이 없을 때만 새 티켓을 저장하고 대기열에 넣는다.
-- KEYS[1]=mm:player:{player}  KEYS[2]=mm:ticket:{id}  KEYS[3]=mm:queue:{mode}  KEYS[4]=mm:seq
-- ARGV[1]=id  ARGV[2]=player  ARGV[3]=mode  ARGV[4]=created(ms)
-- 반환: {1, 순번} 저장함 | {0, 진행 중인 티켓 ID} 거절
local current = redis.call('GET', KEYS[1])
if current then
  local status = redis.call('HGET', 'mm:ticket:' .. current, 'status')
  if status and is_active(status) then
    return {0, current}
  end
end

-- 대기열은 점수(생성 시각)가 같으면 멤버 문자열 순이다. 멤버 앞에 0으로 채운 순번을 붙여 만든 순서를 지킨다.
local seq = redis.call('INCR', KEYS[4])
local digits = tostring(seq)
local member = string.rep('0', 20 - #digits) .. digits .. ':' .. ARGV[1]

redis.call('HSET', KEYS[2],
  'id', ARGV[1], 'player', ARGV[2], 'mode', ARGV[3], 'status', 'Queued',
  'created', ARGV[4], 'lastSeen', ARGV[4], 'seq', seq, 'member', member)
redis.call('SET', KEYS[1], ARGV[1]) -- SET은 이전 티켓 때 걸린 EXPIRE도 없앤다.
redis.call('ZADD', KEYS[3], ARGV[4], member)
return {1, seq}
