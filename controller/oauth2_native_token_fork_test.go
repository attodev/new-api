// fork: O13 — tests for the native client's token endpoint and userinfo.

package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

func setupNativeTokenTest(t *testing.T) *oidcTestEnv {
	t.Helper()
	env := setupNativeAuthorizeTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	return env
}

// nativeCode runs the confirmed authorize step as userId and returns the code.
func nativeCode(t *testing.T, env *oidcTestEnv, userId int, verifier, device string) string {
	t.Helper()
	login := env.login(t, userId)
	body, err := common.Marshal(map[string]any{
		"response_type": "code", "client_id": system_setting.DefaultNativeClientId, "redirect_uri": nativeTestRedirect,
		"scope": "openid", "state": "xyz", "code_challenge": pkceChallenge(verifier), "code_challenge_method": "S256",
		"device_name": device, "confirmed": true,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/oauth2/authorize", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+login.access)
	rec := httptest.NewRecorder()
	env.engine.ServeHTTP(rec, req)
	var res map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &res), rec.Body.String())
	return redirectURL(t, res).Query().Get("code")
}

func nativeForm(code, verifier string) url.Values {
	return url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {nativeTestRedirect},
		"code_verifier": {verifier}, "client_id": {system_setting.DefaultNativeClientId},
	}
}

func nativeLogin(t *testing.T, env *oidcTestEnv, userId int, device string) (int, map[string]any) {
	t.Helper()
	status, res, _ := env.token(t, nativeForm(nativeCode(t, env, userId, "verifier-1", device), "verifier-1"), false)
	return status, res
}

func nativeTokenRows(t *testing.T, userId int) []model.Token {
	t.Helper()
	var rows []model.Token
	require.NoError(t, model.DB.Where("user_id = ?", userId).Find(&rows).Error)
	return rows
}

func TestOAuth2TokenNative_ReturnsAPIKey(t *testing.T) {
	env := setupNativeTokenTest(t)
	code := nativeCode(t, env, 7, "v", "my-laptop")
	form := nativeForm(code, "v")
	require.Empty(t, form.Get("client_secret"))
	status, res, hdr := env.token(t, form, false)
	require.Equal(t, http.StatusOK, status, res)
	require.Equal(t, "no-store", hdr.Get("Cache-Control"))
	apiKey, _ := res["api_key"].(string)
	require.True(t, strings.HasPrefix(apiKey, "sk-"), res)
	_, hasID := res["id_token"]
	require.False(t, hasID)
	require.Equal(t, "Bearer", res["token_type"])
	require.NotEmpty(t, res["access_token"])
	require.EqualValues(t, 3600, res["expires_in"])
	require.Equal(t, "openid", res["scope"])

	rows := nativeTokenRows(t, 7)
	require.Len(t, rows, 1)
	require.Equal(t, "aionui-my-laptop", rows[0].Name)
	_, err := model.ValidateUserToken(strings.TrimPrefix(apiKey, "sk-"))
	require.NoError(t, err)
}

func TestOAuth2TokenNative_NoSecretNeeded(t *testing.T) {
	env := setupNativeTokenTest(t)
	form := nativeForm(nativeCode(t, env, 7, "v", "d"), "v")
	require.Empty(t, form.Get("client_secret"))
	status, res, _ := env.token(t, form, false)
	require.Equal(t, http.StatusOK, status, res)
	require.NotEmpty(t, res["api_key"])
}

func TestOAuth2TokenNative_ReusesToken(t *testing.T) {
	env := setupNativeTokenTest(t)
	_, first := nativeLogin(t, env, 7, "my-laptop")
	_, second := nativeLogin(t, env, 7, "my-laptop")
	require.NotEmpty(t, first["api_key"])
	require.Equal(t, first["api_key"], second["api_key"])
	require.Len(t, nativeTokenRows(t, 7), 1)
}

func TestOAuth2TokenNative_ReplacesUnusableToken(t *testing.T) {
	cases := map[string]map[string]any{
		"disabled": {"status": common.TokenStatusDisabled},
		"expired":  {"expired_time": time.Now().Add(-time.Hour).Unix()},
	}
	for name, update := range cases {
		t.Run(name, func(t *testing.T) {
			env := setupNativeTokenTest(t)
			_, first := nativeLogin(t, env, 7, "my-laptop")
			require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", 7).Updates(update).Error)
			status, second := nativeLogin(t, env, 7, "my-laptop")
			require.Equal(t, http.StatusOK, status, second)
			require.NotEqual(t, first["api_key"], second["api_key"])
			_, err := model.ValidateUserToken(strings.TrimPrefix(second["api_key"].(string), "sk-"))
			require.NoError(t, err)
			require.Len(t, nativeTokenRows(t, 7), 1)
		})
	}
}

func TestOAuth2TokenNative_WrongVerifier(t *testing.T) {
	env := setupNativeTokenTest(t)
	status, res, _ := env.token(t, nativeForm(nativeCode(t, env, 7, "v", "d"), "wrong"), false)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", res["error"])
	_, has := res["api_key"]
	require.False(t, has)
	require.Empty(t, nativeTokenRows(t, 7))
}

func TestOAuth2TokenNative_WrongGrantType(t *testing.T) {
	env := setupNativeTokenTest(t)
	form := nativeForm(nativeCode(t, env, 7, "v", "d"), "v")
	form.Set("grant_type", "client_credentials")
	status, res, _ := env.token(t, form, false)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "unsupported_grant_type", res["error"])
}

func TestOAuth2TokenNative_DisabledAfterCode(t *testing.T) {
	env := setupNativeTokenTest(t)
	code := nativeCode(t, env, 7, "v", "d")
	system_setting.GetOAuth2Settings().NativeClientEnabled = false
	status, res, _ := env.token(t, nativeForm(code, "v"), false)
	require.Equal(t, http.StatusUnauthorized, status)
	require.Equal(t, "invalid_client", res["error"])
	_, has := res["api_key"]
	require.False(t, has)
}

func TestOAuth2TokenNative_CodeSingleUse(t *testing.T) {
	env := setupNativeTokenTest(t)
	form := nativeForm(nativeCode(t, env, 7, "v", "d"), "v")
	status, _, _ := env.token(t, form, false)
	require.Equal(t, http.StatusOK, status)
	status, res, _ := env.token(t, form, false)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", res["error"])
	_, has := res["api_key"]
	require.False(t, has)
}

func TestOAuth2TokenNative_DisabledUser(t *testing.T) {
	env := setupNativeTokenTest(t)
	code := nativeCode(t, env, 7, "v", "d")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 7).Update("status", common.UserStatusDisabled).Error)
	status, res, _ := env.token(t, nativeForm(code, "v"), false)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", res["error"])
	require.Empty(t, nativeTokenRows(t, 7))
}

func TestOAuth2Token_OpenWebUIResponseHasNoAPIKey(t *testing.T) {
	env := setupNativeTokenTest(t)
	system_setting.GetOAuth2Settings().Enabled = true
	login := env.login(t, 7)
	_, res := env.authorize(t, login.access, baseAuthorizeParams(pkceChallenge("v")))
	code := redirectURL(t, res).Query().Get("code")
	require.NotEmpty(t, code, res)
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {oidcTestRedirect}, "code_verifier": {"v"}}
	status, tok, _ := env.token(t, form, true)
	require.Equal(t, http.StatusOK, status, tok)
	_, has := tok["api_key"]
	require.False(t, has)
	require.NotEmpty(t, tok["id_token"])
}

func TestOAuth2UserInfoNative(t *testing.T) {
	env := setupNativeTokenTest(t)
	_, res := nativeLogin(t, env, 7, "d")
	status, info, _ := env.userinfo(t, res["access_token"].(string))
	require.Equal(t, http.StatusOK, status, info)
	require.Equal(t, "alice", info["preferred_username"])
}

func TestOAuth2UserInfoNative_DisabledClient(t *testing.T) {
	env := setupNativeTokenTest(t)
	_, res := nativeLogin(t, env, 7, "d")
	system_setting.GetOAuth2Settings().NativeClientEnabled = false
	status, _, _ := env.userinfo(t, res["access_token"].(string))
	require.Equal(t, http.StatusUnauthorized, status)
}

// A client id already stored in the database (option validation bypassed)
// must not turn the Open WebUI client into the native one.
func TestOpenWebUIUnchangedWhenNativeIdCollides(t *testing.T) {
	cases := map[string]func(s *system_setting.OAuth2Settings){
		"open webui client id": func(s *system_setting.OAuth2Settings) { s.NativeClientId = " OpenWebUI " },
		"token-from-key id": func(s *system_setting.OAuth2Settings) {
			s.TokenFromKeyClientId = "aionui"
		},
	}
	for name, collide := range cases {
		t.Run(name, func(t *testing.T) {
			env := setupNativeTokenTest(t)
			s := system_setting.GetOAuth2Settings()
			s.Enabled = true
			s.NativeClientEnabled = true
			collide(s)

			login := env.login(t, 7)
			_, res := env.authorize(t, login.access, baseAuthorizeParams(pkceChallenge("v")))
			code := redirectURL(t, res).Query().Get("code")
			require.NotEmpty(t, code, res)
			form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {oidcTestRedirect}, "code_verifier": {"v"}}
			status, tok, _ := env.token(t, form, true)
			require.Equal(t, http.StatusOK, status, tok)
			require.NotEmpty(t, tok["id_token"])
			_, has := tok["api_key"]
			require.False(t, has)
			status, info, _ := env.userinfo(t, tok["access_token"].(string))
			require.Equal(t, http.StatusOK, status, info)
			require.Equal(t, "alice", info["preferred_username"])
		})
	}
}

func TestOAuth2AuthorizeNative_NotNativeWhenColliding(t *testing.T) {
	env := setupNativeTokenTest(t)
	s := system_setting.GetOAuth2Settings()
	s.ClientId = system_setting.DefaultNativeClientId // Open WebUI owns "aionui"
	login := env.login(t, 7)
	_, res := env.authorize(t, login.access, nativeAuthorizeParams(pkceChallenge("v")))
	data, _ := res["data"].(map[string]any)
	_, native := data["needs_confirmation"]
	require.False(t, native, res)
}

func TestOAuth2TokenNative_UserLookupDBError(t *testing.T) {
	env := setupNativeTokenTest(t)
	code := nativeCode(t, env, 7, "v", "d")
	require.NoError(t, model.DB.Migrator().DropTable(&model.User{}))
	status, res, _ := env.token(t, nativeForm(code, "v"), false)
	require.Equal(t, http.StatusInternalServerError, status, res)
	require.Equal(t, "server_error", res["error"])
}
