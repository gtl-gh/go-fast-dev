package token

import goredis "github.com/redis/go-redis/v9"

// refreshRotateScript 在单段同槽 Redis Lua 中完成 Refresh 原子轮换、并发宽限幂等与防复活重放检测。
// KEYS[1]: auth:{u:uid}:sess:{sid}
// KEYS[2]: auth:{u:uid}:zset
// KEYS[3]: auth:{u:uid}:rev:{sid}
// ARGV[1]: sid
// ARGV[2]: submittedRefreshJTI
// ARGV[3]: nowMs
// ARGV[4]: newAccessJTI
// ARGV[5]: newRefreshJTI
// ARGV[6]: newAccessExpireMs
// ARGV[7]: accessGraceMs
// ARGV[8]: refreshGraceMs
// ARGV[9]: pairJSON
// ARGV[10]: revokeTTLms
// ARGV[11]: revokeReasonReuse
// 返回值：{1, pairJSON} 正常轮换；{2, gracePairJSON} 宽限期幂等；{0, reason} 拒绝/重放吊销。
var refreshRotateScript = goredis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then
  local reason = redis.call('GET', KEYS[3])
  if reason then
    return {0, reason}
  end
  return {0, 'SESSION_GONE'}
end

local sess = cjson.decode(raw)
local nowMs = tonumber(ARGV[3])
local remainMs = tonumber(sess.refresh_expire_at) - nowMs
if remainMs <= 0 then
  redis.call('DEL', KEYS[1])
  redis.call('ZREM', KEYS[2], ARGV[1])
  return {0, 'SESSION_GONE'}
end

if sess.prev_refresh_jti == ARGV[2] and sess.prev_refresh_grace_until
   and nowMs <= tonumber(sess.prev_refresh_grace_until) and sess.grace_token_pair then
  return {2, cjson.encode(sess.grace_token_pair)}
end

if sess.refresh_jti ~= ARGV[2] then
  redis.call('DEL', KEYS[1])
  redis.call('ZREM', KEYS[2], ARGV[1])
  local revTTL = math.max(remainMs, tonumber(ARGV[10]))
  redis.call('SET', KEYS[3], ARGV[11], 'PX', revTTL)
  return {0, ARGV[11]}
end

sess.prev_access_jti = sess.access_jti
sess.prev_access_grace_until = nowMs + tonumber(ARGV[7])
sess.prev_refresh_jti = sess.refresh_jti
sess.prev_refresh_grace_until = nowMs + tonumber(ARGV[8])
sess.grace_token_pair = cjson.decode(ARGV[9])
sess.access_jti = ARGV[4]
sess.refresh_jti = ARGV[5]
sess.access_expire_at = tonumber(ARGV[6])
sess.refresh_family_gen = (tonumber(sess.refresh_family_gen) or 0) + 1
sess.last_active_at = nowMs

redis.call('SET', KEYS[1], cjson.encode(sess), 'PX', remainMs)
return {1, ARGV[9]}
`)

// renewAccessScript 原子静默续期 Access Token，保留剩余 RefreshExpireAt 并内嵌旧 Access 宽限。
// KEYS[1]: auth:{u:uid}:sess:{sid}
// ARGV[1]: expectedAccessJTI
// ARGV[2]: newAccessJTI
// ARGV[3]: newAccessExpireMs
// ARGV[4]: accessGraceMs
// ARGV[5]: nowMs
// 返回值：1 更新成功；0 会话不存在、过期或已被其他并发请求先续期。
var renewAccessScript = goredis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local sess = cjson.decode(raw)
local nowMs = tonumber(ARGV[5])
local remainMs = tonumber(sess.refresh_expire_at) - nowMs
if remainMs <= 0 then
  redis.call('DEL', KEYS[1])
  return 0
end
if sess.access_jti ~= ARGV[1] then
  return 0
end
sess.prev_access_jti = sess.access_jti
sess.prev_access_grace_until = nowMs + tonumber(ARGV[4])
sess.access_jti = ARGV[2]
sess.access_expire_at = tonumber(ARGV[3])
sess.last_active_at = nowMs
redis.call('SET', KEYS[1], cjson.encode(sess), 'PX', remainMs)
return 1
`)

// touchSessionScript 节流刷新 LastActiveAt 并保留剩余 RefreshExpireAt TTL。
// KEYS[1]: auth:{u:uid}:sess:{sid}
// ARGV[1]: nowMs
// 返回值：1 已更新；0 不存在或已过期。
var touchSessionScript = goredis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local sess = cjson.decode(raw)
local nowMs = tonumber(ARGV[1])
local remainMs = tonumber(sess.refresh_expire_at) - nowMs
if remainMs <= 0 then
  redis.call('DEL', KEYS[1])
  return 0
end
sess.last_active_at = nowMs
redis.call('SET', KEYS[1], cjson.encode(sess), 'PX', remainMs)
return 1
`)

// kickSessionScript 原子校验 session.user_id == ownerUserID（若 ownerCheck==1）后删除会话并写入 RevokeReason。
// KEYS[1]: auth:{u:uid}:sess:{sid}
// KEYS[2]: auth:{u:uid}:zset
// KEYS[3]: auth:{u:uid}:rev:{sid}
// ARGV[1]: sid
// ARGV[2]: ownerUserID (字符串)
// ARGV[3]: checkOwner ("1" 校验归属，"0" 管理员强退)
// ARGV[4]: reason
// ARGV[5]: revokeTTLms
// 返回值：1 已删除；-1 归属不匹配；0 不存在。
var kickSessionScript = goredis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then
  if ARGV[3] == '0' then
    redis.call('ZREM', KEYS[2], ARGV[1])
    redis.call('SET', KEYS[3], ARGV[4], 'PX', tonumber(ARGV[5]))
  end
  return 0
end
local sess = cjson.decode(raw)
if ARGV[3] == '1' and tostring(sess.user_id) ~= ARGV[2] then
  return -1
end
redis.call('DEL', KEYS[1])
redis.call('ZREM', KEYS[2], ARGV[1])
redis.call('SET', KEYS[3], ARGV[4], 'PX', tonumber(ARGV[5]))
return 1
`)

// createSessionScript 在单段同槽 Redis Lua 中原子写入新会话、维护用户 ZSET（只延长不缩短 TTL）并驱逐超出 maxDevices 的最老会话 ID。
// KEYS[1]: auth:{u:uid}:sess:{sid}
// KEYS[2]: auth:{u:uid}:zset
// ARGV[1]: sessionJSON
// ARGV[2]: sid
// ARGV[3]: nowMs (ZSET score)
// ARGV[4]: refreshTTLMs
// ARGV[5]: maxDevices (<= 0 表示不限制)
// 返回值：被驱逐的最老 sid 字符串数组（未超限返回空数组）。
// 说明：严格遵循 Redis Cluster 硬禁令，不在 Lua 内动态拼接未声明 Key；被驱逐 sid 由调用方再走 3-Key 同槽 kickSessionScript 清理。
var createSessionScript = goredis.NewScript(`
redis.call('SET', KEYS[1], ARGV[1], 'PX', tonumber(ARGV[4]))
redis.call('ZADD', KEYS[2], tonumber(ARGV[3]), ARGV[2])
local cur = redis.call('PTTL', KEYS[2])
local want = tonumber(ARGV[4])
if cur < want then
  redis.call('PEXPIRE', KEYS[2], want)
end
local maxDev = tonumber(ARGV[5])
local evicted = {}
if maxDev and maxDev > 0 then
  local cnt = redis.call('ZCARD', KEYS[2])
  if cnt > maxDev then
    local popped = redis.call('ZPOPMIN', KEYS[2], cnt - maxDev)
    for i = 1, #popped, 2 do
      table.insert(evicted, popped[i])
    end
  end
end
return evicted
`)

// loginFailIncrScript 原子递增登录失败计数并仅在首次设置锁定窗口过期时间。
// KEYS[1]: auth:login_fail:{lowerUsername}
// ARGV[1]: windowSeconds
// 返回值：递增后的失败次数。
var loginFailIncrScript = goredis.NewScript(`
local cnt = redis.call('INCR', KEYS[1])
if cnt == 1 or redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
end
return cnt
`)
