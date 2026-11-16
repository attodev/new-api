// fork: O13 — native desktop client validation tests.

package oidc

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

func TestValidNativeRedirectURI(t *testing.T) {
	require.True(t, ValidNativeRedirectURI("http://127.0.0.1:53124/api/newapi/login/callback"))

	for _, raw := range []string{
		"http://127.0.0.1.evil.com:1/api/newapi/login/callback",
		"http://127.0.0.1:80@evil.com/api/newapi/login/callback",
		"http://localhost:1/api/newapi/login/callback",
		"HTTP://127.0.0.1:1/api/newapi/login/callback",
		"http://127.0.0.1/api/newapi/login/callback",
		"http://127.0.0.1:1/api/newapi/login/callback/",
		"http://127.0.0.1:1/api/newapi/login/callback?x=1",
		"",
		"https://127.0.0.1:1/api/newapi/login/callback",
		"http://127.0.0.1:1/api/newapi/login/callback#frag",
		"http://127.0.0.1:1/api/newapi/login/callback?",
		"http://user@127.0.0.1:1/api/newapi/login/callback",
		"http://127.0.0.1:1/api/newapi/login/%63allback",
	} {
		require.False(t, ValidNativeRedirectURI(raw), raw)
	}
}

func TestNativeTokenName(t *testing.T) {
	require.Equal(t, "aionui", NativeTokenName(""))
	require.Equal(t, "aionui-my-laptop", NativeTokenName("my-laptop"))
	require.Equal(t, "aionui", NativeTokenName("   "))
	require.Equal(t, "aionui", NativeTokenName("\n\t"))

	long := NativeTokenName(strings.Repeat("a", 200))
	require.LessOrEqual(t, utf8.RuneCountInString(long), 50)
	require.True(t, strings.HasPrefix(long, "aionui-"))

	longKorean := NativeTokenName(strings.Repeat("가", 200))
	require.LessOrEqual(t, utf8.RuneCountInString(longKorean), 50)
	require.True(t, utf8.ValidString(longKorean))

	for _, r := range NativeTokenName("a\nb\tc") {
		require.False(t, unicode.IsControl(r))
	}
}

func TestIsNativeClientId(t *testing.T) {
	s := system_setting.GetOAuth2Settings()
	original := *s
	t.Cleanup(func() { *s = original })

	s.NativeClientId = system_setting.DefaultNativeClientId
	require.True(t, IsNativeClientId("aionui"))
	require.False(t, IsNativeClientId("openwebui"))

	s.NativeClientId = "desk"
	require.True(t, IsNativeClientId("desk"))
	require.False(t, IsNativeClientId("aionui"))
}

func TestNativeClientEnabled(t *testing.T) {
	s := system_setting.GetOAuth2Settings()
	original := *s
	t.Cleanup(func() { *s = original })

	s.Enabled, s.NativeClientEnabled = false, true
	require.True(t, NativeClientEnabled(), "independent of oauth2.enabled")
	s.NativeClientEnabled = false
	require.False(t, NativeClientEnabled())
}

func TestSanitizeDeviceName(t *testing.T) {
	require.Equal(t, "My Laptop", SanitizeDeviceName("  My Laptop \n"))
	// bidi override (Cf) and newline (Cc) must not survive
	require.Equal(t, "evilname", SanitizeDeviceName("evil\u202Ename"))
	require.Equal(t, "ab", SanitizeDeviceName("a\nb"))
	require.Equal(t, "ab", SanitizeDeviceName("a\u200Bb"))
	require.Equal(t, "", SanitizeDeviceName("\u202E \n"))
	require.Equal(t, strings.Repeat("가", 64), SanitizeDeviceName(strings.Repeat("가", 80)))
	// truncation right after an internal space leaves no trailing space
	got := SanitizeDeviceName(strings.Repeat("a", 63) + " b")
	require.Equal(t, strings.Repeat("a", 63), got)
}

func TestNativeTokenName_NoTrailingSpaceAfterTruncation(t *testing.T) {
	// room is 50-len("aionui")-1 = 43 runes; cut falls right after a space
	name := NativeTokenName(strings.Repeat("a", 42) + " b")
	require.Equal(t, "aionui-"+strings.Repeat("a", 42), name)
	require.Equal(t, "aionui-ab", NativeTokenName("a\u202Eb"))
}

func TestNativeClientIdCollision(t *testing.T) {
	s := system_setting.GetOAuth2Settings()
	original := *s
	t.Cleanup(func() { *s = original })

	s.NativeClientEnabled = true
	s.NativeClientId = ""
	s.ClientId = "other"
	require.True(t, IsNativeClientId("aionui"))
	require.True(t, NativeClientEnabled())

	s.ClientId = " AIONUI "
	require.False(t, IsNativeClientId("aionui"))
	require.False(t, NativeClientEnabled())

	s.ClientId = "other"
	s.TokenFromKeyClientId = "Aionui"
	require.False(t, IsNativeClientId("aionui"))
	require.False(t, NativeClientEnabled())
}
