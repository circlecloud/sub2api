export type KiroAccountType = 'oauth' | 'apikey'

export const KIRO_API_KEY_FORBIDDEN_CREDENTIAL_KEYS = [
  'access_token',
  'refresh_token',
  'expires_at',
  'client_id',
  'client_secret',
  'token_type',
  'scope',
  'expires_in',
  'base_url'
] as const

export const sanitizeKiroCredentialsForAccountType = (
  credentials: Record<string, unknown>,
  accountType: KiroAccountType
) => {
  const next = { ...(credentials || {}) }
  if (accountType === 'apikey') {
    for (const key of KIRO_API_KEY_FORBIDDEN_CREDENTIAL_KEYS) {
      delete next[key]
    }
  } else {
    delete next.api_key
    delete next.base_url
  }
  return next
}
