package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fork: O3/O12 — in batch mode a charge reaches Redis first and the database
// only at the next flush. A write of the member limit in between must not make
// the cached limit forget that charge, or the member spends past the limit.
func TestOrganizationMemberLimitWritesKeepPendingCharges(t *testing.T) {
	const organizationId = 1
	const charged = 3830

	cases := []struct {
		name  string
		write func(t *testing.T, userId int)
		want  int // limit left once the pending charge has reached the database
	}{
		{"settlement refund", func(t *testing.T, userId int) {
			credited, err := IncreaseOrganizationMemberQuota(userId, organizationId, 1016)
			require.NoError(t, err)
			require.True(t, credited)
		}, 10000 - charged + 1016},
		{"admin edits the limit", func(t *testing.T, userId int) {
			require.NoError(t, UpdateOrganizationMemberFields(userId, organizationId, map[string]any{"quota": int64(5000)}))
		}, 5000 - charged},
		{"admin edits only the note", func(t *testing.T, userId int) {
			require.NoError(t, UpdateOrganizationMemberFields(userId, organizationId, map[string]any{"organization_remark": "note"}))
		}, 10000 - charged},
		{"import sets the limit", func(t *testing.T, userId int) {
			require.NoError(t, SetOrganizationMemberQuota(userId, organizationId, 20000))
		}, 20000 - charged},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user := seedCachedOrganizationMember(t, 9301+i, organizationId, 10000)
			ok, err := TryReserveUserQuota(user.Id, charged)
			require.NoError(t, err)
			require.True(t, ok)

			tc.write(t, user.Id)

			ok, err = TryReserveUserQuota(user.Id, tc.want+1)
			require.NoError(t, err)
			assert.False(t, ok, "the pending charge must still count against the limit")
			cached, err := GetUserQuota(user.Id, false)
			require.NoError(t, err)
			batchUpdate()
			stored, err := GetUserQuota(user.Id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.want, cached)
			assert.Equal(t, tc.want, stored)
		})
	}
}

// Leaving drops the cached limit at once. The charge still pending then reaches
// the database later, so the repair pass must drop the hash again after it.
func TestRemovedOrganizationMemberCacheFollowsPendingCharge(t *testing.T) {
	user := seedCachedOrganizationMember(t, 9311, 1, 10000)
	ok, err := TryReserveUserQuota(user.Id, 3830)
	require.NoError(t, err)
	require.True(t, ok)

	_, err = ClearOrganizationMembership(user.Id, 1)
	require.NoError(t, err)
	require.NoError(t, InvalidateUserCache(user.Id))
	cached, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Zero(t, cached, "the limit never survives as personal balance")

	batchUpdate()
	repairUserCaches()
	cached, err = GetUserQuota(user.Id, false)
	require.NoError(t, err)
	stored, err := GetUserQuota(user.Id, true)
	require.NoError(t, err)
	require.Equal(t, stored, cached)
}

func seedCachedOrganizationMember(t *testing.T, id int, organizationId int, quota int) User {
	t.Helper()
	truncateTables(t)
	useUserCacheMiniRedis(t)
	withQuotaCacheTTL(t, 3600)
	enableBatchForResidencyTest(t)
	user := insertUserForPaymentGuardTest(t, id, quota)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", id).Updates(map[string]any{
		"organization_id": organizationId, "organization_role": OrganizationRoleMember,
	}).Error)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.True(t, common.BatchUpdateEnabled)
	return *user
}
