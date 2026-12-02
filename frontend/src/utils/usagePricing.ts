import type { UsageLog } from '@/types'

export const TOKENS_PER_MILLION = 1_000_000

export interface UsageModelPricing {
  input_price: number
  output_price: number
  cache_write_price: number
  cache_read_price: number
  cache_write_1h_price?: number | null
  cache_write_12h_price?: number | null
}

type CacheCreationRow = Partial<Pick<UsageLog,
  'cache_creation_tokens' | 'cache_creation_5m_tokens' | 'cache_creation_1h_tokens'
  | 'cache_creation_30m_tokens' | 'cache_creation_12h_tokens'
>>

export function getUsageCacheCreationTokens(row: CacheCreationRow): number | null {
  const counts = [row.cache_creation_tokens, row.cache_creation_5m_tokens, row.cache_creation_1h_tokens,
    row.cache_creation_30m_tokens, row.cache_creation_12h_tokens]
  if (counts.some(value => value != null && (!isFiniteNumber(value) || value < 0))) return null
  const aggregate = row.cache_creation_tokens ?? 0
  const total = aggregate > 0 ? aggregate : counts.slice(1).reduce<number>((sum, value) => sum + (value ?? 0), 0)
  return Number.isFinite(total) && total > 0 ? total : null
}

export function getUsageCacheCreationBasePrice(row: CacheCreationRow, pricing: UsageModelPricing): number | null {
  const tokens = getUsageCacheCreationTokens(row)
  if (tokens == null) return null
  const buckets = [
    [row.cache_creation_5m_tokens ?? 0, pricing.cache_write_price],
    [row.cache_creation_1h_tokens ?? 0, pricing.cache_write_1h_price],
    [row.cache_creation_30m_tokens ?? 0, pricing.cache_write_price],
    [row.cache_creation_12h_tokens ?? 0, pricing.cache_write_12h_price],
  ] as const
  const bucketTokens = buckets.reduce((sum, [count]) => sum + count, 0)
  if (bucketTokens === 0) return isFiniteNumber(pricing.cache_write_price) && pricing.cache_write_price > 0
    ? pricing.cache_write_price : null
  if (bucketTokens !== tokens) return null
  let baseCost = 0
  for (const [count, price] of buckets) {
    if (count === 0) continue
    if (!isFiniteNumber(price) || price <= 0) return null
    baseCost += count * price
  }
  const unitPrice = baseCost / tokens
  return Number.isFinite(unitPrice) && unitPrice > 0 ? unitPrice : null
}

export function calculateUsageBillingMultiplier(
  cost: number | null | undefined,
  tokens: number | null | undefined,
  basePrice: number | null | undefined,
): number | null {
  if (!isFiniteNumber(cost) || cost < 0 || !isFiniteNumber(tokens) || tokens <= 0
    || !isFiniteNumber(basePrice) || basePrice <= 0) return null
  const multiplier = cost / tokens / basePrice
  return Number.isFinite(multiplier) ? multiplier : null
}

export function formatUsageBillingMultiplier(value: number | null | undefined): string {
  return isFiniteNumber(value) && value >= 0 ? String(Number(value.toPrecision(4))) : '-'
}

interface TokenPriceFormatOptions {
  fractionDigits?: number
  withCurrencySymbol?: boolean
  emptyValue?: string
}

function isFiniteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

export function calculateTokenUnitPrice(
  cost: number | null | undefined,
  tokens: number | null | undefined
): number | null {
  if (!isFiniteNumber(cost) || !isFiniteNumber(tokens) || tokens <= 0) {
    return null
  }

  return cost / tokens
}

export function calculateTokenPricePerMillion(
  cost: number | null | undefined,
  tokens: number | null | undefined
): number | null {
  const unitPrice = calculateTokenUnitPrice(cost, tokens)
  if (unitPrice == null) {
    return null
  }

  return unitPrice * TOKENS_PER_MILLION
}

export function formatTokenPricePerMillion(
  cost: number | null | undefined,
  tokens: number | null | undefined,
  options: TokenPriceFormatOptions = {}
): string {
  const pricePerMillion = calculateTokenPricePerMillion(cost, tokens)
  if (pricePerMillion == null) {
    return options.emptyValue ?? '-'
  }

  const fractionDigits = options.fractionDigits ?? 4
  const formatted = pricePerMillion.toFixed(fractionDigits)
  return options.withCurrencySymbol == false ? formatted : `$${formatted}`
}
