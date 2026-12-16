package service

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedOrganizationUser(t *testing.T, id int, username string, quota int, organizationId int, organizationRole string) {
	t.Helper()
	user := &model.User{
		Id:               id,
		Username:         username,
		Password:         "password",
		Quota:            quota,
		Status:           common.UserStatusEnabled,
		Role:             common.RoleCommonUser,
		OrganizationId:   organizationId,
		OrganizationRole: organizationRole,
		AffCode:          username,
	}
	require.NoError(t, model.DB.Create(user).Error)
}

func seedOrganization(t *testing.T, id int, ownerUserId int) {
	t.Helper()
	org := &model.Organization{
		Id:          id,
		Name:        "org",
		OwnerUserId: ownerUserId,
		Status:      model.OrganizationStatusEnabled,
		Quota:       1000,
	}
	require.NoError(t, model.DB.Create(org).Error)
}

func getOrganizationForBillingTest(t *testing.T, organizationId int) model.Organization {
	t.Helper()
	var org model.Organization
	require.NoError(t, model.DB.First(&org, organizationId).Error)
	return org
}

func newOrganizationBillingContext() *gin.Context {
	c, _ := gin.CreateTestContext(nil)
	c.Request, _ = http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

func getUserQuotaForBillingTest(t *testing.T, userId int) int {
	t.Helper()
	quota, err := model.GetUserQuota(userId, true)
	require.NoError(t, err)
	return quota
}

func TestOrganizationWalletBillingPreConsumesMemberLimitAndOrganizationWallet(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 1},
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	require.Equal(t, 75, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, 1000, getUserQuotaForBillingTest(t, 1))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(975), org.Quota)
	require.Equal(t, int64(0), org.UsedQuota)
	require.Equal(t, 1, relayInfo.BillingOrganizationId)
	task := model.InitTask("", relayInfo)
	require.Equal(t, 1, task.PrivateData.OrganizationId)
}

func TestOrganizationWalletFundingPinsOrganizationAcrossMembershipChange(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 1, "owner-one", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganizationUser(t, 3, "owner-two", 1000, 2, model.OrganizationRoleOwner)
	seedOrganization(t, 1, 1)
	second := &model.Organization{Id: 2, Name: "org-two", OwnerUserId: 3, Status: model.OrganizationStatusEnabled, Quota: 1000}
	require.NoError(t, model.DB.Create(second).Error)

	funding := &OrganizationWalletFunding{memberId: 2, organizationId: 1}
	require.NoError(t, funding.PreConsume(25))
	// The member leaves organization 1 (cap zeroed) and joins organization 2
	// before the request is refunded.
	previousQuota, err := model.ClearOrganizationMembership(2, 1)
	require.NoError(t, err)
	require.Equal(t, 75, previousQuota)
	require.NoError(t, model.AssignUserToOrganization(2, 2, model.OrganizationRoleMember))
	require.NoError(t, funding.Refund())

	require.Equal(t, 0, getUserQuotaForBillingTest(t, 2), "an ex-member's cap is not refunded into a balance")
	require.Equal(t, int64(1000), getOrganizationForBillingTest(t, 1).Quota, "the pinned organization is refunded")
	require.Equal(t, int64(1000), getOrganizationForBillingTest(t, 2).Quota)
}

func TestOrganizationWalletFundingRefundCreditsMemberStillInPinnedOrganization(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)

	funding := &OrganizationWalletFunding{memberId: 2, organizationId: 1}
	require.NoError(t, funding.PreConsume(25))
	require.NoError(t, funding.Refund())

	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, int64(1000), getOrganizationForBillingTest(t, 1).Quota)
}

func TestOrganizationWalletFundingRefundAfterRemovalDoesNotMintPersonalBalance(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)

	funding := &OrganizationWalletFunding{memberId: 2, organizationId: 1}
	require.NoError(t, funding.PreConsume(25))
	_, err := model.ClearOrganizationMembership(2, 1)
	require.NoError(t, err)
	// A negative settlement (actual usage below the pre-charge) after removal.
	require.NoError(t, funding.Settle(-10))

	require.Equal(t, 0, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, int64(985), getOrganizationForBillingTest(t, 1).Quota)
}

func TestOrganizationWalletFundingRollsBackMemberWhenOrganizationInsufficient(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", 1).Update("quota", 10).Error)

	funding := &OrganizationWalletFunding{memberId: 2, organizationId: 1}
	require.ErrorIs(t, funding.PreConsume(25), ErrInsufficientOrganizationWalletQuota)
	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, int64(10), getOrganizationForBillingTest(t, 1).Quota)
}

func TestOrganizationWalletBillingSettlesRefundToMemberLimitAndOrganizationWallet(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.NoError(t, session.Settle(10))

	require.Equal(t, 90, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, 1000, getUserQuotaForBillingTest(t, 1))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(990), org.Quota)
	require.Equal(t, int64(0), org.UsedQuota)
}

func TestOrganizationWalletBillingReserveIncreasesRetryPreConsume(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.NoError(t, session.Reserve(40))

	require.Equal(t, 40, session.GetPreConsumedQuota())
	require.Equal(t, 60, getUserQuotaForBillingTest(t, 2))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(960), org.Quota)

	session.Refund(newOrganizationBillingContext())
	require.Eventually(t, func() bool {
		org = getOrganizationForBillingTest(t, 1)
		return getUserQuotaForBillingTest(t, 2) == 100 && org.Quota == 1000
	}, time.Second, 10*time.Millisecond)
}

func TestOrganizationWalletBillingOwnerRequestUsesOrganizationWallet(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganization(t, 1, 1)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          1,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	require.Equal(t, 975, getUserQuotaForBillingTest(t, 1))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(975), org.Quota)
	require.Equal(t, int64(0), org.UsedQuota)
}

func TestOrganizationWalletBillingRejectsWhenOrganizationWalletInsufficient(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", 1).Update("quota", 10).Error)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, session)
	require.NotNil(t, apiErr)

	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, 1000, getUserQuotaForBillingTest(t, 1))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(10), org.Quota)
}

func TestOrganizationSubscriptionBillingPreConsumesSubscriptionAndOrganizationWallet(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	plan := &model.OrganizationSubscriptionPlan{
		OrganizationId: 1,
		Title:          "Team Plan",
		DurationUnit:   model.SubscriptionDurationMonth,
		DurationValue:  1,
		TotalAmount:    80,
		Enabled:        true,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	sub, err := model.CreateOrganizationUserSubscriptionFromPlan(1, 2, plan.Id, 1)
	require.NoError(t, err)

	relayInfo := &relaycommon.RelayInfo{
		RequestId:       "org-sub-req-1",
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.NotNil(t, session)

	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(975), org.Quota)

	var reloaded model.OrganizationUserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	require.Equal(t, int64(25), reloaded.AmountUsed)
	require.Equal(t, BillingSourceOrganizationSubscription, relayInfo.BillingSource)
	require.Equal(t, sub.Id, relayInfo.SubscriptionId)
}

func TestOrganizationSubscriptionBillingRejectsWhenPlanLimitInsufficient(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	plan := &model.OrganizationSubscriptionPlan{
		OrganizationId: 1,
		Title:          "Small Plan",
		DurationUnit:   model.SubscriptionDurationMonth,
		DurationValue:  1,
		TotalAmount:    10,
		Enabled:        true,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	_, err := model.CreateOrganizationUserSubscriptionFromPlan(1, 2, plan.Id, 1)
	require.NoError(t, err)

	relayInfo := &relaycommon.RelayInfo{
		RequestId:       "org-sub-req-2",
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, session)
	require.NotNil(t, apiErr)

	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(1000), org.Quota)
}

func TestOrganizationSubscriptionBillingSettlesRefundToSubscriptionAndOrganizationWallet(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	plan := &model.OrganizationSubscriptionPlan{
		OrganizationId: 1,
		Title:          "Team Plan",
		DurationUnit:   model.SubscriptionDurationMonth,
		DurationValue:  1,
		TotalAmount:    80,
		Enabled:        true,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	sub, err := model.CreateOrganizationUserSubscriptionFromPlan(1, 2, plan.Id, 1)
	require.NoError(t, err)

	relayInfo := &relaycommon.RelayInfo{
		RequestId:       "org-sub-settle-refund-req",
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.NoError(t, session.Settle(10))

	var reloaded model.OrganizationUserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	require.Equal(t, int64(10), reloaded.AmountUsed)
	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	org := getOrganizationForBillingTest(t, 1)
	require.Equal(t, int64(990), org.Quota)
}

func TestOrganizationSubscriptionBillingRefundRestoresSubscriptionAndOrganizationWallet(t *testing.T) {
	truncate(t)

	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	plan := &model.OrganizationSubscriptionPlan{
		OrganizationId: 1,
		Title:          "Team Plan",
		DurationUnit:   model.SubscriptionDurationMonth,
		DurationValue:  1,
		TotalAmount:    80,
		Enabled:        true,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	sub, err := model.CreateOrganizationUserSubscriptionFromPlan(1, 2, plan.Id, 1)
	require.NoError(t, err)

	relayInfo := &relaycommon.RelayInfo{
		RequestId:       "org-sub-refund-req",
		UserId:          2,
		OriginModelName: "test-model",
		IsPlayground:    true,
		ForcePreConsume: true,
	}

	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	session.Refund(newOrganizationBillingContext())

	require.Eventually(t, func() bool {
		var reloaded model.OrganizationUserSubscription
		if err := model.DB.First(&reloaded, sub.Id).Error; err != nil {
			return false
		}
		org := getOrganizationForBillingTest(t, 1)
		return reloaded.AmountUsed == 0 && org.Quota == 1000
	}, time.Second, 10*time.Millisecond)
	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
}

// createOrganizationPlanAndAssign creates a monthly organization plan with the
// given total and assigns it to the user.
func createOrganizationPlanAndAssign(t *testing.T, organizationId int, userId int, total int64) (*model.OrganizationUserSubscription, error) {
	t.Helper()
	plan := &model.OrganizationSubscriptionPlan{
		OrganizationId: organizationId,
		Title:          "p",
		DurationUnit:   model.SubscriptionDurationMonth,
		DurationValue:  1,
		Enabled:        true,
		TotalAmount:    total,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	return model.CreateOrganizationUserSubscriptionFromPlan(organizationId, userId, plan.Id, 0)
}

// Review Focus 1: an organization plan with remaining limit must still be
// rejected when the organization wallet cannot cover the request, without
// touching the member limit or the plan.
func TestOrganizationSubscriptionBillingRejectsWhenOrganizationWalletInsufficient(t *testing.T) {
	truncate(t)

	const orgID = 1
	seedOrganization(t, orgID, 30)
	// plan limit remains, organization wallet is empty
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", orgID).Update("quota", 0).Error)
	seedOrganizationUser(t, 30, "member", 5000, orgID, model.OrganizationRoleMember)
	created, err := createOrganizationPlanAndAssign(t, orgID, 30, 100000)
	require.NoError(t, err)
	require.NotNil(t, created)

	relayInfo := &relaycommon.RelayInfo{
		RequestId:       "org-sub-empty-wallet-req",
		UserId:          30,
		OriginModelName: "gpt-x",
		IsPlayground:    true,
		ForcePreConsume: true,
	}
	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 100)
	require.Nil(t, session)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	require.Contains(t, apiErr.Error(), "organization quota insufficient")

	var member model.User
	require.NoError(t, model.DB.First(&member, 30).Error)
	require.Equal(t, 5000, member.Quota, "member limit untouched")
	sub, err := model.GetActiveOrganizationUserSubscription(orgID, 30)
	require.NoError(t, err)
	require.EqualValues(t, 0, sub.AmountUsed, "plan untouched")
}

// Image quantity is known up front: an organization member's Reserve must
// fail instead of driving the member limit or organization wallet negative.
func TestOrganizationWalletReserveForImageRequestRejectsInsteadOfDebt(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", 1).Update("quota", 50).Error)

	relayInfo := &relaycommon.RelayInfo{
		UserId:            2,
		OriginModelName:   "test-image",
		IsPlayground:      true,
		ForcePreConsume:   true,
		ImageRequestCount: 10,
	}
	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.Equal(t, 75, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, int64(25), getOrganizationForBillingTest(t, 1).Quota)

	err := session.Reserve(250)
	require.Error(t, err)
	var reserveErr *types.NewAPIError
	require.True(t, errors.As(err, &reserveErr))
	require.Equal(t, http.StatusForbidden, reserveErr.StatusCode)
	require.Equal(t, 25, session.GetPreConsumedQuota())
	require.Equal(t, 75, getUserQuotaForBillingTest(t, 2), "member limit not driven into debt")
	require.Equal(t, int64(25), getOrganizationForBillingTest(t, 1).Quota, "organization wallet not driven into debt")

	// A reserve the organization wallet can cover still succeeds and is refundable.
	require.NoError(t, session.Reserve(45))
	require.Equal(t, 55, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, int64(5), getOrganizationForBillingTest(t, 1).Quota)
	session.Refund(newOrganizationBillingContext())
	require.Eventually(t, func() bool {
		return getUserQuotaForBillingTest(t, 2) == 100 && getOrganizationForBillingTest(t, 1).Quota == 50
	}, time.Second, 10*time.Millisecond)
}

func TestOrganizationSubscriptionReserveForImageRequestRejectsInsteadOfDebt(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 2)
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", 1).Update("quota", 50).Error)
	sub, err := createOrganizationPlanAndAssign(t, 1, 2, 1000)
	require.NoError(t, err)

	relayInfo := &relaycommon.RelayInfo{
		RequestId:         "org-sub-image-reserve-req",
		UserId:            2,
		OriginModelName:   "test-image",
		IsPlayground:      true,
		ForcePreConsume:   true,
		ImageRequestCount: 4,
	}
	session, apiErr := NewBillingSession(newOrganizationBillingContext(), relayInfo, 25)
	require.Nil(t, apiErr)
	require.Equal(t, int64(25), getOrganizationForBillingTest(t, 1).Quota)

	err = session.Reserve(100)
	require.Error(t, err)
	var reserveErr *types.NewAPIError
	require.True(t, errors.As(err, &reserveErr))
	require.Equal(t, http.StatusForbidden, reserveErr.StatusCode)
	require.Equal(t, int64(25), getOrganizationForBillingTest(t, 1).Quota, "organization wallet not driven into debt")
	var reloaded model.OrganizationUserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	require.Equal(t, int64(25), reloaded.AmountUsed, "plan delta undone when the organization wallet cannot cover it")
	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2), "plan members never touch the member limit")

	require.NoError(t, session.Reserve(45))
	require.Equal(t, int64(5), getOrganizationForBillingTest(t, 1).Quota)
	session.Refund(newOrganizationBillingContext())
	require.Eventually(t, func() bool {
		var after model.OrganizationUserSubscription
		if err := model.DB.First(&after, sub.Id).Error; err != nil {
			return false
		}
		return after.AmountUsed == 0 && getOrganizationForBillingTest(t, 1).Quota == 50
	}, time.Second, 10*time.Millisecond)
}

// Review finding 3: the plan-mode organization wallet pre-consume is atomic.
func TestOrganizationSubscriptionPreConsumeIsAtomicOnOrganizationWallet(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 2)
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", 1).Update("quota", 100).Error)
	sub, err := createOrganizationPlanAndAssign(t, 1, 2, 1000)
	require.NoError(t, err)

	first := &OrganizationSubscriptionFunding{requestId: "atomic-1", organizationId: 1, userId: 2, modelName: "m", amount: 60}
	require.NoError(t, first.PreConsume(60))
	second := &OrganizationSubscriptionFunding{requestId: "atomic-2", organizationId: 1, userId: 2, modelName: "m", amount: 60}
	require.ErrorIs(t, second.PreConsume(60), ErrInsufficientOrganizationWalletQuota)
	require.Equal(t, int64(0), second.preConsumed)

	require.Equal(t, int64(40), getOrganizationForBillingTest(t, 1).Quota)
	var reloaded model.OrganizationUserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	require.Equal(t, int64(60), reloaded.AmountUsed, "the second pre-consume's plan usage is refunded")
}

// Review M4: an organization wallet shortfall at pre-consume names the
// organization wallet, not the member's personal balance.
func TestOrganizationWalletShortfallNamesTheOrganizationWallet(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 2)
	require.NoError(t, model.DB.Model(&model.Organization{}).Where("id = ?", 1).Update("quota", 10).Error)
	_, err := createOrganizationPlanAndAssign(t, 1, 2, 1000)
	require.NoError(t, err)

	for _, funding := range []FundingSource{
		&OrganizationSubscriptionFunding{requestId: "m4-plan", organizationId: 1, userId: 2, modelName: "m", amount: 50},
		&OrganizationWalletFunding{memberId: 2, organizationId: 1},
	} {
		session := &BillingSession{relayInfo: &relaycommon.RelayInfo{UserId: 2, IsPlayground: true}, funding: funding}
		apiErr := session.preConsume(newOrganizationBillingContext(), 50)
		require.NotNil(t, apiErr, funding.Source())
		require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
		require.Contains(t, apiErr.Error(), "organization quota insufficient", funding.Source())
	}
	require.Equal(t, 100, getUserQuotaForBillingTest(t, 2))
	require.Equal(t, int64(10), getOrganizationForBillingTest(t, 1).Quota)
}

// A request that used more than the plan has left fills the plan, so the next
// request is refused instead of passing on a small pre-consume. The organization
// wallet pays for all of the usage. A reservation made while the request is
// still running keeps being refused beyond the plan.
func TestOrganizationSubscriptionSettlementCapsPlanAndChargesWalletInFull(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 1, "owner", 1000, 1, model.OrganizationRoleOwner)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	sub, err := createOrganizationPlanAndAssign(t, 1, 2, 80)
	require.NoError(t, err)
	planUsed := func() int64 {
		var reloaded model.OrganizationUserSubscription
		require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
		return reloaded.AmountUsed
	}
	newSession := func(requestId string, quota int) (*BillingSession, *relaycommon.RelayInfo, *types.NewAPIError) {
		info := &relaycommon.RelayInfo{RequestId: requestId, UserId: 2, OriginModelName: "test-model", IsPlayground: true, ForcePreConsume: true}
		session, apiErr := NewBillingSession(newOrganizationBillingContext(), info, quota)
		return session, info, apiErr
	}

	session, info, apiErr := newSession("org-sub-overrun", 10)
	require.Nil(t, apiErr)
	require.Error(t, session.Reserve(200), "a running request cannot reserve beyond the plan")
	assert.Equal(t, int64(10), planUsed())
	assert.Equal(t, int64(990), getOrganizationForBillingTest(t, 1).Quota)

	require.NoError(t, session.Settle(200))
	assert.Equal(t, int64(80), planUsed())
	assert.Equal(t, int64(70), info.SubscriptionPostDelta)
	assert.Equal(t, int64(800), getOrganizationForBillingTest(t, 1).Quota)

	_, _, apiErr = newSession("org-sub-after-overrun", 1)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Equal(t, int64(800), getOrganizationForBillingTest(t, 1).Quota)
}

func TestTaskOrganizationSubscriptionOverrunCapsPlan(t *testing.T) {
	truncate(t)
	seedOrganizationUser(t, 2, "member", 100, 1, model.OrganizationRoleMember)
	seedOrganization(t, 1, 1)
	sub, err := createOrganizationPlanAndAssign(t, 1, 2, 80)
	require.NoError(t, err)
	task := &model.Task{UserId: 2, PrivateData: model.TaskPrivateData{
		BillingSource: BillingSourceOrganizationSubscription, SubscriptionId: sub.Id, OrganizationId: 1,
	}}

	handled, err := taskAdjustOrganizationFunding(task, 150)
	require.True(t, handled)
	require.NoError(t, err)
	var reloaded model.OrganizationUserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.Equal(t, int64(80), reloaded.AmountUsed)
	assert.Equal(t, int64(850), getOrganizationForBillingTest(t, 1).Quota)
}
