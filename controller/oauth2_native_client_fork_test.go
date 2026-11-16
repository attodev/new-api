// fork: O13 — tests for the native client's authorize branch.

package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/oidc"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

const nativeTestRedirect = "http://127.0.0.1:53124/api/newapi/login/callback"

// setupNativeAuthorizeTest enables only the native client; oauth2.enabled
// stays off to prove the two are independent.
func setupNativeAuthorizeTest(t *testing.T) *oidcTestEnv {
	t.Helper()
	env := setupOIDCProviderTest(t)
	s := system_setting.GetOAuth2Settings()
	s.Enabled = false
	s.NativeClientEnabled = true
	return env
}

func nativeAuthorizeParams(challenge string) map[string]string {
	p := map[string]string{
		"response_type": "code", "client_id": system_setting.DefaultNativeClientId, "redirect_uri": nativeTestRedirect,
		"scope": "openid", "state": "xyz",
	}
	if challenge != "" {
		p["code_challenge"] = challenge
		p["code_challenge_method"] = "S256"
	}
	return p
}

func TestOAuth2AuthorizeNative_NeedsConfirmationFirst(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 7)
	p := nativeAuthorizeParams(pkceChallenge("v"))
	p["device_name"] = "My Laptop"
	_, res := env.authorize(t, login.access, p)
	require.Equal(t, true, res["success"], res)
	data := res["data"].(map[string]any)
	require.Equal(t, true, data["needs_confirmation"])
	require.Equal(t, "alice", data["username"])
	require.Equal(t, "My Laptop", data["device_name"])
	_, has := data["redirect_url"]
	require.False(t, has)
	cancel := data["cancel_url"].(string)
	require.True(t, strings.HasPrefix(cancel, nativeTestRedirect+"?"), cancel)
	require.Contains(t, cancel, "error=access_denied&state=xyz")
}

func TestOAuth2AuthorizeNative_ConfirmedIssuesCode(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 7)
	body, err := common.Marshal(map[string]any{
		"response_type": "code", "client_id": system_setting.DefaultNativeClientId, "redirect_uri": nativeTestRedirect,
		"scope": "openid", "state": "xyz", "code_challenge": pkceChallenge("v"), "code_challenge_method": "S256",
		"device_name": strings.Repeat("가", 80), "confirmed": true,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/oauth2/authorize", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+login.access)
	rec := httptest.NewRecorder()
	env.engine.ServeHTTP(rec, req)
	var res map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &res), rec.Body.String())
	require.Equal(t, true, res["success"], res)
	u := redirectURL(t, res)
	require.True(t, strings.HasPrefix(u.String(), nativeTestRedirect+"?code="), u.String())
	require.Equal(t, "xyz", u.Query().Get("state"))
	ac, err := oidc.ConsumeCode(u.Query().Get("code"), system_setting.DefaultNativeClientId, nativeTestRedirect, "v")
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("가", 64), ac.DeviceName)
}

func TestOAuth2AuthorizeNative_NoEmailAllowed(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 8) // bob has no email
	p := nativeAuthorizeParams(pkceChallenge("v"))
	body, err := common.Marshal(map[string]any{
		"response_type": p["response_type"], "client_id": p["client_id"], "redirect_uri": p["redirect_uri"],
		"scope": p["scope"], "state": p["state"], "code_challenge": p["code_challenge"],
		"code_challenge_method": "S256", "confirmed": true,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/oauth2/authorize", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+login.access)
	rec := httptest.NewRecorder()
	env.engine.ServeHTTP(rec, req)
	var res map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &res), rec.Body.String())
	require.Equal(t, true, res["success"], res)
	require.Contains(t, redirectURL(t, res).String(), "code=")
}

func TestOAuth2AuthorizeNative_RequiresPKCE(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 7)
	_, res := env.authorize(t, login.access, nativeAuthorizeParams(""))
	require.Equal(t, "invalid_request", res["error"], res)
	p := nativeAuthorizeParams("abc")
	p["code_challenge_method"] = "plain"
	_, res = env.authorize(t, login.access, p)
	require.Equal(t, "invalid_request", res["error"], res)
}

func TestOAuth2AuthorizeNative_BadRedirect(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 7)
	p := nativeAuthorizeParams(pkceChallenge("v"))
	p["redirect_uri"] = "http://localhost:1/api/newapi/login/callback"
	_, res := env.authorize(t, login.access, p)
	require.Equal(t, "invalid_redirect_uri", res["error"], res)
	_, has := res["data"]
	require.False(t, has, res)
}

func TestOAuth2AuthorizeNative_Disabled(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	system_setting.GetOAuth2Settings().NativeClientEnabled = false
	login := env.login(t, 7)
	_, res := env.authorize(t, login.access, nativeAuthorizeParams(pkceChallenge("v")))
	require.Equal(t, "invalid_client", res["error"], res)
	_, has := res["data"]
	require.False(t, has, res)
}

func TestOAuth2AuthorizeNative_DeviceNameSanitized(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 7)
	p := nativeAuthorizeParams(pkceChallenge("v"))
	p["device_name"] = "evil\u202Ename\nline"
	_, res := env.authorize(t, login.access, p)
	data := res["data"].(map[string]any)
	require.Equal(t, "evilnameline", data["device_name"])
}

func TestOAuth2AuthorizeNative_ChallengeShape(t *testing.T) {
	env := setupNativeAuthorizeTest(t)
	login := env.login(t, 7)
	for name, challenge := range map[string]string{
		"too short":     strings.Repeat("a", 42),
		"too long":      strings.Repeat("a", 129),
		"bad character": strings.Repeat("a", 42) + "+",
		"padding":       strings.Repeat("a", 42) + "=",
	} {
		t.Run(name, func(t *testing.T) {
			_, res := env.authorize(t, login.access, nativeAuthorizeParams(challenge))
			require.Equal(t, "invalid_request", res["error"], res)
		})
	}
	_, res := env.authorize(t, login.access, nativeAuthorizeParams(pkceChallenge("v")))
	require.Equal(t, true, res["success"], res)
}
