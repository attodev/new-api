package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ImageConcurrencyLimit admits an image generation or edit only while the
// process has free image slots, and caps the body of an edit. fork: O14. It
// runs before anything reads the body, so a rejected upload never reaches
// memory. See service.ImageSlotLimiter for the slot accounting.
func ImageConcurrencyLimit() gin.HandlerFunc {
	return imageConcurrencyLimit(service.DefaultImageSlotLimiter())
}

func imageConcurrencyLimit(limiter *service.ImageSlotLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		edit := strings.HasSuffix(c.Request.URL.Path, "/images/edits")
		if maxBytes := limiter.EditMaxBodyBytes(); edit && maxBytes > 0 {
			if c.Request.ContentLength > maxBytes {
				message := i18n.T(c, i18n.MsgImageEditBodyTooLarge, map[string]any{"MaxMB": maxBytes >> 20})
				abortWithOpenAiMessage(c, http.StatusRequestEntityTooLarge, message, service.ErrorCodeImageEditBodyTooLarge)
				return
			}
			// A body without a declared length is cut off while it is read.
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}

		if !limiter.Acquire(c, edit) {
			c.Header("Retry-After", service.ImageConcurrencyRetryAfterSeconds)
			abortWithOpenAiMessage(c, http.StatusTooManyRequests, i18n.T(c, i18n.MsgImageConcurrencyLimitExceeded), service.ErrorCodeImageConcurrencyLimitExceeded)
			return
		}
		defer service.ReleaseImageSlots(c)
		c.Next()
	}
}
