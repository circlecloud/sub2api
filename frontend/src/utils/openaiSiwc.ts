import type { Account, CreateAccountRequest } from '@/types'

type SIWCAccount = Pick<Account, 'openai_siwc_eligibility'> & { platform?: string; type?: string; credentials?: Record<string, unknown> | null }

export function isOpenAISiwcAccount(account: SIWCAccount | null | undefined): boolean {
  return account?.platform === 'openai' && account.type === 'oauth' && account.credentials?.oauth_flow === 'siwc'
}

export function siwcAuthorizationStatus(account: SIWCAccount | null | undefined): string {
  if (!isOpenAISiwcAccount(account)) return ''
  const status = account?.credentials?.siwc_authorization_status
  if (status === undefined || status === null || status === '') return 'pending'
  return typeof status === 'string' && ['authorized', 'pending', 'scope_insufficient', 'revoked', 'reauthorization_required'].includes(status) ? status : 'unknown'
}

/** Admission uses the versioned server projection, independently of administrator switches. */
export function canUseAccountInference(account: SIWCAccount | null | undefined): boolean {
  if (!account) return false
  if (!isOpenAISiwcAccount(account)) return true
  return siwcAuthorizationStatus(account) === 'authorized' && account.openai_siwc_eligibility?.version === 1 && account.openai_siwc_eligibility.eligible === true
}

const eligibilityReasons: Record<string, string> = {
  OPENAI_SIWC_AUTHORIZATION_REQUIRED: 'admin.accounts.siwc.status.pending',
  OPENAI_SIWC_AUTHORIZATION_UNKNOWN: 'admin.accounts.siwc.status.unknown',
  OPENAI_SIWC_SCOPE_INSUFFICIENT: 'admin.accounts.siwc.scopeInsufficient',
  OPENAI_SIWC_REVOKED: 'admin.accounts.siwc.status.revoked',
  OPENAI_SIWC_REAUTHORIZATION_REQUIRED: 'admin.accounts.siwc.status.reauthorization_required',
  OPENAI_SIWC_REGISTRATION_INVALID: 'admin.accounts.siwc.eligibility.registrationInvalid',
  OPENAI_SIWC_IDENTITY_UNVERIFIED: 'admin.accounts.siwc.eligibility.identityUnverified',
  OPENAI_SIWC_REFRESH_TOKEN_REQUIRED: 'admin.accounts.siwc.eligibility.refreshRequired',
  OPENAI_SIWC_TOKEN_TYPE_INVALID: 'admin.accounts.siwc.eligibility.tokenTypeInvalid',
  OPENAI_SIWC_ACCOUNT_MISMATCH: 'admin.accounts.siwc.eligibility.accountMismatch'
}

export function siwcInferenceHintKey(account: SIWCAccount | null | undefined): string {
  const status = siwcAuthorizationStatus(account)
  if (status !== 'authorized') return `admin.accounts.siwc.status.${status || 'unknown'}`
  if (account?.openai_siwc_eligibility?.version !== 1) return 'admin.accounts.siwc.eligibility.unavailable'
  if (canUseAccountInference(account)) return 'admin.accounts.siwc.capabilityLimits'
  return eligibilityReasons[account.openai_siwc_eligibility.reason || ''] || 'admin.accounts.siwc.eligibility.unavailable'
}

/** A copied SIWC account receives its own registration through authorization. */
export function buildSIWCAccountCopy(account: Account, name: string): CreateAccountRequest {
  return {
    name,
    notes: account.notes,
    platform: 'openai',
    type: 'oauth',
    credentials: { oauth_flow: 'siwc' },
    schedulable: false,
    proxy_id: account.proxy_id,
    proxy_pool_config: account.proxy_pool_config,
    concurrency: account.concurrency,
    load_factor: account.load_factor,
    priority: account.priority,
    rate_multiplier: account.rate_multiplier,
    group_ids: [...(account.group_ids ?? account.groups?.map(group => group.id) ?? [])],
    expires_at: account.expires_at,
    auto_pause_on_expired: account.auto_pause_on_expired
  }
}
