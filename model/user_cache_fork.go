package model

import "github.com/QuantumNous/new-api/common"

// fork: O3 — a user who leaves an organization loses the cached member limit at
// once. Charges still queued for the next batch reach the database after that,
// so the user is also listed for repair (O12), which drops the hash again once
// nothing is pending. Limit changes of a staying member must not use this; see
// syncOrganizationMemberQuotaCache.
func InvalidateUserCache(userId int) error {
	if err := noteUserCacheSyncFailure(userId, invalidateUserCache(userId)); err != nil {
		return err
	}
	if common.RedisEnabled && userQuotaBatchPending(userId) {
		requeueUserCacheRepair(userId)
	}
	return nil
}
