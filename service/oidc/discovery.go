// fork: O13 — OIDC discovery document, including the RFC 7662 introspection endpoint (ported from OpenWebUI service/oidc/discovery.go).

package oidc

// DiscoveryDocument renders /.well-known/openid-configuration.
func DiscoveryDocument() map[string]any {
	iss := Issuer()
	tokenAuthMethods := []string{"client_secret_basic", "client_secret_post"}
	if NativeClientEnabled() {
		// The native desktop client is a public client and authenticates with PKCE only.
		tokenAuthMethods = append(tokenAuthMethods, "none")
	}
	return map[string]any{
		"issuer":                 iss,
		"authorization_endpoint": iss + "/oauth2/authorize",
		"token_endpoint":         iss + "/oauth2/token",
		"userinfo_endpoint":      iss + "/oauth2/userinfo",
		"jwks_uri":               iss + "/oauth2/jwks",
		"end_session_endpoint":   iss + "/oauth2/logout",
		"introspection_endpoint": iss + "/oauth2/introspect",
		"introspection_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"response_types_supported":                      []string{"code"},
		"subject_types_supported":                       []string{"public"},
		"id_token_signing_alg_values_supported":         []string{"RS256"},
		"code_challenge_methods_supported":              []string{"S256"},
		"token_endpoint_auth_methods_supported":         tokenAuthMethods,
		"grant_types_supported":                         []string{"authorization_code"},
		"scopes_supported":                              []string{"openid", "email", "profile"},
		"claims_supported":                              []string{"sub", "email", "email_verified", "name", "preferred_username", "roles", "groups"},
	}
}
