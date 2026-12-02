import type { Account } from '@/types'
import { isOpenAIWebAccount } from '@/utils/openaiWebAccount'
import { isOpenAISiwcAccount } from '@/utils/openaiSiwc'

export function normalizeOpenAIPlanType(value: unknown): string {
  if (typeof value !== 'string') return ''
  const lower = value.trim().toLowerCase()
  if (lower === 'chatgptpro') return 'pro'
  if (lower === 'chatgptprolite') return 'prolite'
  return lower
}

export function getAccountOpenAIPlanType(account: Account): string {
  if (account.platform !== 'openai' || (account.type !== 'oauth' && !isOpenAIWebAccount(account))) return ''
  if (isOpenAISiwcAccount(account)) return normalizeOpenAIPlanType(account.parent_plan_type)
  const credentials = account.credentials as Record<string, unknown> | undefined
  return normalizeOpenAIPlanType(credentials?.plan_type) ||
    normalizeOpenAIPlanType(credentials?.chatgpt_plan_type) ||
    normalizeOpenAIPlanType(account.parent_plan_type)
}
