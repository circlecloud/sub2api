import type { Account } from '@/types'
import { OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID } from '@/composables/useOpenAIOAuth'

export function getOpenAIWebClientId(credentials: Account['credentials'] | null | undefined): string {
  const session = credentials?.session && typeof credentials.session === 'object' && !Array.isArray(credentials.session)
    ? credentials.session as Record<string, unknown>
    : {}
  return [credentials?.client_id, session.client_id].find(
    (value): value is string => typeof value === 'string' && value.trim().length > 0
  )?.trim() || OPENAI_WEB_PLATFORM_CLIENT_ID
}

export function isWebOAuthClientRefreshSupported(account: Account | null | undefined): boolean {
  if (!isOpenAIWebAccount(account)) return false
  const credentials = account?.credentials || {}
  const session = credentials.session && typeof credentials.session === 'object' && !Array.isArray(credentials.session)
    ? credentials.session as Record<string, unknown>
    : {}
  const clientId = getOpenAIWebClientId(credentials)
  const hasRefreshToken = [credentials.refresh_token, session.refresh_token].some(
    value => typeof value === 'string' && value.trim().length > 0
  )
  return hasRefreshToken && (clientId === OPENAI_WEB_PLATFORM_CLIENT_ID || clientId === OPENAI_WEB_EXCEL_CLIENT_ID)
}

export function isOpenAIWebAccount(account: Pick<Account, 'platform' | 'type'> | null | undefined) {
  return account?.platform === 'openai' && account.type === 'web'
}

export function isOpenAIWebAccountType(type: string | null | undefined) {
  return type === 'web'
}

export function isOpenAIBackendOnlyWebAccount(
  account: (Pick<Account, 'platform' | 'type'> & { credentials?: Record<string, unknown> | null }) | null | undefined
): boolean {
  const authMode = account?.credentials?.auth_mode
  return isOpenAIWebAccount(account) &&
    !(typeof authMode === 'string' && authMode.trim().toLowerCase() === 'agentidentity')
}

export type OpenAIUsageResourceAccount = Pick<Account, 'id' | 'name' | 'platform' | 'type' | 'parent_account_id' | 'upstream_protocol' | 'quota_dimension' | 'siwc_shadow_id' | 'extra'>

export function supportsOpenAICredits(account: OpenAIUsageResourceAccount | null | undefined): boolean {
  return account?.platform === 'openai' && account.type === 'oauth' &&
    account.parent_account_id == null && account.upstream_protocol !== 'excel' &&
    account.quota_dimension !== 'spark'
}

type OAuthResourceSnapshotKey = 'codex_reset_credit_snapshot' | 'codex_credits_snapshot' | 'codex_referral_snapshot'

// All resource accounts and Excel projections expose canonical Codex snapshots.
// Historical namespaces never participate in resource reads.
export function readOpenAIOAuthResourceSnapshot<K extends OAuthResourceSnapshotKey>(account: OpenAIUsageResourceAccount, key: K): NonNullable<Account['extra']>[K] {
  return account.extra?.[key]
}
