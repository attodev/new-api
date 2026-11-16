// fork: O13 — secret-less native desktop client: settings lookups and redirect_uri / token name validation.

package oidc

import (
	"net/url"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	// NativeCallbackPath is the only path a native client may redirect to.
	NativeCallbackPath = "/api/newapi/login/callback"

	nativeTokenPrefix    = "aionui"
	nativeTokenNameLimit = 50
)

// IsNativeClientId reports whether clientId is the native client's id,
// whether or not the native client is enabled.
func IsNativeClientId(clientId string) bool {
	return system_setting.SameOAuth2ClientId(clientId, system_setting.GetOAuth2Settings().EffectiveNativeClientId())
}

// NativeClientEnabled reports whether the native client is switched on. It
// does not depend on oauth2.enabled.
func NativeClientEnabled() bool {
	return system_setting.GetOAuth2Settings().NativeClientEnabled
}

// ValidNativeRedirectURI accepts only http://127.0.0.1:<port>/api/newapi/login/callback
// without userinfo, query or fragment. The literal prefix check on the raw
// string rejects case and encoding tricks that url.Parse would normalise.
func ValidNativeRedirectURI(raw string) bool {
	if !strings.HasPrefix(raw, "http://127.0.0.1:") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "http" &&
		u.Hostname() == "127.0.0.1" &&
		u.Port() != "" &&
		u.User == nil &&
		u.Path == NativeCallbackPath &&
		u.RawPath == "" &&
		u.RawQuery == "" &&
		!u.ForceQuery &&
		u.Fragment == "" &&
		!strings.Contains(raw, "#")
}

// NativeTokenName is the API key name for a native login: "aionui-<device>",
// or "aionui" without a usable device name, at most 50 characters.
func NativeTokenName(deviceName string) string {
	clean := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, deviceName))
	if clean == "" {
		return nativeTokenPrefix
	}
	room := nativeTokenNameLimit - len(nativeTokenPrefix) - 1
	runes := []rune(clean)
	if len(runes) > room {
		runes = runes[:room]
	}
	return nativeTokenPrefix + "-" + string(runes)
}
