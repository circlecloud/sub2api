package service

// SanitizeStoredCredentials strips secrets that must never be persisted on the
// account credentials map after conversion to OAuth tokens (Grok Web SSO / password).
// Call from admin create/update/import/apply-oauth paths.
//
// Cookie is always stripped: bulk paths may pass an empty platform label, and
// session-jar residue must never sit next to OAuth tokens on any platform.
// The platform argument is retained for call-site clarity / future scrubbing.
func SanitizeStoredCredentials(_ string, creds map[string]any) map[string]any {
	return sanitizeAccountCredentials(creds, false)
}

func sanitizeAccountCredentials(creds map[string]any, keepOpenAILoginPassword bool) map[string]any {
	for _, key := range []string{"sso_token", "sso", "sso-rw", "clearTextPassword", "cookie"} {
		delete(creds, key)
	}
	if !keepOpenAILoginPassword {
		delete(creds, "password")
	}
	return creds
}
