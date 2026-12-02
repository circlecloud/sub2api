import type { Account } from '@/types'

export function isOpenAIWebAccount(account: Pick<Account, 'platform' | 'type'> | null | undefined) {
  return account?.platform === 'openai' && account.type === 'web'
}

