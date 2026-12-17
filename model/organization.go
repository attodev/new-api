package model

// fork: O3 — organizations. Hooks: model/user.go (OrganizationId/OrganizationRole, OrganizationMemberStatus/OrganizationRemark), model/main.go (MigrateForkOrganizationTables).

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	OrganizationStatusEnabled  = 1
	OrganizationStatusDisabled = 2
)

const (
	OrganizationRoleMember = "member"
	OrganizationRoleAdmin  = "admin"
	OrganizationRoleOwner  = "owner"
)

type Organization struct {
	Id          int    `json:"id"`
	Name        string `json:"name" gorm:"type:varchar(64);not null;uniqueIndex" validate:"max=64"`
	Description string `json:"description,omitempty" gorm:"type:varchar(255)" validate:"max=255"`
	OwnerUserId int    `json:"owner_user_id" gorm:"column:owner_user_id;index"`
	Quota       int64  `json:"quota" gorm:"type:bigint;default:0"`
	UsedQuota   int64  `json:"used_quota" gorm:"type:bigint;default:0;column:used_quota"`
	Status      int    `json:"status" gorm:"type:int;default:1"`
	CreatedAt   int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt   int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

// ErrOrganizationDisabled is returned wherever a disabled organization would
// otherwise be used: relay billing, organization top-ups and organization
// admin mutations. Root manages disabled organizations normally.
var ErrOrganizationDisabled = common.NewMessage("organization is disabled")

// GetOrganizationStatus reads only the status column.
func GetOrganizationStatus(organizationId int) (int, error) {
	var org Organization
	if err := DB.Select("status").Where("id = ?", organizationId).First(&org).Error; err != nil {
		return 0, err
	}
	return org.Status, nil
}

// RequireActiveOrganization returns ErrOrganizationDisabled unless the
// organization is enabled.
func RequireActiveOrganization(organizationId int) error {
	status, err := GetOrganizationStatus(organizationId)
	if err != nil {
		return err
	}
	if status != OrganizationStatusEnabled {
		return ErrOrganizationDisabled
	}
	return nil
}

// IsUserOrganizationDisabled reports whether the user belongs to an
// organization that exists and is not enabled. Users without an organization
// (or whose organization row is gone) are not affected.
func IsUserOrganizationDisabled(userId int) (bool, error) {
	organizationId, err := GetUserOrganizationId(userId)
	if err != nil || organizationId <= 0 {
		return false, err
	}
	return IsOrganizationDisabled(organizationId)
}

// IsOrganizationDisabled reports whether the organization is not enabled; a
// missing organization row is not "disabled" (same as IsUserOrganizationDisabled).
func IsOrganizationDisabled(organizationId int) (bool, error) {
	if organizationId <= 0 {
		return false, nil
	}
	status, err := GetOrganizationStatus(organizationId)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status != OrganizationStatusEnabled, nil
}

func IsValidOrganizationRole(role string) bool {
	return role == OrganizationRoleMember || role == OrganizationRoleAdmin || role == OrganizationRoleOwner
}

func HasOrganizationAdminRole(role string) bool {
	return role == OrganizationRoleAdmin || role == OrganizationRoleOwner
}

func HasOrganizationOwnerRole(role string) bool {
	return role == OrganizationRoleOwner
}

func GetOrganizationOwnerUserId(organizationId int) (int, error) {
	if organizationId <= 0 {
		return 0, nil
	}

	var ownerUserId int
	err := DB.Model(&Organization{}).
		Where("id = ?", organizationId).
		Select("owner_user_id").
		First(&ownerUserId).Error
	if err != nil {
		return 0, err
	}
	return ownerUserId, nil
}

func GetOrganizationQuota(organizationId int) (int64, error) {
	if organizationId <= 0 {
		return 0, nil
	}

	var quota int64
	err := DB.Model(&Organization{}).
		Where("id = ?", organizationId).
		Select("quota").
		First(&quota).Error
	return quota, err
}

func IncreaseOrganizationQuota(organizationId int, quota int64) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if organizationId <= 0 || quota == 0 {
		return nil
	}
	// Like increaseUserQuota, this deliberately does NOT enforce common.MaxWalletQuota:
	// its callers are subscription and wallet refund paths, and a refund that
	// cannot be applied destroys quota the organization already paid for. The
	// ceiling is enforced where new quota enters instead -- CreditTopUpTarget for
	// payments, request validation for admin writes.
	return DB.Model(&Organization{}).
		Where("id = ?", organizationId).
		Update("quota", gorm.Expr("quota + ?", quota)).Error
}

func DecreaseOrganizationQuota(organizationId int, quota int64) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if organizationId <= 0 || quota == 0 {
		return nil
	}
	return DB.Model(&Organization{}).
		Where("id = ?", organizationId).
		Update("quota", gorm.Expr("quota - ?", quota)).Error
}

// TryReserveOrganizationQuota atomically deducts a shared organization wallet
// only when the full amount is available.
func TryReserveOrganizationQuota(organizationId int, quota int64) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if organizationId <= 0 || quota == 0 {
		return true, nil
	}
	result := DB.Model(&Organization{}).
		Where("id = ? AND quota >= ?", organizationId, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	return result.RowsAffected == 1, result.Error
}

// IncreaseOrganizationMemberQuota refunds quota to a member limit only while
// the user is still a member of organizationId. Removal zeroes users.quota so
// the cap never becomes personal money; a refund that arrives after removal
// must not undo that. credited=false (and no write) when the user has left.
func IncreaseOrganizationMemberQuota(userId int, organizationId int, quota int) (credited bool, err error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if userId <= 0 || organizationId <= 0 {
		return false, errors.New("invalid organization member")
	}
	if quota == 0 {
		return true, nil
	}
	result := DB.Model(&User{}).
		Where("id = ? AND organization_id = ?", userId, organizationId).
		Update("quota", gorm.Expr("quota + ?", quota))
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	syncOrganizationMemberQuotaCache(userId, int64(quota))
	return true, nil
}

// syncOrganizationMemberQuotaCache applies a committed member limit change to
// the cached balance. The hash must not be deleted instead: in batch mode it
// holds charges the database does not have yet, and a reload would forget them.
func syncOrganizationMemberQuotaCache(userId int, delta int64) {
	if delta == 0 {
		return
	}
	if err := cacheIncrUserQuota(userId, delta); err != nil {
		common.SysLog(common.LogText("failed to sync organization member limit to user quota cache (userId=%d): %s", userId, err.Error()))
	}
}

func UpdateOrganizationUsedQuota(organizationId int, quota int64) error {
	if organizationId <= 0 || quota == 0 {
		return nil
	}
	return DB.Model(&Organization{}).
		Where("id = ?", organizationId).
		Update("used_quota", gorm.Expr("used_quota + ?", quota)).Error
}

func CreateOrganization(name string, description string, ownerUserId int, quota ...int64) (*Organization, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || ownerUserId <= 0 {
		return nil, errors.New("invalid organization parameters")
	}
	var initialQuota int64
	if len(quota) > 0 {
		initialQuota = quota[0]
	}
	if initialQuota < 0 {
		return nil, errors.New("quota cannot be negative")
	}

	org := &Organization{
		Name:        name,
		Description: description,
		OwnerUserId: ownerUserId,
		Quota:       initialQuota,
		Status:      OrganizationStatusEnabled,
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var owner User
		if err := lockForUpdate(tx).Where("id = ?", ownerUserId).First(&owner).Error; err != nil {
			return err
		}
		if owner.OrganizationId > 0 {
			return common.NewMessage("user already belongs to an organization")
		}
		if err := tx.Create(org).Error; err != nil {
			return err
		}
		return tx.Model(&User{}).
			Where("id = ?", ownerUserId).
			Updates(map[string]interface{}{
				"organization_id":   org.Id,
				"organization_role": OrganizationRoleOwner,
			}).Error
	})
	if err != nil {
		return nil, err
	}
	return org, nil
}

// ErrOrganizationAssignHasPersonalBalance refuses to pull a user into an
// organization while the user still owns personal value (spec §9 decision 6):
// inside an organization users.quota becomes an allowance the organization
// admins control, so joining must not hand them someone's own balance —
// pending affiliate earnings (aff_quota) included — and so must a personal
// top-up or subscription order still pending at a payment provider, which
// would otherwise settle into the organization allowance after joining.
var ErrOrganizationAssignHasPersonalBalance = common.NewMessage("user still has a personal balance, affiliate balance, subscription or pending orders; it must be cleared before joining an organization")

// AssignUserToOrganization serializes membership changes on the user row.
// Cross-organization transfers are deliberately rejected; they require a
// separate owner/organization lifecycle. A user joining from outside must have
// no personal balance, no affiliate balance and no active personal subscription.
func AssignUserToOrganization(userID, organizationID int, organizationRole string) error {
	return assignUserToOrganization(userID, organizationID, organizationRole, true)
}

// OrganizationMemberFieldsError marks the member-field write (member_status,
// organization_remark) of AssignUserToOrganizationWithMemberFields as the step
// that failed, so callers can report it apart from an assignment refusal.
type OrganizationMemberFieldsError struct{ Err error }

func (e *OrganizationMemberFieldsError) Error() string { return e.Err.Error() }
func (e *OrganizationMemberFieldsError) Unwrap() error { return e.Err }

// AssignUserToOrganizationWithMemberFields is AssignUserToOrganization (with the
// personal-balance refusal) plus the member-field write in one transaction
// (Excel import of an existing unaffiliated user): a failed field write rolls
// the join back, so the user never joins without the sheet's status or note.
func AssignUserToOrganizationWithMemberFields(userID, organizationID int, organizationRole string, memberFields map[string]interface{}) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := assignUserToOrganizationTx(tx, userID, organizationID, organizationRole, true); err != nil {
			return err
		}
		if err := updateOrganizationMemberFieldsTx(tx, userID, organizationID, memberFields); err != nil {
			return &OrganizationMemberFieldsError{Err: err}
		}
		return nil
	})
}

// CreateUserInOrganization inserts a new account, assigns it to the
// organization and writes its organization member fields (member_status,
// organization_remark; may be empty) in one transaction (Excel import), so a
// failed assignment or field write (disabled organization, invalid role) leaves
// no orphan or half-created member behind. Nobody else owns the new account's
// sign-up bonus, so the personal-balance refusal does not apply. The
// post-insert work (sidebar defaults, sign-up bonus log) runs after commit.
func CreateUserInOrganization(user *User, organizationId int, organizationRole string, memberFields map[string]interface{}) error {
	if user == nil || organizationId <= 0 || !IsValidOrganizationRole(organizationRole) {
		return errors.New("invalid organization assignment")
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := user.InsertWithTx(tx, 0); err != nil {
			return err
		}
		if err := assignUserToOrganizationTx(tx, user.Id, organizationId, organizationRole, false); err != nil {
			return fmt.Errorf("failed to set org membership: %w", err)
		}
		if err := updateOrganizationMemberFieldsTx(tx, user.Id, organizationId, memberFields); err != nil {
			return fmt.Errorf("failed to set member status or note: %w", err)
		}
		return nil
	}); err != nil {
		user.Id = 0
		return err
	}
	user.FinishInsert(0)
	return nil
}

func assignUserToOrganization(userID, organizationID int, organizationRole string, requireClearedBalance bool) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		return assignUserToOrganizationTx(tx, userID, organizationID, organizationRole, requireClearedBalance)
	})
}

func assignUserToOrganizationTx(tx *gorm.DB, userID, organizationID int, organizationRole string, requireClearedBalance bool) error {
	if userID <= 0 || organizationID <= 0 || !IsValidOrganizationRole(organizationRole) {
		return errors.New("invalid organization assignment")
	}
	var user User
	if err := lockForUpdate(tx).Where("id = ?", userID).First(&user).Error; err != nil {
		return err
	}
	if user.OrganizationId != 0 && user.OrganizationId != organizationID {
		return common.NewMessage("user belongs to another organization")
	}
	if requireClearedBalance && user.OrganizationId == 0 { // joining from outside: personal balance must be clear
		if user.Quota > 0 || user.AffQuota > 0 {
			return ErrOrganizationAssignHasPersonalBalance
		}
		active, err := hasActiveUserSubscriptionTx(tx, userID)
		if err != nil {
			return err
		}
		if active {
			return ErrOrganizationAssignHasPersonalBalance
		}
		pending, err := hasPendingPersonalOrderTx(tx, userID)
		if err != nil {
			return err
		}
		if pending {
			return ErrOrganizationAssignHasPersonalBalance
		}
	}
	var organization Organization
	if err := lockForUpdate(tx).Select("id", "status").Where("id = ?", organizationID).First(&organization).Error; err != nil {
		return err
	}
	if organization.Status != OrganizationStatusEnabled {
		return common.NewMessage("organization is not active")
	}
	result := tx.Model(&User{}).
		Where("id = ? AND organization_id = ?", userID, user.OrganizationId).
		Updates(map[string]interface{}{
			"organization_id":   organizationID,
			"organization_role": organizationRole,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return common.NewMessage("organization membership changed concurrently")
	}
	return nil
}

// hasActiveUserSubscriptionTx is HasActiveUserSubscription (model/subscription.go)
// inside tx.
func hasActiveUserSubscriptionTx(tx *gorm.DB, userID int) (bool, error) {
	var count int64
	if err := tx.Model(&UserSubscription{}).
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", common.GetTimestamp()).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// hasPendingPersonalOrderTx reports a pending personal top-up (any target other
// than an organization wallet, matching TopUp.EffectiveTargetType) or a pending
// subscription order (always personal). Settlement credits pending orders
// without re-checking membership, so such an order must not outlive the join.
func hasPendingPersonalOrderTx(tx *gorm.DB, userID int) (bool, error) {
	var count int64
	if err := tx.Model(&TopUp{}).
		Where("user_id = ? AND status = ? AND (target_type IS NULL OR target_type <> ?)",
			userID, common.TopUpStatusPending, TopUpTargetTypeOrganization).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := tx.Model(&SubscriptionOrder{}).
		Where("user_id = ? AND status = ?", userID, common.TopUpStatusPending).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func CanManageOrganizationTarget(actor User, target User) bool {
	if actor.OrganizationId == 0 || target.OrganizationId == 0 {
		return false
	}
	if actor.OrganizationId != target.OrganizationId {
		return false
	}
	if !HasOrganizationAdminRole(actor.OrganizationRole) {
		return false
	}
	if target.Role >= common.RoleAdminUser {
		return false
	}
	return true
}

// UpdateOrganizationFields applies organization updates under a row lock.
func UpdateOrganizationFields(id int, updates map[string]interface{}) error {
	if id <= 0 {
		return common.NewMessage("invalid organization id")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var org Organization
		if err := lockForUpdate(tx).Where("id = ?", id).First(&org).Error; err != nil {
			return err
		}
		return tx.Model(&org).Updates(updates).Error
	})
}

var errOrganizationDeleteOwnerChanged = errors.New("organization owner changed during deletion")

func DeleteOrganization(id int) error {
	_, _, err := DeleteOrganizationClearingOwner(id)
	return err
}

// DeleteOrganizationClearingOwner deletes an organization without members and
// returns the owner whose membership (and member quota) was cleared, with that
// owner's quota before it was zeroed. ownerUserId is 0 when no owner row was
// cleared.
func DeleteOrganizationClearingOwner(id int) (ownerUserId int, ownerPreviousQuota int, err error) {
	if id <= 0 {
		return 0, 0, common.NewMessage("invalid organization id")
	}
	// Reading the owner before taking locks is safe only when it is verified
	// again under the organization lock. If an owner transfer wins that race,
	// roll back and retry from the new owner instead of ever taking a user lock
	// after the organization lock. This keeps organization deletion compatible
	// with checkout/settlement's owner -> organization -> order sequence.
	for attempt := 0; attempt < 3; attempt++ {
		err := DB.Transaction(func(tx *gorm.DB) error {
			var reference Organization
			if err := tx.Select("owner_user_id").Where("id = ?", id).First(&reference).Error; err != nil {
				return err
			}
			if reference.OwnerUserId > 0 {
				var owner User
				err := lockForUpdate(tx.Unscoped()).
					Select("id").Where("id = ?", reference.OwnerUserId).First(&owner).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}

			var org Organization
			if err := lockForUpdate(tx).Where("id = ?", id).First(&org).Error; err != nil {
				return err
			}
			if org.OwnerUserId != reference.OwnerUserId {
				return errOrganizationDeleteOwnerChanged
			}

			// 2. Check for non-owner active members
			var memberCount int64
			if err := tx.Model(&User{}).
				Where("organization_id = ? AND deleted_at IS NULL AND id != ?", id, org.OwnerUserId).
				Count(&memberCount).Error; err != nil {
				return err
			}
			if memberCount > 0 {
				return common.NewMessage("organization has {{count}} non-owner members, remove them first", map[string]any{"count": memberCount})
			}

			// A pending organization top-up would settle into a deleted wallet
			// ("organization not found") and strand a paid order.
			var pendingTopUps int64
			if err := tx.Model(&TopUp{}).
				Where("target_type = ? AND target_id = ? AND status = ?", TopUpTargetTypeOrganization, id, common.TopUpStatusPending).
				Count(&pendingTopUps).Error; err != nil {
				return err
			}
			if pendingTopUps > 0 {
				return common.NewMessage("organization has {{count}} pending top-up orders, wait for them to settle or expire first", map[string]any{"count": pendingTopUps})
			}

			// 2. Delete user subscriptions
			if err := tx.Where("organization_id = ?", id).
				Delete(&OrganizationUserSubscription{}).Error; err != nil {
				return err
			}

			// 3. Delete subscription plans
			if err := tx.Where("organization_id = ?", id).
				Delete(&OrganizationSubscriptionPlan{}).Error; err != nil {
				return err
			}

			// 4. Clear org membership from remaining users (owner). The owner row
			// was locked before the organization, so this write cannot invert a
			// concurrent checkout, recovery, or user-deletion lifecycle.
			// The owner leaves through clearOrganizationMembershipTx so the member
			// quota cap does not survive as a personal balance.
			ownerUserId, ownerPreviousQuota = 0, 0
			if org.OwnerUserId > 0 {
				previousQuota, err := clearOrganizationMembershipTx(tx, org.OwnerUserId, id)
				switch {
				case err == nil:
					ownerUserId, ownerPreviousQuota = org.OwnerUserId, previousQuota
				case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, ErrOrganizationMembershipChanged):
					// A deleted owner row, or an owner no longer in this organization,
					// has no membership here to clear.
				default:
					return err
				}
			}
			// Use Select to force-update zero-value fields that GORM might otherwise skip.
			if err := tx.Model(&User{}).
				Select("organization_id", "organization_role", "organization_member_status", "organization_remark").
				Where("organization_id = ?", id).
				Updates(User{OrganizationId: 0, OrganizationRole: "", OrganizationMemberStatus: OrganizationMemberStatusActive}).Error; err != nil {
				return err
			}

			// 5. Delete the organization
			result := tx.Where("id = ?", id).Delete(&Organization{})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return gorm.ErrRecordNotFound
			}

			return nil
		})
		if !errors.Is(err, errOrganizationDeleteOwnerChanged) {
			if err != nil {
				return 0, 0, err
			}
			return ownerUserId, ownerPreviousQuota, nil
		}
	}
	return 0, 0, common.NewMessage("organization owner changed concurrently, retry deletion")
}

// ErrOrganizationMembershipChanged reports that the user is no longer a member
// of the organization a membership clear was scoped to.
var ErrOrganizationMembershipChanged = common.NewMessage("user is no longer a member of this organization")

// ClearOrganizationMembership removes a user from organizationId and zeroes
// users.quota in the same transaction: inside an organization the user quota is
// the member spending cap set by organization admins, so it must not survive as
// a personal balance once the user leaves. The clear is scoped to
// organizationId; ErrOrganizationMembershipChanged is returned (and nothing is
// written) when the user has meanwhile left or joined another organization.
// Returns the quota before clearing.
func ClearOrganizationMembership(userId int, organizationId int) (previousQuota int, err error) {
	if userId <= 0 || organizationId <= 0 {
		return 0, errors.New("invalid organization member")
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var clearErr error
		previousQuota, clearErr = clearOrganizationMembershipTx(tx, userId, organizationId)
		return clearErr
	})
	if err != nil {
		return 0, err
	}
	return previousQuota, nil
}

// clearOrganizationMembershipTx locks the user and clears organization_id,
// organization_role, quota and the organization-scoped member status/note with an UPDATE scoped to organizationId. It
// returns ErrOrganizationMembershipChanged when no row matched.
func clearOrganizationMembershipTx(tx *gorm.DB, userId int, organizationId int) (previousQuota int, err error) {
	var user User
	if err := lockForUpdate(tx).Select("id", "quota", "organization_id").Where("id = ?", userId).First(&user).Error; err != nil {
		return 0, err
	}
	result := tx.Model(&User{}).
		Where("id = ? AND organization_id = ?", userId, organizationId).
		Updates(map[string]interface{}{
			"organization_id":            0,
			"organization_role":          "",
			"quota":                      0,
			"organization_member_status": OrganizationMemberStatusActive,
			"organization_remark":        "",
		})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 0 {
		return 0, ErrOrganizationMembershipChanged
	}
	// The member's organization plan ends with the membership; a later
	// re-assignment must not silently resume it.
	if _, _, err := cancelActiveOrganizationUserSubscriptionsTx(tx, organizationId, userId); err != nil {
		return 0, err
	}
	return user.Quota, nil
}

// SetOrganizationMemberQuota writes a member limit as one absolute value
// (the import's cap column), scoped to the organization; it never derives the
// value from an earlier read, so concurrent spend cannot skew it.
func SetOrganizationMemberQuota(userId int, organizationId int, quota int) error {
	if userId <= 0 || organizationId <= 0 {
		return errors.New("invalid organization member")
	}
	if err := common.ValidateWalletQuota(quota); err != nil {
		return err
	}
	err := UpdateOrganizationMemberFields(userId, organizationId, map[string]any{"quota": quota})
	if errors.Is(err, ErrOrganizationMembershipChanged) {
		return nil // not a member (anymore): nothing to write
	}
	return err
}
