export const OPENAI_EMAIL_OTP_OAUTH_PROXY_STORAGE_KEY = 'openai-email-otp-oauth-proxy-id'

export function readStoredOpenAIEmailOtpOAuthProxyId(): number | null {
  try {
    const raw = window.localStorage.getItem(OPENAI_EMAIL_OTP_OAUTH_PROXY_STORAGE_KEY)
    if (!raw) return null
    const parsed = Number(raw)
    return Number.isInteger(parsed) && parsed > 0 ? parsed : null
  } catch {
    return null
  }
}

export function writeStoredOpenAIEmailOtpOAuthProxyId(value: number | null): void {
  try {
    if (value && value > 0) {
      window.localStorage.setItem(OPENAI_EMAIL_OTP_OAUTH_PROXY_STORAGE_KEY, String(value))
      return
    }
    window.localStorage.removeItem(OPENAI_EMAIL_OTP_OAUTH_PROXY_STORAGE_KEY)
  } catch {
    // Ignore storage failures; proxy selection still works for the current modal session.
  }
}
