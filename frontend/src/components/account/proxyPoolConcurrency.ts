export interface ProxyPoolAssignmentCountSummary {
  assigned_count?: number | null
}

interface EffectiveProxyPoolConcurrencyInput {
  accountConcurrency: number
  perIPConcurrency: number
  targetCount: number
  assignment?: ProxyPoolAssignmentCountSummary | null
}

export type EffectiveProxyPoolConcurrency = number | '∞'

export const PROXY_POOL_CONFIG_MAX = 256

export const normalizeProxyPoolConfigValue = (value: number): number =>
  Number.isFinite(value) ? Math.min(PROXY_POOL_CONFIG_MAX, Math.max(0, value)) : 0

const toNonNegativeFiniteNumber = (value: number): number =>
  Number.isFinite(value) ? Math.max(0, value) : 0

export const getAssignedProxyPoolCount = (
  assignment?: ProxyPoolAssignmentCountSummary | null
): number | null => {
  const assignedCount = assignment?.assigned_count
  return typeof assignedCount === 'number' && Number.isFinite(assignedCount) && assignedCount >= 0
    ? assignedCount
    : null
}

export const calculateEffectiveProxyPoolConcurrency = ({
  accountConcurrency,
  perIPConcurrency,
  targetCount,
  assignment
}: EffectiveProxyPoolConcurrencyInput): EffectiveProxyPoolConcurrency => {
  const safeAccountConcurrency = toNonNegativeFiniteNumber(accountConcurrency)
  const safePerIPConcurrency = toNonNegativeFiniteNumber(perIPConcurrency)
  const safeTargetCount = toNonNegativeFiniteNumber(targetCount)
  const assignedCount = getAssignedProxyPoolCount(assignment)
  const proxyCount = assignedCount ?? safeTargetCount

  if (proxyCount === 0) return 0
  if (safePerIPConcurrency === 0) {
    return safeAccountConcurrency === 0 ? '∞' : safeAccountConcurrency
  }

  const proxyCapacity = proxyCount * safePerIPConcurrency
  return safeAccountConcurrency === 0 ? proxyCapacity : Math.min(safeAccountConcurrency, proxyCapacity)
}
