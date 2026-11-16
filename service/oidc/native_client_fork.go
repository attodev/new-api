// fork: O13 — secret-less native desktop client: settings lookups and redirect_uri / token name validation.

package oidc

import (
	"net/url"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/QuantumNous/new-api/common"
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
// It is false while the id collides with another client's, so Open WebUI
// and token-from-key keep working untouched.
func IsNativeClientId(clientId string) bool {
	s := system_setting.GetOAuth2Settings()
	return !s.NativeClientIdCollides() && system_setting.SameOAuth2ClientId(clientId, s.EffectiveNativeClientId())
}

// NativeClientEnabled reports whether the native client is switched on. It
// does not depend on oauth2.enabled.
// A client id that collides with another client's disables it.
func NativeClientEnabled() bool {
	s := system_setting.GetOAuth2Settings()
	if !s.NativeClientEnabled {
		nativeCollisionWarned.Store(false)
		return false
	}
	if s.NativeClientIdCollides() {
		if !nativeCollisionWarned.Swap(true) {
			common.SysError("oidc: native client is enabled but its client_id equals another OIDC client's client_id; it stays disabled until one is changed")
		}
		return false
	}
	nativeCollisionWarned.Store(false)
	return true
}

var nativeCollisionWarned atomic.Bool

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

// NativeDeviceNameRunes is the longest device name that is stored or shown.
const NativeDeviceNameRunes = 64

// SanitizeDeviceName makes a client-supplied device name safe to show on the
// confirmation screen and to store: Unicode control (Cc) and format (Cf)
// characters (newlines, bidi overrides, zero-width marks) are removed, the
// result is trimmed, cut to 64 runes and trimmed again.
func SanitizeDeviceName(raw string) string {
	clean := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, raw))
	if r := []rune(clean); len(r) > NativeDeviceNameRunes {
		clean = strings.TrimSpace(string(r[:NativeDeviceNameRunes]))
	}
	return clean
}

// NativeTokenName is the API key name for a native login: "aionui-<device>",
// or "aionui" without a usable device name, at most 50 characters.
func NativeTokenName(deviceName string) string {
	clean := SanitizeDeviceName(deviceName)
	if clean == "" {
		return nativeTokenPrefix
	}
	room := nativeTokenNameLimit - len(nativeTokenPrefix) - 1
	runes := []rune(clean)
	if len(runes) > room {
		clean = strings.TrimSpace(string(runes[:room]))
		if clean == "" {
			return nativeTokenPrefix
		}
	}
	return nativeTokenPrefix + "-" + clean
}
