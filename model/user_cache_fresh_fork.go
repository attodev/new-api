package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

// fork: O12 — 상주 해시의 쓰기와 읽기. 사용자 정보의 기한은 upstream 서명의
// CacheExpiresAt(쓴 시각 + SYNC_FREQUENCY)이고, 지났거나 서명이 틀리면 정보만 DB에서
// 다시 읽어 덮어쓴다. 잔액은 두고 TTL은 연장하지 않는다.
// 설계 2026-10-15 §4.3·§4.4, 2026-12-17 §3.

// writeUserCacheResident is upstream writeUserCache's script (model/user_auth_cache.go),
// run after the caller signed the snapshot, with two changes: EXPIRE is set only
// when the hash has no TTL yet (new hash) and that TTL is the quota TTL, and
// replacing an unreadable Quota returns 2. Keep in sync on merges.
// upstream 복사본, 병합 때 원본 변경 반영.
func writeUserCacheResident(user *UserBase, mac string, includeQuotaArg string) error {
	const script = `
local incoming = tonumber(ARGV[1])
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
local committed = tonumber(redis.call('GET', KEYS[3]) or '0')
local current = tonumber(redis.call('HGET', KEYS[1], 'AuthVersion') or '0')
if pending > incoming or committed > incoming or current > incoming then
  return 0
end
if committed < incoming then
  redis.call('SET', KEYS[3], ARGV[1])
end
if pending > 0 and pending <= incoming then
  redis.call('DEL', KEYS[2])
end
if ARGV[10] == '0' and redis.call('EXISTS', KEYS[1]) == 0 then
  return 1
end
redis.call('HSET', KEYS[1],
  'Id', ARGV[2], 'Group', ARGV[3], 'Email', ARGV[4],
  'Status', ARGV[5], 'Role', ARGV[6], 'Username', ARGV[7],
  'Setting', ARGV[8], 'AuthVersion', ARGV[1], 'CacheSchema', ARGV[9],
  'CacheExpiresAt', ARGV[13], 'CacheMAC', ARGV[14])
local result = 1
local quota = redis.call('HGET', KEYS[1], 'Quota')
if ARGV[10] == '1' and not string.match(quota or '', '^-?%d+$') then
  redis.call('HSET', KEYS[1], 'Quota', ARGV[11])
  if quota then
    result = 2
  end
end
if redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[12])
end
return result`
	result, err := common.RDB.Eval(context.Background(), script,
		[]string{getUserCacheKey(user.Id), getUserAuthFenceKey(user.Id), getUserAuthVersionKey(user.Id)},
		user.AuthVersion, user.Id, user.Group, user.Email, user.Status, user.Role,
		user.Username, user.Setting, user.CacheSchema, includeQuotaArg, user.Quota,
		quotaCacheTTLSeconds(), user.CacheExpiresAt, mac,
	).Int()
	if err != nil {
		return err
	}
	if result == 0 {
		return ErrUserAuthCachePending
	}
	if result == 2 {
		// The database balance may still miss queued charges; repair drops the
		// hash once nothing is pending so it is filled again.
		common.SysError(common.LogText("user quota cache was unreadable and reset from the database: user=%d", user.Id))
		requeueUserCacheRepair(user.Id)
	}
	return nil
}

// userBaseAfterPopulate returns what callers must act on after a DB read:
// the hash balance (which may already be ahead of the DB by pending batches),
// not the DB snapshot. Falls back to the snapshot when the hash is unreadable.
func userBaseAfterPopulate(user *User) (*UserBase, error) {
	if !quotaCacheResidencyEnabled() {
		return user.ToBaseUser(), nil
	}
	cached, err := cacheGetUserBase(user.Id)
	if err != nil {
		return user.ToBaseUser(), nil
	}
	observeUserQuotaDrift(user.Id, cached.Quota, user.Quota)
	return cached, nil
}
