package service

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	ErrorCodeImageConcurrencyLimitExceeded types.ErrorCode = "image_concurrency_limit_exceeded"
	ErrorCodeImageCountExceedsLimit        types.ErrorCode = "image_count_exceeds_limit"
	ErrorCodeImageEditBodyTooLarge         types.ErrorCode = "image_edit_body_too_large"

	// ImageConcurrencyRetryAfterSeconds is sent with a concurrency rejection.
	ImageConcurrencyRetryAfterSeconds = "5"

	imageSlotLeaseKey = "fork_image_slot_lease"
)

// ImageSlotLimiter bounds the images this process handles at once. fork: O14.
// The gateway holds an image response in memory whole, and an edit also holds
// its uploads for as long as the upstream takes, so the number in flight, not
// the arrival rate, decides memory. A generation occupies one slot per image;
// an edit occupies editExtra more for its input.
type ImageSlotLimiter struct {
	limit        int64
	editExtra    int64
	editMaxBytes int64
	inUse        atomic.Int64
}

type imageSlotLease struct {
	limiter *ImageSlotLimiter
	slots   int64
	edit    bool
}

// NewImageSlotLimiter builds a limiter. limit 0 disables the slot limit and
// editMaxBodyMB 0 disables the edit body limit.
func NewImageSlotLimiter(limit, editExtra, editMaxBodyMB int) *ImageSlotLimiter {
	return &ImageSlotLimiter{
		limit:        int64(max(limit, 0)),
		editExtra:    int64(max(editExtra, 0)),
		editMaxBytes: int64(max(editMaxBodyMB, 0)) << 20,
	}
}

// DefaultImageSlotLimiter is configured by IMAGE_CONCURRENCY_LIMIT (default
// 20), IMAGE_EDIT_SLOT_EXTRA (default 3) and IMAGE_EDIT_MAX_BODY_MB (default 20).
var DefaultImageSlotLimiter = sync.OnceValue(func() *ImageSlotLimiter {
	return NewImageSlotLimiter(
		common.GetEnvOrDefault("IMAGE_CONCURRENCY_LIMIT", 20),
		common.GetEnvOrDefault("IMAGE_EDIT_SLOT_EXTRA", 3),
		common.GetEnvOrDefault("IMAGE_EDIT_MAX_BODY_MB", 20),
	)
})

// EditMaxBodyBytes is the largest edit request body accepted; 0 means no limit.
func (l *ImageSlotLimiter) EditMaxBodyBytes() int64 {
	return l.editMaxBytes
}

// InUse reports the slots currently occupied.
func (l *ImageSlotLimiter) InUse() int64 {
	return l.inUse.Load()
}

// Acquire takes the slots of a one-image request before its body is read and
// records them on c. It reports false when the limiter is full.
func (l *ImageSlotLimiter) Acquire(c *gin.Context, edit bool) bool {
	if l.limit == 0 {
		return true
	}
	slots := int64(1)
	if edit {
		slots += l.editExtra
	}
	if !l.tryAdd(slots) {
		return false
	}
	c.Set(imageSlotLeaseKey, &imageSlotLease{limiter: l, slots: slots, edit: edit})
	return true
}

func (l *ImageSlotLimiter) tryAdd(slots int64) bool {
	for {
		current := l.inUse.Load()
		if current+slots > l.limit {
			return false
		}
		if l.inUse.CompareAndSwap(current, current+slots) {
			return true
		}
	}
}

// ReleaseImageSlots returns every slot the request holds.
func ReleaseImageSlots(c *gin.Context) {
	lease, ok := common.GetContextKeyType[*imageSlotLease](c, imageSlotLeaseKey)
	if !ok || lease == nil {
		return
	}
	lease.limiter.inUse.Add(-lease.slots)
	lease.slots = 0
	c.Set(imageSlotLeaseKey, nil)
}

// ReserveImageSlots grows the request's slots to cover imageCount images once
// the request is parsed. Retries of one request call it again and change
// nothing. A request admitted without slots (limit off, or a route outside the
// limiter) passes untouched.
func ReserveImageSlots(c *gin.Context, imageCount int) *types.NewAPIError {
	lease, ok := common.GetContextKeyType[*imageSlotLease](c, imageSlotLeaseKey)
	if !ok || lease == nil {
		return nil
	}
	limiter := lease.limiter
	target := int64(imageCount)
	if lease.edit {
		target += limiter.editExtra
	}
	if target > limiter.limit {
		message := i18n.T(c, i18n.MsgImageCountExceedsLimit, map[string]any{"Max": limiter.limit})
		return types.NewErrorWithStatusCode(errors.New(message), ErrorCodeImageCountExceedsLimit, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	extra := target - lease.slots
	if extra <= 0 {
		return nil
	}
	if !limiter.tryAdd(extra) {
		c.Header("Retry-After", ImageConcurrencyRetryAfterSeconds)
		message := i18n.T(c, i18n.MsgImageConcurrencyLimitExceeded)
		return types.NewErrorWithStatusCode(errors.New(message), ErrorCodeImageConcurrencyLimitExceeded, http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
	}
	lease.slots = target
	return nil
}
