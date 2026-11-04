package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Signed user metadata on the resident hash (QUOTA_CACHE_TTL > 0). The balance is
// unsigned and may be ahead of the database, so no repair may lose it.
func TestResidentUserCacheIntegrity(t *testing.T) {
	// DB balance 1000, cached balance 900: 100 is still queued for the batch.
	setup := func(t *testing.T) *User {
		truncateTables(t)
		useUserCacheMiniRedis(t) // SyncFrequency = 2
		withQuotaCacheTTL(t, 3600)
		resetUserCacheRepairForTest(t)
		user := insertUserForPaymentGuardTest(t, 9401, 1000)
		_, err := GetUserCache(user.Id)
		require.NoError(t, err)
		_, err = cacheApplyUserQuotaDelta(user.Id, -100)
		require.NoError(t, err)
		require.NoError(t, common.RDB.Expire(t.Context(), getUserCacheKey(user.Id), 1000*time.Second).Err())
		return user
	}
	requireRepaired := func(t *testing.T, user *User) {
		got, err := GetUserCache(user.Id)
		require.NoError(t, err)
		require.Equal(t, user.Role, got.Role)
		require.Equal(t, user.Group, got.Group)
		require.Equal(t, 900, got.Quota, "queued charge kept")
		require.Equal(t, 1000*time.Second, userHashTTL(t, user.Id))
		_, err = cacheGetUserBase(user.Id)
		require.NoError(t, err, "signed again")
		require.False(t, userCacheRepairListed(user.Id), "the hash must not be dropped")
	}

	t.Run("valid hash is served without a database read", func(t *testing.T) {
		user := setup(t)
		reads := 0
		require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("count_user_reads", func(*gorm.DB) { reads++ }))
		t.Cleanup(func() { require.NoError(t, DB.Callback().Query().Remove("count_user_reads")) })
		got, err := GetUserCache(user.Id)
		require.NoError(t, err)
		require.Equal(t, 900, got.Quota)
		require.Zero(t, reads)
	})

	t.Run("signature expires with SYNC_FREQUENCY, not with the balance", func(t *testing.T) {
		user := setup(t)
		got, err := cacheGetUserBase(user.Id)
		require.NoError(t, err)
		require.LessOrEqual(t, got.CacheExpiresAt, time.Now().Add(2*time.Second).UnixMilli())
	})

	for name, fields := range map[string][]any{
		"changed role and group":     {"Role", common.RoleRootUser, "Group", "vip"},
		"extended deadline":          {"CacheExpiresAt", time.Now().Add(time.Hour).UnixMilli()},
		"forged signature":           {"Role", common.RoleRootUser, "CacheMAC", "forged"},
		"unreadable metadata number": {"Role", "garbage"},
	} {
		t.Run(name+" is rejected and repaired", func(t *testing.T) {
			user := setup(t)
			require.NoError(t, common.RDB.HSet(t.Context(), getUserCacheKey(user.Id), fields...).Err())
			_, err := cacheGetUserBase(user.Id)
			require.Error(t, err)
			requireRepaired(t, user)
		})
	}

	t.Run("hash written before the upgrade keeps its balance", func(t *testing.T) {
		user := setup(t)
		require.NoError(t, common.RDB.HDel(t.Context(), getUserCacheKey(user.Id), "CacheMAC", "CacheExpiresAt").Err())
		setHashField(t, user.Id, "FreshUntil", common.GetTimestamp()+60)
		requireRepaired(t, user)
	})

	t.Run("hash signed by a node with another secret keeps its balance", func(t *testing.T) {
		user := setup(t)
		previous := common.CryptoSecret
		common.CryptoSecret = previous + "-other"
		t.Cleanup(func() { common.CryptoSecret = previous })
		requireRepaired(t, user)
	})

	t.Run("unreadable balance is reset from the database and listed for repair", func(t *testing.T) {
		user := setup(t)
		setHashField(t, user.Id, "Quota", "garbage")
		got, err := GetUserCache(user.Id)
		require.NoError(t, err)
		require.Equal(t, 1000, got.Quota)
		result, err := evalUserQuotaReserve(user.Id, 400)
		require.NoError(t, err)
		require.Equal(t, 1, result, "the user can spend again")
		require.True(t, userCacheRepairListed(user.Id))
	})
}
