import type { Account } from '@/types'
import { getAccountOpenAIPlanType, normalizeOpenAIPlanType } from './localFilters'
import { isOpenAISiwcAccount } from '@/utils/openaiSiwc'

export interface AccountListFilters {
  platform?: string
  type?: string
  status?: string
  openai_plan_type?: string
  shadow_type?: string
  group?: string
  group_exclude?: string
  group_match?: string
  search?: string
  privacy_mode?: string
  has_refresh_token?: string
  last_used_filter?: string
  last_used_start_date?: string
  last_used_end_date?: string
  timezone?: string
}

export interface AccountListMatchOptions {
  now?: number
}

export interface AccountListUpdateResult {
  accounts: Account[]
  removed: boolean
  updated: boolean
  matched: boolean
}

export interface ParsedAccountGroupCsv {
  ids: number[]
  ungrouped: boolean
  invalid: boolean
}

export const ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE = 'ungrouped'
export const ACCOUNT_PRIVACY_MODE_UNSET_QUERY_VALUE = '__unset__'
export const ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE = 'exact'

const hasFutureTimestamp = (value: string | null | undefined, now: number) => {
  if (!value) return false
  const timestamp = new Date(value).getTime()
  return Number.isFinite(timestamp) && timestamp > now
}

const isAutoPausedExpiredAccount = (account: Account, now: number) => {
  if (!account.auto_pause_on_expired || !account.expires_at) return false
  return account.expires_at * 1000 <= now
}

const parseLocalDateStart = (value: string | undefined) => {
  if (!value) return Number.NaN
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value.trim())
  if (!match) return Number.NaN
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const date = new Date(year, month - 1, day, 0, 0, 0, 0)
  if (date.getFullYear() !== year || date.getMonth() !== month - 1 || date.getDate() !== day) {
    return Number.NaN
  }
  return date.getTime()
}

const parseLocalDateEndExclusive = (value: string | undefined) => {
  const start = parseLocalDateStart(value)
  if (!Number.isFinite(start)) return Number.NaN
  const date = new Date(start)
  date.setDate(date.getDate() + 1)
  return date.getTime()
}

const accountMatchesLastUsedFilter = (account: Account, filters: AccountListFilters) => {
  const filter = String(filters.last_used_filter || '').trim()
  if (!filter) return true

  if (filter === 'unused') {
    return !account.last_used_at
  }

  if (filter !== 'range') {
    return true
  }

  if (!account.last_used_at) return false
  const lastUsedAt = new Date(account.last_used_at).getTime()
  const startAt = parseLocalDateStart(filters.last_used_start_date)
  const endAt = parseLocalDateEndExclusive(filters.last_used_end_date)
  if (!Number.isFinite(lastUsedAt) || !Number.isFinite(startAt) || !Number.isFinite(endAt)) {
    return false
  }
  return lastUsedAt >= startAt && lastUsedAt < endAt
}

export const normalizeAccountGroupIds = (ids: Array<number | null | undefined>) => {
  const normalized = new Set<number>()
  ids.forEach((id) => {
    if (typeof id !== 'number') return
    if (!Number.isSafeInteger(id) || id <= 0) return
    normalized.add(id)
  })
  return [...normalized].sort((a, b) => a - b)
}

export const parseAccountGroupCsv = (raw: string | undefined): ParsedAccountGroupCsv => {
  const trimmed = String(raw || '').trim()
  if (!trimmed) return { ids: [], ungrouped: false, invalid: false }

  const ids: number[] = []
  let ungrouped = false
  let invalid = false
  const seen = new Set<number>()

  trimmed.split(',').forEach((part) => {
    const value = part.trim()
    if (!value) {
      invalid = true
      return
    }
    if (value.toLowerCase() === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) {
      ungrouped = true
      return
    }
    if (!/^\d+$/.test(value)) {
      invalid = true
      return
    }
    const id = Number(value)
    if (!Number.isSafeInteger(id) || id <= 0) {
      invalid = true
      return
    }
    if (!seen.has(id)) {
      seen.add(id)
      ids.push(id)
    }
  })

  if (ungrouped && ids.length > 0) {
    invalid = true
  }

  return {
    ids: normalizeAccountGroupIds(ids),
    ungrouped,
    invalid
  }
}

export const normalizeAccountGroupCsv = (raw: string | undefined) => {
  const trimmed = String(raw || '').trim()
  if (!trimmed) return ''
  const parsed = parseAccountGroupCsv(trimmed)
  if (parsed.invalid) return trimmed
  if (parsed.ungrouped) return ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE
  return parsed.ids.join(',')
}

const getAccountGroupIds = (account: Account) => {
  const ids = account.group_ids ?? account.groups?.map((group) => group.id) ?? []
  return normalizeAccountGroupIds(ids)
}

const getAccountPrivacyMode = (account: Account) => {
  const mode = isOpenAISiwcAccount(account) ? account.parent_privacy_mode : account.extra?.privacy_mode
  return typeof mode === 'string' ? mode : ''
}

const accountHasRefreshToken = (account: Account) => {
  const token = account.credentials?.refresh_token
  if (typeof token === 'string') return token !== ''
  return token !== null && token !== undefined
}

const parseSearchAccountId = (rawSearch: string) => {
  const trimmed = rawSearch.trim()
  if (!trimmed.toLowerCase().startsWith('id:')) return null

  const candidate = trimmed.slice(3).trim()
  if (!candidate || !/^[+-]?\d+$/.test(candidate)) return null

  const id = Number(candidate)
  return Number.isSafeInteger(id) && id > 0 ? id : null
}

const sameNumberSet = (left: number[], right: number[]) => {
  if (left.length !== right.length) return false
  for (let index = 0; index < left.length; index += 1) {
    if (left[index] !== right[index]) return false
  }
  return true
}

export function accountMatchesGroupFilters(account: Account, filters: AccountListFilters): boolean {
  const groupIds = getAccountGroupIds(account)
  const include = parseAccountGroupCsv(filters.group)
  const exclude = parseAccountGroupCsv(filters.group_exclude)

  if (include.invalid || exclude.invalid) {
    return true
  }

  if (include.ungrouped) {
    return groupIds.length === 0
  }

  if (include.ids.length > 0) {
    if (String(filters.group_match || '').trim().toLowerCase() === ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE) {
      if (!sameNumberSet(groupIds, include.ids)) return false
    } else if (!include.ids.some((id) => groupIds.includes(id))) {
      return false
    }
  }

  if (exclude.ungrouped && groupIds.length === 0) {
    return false
  }

  if (exclude.ids.some((id) => groupIds.includes(id))) {
    return false
  }

  return true
}

export function accountMatchesListFilters(
  account: Account,
  filters: AccountListFilters,
  options: AccountListMatchOptions = {}
): boolean {
  if (filters.platform && account.platform !== filters.platform) return false
  if (filters.type && account.type !== filters.type) return false
  if (filters.shadow_type === 'siwc' && !isOpenAISiwcAccount(account)) return false

  const openAIPlanType = normalizeOpenAIPlanType(filters.openai_plan_type)
  if (openAIPlanType) {
    if (account.platform !== 'openai' || account.type !== 'oauth') return false
    if (getAccountOpenAIPlanType(account) !== openAIPlanType) return false
  }

  if (filters.status) {
    const now = options.now ?? Date.now()
    const isRateLimited = hasFutureTimestamp(account.rate_limit_reset_at, now)
    const isOverloaded = hasFutureTimestamp(account.overload_until, now)
    const isTempUnschedulable = hasFutureTimestamp(account.temp_unschedulable_until, now)
    const isExpired = isAutoPausedExpiredAccount(account, now)

    if (filters.status === 'active') {
      if (account.status !== 'active' || isRateLimited || isOverloaded || isTempUnschedulable || isExpired || !account.schedulable) return false
    } else if (filters.status === 'rate_limited') {
      if (!isRateLimited) return false
    } else if (filters.status === 'temp_unschedulable') {
      if (account.status !== 'active' || !isTempUnschedulable) return false
    } else if (filters.status === 'unschedulable') {
      if (account.status !== 'active' || account.schedulable || isRateLimited || isTempUnschedulable) return false
    } else if (account.status !== filters.status) {
      return false
    }
  }

  if (!accountMatchesGroupFilters(account, filters)) return false

  if (filters.privacy_mode) {
    const privacyMode = getAccountPrivacyMode(account)
    if (filters.privacy_mode === ACCOUNT_PRIVACY_MODE_UNSET_QUERY_VALUE) {
      if (privacyMode.trim() !== '') return false
    } else if (privacyMode !== filters.privacy_mode) {
      return false
    }
  }

  const refreshTokenFilter = String(filters.has_refresh_token || '').trim().toLowerCase()
  if (refreshTokenFilter) {
    const hasRefreshToken = accountHasRefreshToken(account)
    if ((refreshTokenFilter === 'yes' || refreshTokenFilter === 'true' || refreshTokenFilter === '1') && !hasRefreshToken) return false
    if ((refreshTokenFilter === 'no' || refreshTokenFilter === 'false' || refreshTokenFilter === '0') && hasRefreshToken) return false
  }

  if (!accountMatchesLastUsedFilter(account, filters)) return false

  const search = String(filters.search || '').trim()
  if (!search) return true

  const searchAccountId = parseSearchAccountId(search)
  if (searchAccountId !== null) return account.id === searchAccountId

  return account.name.toLowerCase().includes(search.toLowerCase())
}

const keepIfUndefined = <K extends keyof Account>(currentAccount: Account, updatedAccount: Account, key: K): Account[K] => {
  return updatedAccount[key] === undefined ? currentAccount[key] : updatedAccount[key]
}

export const mergeRuntimeAccountFields = (currentAccount: Account, updatedAccount: Account): Account => ({
  ...updatedAccount,
  name: keepIfUndefined(currentAccount, updatedAccount, 'name'),
  platform: keepIfUndefined(currentAccount, updatedAccount, 'platform'),
  type: keepIfUndefined(currentAccount, updatedAccount, 'type'),
  credentials: keepIfUndefined(currentAccount, updatedAccount, 'credentials'),
  extra: keepIfUndefined(currentAccount, updatedAccount, 'extra'),
  parent_plan_type: keepIfUndefined(currentAccount, updatedAccount, 'parent_plan_type'),
  group_ids: keepIfUndefined(currentAccount, updatedAccount, 'group_ids'),
  groups: keepIfUndefined(currentAccount, updatedAccount, 'groups'),
  priority: keepIfUndefined(currentAccount, updatedAccount, 'priority'),
  rate_multiplier: keepIfUndefined(currentAccount, updatedAccount, 'rate_multiplier'),
  status: keepIfUndefined(currentAccount, updatedAccount, 'status'),
  schedulable: keepIfUndefined(currentAccount, updatedAccount, 'schedulable'),
  rate_limit_reset_at: keepIfUndefined(currentAccount, updatedAccount, 'rate_limit_reset_at'),
  overload_until: keepIfUndefined(currentAccount, updatedAccount, 'overload_until'),
  temp_unschedulable_until: keepIfUndefined(currentAccount, updatedAccount, 'temp_unschedulable_until'),
  proxy_pool_assignment: keepIfUndefined(currentAccount, updatedAccount, 'proxy_pool_assignment'),
  last_used_at: keepIfUndefined(currentAccount, updatedAccount, 'last_used_at'),
  expires_at: keepIfUndefined(currentAccount, updatedAccount, 'expires_at'),
  auto_pause_on_expired: keepIfUndefined(currentAccount, updatedAccount, 'auto_pause_on_expired'),
  current_concurrency: updatedAccount.current_concurrency ?? currentAccount.current_concurrency,
  current_window_cost: updatedAccount.current_window_cost ?? currentAccount.current_window_cost,
  active_sessions: updatedAccount.active_sessions ?? currentAccount.active_sessions
})

export function applyAccountUpdateToList(
  accounts: Account[],
  updatedAccount: Account,
  filters: AccountListFilters,
  options: AccountListMatchOptions = {}
): AccountListUpdateResult {
  const index = accounts.findIndex((account) => account.id === updatedAccount.id)
  if (index === -1) {
    return {
      accounts,
      removed: false,
      updated: false,
      matched: false
    }
  }

  const mergedAccount = mergeRuntimeAccountFields(accounts[index], updatedAccount)
  const matched = accountMatchesListFilters(mergedAccount, filters, options)
  if (!matched) {
    return {
      accounts: accounts.filter((account) => account.id !== mergedAccount.id),
      removed: true,
      updated: true,
      matched: false
    }
  }

  const nextAccounts = [...accounts]
  nextAccounts[index] = mergedAccount
  return {
    accounts: nextAccounts,
    removed: false,
    updated: true,
    matched: true
  }
}
