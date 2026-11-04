package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func setHashField(t *testing.T, userID int, field string, value any) {
	t.Helper()
	require.NoError(t, common.RDB.HSet(t.Context(), getUserCacheKey(userID), field, value).Err())
}

// expireUserInfo moves the signed metadata deadline into the past, as when
// SYNC_FREQUENCY elapses. The balance and the hash TTL stay as they are.
func expireUserInfo(t *testing.T, userID int) {
	t.Helper()
	var cached UserBase
	require.NoError(t, common.RedisHGetObj(getUserCacheKey(userID), &cached))
	cached.CacheExpiresAt = time.Now().Add(-time.Second).UnixMilli()
	mac, err := cached.cacheMAC()
	require.NoError(t, err)
	require.NoError(t, common.RDB.HSet(t.Context(), getUserCacheKey(userID),
		"CacheExpiresAt", cached.CacheExpiresAt, "CacheMAC", mac).Err())
}

func TestUserInfoRefreshKeepsQuotaAndTTL(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t) // SyncFrequency = 2
	withQuotaCacheTTL(t, 3600)
	user := insertUserForPaymentGuardTest(t, 9301, 1000)
	first, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, 3600*time.Second, userHashTTL(t, user.Id))
	require.Greater(t, first.CacheExpiresAt, time.Now().UnixMilli())

	// cache spends 100 (DB still 1000), profile changes in DB
	_, err = cacheApplyUserQuotaDelta(user.Id, -100)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).Update("email", "new@example.com").Error)
	require.NoError(t, common.RDB.Expire(t.Context(), getUserCacheKey(user.Id), 1000*time.Second).Err())

	expireUserInfo(t, user.Id) // fresh-until passes, TTL does not
	second, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, "new@example.com", second.Email, "profile re-read from DB")
	require.Equal(t, 900, second.Quota, "cached balance kept and returned")
	require.Equal(t, 1000*time.Second, userHashTTL(t, user.Id), "refresh does not extend TTL")
	require.Greater(t, second.CacheExpiresAt, time.Now().UnixMilli(), "fresh again")
}

func TestGetUserCacheReturnsCachedQuotaAfterInfoRefresh(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	withQuotaCacheTTL(t, 3600)
	user := insertUserForPaymentGuardTest(t, 9302, 1000)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	_, err = cacheApplyUserQuotaDelta(user.Id, -250)
	require.NoError(t, err)
	expireUserInfo(t, user.Id) // force stale
	got, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, 750, got.Quota)
}

func TestStaleUserInfoRejectedWhileAuthFencePending(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	withQuotaCacheTTL(t, 3600)
	user := insertUserForPaymentGuardTest(t, 9303, 1000)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	expireUserInfo(t, user.Id)
	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	require.NoError(t, SetUserAuthVersionFence(user.Id, fresh.AuthVersion+1))
	_, err = GetUserCache(user.Id)
	require.ErrorIs(t, err, ErrUserAuthCachePending, "stale info is not served while a newer version is pending")
}

func TestWriteUserCacheMatchesUpstreamWhenResidencyOff(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	withQuotaCacheTTL(t, 0)
	user := insertUserForPaymentGuardTest(t, 9304, 1000)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, 2*time.Second, userHashTTL(t, user.Id))
}
