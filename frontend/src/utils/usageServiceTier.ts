export function normalizeUsageServiceTier(serviceTier?: string | null): string | null {
  const value = serviceTier?.trim().toLowerCase()
  if (!value) return null
  if (value === 'fast') return 'priority'
  if (value === 'default' || value === 'standard') return 'standard'
  if (value === 'priority' || value === 'flex' || value === 'ultrafast') return value
  return value
}

export function formatUsageServiceTier(serviceTier?: string | null): string {
  const normalized = normalizeUsageServiceTier(serviceTier)
  if (!normalized) return 'standard'
  return normalized
}

export function getUsageServiceTierInputBillingMultiplier(serviceTier?: string | null): number {
  return normalizeUsageServiceTier(serviceTier) === 'priority' ? 2 : 1
}

export function getUsageServiceTierOutputBillingMultiplier(serviceTier?: string | null): number {
  return normalizeUsageServiceTier(serviceTier) === 'priority' ? 2 : 1
}

export function getUsageLongContextInputBillingMultiplier(longContextBillingApplied?: boolean | null): number {
  return longContextBillingApplied === true ? 2 : 1
}

export function getUsageLongContextOutputBillingMultiplier(longContextBillingApplied?: boolean | null): number {
  return longContextBillingApplied === true ? 1.5 : 1
}

export function getUsageInputBillingMultiplier(
  serviceTier?: string | null,
  longContextBillingApplied?: boolean | null,
): number {
  return getUsageServiceTierInputBillingMultiplier(serviceTier)
    * getUsageLongContextInputBillingMultiplier(longContextBillingApplied)
}

export function getUsageOutputBillingMultiplier(
  serviceTier?: string | null,
  longContextBillingApplied?: boolean | null,
): number {
  return getUsageServiceTierOutputBillingMultiplier(serviceTier)
    * getUsageLongContextOutputBillingMultiplier(longContextBillingApplied)
}

/**
 * Returns the compact unified multiplier used by the usage list tag.
 * Tooltip details use the direction-specific input/output helpers above.
 */
export function getUsageBillingMultiplier(
  serviceTier?: string | null,
  longContextBillingApplied?: boolean | null,
): number | null {
  const multiplier = getUsageServiceTierInputBillingMultiplier(serviceTier)
    * getUsageLongContextInputBillingMultiplier(longContextBillingApplied)
  return multiplier === 1 ? null : multiplier
}

export function getUsageServiceTierLabel(
  serviceTier: string | null | undefined,
  translate: (key: string) => string,
): string {
  const tier = formatUsageServiceTier(serviceTier)
  if (tier === 'priority') return translate('usage.serviceTierPriority')
  if (tier === 'ultrafast') return translate('usage.serviceTierUltrafast')
  if (tier === 'flex') return translate('usage.serviceTierFlex')
  if (tier === 'standard') return translate('usage.serviceTierStandard')
  return tier
}

export function getUsageServiceTierTagLabel(
  serviceTier: string | null | undefined,
  translate: (key: string) => string,
): string | null {
  const tier = normalizeUsageServiceTier(serviceTier)
  if (!tier || tier === 'standard') return null
  return getUsageServiceTierLabel(tier, translate)
}
