import type { BulkAccountFilters } from '@/api/admin/accounts'

export type AccountSortOrder = 'asc' | 'desc'

export interface AccountTableParams {
  platform?: string
  type?: string
  status?: string
  openai_plan_type?: string
  shadow_type?: string
  privacy_mode?: string
  has_refresh_token?: string
  group?: string
  group_exclude?: string
  group_match?: string
  search?: string
  last_used_filter?: string
  last_used_start_date?: string
  last_used_end_date?: string
  sort_by?: string
  sort_order?: AccountSortOrder | string
  lite?: string
  include_scheduler_score?: string
}

export type AccountQuerySource = Partial<AccountTableParams> & Record<string, unknown>

export interface BuildBulkAccountFiltersOptions {
  timezone?: string
}

const ACTIVE_ACCOUNT_FILTER_KEYS = [
  'platform',
  'type',
  'status',
  'search',
  'openai_plan_type',
  'privacy_mode',
  'has_refresh_token',
  'last_used_filter',
  'last_used_start_date',
  'last_used_end_date'
] as const

const ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE = 'ungrouped'
const ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE = 'exact'

const getCurrentTimezone = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

const normalizeFilterValue = (value: unknown): string | undefined => {
  if (value === null || value === undefined) return undefined
  const normalized = String(value).trim()
  return normalized ? normalized : undefined
}

const normalizeGroupCsvValue = (value: unknown): string | undefined => {
  const normalized = normalizeFilterValue(value)
  if (!normalized) return undefined

  if (normalized.toLowerCase() === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) {
    return ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE
  }

  const parts = normalized.split(',')
  const ids = new Set<number>()
  for (const part of parts) {
    const item = part.trim()
    if (!/^\d+$/.test(item)) return normalized
    const id = Number(item)
    if (!Number.isSafeInteger(id) || id <= 0) return normalized
    ids.add(id)
  }

  if (ids.size === 0) return undefined
  return [...ids].sort((a, b) => a - b).join(',')
}

const normalizeGroupMatchValue = (value: unknown): string | undefined => {
  const normalized = normalizeFilterValue(value)
  if (!normalized) return undefined
  return normalized.toLowerCase() === ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE
    ? ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE
    : undefined
}

const normalizeSortOrder = (value: unknown): string => {
  const normalized = normalizeFilterValue(value)?.toLowerCase()
  if (!normalized) return 'asc'
  return normalized
    .split(',')
    .map(item => item.trim() === 'desc' ? 'desc' : 'asc')
    .join(',')
}

export function buildActiveAccountFilters(
  source: AccountQuerySource,
  options: BuildBulkAccountFiltersOptions = {}
): BulkAccountFilters {
  const filters: BulkAccountFilters = {}

  // Only an omitted value or the exact empty string means all accounts.
  // Preserve invalid strings for server validation rather than broadening the scope.
  const shadowType: unknown = source.shadow_type
  if (shadowType !== undefined && shadowType !== '') {
    if (typeof shadowType !== 'string') {
      throw new TypeError('shadow_type must be a string')
    }
    filters.shadow_type = shadowType
  }

  for (const key of ACTIVE_ACCOUNT_FILTER_KEYS) {
    const value = normalizeFilterValue(source[key])
    if (value) {
      filters[key] = value
    }
  }

  const group = normalizeGroupCsvValue(source.group)
  if (group) {
    filters.group = group
  }

  if (filters.group === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) {
    delete filters.group_exclude
    delete filters.group_match
  } else {
    const groupExclude = normalizeGroupCsvValue(source.group_exclude)
    if (groupExclude) {
      filters.group_exclude = groupExclude
    }

    const groupMatch = normalizeGroupMatchValue(source.group_match)
    if (filters.group && groupMatch) {
      filters.group_match = groupMatch
    }
  }

  if (filters.last_used_filter !== 'range') {
    delete filters.last_used_start_date
    delete filters.last_used_end_date
    return filters
  }

  const timezone = normalizeFilterValue(options.timezone) ?? getCurrentTimezone()
  if (timezone) {
    filters.timezone = timezone
  }

  return filters
}

export function buildBulkAccountFilters(
  source: AccountQuerySource,
  options: BuildBulkAccountFiltersOptions = {}
): BulkAccountFilters {
  return buildActiveAccountFilters(source, options)
}

export function buildAccountSortQuery(source: AccountQuerySource): BulkAccountFilters {
  const query: BulkAccountFilters = {}
  const sortBy = normalizeFilterValue(source.sort_by)
  if (sortBy) {
    query.sort_by = sortBy
    query.sort_order = normalizeSortOrder(source.sort_order)
  }

  const lite = normalizeFilterValue(source.lite)
  if (lite) {
    query.lite = lite
  }

  const includeSchedulerScore = normalizeFilterValue(source.include_scheduler_score)
  if (includeSchedulerScore) {
    query.include_scheduler_score = includeSchedulerScore
  }

  return query
}

export function buildAccountListFilters(
  source: AccountQuerySource,
  options: BuildBulkAccountFiltersOptions = {}
): BulkAccountFilters {
  return {
    ...buildActiveAccountFilters(source, options),
    ...buildAccountSortQuery(source)
  }
}
