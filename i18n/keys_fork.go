package i18n

// fork: O3 — organization billing errors returned to AI clients (relay and
// legacy Midjourney); see service/organization_relay_errors_fork.go.
const (
	MsgOrganizationDisabled                   = "organization.disabled"
	MsgOrganizationMemberSuspended            = "organization.member_suspended"
	MsgOrganizationWalletInsufficient         = "organization.wallet_insufficient"
	MsgOrganizationMemberQuotaInsufficient    = "organization.member_quota_insufficient"
	MsgOrganizationMjPlanUnsupported          = "organization.mj_plan_unsupported"
	MsgOrganizationQuotaInsufficient          = "organization.quota_insufficient"
	MsgOrganizationQuotaInsufficientRemaining = "organization.quota_insufficient_remaining"
	MsgOrganizationPreChargeInsufficient      = "organization.pre_charge_insufficient"
	MsgOrganizationWalletReserveInsufficient  = "organization.wallet_reserve_insufficient"
)

// fork: O14 — image concurrency limit; see service/image_concurrency_fork.go.
const (
	MsgImageConcurrencyLimitExceeded = "image.concurrency_limit_exceeded"
	MsgImageCountExceedsLimit        = "image.count_exceeds_limit"
	MsgImageEditBodyTooLarge         = "image.edit_body_too_large"
)
