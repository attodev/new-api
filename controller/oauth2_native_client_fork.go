// fork: O13 — authorize for the secret-less native desktop client: PKCE-only, loopback redirect, explicit confirmation step.

package controller

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/oidc"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const nativeDeviceNameRunes = 64

// oauth2AuthorizeNative handles /api/oauth2/authorize for the native client.
// It is independent of oauth2.enabled and does not require an email. The
// first call (confirmed=false) only describes who is about to be signed in;
// the code is issued once the page repeats the request with confirmed=true.
func oauth2AuthorizeNative(c *gin.Context, req *oauth2AuthorizeRequest) {
	ip := c.ClientIP()
	hardReject := func(code string) {
		logger.LogWarn(c, "oidc: native authorize rejected (%s) ip=%s", code, ip)
		oidcPageError(c, code, oidcInvalidRequestMessage)
	}
	redirectReject := func(code string) {
		logger.LogWarn(c, "oidc: native authorize rejected (%s) ip=%s", code, ip)
		c.JSON(http.StatusOK, gin.H{"success": false, "error": code, "data": gin.H{"redirect_url": appendQuery(req.RedirectURI, nativeErrorQuery(code, req.State))}})
	}

	if !oidc.NativeClientEnabled() {
		hardReject("invalid_client")
		return
	}
	if !oidc.ValidNativeRedirectURI(req.RedirectURI) {
		hardReject("invalid_redirect_uri")
		return
	}
	if req.ResponseType != "code" {
		redirectReject("unsupported_response_type")
		return
	}
	if !common.StringsContains(strings.Fields(req.Scope), "openid") {
		redirectReject("invalid_scope")
		return
	}
	if req.CodeChallenge == "" || req.CodeChallengeMethod != "S256" {
		redirectReject("invalid_request")
		return
	}

	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			redirectReject("access_denied")
			return
		}
		common.ApiError(c, err)
		return
	}
	if user.Status != common.UserStatusEnabled {
		redirectReject("access_denied")
		return
	}

	deviceName := req.DeviceName
	if r := []rune(deviceName); len(r) > nativeDeviceNameRunes {
		deviceName = string(r[:nativeDeviceNameRunes])
	}

	if !req.Confirmed {
		common.ApiSuccess(c, gin.H{
			"needs_confirmation": true,
			"username":           user.Username,
			"device_name":        deviceName,
			"cancel_url":         appendQuery(req.RedirectURI, nativeErrorQuery("access_denied", req.State)),
		})
		return
	}

	code, err := oidc.IssueCode(oidc.AuthCode{
		UserId: user.Id, ClientId: req.ClientId, RedirectURI: req.RedirectURI,
		Nonce: req.Nonce, Scope: req.Scope,
		CodeChallenge: req.CodeChallenge, CodeChallengeMethod: req.CodeChallengeMethod,
		AuthTime: common.GetTimestamp(), DeviceName: deviceName,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	q := url.Values{"code": {code}}
	if req.State != "" {
		q.Set("state", req.State)
	}
	common.ApiSuccess(c, gin.H{"redirect_url": appendQuery(req.RedirectURI, q)})
}

func nativeErrorQuery(code, state string) url.Values {
	q := url.Values{"error": {code}}
	if state != "" {
		q.Set("state", state)
	}
	return q
}
