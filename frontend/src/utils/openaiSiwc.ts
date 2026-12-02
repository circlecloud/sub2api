import type { Account } from '@/types'

export interface OpenAISiwcParentWorkspace {
  id: string
  email: string
}

export function getSIWCParentWorkspace(account: Account | undefined, parentId: number): OpenAISiwcParentWorkspace | undefined {
  if (account?.id !== parentId || account.platform !== 'openai' || !['oauth', 'web'].includes(account.type) ||
    account.parent_account_id != null || account.siwc_authorization_manageable === false) return

  // The administrator-only login hint attests to the identity of this credential snapshot.
  const email = account.siwc_parent_login?.email?.trim().toLowerCase()
  const workspaceId = account.credentials?.chatgpt_account_id
  if (email && typeof workspaceId === 'string' && workspaceId.trim()) return { id: workspaceId.trim(), email }
}

type SIWCAccount = Pick<Account, 'openai_siwc_eligibility'> & {
  id?: number
  platform?: string
  type?: string
  parent_account_id?: number | null
  upstream_protocol?: string | null
  quota_dimension?: string | null
  siwc_authorization_manageable?: boolean
  credentials?: Record<string, unknown> | null
}

export function isOpenAISiwcAccount(account: SIWCAccount | null | undefined): boolean {
  return account?.platform === 'openai' && account.type === 'oauth' && account.upstream_protocol === 'siwc'
}

export function isOpenAISiwcShadow(account: SIWCAccount | null | undefined): boolean {
  return !!account && isOpenAISiwcAccount(account) && Number.isInteger(account.parent_account_id) &&
    (account.parent_account_id ?? 0) > 0 && account.parent_account_id !== account.id && account.quota_dimension === 'global'
}

export function canManageSIWCAuthorization(account: SIWCAccount | null | undefined): boolean {
  return isOpenAISiwcShadow(account) && account?.siwc_authorization_manageable !== false
}

export function isUnboundSIWCAccount(account: SIWCAccount | null | undefined): boolean {
  const flow = account?.credentials?.oauth_flow
  return (account?.upstream_protocol === 'siwc' ||
    (account?.platform === 'openai' && typeof flow === 'string' && flow.trim().toLowerCase() === 'siwc')) && !isOpenAISiwcShadow(account)
}

export function getOpenAIParentCompactState(account: Pick<Account, 'parent_openai_compact_supported'>) {
  const supported = account.parent_openai_compact_supported
  return typeof supported !== 'boolean' ? 'unknown' : supported ? 'supported' : 'unsupported'
}

export function siwcAuthorizationStatus(account: SIWCAccount | null | undefined): string {
  if (!isOpenAISiwcAccount(account)) return ''
  const status = account?.credentials?.siwc_authorization_status
  if (status === undefined || status === null || status === '') return 'pending'
  return typeof status === 'string' && ['authorized', 'pending', 'scope_insufficient', 'revoked', 'reauthorization_required'].includes(status) ? status : 'unknown'
}

/** Admission uses the versioned server projection, independently of administrator switches. */
export function canUseAccountInference(account: SIWCAccount | null | undefined): boolean {
  if (!account || isUnboundSIWCAccount(account)) return false
  if (!isOpenAISiwcAccount(account)) return true
  return siwcAuthorizationStatus(account) === 'authorized' && account.openai_siwc_eligibility?.version === 1 && account.openai_siwc_eligibility.eligible === true
}

export function getSIWCAuthorizationWarningKey(account: SIWCAccount | null | undefined): string | undefined {
  const status = siwcAuthorizationStatus(account)
  if (['scope_insufficient', 'revoked', 'reauthorization_required', 'unknown'].includes(status)) {
    return `admin.accounts.siwc.status.${status}`
  }
  if (status === 'authorized' && account?.openai_siwc_eligibility?.version === 1 && !canUseAccountInference(account)) {
    return siwcInferenceHintKey(account)
  }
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

export function siwcParentErrorKey(reason: string | undefined): string | undefined {
  switch (reason) {
    case 'SIWC_SHADOW_PARENT_IDENTITY_REQUIRED':
      return 'admin.accounts.siwc.parentAuthorizationRequired'
    case 'SIWC_SHADOW_PARENT_IDENTITY_MISMATCH':
      return 'admin.accounts.siwc.parentIdentityMismatch'
    case 'OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE':
      return 'admin.accounts.siwc.parentVerificationUnavailable'
    case 'OPENAI_SIWC_PARENT_CHANGED':
      return 'admin.accounts.siwc.parentChanged'
  }
}

export function canCreateSIWCShadow(account: Pick<Account, 'platform' | 'type' | 'parent_account_id' | 'upstream_protocol' | 'quota_dimension' | 'credentials' | 'siwc_authorization_manageable' | 'siwc_shadow_id'> | null | undefined): boolean {
  if (account?.platform !== 'openai' || !['oauth', 'web'].includes(account.type) || account.parent_account_id != null ||
    account.siwc_authorization_manageable === false || account.siwc_shadow_id != null ||
    (account.upstream_protocol && account.upstream_protocol !== 'default') ||
    (account.quota_dimension && account.quota_dimension !== 'global')) return false

  const flow = String(account.credentials?.oauth_flow ?? '').trim().toLowerCase()
  const authMode = String(account.credentials?.auth_mode ?? '').trim().toLowerCase()
  const legacyAuthMode = String(account.credentials?.openai_auth_mode ?? '').trim().toLowerCase()
  const patModes = ['personalaccesstoken', 'personal_access_token']
  return (!flow || flow === 'codex') && authMode !== 'agentidentity' &&
    !patModes.includes(authMode) && !patModes.includes(legacyAuthMode)
}
