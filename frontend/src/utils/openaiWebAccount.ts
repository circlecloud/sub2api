import type { Account } from '@/types'

export function getOpenAIWebClientId(credentials: Account['credentials'] | null | undefined): string {
  const session = credentials?.session && typeof credentials.session === 'object' && !Array.isArray(credentials.session)
    ? credentials.session as Record<string, unknown>
    : {}
  return [credentials?.client_id, session.client_id].find(
    (value): value is string => typeof value === 'string' && value.trim().length > 0
  )?.trim() || OPENAI_WEB_PLATFORM_CLIENT_ID
}

export function isOpenAIWebAccount(account: Pick<Account, 'platform' | 'type'> | null | undefined) {
  return account?.platform === 'openai' && account.type === 'web'
}

