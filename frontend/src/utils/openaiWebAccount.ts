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

