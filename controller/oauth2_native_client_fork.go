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
	"github.com/QuantumNous/new-api/service/openwebui"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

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
	if req.CodeChallengeMethod != "S256" || !validPKCEChallenge(req.CodeChallenge) {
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

	deviceName := oidc.SanitizeDeviceName(req.DeviceName)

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

// validPKCEChallenge accepts 43-128 base64url characters (RFC 7636 §4.2; an
// S256 challenge is exactly 43).
func validPKCEChallenge(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		b := v[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

func nativeErrorQuery(code, state string) url.Values {
	q := url.Values{"error": {code}}
	if state != "" {
		q.Set("state", state)
	}
	return q
}

// oauth2TokenNative handles /oauth2/token for the native client: a secret-less
// PKCE exchange whose response carries the user's API key. The PKCE verifier
// is the only proof of possession, so every refusal before ConsumeCode must
// not reveal anything, and the key is never logged.
func oauth2TokenNative(c *gin.Context) {
	if !oidc.NativeClientEnabled() {
		tokenError(c, http.StatusUnauthorized, "invalid_client", "native client is not enabled")
		return
	}
	if c.PostForm("grant_type") != "authorization_code" {
		tokenError(c, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code is supported")
		return
	}
	// The code was stored with the raw client_id the client sent at authorize.
	clientId := c.PostForm("client_id")
	ac, err := oidc.ConsumeCode(c.PostForm("code"), clientId, c.PostForm("redirect_uri"), c.PostForm("code_verifier"))
	if err != nil {
		if errors.Is(err, oidc.ErrInvalidGrant) {
			logger.LogWarn(c, "oidc: native token rejected (invalid_grant) ip=%s", c.ClientIP())
			tokenError(c, http.StatusBadRequest, "invalid_grant", "authorization code is invalid, expired or already used")
			return
		}
		logger.LogError(c, "oidc: native token: "+err.Error())
		tokenError(c, http.StatusInternalServerError, "server_error", "temporary failure")
		return
	}
	user, err := model.GetUserById(ac.UserId, false)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		logger.LogError(c, "oidc: native token user lookup: "+err.Error())
		tokenError(c, http.StatusInternalServerError, "server_error", "temporary failure")
		return
	}
	if err != nil || user.Status != common.UserStatusEnabled {
		tokenError(c, http.StatusBadRequest, "invalid_grant", "user is not available")
		return
	}
	apiKey, err := nativeAPIKey(user.Id, ac.DeviceName)
	if err != nil {
		logger.LogError(c, "oidc: native api key: "+err.Error())
		tokenError(c, http.StatusInternalServerError, "server_error", "temporary failure")
		return
	}
	access, err := oidc.IssueAccessToken(oidc.AccessToken{UserId: user.Id, ClientId: clientId, Scope: ac.Scope})
	if err != nil {
		logger.LogError(c, "oidc: native issue access token: "+err.Error())
		tokenError(c, http.StatusInternalServerError, "server_error", "temporary failure")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.JSON(http.StatusOK, gin.H{
		"access_token": access,
		"token_type":   "Bearer",
		"expires_in":   int(oidc.AccessTokenTTL.Seconds()),
		"scope":        ac.Scope,
		"api_key":      apiKey,
	})
}

// nativeAPIKey returns the "sk-" API key for the user's native-client token,
// creating it on first use. A stored token that can no longer authenticate
// (disabled, expired, exhausted) is deleted through Token.Delete, the same
// path the key list uses so caches are invalidated, and replaced once.
func nativeAPIKey(userId int, deviceName string) (string, error) {
	name := oidc.NativeTokenName(deviceName)
	for attempt := 0; attempt < 2; attempt++ {
		token, err := openwebui.GetOrCreateUserToken(userId, name)
		if err != nil {
			return "", err
		}
		_, err = model.ValidateUserToken(token.Key)
		if err == nil {
			return "sk-" + token.Key, nil
		}
		if !errors.Is(err, model.ErrTokenInvalid) {
			return "", err
		}
		if attempt == 0 {
			if delErr := token.Delete(); delErr != nil {
				return "", delErr
			}
		}
	}
	return "", errors.New("native client token is unusable")
}

// oauth2UserInfoNativeHandled serves userinfo for native access tokens and
// reports whether it answered. It runs before the Open WebUI configuration
// check because the native client is independent of oauth2.enabled. A native
// token is refused outright once the native client is switched off.
func oauth2UserInfoNativeHandled(c *gin.Context) bool {
	bearer := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(bearer) <= 7 || !strings.EqualFold(bearer[:7], "Bearer ") {
		return false
	}
	raw := strings.TrimSpace(bearer[7:])
	at, found, err := oidc.LookupAccessToken(raw)
	if err != nil || !found || !oidc.IsNativeClientId(at.ClientId) {
		return false // the regular handler reports lookup errors and misses
	}
	if !oidc.NativeClientEnabled() {
		userinfoUnauthorized(c)
		return true
	}
	user, err := model.GetUserById(at.UserId, false)
	if err != nil || user.Status != common.UserStatusEnabled {
		oidc.RevokeAccessToken(raw)
		userinfoUnauthorized(c)
		return true
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, oidc.BuildClaims(user, oidc.LookupOrganizationName(user.OrganizationId)).UserInfo())
	return true
}
