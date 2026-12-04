/**
 * Admin Accounts API endpoints
 * Handles AI platform account management for administrators
 */

import { apiClient, buildApiUrl } from '../client'
import { ADMIN_UI_REQUEST_HEADER } from '@/api/adminUIRequest'
import type { IntelligenceTestEvent, OpenAISiwcCreateShadowOptions } from '@/types'

/** Streaming requests use the server's bounded deadline, not the JSON client's timeout. */
export async function testIntelligence(id: number, requestModel: string, signal: AbortSignal, onEvent: (event: IntelligenceTestEvent) => void, upstreamModel?: string): Promise<void> {
  return intelligenceStream(`/admin/accounts/${id}/intelligence/test`, signal, onEvent, { request_model: requestModel, ...(upstreamModel ? { upstream_model: upstreamModel } : {}) })
}

/** Observing or reconnecting never starts a paid detection. */
export async function observeIntelligence(id: number, taskId: string, signal: AbortSignal, onEvent: (event: IntelligenceTestEvent) => void): Promise<void> {
  return intelligenceStream(`/admin/accounts/${id}/intelligence/tasks/${encodeURIComponent(taskId)}/events`, signal, onEvent)
}

export async function cancelIntelligence(id: number, taskId: string): Promise<void> {
  await apiClient.post(`/admin/accounts/${id}/intelligence/tasks/${encodeURIComponent(taskId)}/cancel`)
}

async function intelligenceStream(path: string, signal: AbortSignal, onEvent: (event: IntelligenceTestEvent) => void, body?: { request_model: string; upstream_model?: string }): Promise<void> {
  const response = await fetch(buildApiUrl(path), {
    method: body ? 'POST' : 'GET',
    headers: { Authorization: `Bearer ${localStorage.getItem('auth_token')}`, 'Content-Type': 'application/json', [ADMIN_UI_REQUEST_HEADER]: '1' },
    ...(body ? { body: JSON.stringify(body) } : {}),
    signal
  })
  if (signal.aborted) { await response.body?.cancel(); return }
  if (!response.ok) {
    let reason = 'request_failed'
    try {
      const payload = await response.json()
      if (typeof payload?.reason === 'string') reason = payload.reason
      else if (typeof payload?.code === 'string') reason = payload.code.toLowerCase()
      else if (typeof payload?.error === 'string' && /^[a-z_]+$/.test(payload.error)) reason = payload.error
    } catch { /* Never expose an upstream body as a diagnostic. */ }
    throw new Error(reason)
  }
  const reader = response.body?.getReader()
  if (!reader) throw new Error('stream_incomplete')
  const decoder = new TextDecoder()
  let buffer = ''
  let eventName = ''
  let data: string[] = []
  let completed = false
  const dispatch = () => {
    if (!data.length) { eventName = ''; return }
    const name = eventName
    const payload = data.join('\n')
    eventName = ''; data = []
    if (!['snapshot', 'observation_error', 'start', 'progress', 'sample', 'result', 'done'].includes(name)) return
    let parsed: unknown
    try { parsed = JSON.parse(payload) } catch { throw new Error('stream_incomplete') }
    if (!parsed || typeof parsed !== 'object') throw new Error('stream_incomplete')
    if (signal.aborted) return
    const frame = parsed as { engine?: unknown; result?: { engine?: unknown; result?: { engine?: unknown } } }
    if (name === 'snapshot' && frame.engine !== 'lm-detector') return
    if (name === 'snapshot' && frame.result?.result && frame.result.result.engine !== 'lm-detector') {
      frame.result = { ...frame.result, result: undefined }
    } else if ((name === 'result' || name === 'done') && frame.result && frame.result.engine !== 'lm-detector') {
      frame.result = undefined
    }
    onEvent({ event: name, data: parsed } as IntelligenceTestEvent)
    if (name === 'done' || name === 'observation_error' || (name === 'snapshot' && ['completed', 'cancelled', 'failed'].includes((parsed as { status: string }).status))) completed = true
  }
  const line = (value: string) => {
    const normalized = value.endsWith('\r') ? value.slice(0, -1) : value
    if (!normalized) dispatch()
    else if (normalized.startsWith('event:')) eventName = normalized.slice(6).trim()
    else if (normalized.startsWith('data:')) data.push(normalized.slice(5).replace(/^ /, ''))
  }
  try {
    while (!completed) {
      const chunk = await reader.read()
      if (signal.aborted) return
      buffer += decoder.decode(chunk.value, { stream: !chunk.done })
      let newline: number
      while ((newline = buffer.indexOf('\n')) >= 0) {
        line(buffer.slice(0, newline)); buffer = buffer.slice(newline + 1)
        if (completed) break
      }
      if (chunk.done) {
        if (buffer) line(buffer)
        dispatch()
        break
      }
    }
    if (!completed && !signal.aborted) throw new Error('stream_incomplete')
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
export interface AccountCapacitySnapshot {
  current_concurrency?: number
  proxy_pool_assignment?: Account['proxy_pool_assignment'] | null
  active_sessions?: number | null
  current_rpm?: number | null
}

import type {
  Account,
  AccountListItem,
  CreateAccountRequest,
  UpdateAccountRequest,
  PaginatedResponse,
  AccountUsageInfo,
  WindowStats,
  ClaudeModel,
  AccountUsageStatsResponse,
  TempUnschedulableStatus,
  AdminDataPayload,
  AdminDataImportResult,
  CodexSessionImportRequest,
  CodexSessionImportResult,
  OpenAICodexPATCreateRequest,
  CheckMixedChannelRequest,
  CheckMixedChannelResponse,
  UpstreamBillingProbeResult,
  UpstreamBillingProbeSettings,
  UpstreamBillingRatesResponse,
  OllamaCloudUsageSettings,
  OllamaCloudUsageState,
  OpenCodeGoUsageSettings,
  OpenCodeGoUsageState,
  GrokMediaEligibilityMode,
  GrokMediaEligibilityState,
  GrokModelDiagnostics,
  AccountPlatform,
  AccountType
} from '@/types'
import type {
  OpenAIReferralRefreshResult,
  OpenAIReferralSendResult
} from '@/types/openaiReferrals'


export interface BulkAccountFilters {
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
  lite?: string
  include_scheduler_score?: string
  sort_by?: string
  sort_order?: string
  [key: string]: string | undefined
}

export interface BulkAccountTargetPreview {
  count: number
  platforms: string[]
  types: string[]
  capabilities?: import('@/utils/accountEditCapabilities').AccountEditCapabilities
}

export interface BulkAccountTargetRef {
  id: number
  platform: string
  type: string
  parent_account_id?: number | null
  upstream_protocol?: string
  quota_dimension?: string
}

export interface BulkAccountTargetResolution {
  items: BulkAccountTargetRef[]
  total: number
}

export interface AccountBatchDeletePreviewAccount {
  id: number
  name: string
  platform: string
  type: string
  parent_account_id?: number | null
  upstream_protocol?: Account['upstream_protocol']
  is_shadow: boolean
}

export interface AccountBatchDeleteSummary {
  direct_count: number
  shadow_count: number
  missing_count: number
  platforms: string[]
  types: string[]
  group_count?: number
  scheduled_count?: number
  usage_count?: number
  monitor_count?: number
}

export interface AccountBatchDeletePreview {
  filters_hash: string
  preview_token: string
  confirmed_hash: string
  confirmed_count: number
  account_ids: number[]
  accounts: AccountBatchDeletePreviewAccount[]
  matched_count: number
  summary: AccountBatchDeleteSummary
  expires_at: string
}

export interface AccountBatchDeleteResult {
  deleted_count: number
  direct_deleted_count?: number
  shadow_count?: number
  missing_count?: number
}

export interface AccountBatchDeleteConfirmPayload {
  filters: BulkAccountFilters
  filters_hash: string
  preview_token: string
  confirmed_hash: string
  confirmed_count: number
}

const successfulPrivacyModes = new Set(['training_off', 'privacy_set'])
const failedPrivacyModes = new Set(['training_set_failed', 'training_set_cf_blocked', 'privacy_set_failed'])

const getAccountPrivacyMode = (account: Account): string => {
  const mode = account.extra?.privacy_mode
  return typeof mode === 'string' ? mode.trim() : ''
}

const assertPrivacySetSuccessfully = (account: Account): void => {
  const privacyMode = getAccountPrivacyMode(account)
  if (successfulPrivacyModes.has(privacyMode)) return
  if (failedPrivacyModes.has(privacyMode) || privacyMode === '') {
    throw new Error('Privacy setting failed')
  }
  throw new Error(`Unexpected privacy mode: ${privacyMode}`)
}
/**
 * List all accounts with pagination
 * @param page - Page number (default: 1)
 * @param pageSize - Items per page (default: 20)
 * @param filters - Optional filters
 * @returns Paginated list of accounts
 */
export async function list(
  page: number = 1,
  pageSize: number = 20,
  filters?: BulkAccountFilters,
  options?: {
    signal?: AbortSignal
  }
): Promise<PaginatedResponse<AccountListItem>> {
  const { data } = await apiClient.get<PaginatedResponse<AccountListItem>>('/admin/accounts', {
    params: {
      page,
      page_size: pageSize,
      ...filters
    },
    signal: options?.signal
  })
  return data
}

export interface AccountListWithEtagResult {
  notModified: boolean
  etag: string | null
  data: PaginatedResponse<AccountListItem> | null
}

export interface AccountUpstreamBillingRatesWithEtagResult {
  notModified: boolean
  etag: string | null
  data: UpstreamBillingRatesResponse | null
}

export async function getUpstreamBillingRatesWithEtag(
  page: number = 1,
  pageSize: number = 20,
  filters?: {
    platform?: string
    type?: string
    status?: string
    group?: string
    search?: string
    privacy_mode?: string
    shadow_type?: string
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: {
    signal?: AbortSignal
    etag?: string | null
  }
): Promise<AccountUpstreamBillingRatesWithEtagResult> {
  const headers: Record<string, string> = {}
  if (options?.etag) headers['If-None-Match'] = options.etag

  const response = await apiClient.get<UpstreamBillingRatesResponse>('/admin/accounts/upstream-billing-rates', {
    params: { page, page_size: pageSize, ...filters },
    headers,
    signal: options?.signal,
    validateStatus: (status) => (status >= 200 && status < 300) || status === 304
  })

  const etagHeader = typeof response.headers?.etag === 'string' ? response.headers.etag : null
  if (response.status === 304) return { notModified: true, etag: etagHeader, data: null }
  return { notModified: false, etag: etagHeader, data: response.data }
}

export async function listWithEtag(
  page: number = 1,
  pageSize: number = 20,
  filters?: BulkAccountFilters,
  options?: {
    signal?: AbortSignal
    etag?: string | null
  }
): Promise<AccountListWithEtagResult> {
  const headers: Record<string, string> = {}
  if (options?.etag) {
    headers['If-None-Match'] = options.etag
  }

  const response = await apiClient.get<PaginatedResponse<AccountListItem>>('/admin/accounts', {
    params: {
      page,
      page_size: pageSize,
      ...filters
    },
    headers,
    signal: options?.signal,
    validateStatus: (status) => (status >= 200 && status < 300) || status === 304
  })

  const etagHeader = typeof response.headers?.etag === 'string' ? response.headers.etag : null
  if (response.status === 304) {
    return {
      notModified: true,
      etag: etagHeader,
      data: null
    }
  }

  return {
    notModified: false,
    etag: etagHeader,
    data: response.data
  }
}

/**
 * Get account by ID
 * @param id - Account ID
 * @returns Account details
 */
export async function getById(id: number, signal?: AbortSignal): Promise<Account> {
  const { data } = signal
    ? await apiClient.get<Account>(`/admin/accounts/${id}`, { signal })
    : await apiClient.get<Account>(`/admin/accounts/${id}`)
  return data
}

export async function prepareOpenAISiwcParent(id: number): Promise<Account> {
  const { data } = await apiClient.get<Account>(`/admin/accounts/${id}`, { params: { prepare_siwc_parent: 1 } })
  return data
}

export async function getCapacity(id: number, signal?: AbortSignal): Promise<AccountCapacitySnapshot> {
  const { data } = await apiClient.get<AccountCapacitySnapshot>(`/admin/accounts/${id}/capacity`, { signal })
  return data
}

/**
 * Create new account
 * @param accountData - Account data
 * @returns Created account
 */
export async function create(accountData: CreateAccountRequest): Promise<Account> {
  const { data } = await apiClient.post<Account>('/admin/accounts', accountData)
  return data
}

/**
 * Duplicate an account while keeping credentials on the server.
 * @param id - Source account ID
 * @returns Newly created account
 */
const duplicateOperationKeys = new Map<number, string>()

function duplicateOperationStorageKey(id: number): string {
  return `sub2api:admin:account-duplicate:${id}`
}

function getStoredDuplicateOperationKey(id: number): string | null {
  try {
    return globalThis.sessionStorage?.getItem(duplicateOperationStorageKey(id)) ?? null
  } catch {
    return null
  }
}

function storeDuplicateOperationKey(id: number, key: string | null): void {
  try {
    if (key) globalThis.sessionStorage?.setItem(duplicateOperationStorageKey(id), key)
    else globalThis.sessionStorage?.removeItem(duplicateOperationStorageKey(id))
  } catch {
    // In-memory retry protection still works when browser storage is unavailable.
  }
}

export async function duplicate(id: number): Promise<Account> {
  let idempotencyKey = duplicateOperationKeys.get(id) ?? getStoredDuplicateOperationKey(id)
  if (!idempotencyKey) {
    const requestID = globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
    idempotencyKey = `account-duplicate-${id}-${requestID}`
  }
  duplicateOperationKeys.set(id, idempotencyKey)
  storeDuplicateOperationKey(id, idempotencyKey)
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/duplicate`, undefined, {
    headers: { 'Idempotency-Key': idempotencyKey }
  })
  duplicateOperationKeys.delete(id)
  storeDuplicateOperationKey(id, null)
  return data
}

/**
 * Update account
 * @param id - Account ID
 * @param updates - Fields to update
 * @returns Updated account
 */
export async function update(id: number, updates: UpdateAccountRequest): Promise<Account> {
  const { data } = await apiClient.put<Account>(`/admin/accounts/${id}`, updates)
  return data
}

export async function getGrokMediaEligibility(id: number): Promise<GrokMediaEligibilityState> {
  const { data } = await apiClient.get<GrokMediaEligibilityState>(
    `/admin/accounts/${id}/grok-media-eligibility`
  )
  return data
}

export async function updateGrokMediaEligibility(
  id: number,
  mode: GrokMediaEligibilityMode
): Promise<GrokMediaEligibilityState> {
  const { data } = await apiClient.put<GrokMediaEligibilityState>(
    `/admin/accounts/${id}/grok-media-eligibility`,
    { mode }
  )
  return data
}

/**
 * Check mixed-channel risk for account-group binding.
 */
export async function checkMixedChannelRisk(
  payload: CheckMixedChannelRequest
): Promise<CheckMixedChannelResponse> {
  const { data } = await apiClient.post<CheckMixedChannelResponse>('/admin/accounts/check-mixed-channel', payload)
  return data
}

/**
 * Delete account
 * @param id - Account ID
 * @returns Success confirmation
 */
export async function deleteAccount(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/accounts/${id}`)
  return data
}

/**
 * Toggle account status
 * @param id - Account ID
 * @param status - New status
 * @returns Updated account
 */
export async function toggleStatus(id: number, status: 'active' | 'inactive'): Promise<Account> {
  return update(id, { status })
}

/**
 * Test account connectivity
 * @param id - Account ID
 * @returns Test result
 */
export async function testAccount(id: number): Promise<{
  success: boolean
  message: string
  latency_ms?: number
}> {
  const { data } = await apiClient.post<{
    success: boolean
    message: string
    latency_ms?: number
  }>(`/admin/accounts/${id}/test`)
  return data
}

/**
 * Refresh account credentials
 * @param id - Account ID
 * @returns Updated account
 */
export type RefreshCredentialsResult =
  | { account: Account; message: string; warning: 'missing_project_id_temporary' }
  | { account: Account; message?: never; warning?: never }

export interface RefreshCredentialsOptions {
  timeout?: number
}

export async function refreshCredentials(id: number, options?: RefreshCredentialsOptions): Promise<RefreshCredentialsResult> {
  if (typeof options?.timeout === 'number') {
    const { data } = await apiClient.post<Account | RefreshCredentialsResult>(`/admin/accounts/${id}/refresh`, undefined, {
      timeout: options.timeout
    })
    return 'account' in data ? data : { account: data }
  }

  const { data } = await apiClient.post<Account | RefreshCredentialsResult>(`/admin/accounts/${id}/refresh`)
  return 'account' in data ? data : { account: data }
}

/**
 * Apply OAuth credentials after re-authorization.
 *
 * Unlike `update()`, this endpoint:
 * - never overwrites the whole `extra` JSONB (merges incrementally instead),
 *   so persistent settings like `base_rpm`, `window_cost_limit`, `max_sessions`,
 *   `quota_*` and `privacy_mode` are preserved
 * - clears the account error and invalidates the token cache server-side
 */
export async function applyOAuthCredentials(
  id: number,
  payload: {
    type: 'oauth' | 'web' | 'setup-token'
    credentials: Record<string, unknown>
    extra?: Record<string, unknown>
  }
): Promise<Account> {
  const { data } = await apiClient.post<Account>(
    `/admin/accounts/${id}/apply-oauth-credentials`,
    payload
  )
  return data
}

/**
 * Get account usage statistics
 * @param id - Account ID
 * @param days - Number of days (default: 30)
 * @returns Account usage statistics with history, summary, and models
 */
export async function getStats(id: number, days: number = 30): Promise<AccountUsageStatsResponse> {
  const { data } = await apiClient.get<AccountUsageStatsResponse>(`/admin/accounts/${id}/stats`, {
    params: { days }
  })
  return data
}

/**
 * Clear account error
 * @param id - Account ID
 * @returns Updated account
 */
export async function clearError(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/clear-error`)
  return data
}

/**
 * Get account usage information (5h/7d window)
 * @param id - Account ID
 * @returns Account usage info
 */
export async function getUsage(
  id: number,
  source?: 'passive' | 'active',
  options?: boolean | {
    force?: boolean
  }
): Promise<AccountUsageInfo> {
  const params: Record<string, string | boolean> = {}
  if (source) {
    params.source = source
  }
  const force = typeof options === 'boolean' ? options : options?.force
  if (force) {
    params.force = true
  }

  const { data } = await apiClient.get<AccountUsageInfo>(`/admin/accounts/${id}/usage`, {
    params: Object.keys(params).length > 0 ? params : undefined
  })
  return data
}

export interface BatchAccountUsageResponse {
  usage: Record<string, AccountUsageInfo>
  errors: Record<string, string>
}

export async function getBatchUsage(accountIds: number[], force?: boolean): Promise<BatchAccountUsageResponse> {
  const { data } = await apiClient.post<BatchAccountUsageResponse>('/admin/accounts/usage/batch', {
    account_ids: accountIds,
    force: force === true
  })
  return data
}

/**
 * Clear account rate limit status
 * @param id - Account ID
 * @returns Updated account
 */
export async function clearRateLimit(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(
    `/admin/accounts/${id}/clear-rate-limit`
  )
  return data
}

/**
 * Recover account runtime state in one call
 * @param id - Account ID
 * @returns Updated account
 */
export async function recoverState(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/recover-state`)
  return data
}

/**
 * Reset account quota usage
 * @param id - Account ID
 * @returns Updated account
 */
export async function resetAccountQuota(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(
    `/admin/accounts/${id}/reset-quota`
  )
  return data
}

/**
 * Get temporary unschedulable status
 * @param id - Account ID
 * @returns Status with detail state if active
 */
export async function getTempUnschedulableStatus(id: number): Promise<TempUnschedulableStatus> {
  const { data } = await apiClient.get<TempUnschedulableStatus>(
    `/admin/accounts/${id}/temp-unschedulable`
  )
  return data
}

/**
 * Reset temporary unschedulable status
 * @param id - Account ID
 * @returns Success confirmation
 */
export async function resetTempUnschedulable(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/admin/accounts/${id}/temp-unschedulable`
  )
  return data
}

/**
 * Generate OAuth authorization URL
 * @param endpoint - API endpoint path
 * @param config - Proxy configuration
 * @returns Auth URL and session ID
 */
export async function generateAuthUrl(
  endpoint: string,
  config: Record<string, unknown> = {}
): Promise<{ auth_url: string; session_id: string }> {
  const { data } = await apiClient.post<{ auth_url: string; session_id: string }>(endpoint, config)
  return data
}

/**
 * Exchange authorization code for tokens
 * @param endpoint - API endpoint path
 * @param exchangeData - Session ID, code, and optional proxy config
 * @returns Token information
 */
export async function exchangeCode(
  endpoint: string,
  exchangeData: { session_id: string; code: string; state?: string; proxy_id?: number; client_id?: string }
): Promise<Record<string, unknown>> {
  const { data } = await apiClient.post<Record<string, unknown>>(endpoint, exchangeData)
  return data
}

export interface OpenAISiwcAuthURL {
  auth_url: string
  session_id: string
  client_id: string
  redirect_uri: string
  oauth_flow: 'siwc'
  account_id?: number
  agent_name: string
}

type OpenAISiwcAccountTarget =
  | { account_id: number; create_shadow?: never }
  | { create_shadow: OpenAISiwcCreateShadowOptions; account_id?: never }

export type OpenAISiwcRefreshRequest = OpenAISiwcAccountTarget & {
  oauth_flow: 'siwc'
  refresh_token: string
  client_id?: string
  proxy_id?: number | null
}

export async function generateOpenAISiwcAuthUrl(target: number | OpenAISiwcCreateShadowOptions, proxyId?: number | null): Promise<OpenAISiwcAuthURL> {
  const accountTarget: OpenAISiwcAccountTarget = typeof target === 'number' ? { account_id: target } : { create_shadow: target }
  const { data } = await apiClient.post<OpenAISiwcAuthURL>('/admin/openai/generate-auth-url', {
    oauth_flow: 'siwc', ...accountTarget, ...(proxyId ? { proxy_id: proxyId } : {})
  })
  return data
}

export async function exchangeOpenAISiwcCode(accountId: number | undefined, sessionId: string, callbackUrl: string, signal?: AbortSignal): Promise<Account> {
  const { data } = await apiClient.post<Account>('/admin/openai/exchange-code', {
    oauth_flow: 'siwc', ...(accountId !== undefined ? { account_id: accountId } : {}), session_id: sessionId, callback_url: callbackUrl
  }, signal ? { signal } : undefined)
  return data
}

export async function importOpenAISiwcRefreshToken(payload: OpenAISiwcRefreshRequest, signal?: AbortSignal): Promise<Account> {
  const { data } = await apiClient.post<Account>('/admin/openai/refresh-token', payload, signal ? { signal } : undefined)
  return data
}

export async function revokeOpenAISiwcAuthorization(accountId: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/openai/accounts/${accountId}/revoke`)
  return data
}

export interface OpenAIWebOAuthExchangeCodePayload {
  session_id: string
  code: string
  state: string
  proxy_id?: number
  client_id?: string
}

export async function exchangeOpenAIWebOAuthCode(
  accountId: number,
  payload: OpenAIWebOAuthExchangeCodePayload
): Promise<Record<string, unknown>> {
  const { data } = await apiClient.post<Record<string, unknown>>(
    `/admin/openai/web/accounts/${accountId}/oauth/exchange-code`,
    payload
  )
  return data
}

/**
 * Batch create accounts
 * @param accounts - Array of account data
 * @returns Results of batch creation
 */
export async function batchCreate(accounts: CreateAccountRequest[]): Promise<{
  success: number
  failed: number
  results: Array<{ success: boolean; account?: Account; error?: string }>
}> {
  const { data } = await apiClient.post<{
    success: number
    failed: number
    results: Array<{ success: boolean; account?: Account; error?: string }>
  }>('/admin/accounts/batch', { accounts })
  return data
}

/**
 * Batch update credentials fields for multiple accounts
 * @param request - Batch update request containing account IDs, field name, and value
 * @returns Results of batch update
 */
export async function batchUpdateCredentials(request: {
  account_ids: number[]
  field: string
  value: any
}): Promise<{
  success: number
  failed: number
  results: Array<{ account_id: number; success: boolean; error?: string }>
}> {
  const { data } = await apiClient.post<{
    success: number
    failed: number
    results: Array<{ account_id: number; success: boolean; error?: string }>
  }>('/admin/accounts/batch-update-credentials', request)
  return data
}

/**
 * Bulk update multiple accounts
 * @param accountIds - Array of account IDs
 * @param updates - Fields to update
 * @returns Success confirmation
 */
export async function bulkUpdate(
  accountIdsOrPayload: number[] | Record<string, unknown>,
  updates?: Record<string, unknown>
): Promise<{
  success: number
  failed: number
  success_ids?: number[]
  failed_ids?: number[]
  long_context_inherited_count?: number
  results: Array<{ account_id: number; success: boolean; error?: string }>
  }> {
  const payload = Array.isArray(accountIdsOrPayload)
    ? {
        account_ids: accountIdsOrPayload,
        ...(updates ?? {})
      }
    : accountIdsOrPayload
  const { data } = await apiClient.post<{
    success: number
    failed: number
    success_ids?: number[]
    failed_ids?: number[]
    long_context_inherited_count?: number
    results: Array<{ account_id: number; success: boolean; error?: string }>
  }>('/admin/accounts/bulk-update', payload)
  return data
}

export async function previewBulkUpdateTargets(
  filters: BulkAccountFilters
): Promise<BulkAccountTargetPreview> {
  const { data } = await apiClient.post<BulkAccountTargetPreview>('/admin/accounts/bulk-update/preview', {
    filters
  })
  return data
}

export async function resolveBulkUpdateTargets(
  target: BulkAccountFilters | { account_ids: number[] }
): Promise<BulkAccountTargetResolution> {
  const body = Array.isArray(target.account_ids) ? target : { filters: target }
  const { data } = await apiClient.post<BulkAccountTargetResolution>('/admin/accounts/bulk-update/resolve', body)
  return data
}

/**
 * Get account today statistics
 * @param id - Account ID
 * @returns Today's stats (requests, tokens, cost)
 */
export async function getTodayStats(id: number): Promise<WindowStats> {
  const { data } = await apiClient.get<WindowStats>(`/admin/accounts/${id}/today-stats`)
  return data
}

export interface BatchTodayStatsResponse {
  stats: Record<string, WindowStats>
}

/**
 * 批量获取多个账号的今日统计
 * @param accountIds - 账号 ID 列表
 * @returns 以账号 ID（字符串）为键的统计映射
 */
export async function getBatchTodayStats(accountIds: number[]): Promise<BatchTodayStatsResponse> {
  const { data } = await apiClient.post<BatchTodayStatsResponse>('/admin/accounts/today-stats/batch', {
    account_ids: accountIds
  })
  return data
}

/**
 * Set account schedulable status
 * @param id - Account ID
 * @param schedulable - Whether the account should participate in scheduling
 * @returns Updated account
 */
export async function setSchedulable(id: number, schedulable: boolean): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/schedulable`, {
    schedulable
  })
  return data
}

/**
 * Get available models for an account
 * @param id - Account ID
 * @param options.refresh - When true, asks the backend to refresh from the upstream provider first
 * @returns List of available models for this account
 */
export interface GetAvailableModelsOptions {
  refresh?: boolean
}

export async function getAvailableModels(id: number, options: GetAvailableModelsOptions = {}): Promise<ClaudeModel[]> {
  const config = options.refresh ? { params: { refresh: true } } : undefined
  const { data } = await apiClient.get<ClaudeModel[]>(`/admin/accounts/${id}/models`, config)
  return data
}

export interface SyncUpstreamModelsResult {
  models: string[]
  metadata?: Record<string, UpstreamModelMetadata>
  warnings?: UpstreamModelSyncWarning[]
  discovery_source?: 'upstream' | 'configured_fallback'
  grok_model_diagnostics?: GrokModelDiagnostics
}

export interface UpstreamModelSyncWarning {
  code: string
  message: string
}

export interface UpstreamModelMetadata {
  id: string
  display_name?: string
  description?: string
  reasoning?: boolean
  default_reasoning_level?: string
  supported_reasoning_levels?: string[]
  input_modalities?: string[]
  context_window?: number
  max_context_window?: number
  max_output_tokens?: number
}

/**
 * Sync live supported models from the account's upstream model-list endpoint
 * @param id - Account ID
 * @returns List of model IDs returned by the upstream
 */
export async function syncUpstreamModels(id: number): Promise<SyncUpstreamModelsResult> {
  const { data } = await apiClient.post<SyncUpstreamModelsResult>(`/admin/accounts/${id}/models/sync-upstream`)
  return data
}

export interface SyncUpstreamPreviewParams {
  platform: string
  type: string
  base_url?: string
  api_key: string
  model_mapping?: Record<string, string>
}

/**
 * Preview upstream models without a saved account (create-flow)
 * @param params - Connection credentials
 * @returns List of model IDs returned by the upstream
 */
export async function syncUpstreamModelsPreview(params: SyncUpstreamPreviewParams): Promise<SyncUpstreamModelsResult> {
  const { data } = await apiClient.post<SyncUpstreamModelsResult>('/admin/accounts/models/sync-upstream-preview', params)
  return data
}

export interface BatchAvailableModelsRepresentativeAccount {
  id: number
  name: string
  platform: AccountPlatform
  type: AccountType
}

export interface BatchAvailableModelsResponse {
  count: number
  signature_count: number
  models: ClaudeModel[]
  representative_accounts: BatchAvailableModelsRepresentativeAccount[]
}

export async function getBatchAvailableModels(accountIds: number[]): Promise<BatchAvailableModelsResponse> {
  const { data } = await apiClient.post<BatchAvailableModelsResponse>('/admin/accounts/models/batch', {
    account_ids: accountIds
  })
  return data
}

export interface CRSPreviewAccount {
  crs_account_id: string
  kind: string
  name: string
  platform: string
  type: string
}

export interface PreviewFromCRSResult {
  new_accounts: CRSPreviewAccount[]
  existing_accounts: CRSPreviewAccount[]
}

export async function previewFromCrs(params: {
  base_url: string
  username: string
  password: string
}): Promise<PreviewFromCRSResult> {
  const { data } = await apiClient.post<PreviewFromCRSResult>('/admin/accounts/sync/crs/preview', params)
  return data
}

export async function syncFromCrs(params: {
  base_url: string
  username: string
  password: string
  sync_proxies?: boolean
  selected_account_ids?: string[]
}): Promise<{
  created: number
  updated: number
  skipped: number
  failed: number
  items: Array<{
    crs_account_id: string
    kind: string
    name: string
    action: string
    error?: string
  }>
}> {
  const { data } = await apiClient.post<{
    created: number
    updated: number
    skipped: number
    failed: number
    items: Array<{
      crs_account_id: string
      kind: string
      name: string
      action: string
      error?: string
    }>
  }>('/admin/accounts/sync/crs', params, {
    timeout: 180000 // 180s timeout: sync refreshes each existing account's OAuth token serially
  })
  return data
}

export async function exportData(options?: {
  ids?: number[]
  filters?: BulkAccountFilters
  includeProxies?: boolean
}): Promise<AdminDataPayload> {
  const params: Record<string, string> = {}
  if (options?.ids && options.ids.length > 0) {
    params.ids = options.ids.join(',')
  } else if (options?.filters) {
    const {
      platform,
      type,
      status,
      openai_plan_type,
      shadow_type,
      group,
      group_exclude,
      group_match,
      privacy_mode,
      has_refresh_token,
      search,
      last_used_filter,
      last_used_start_date,
      last_used_end_date,
      timezone,
      sort_by,
      sort_order
    } = options.filters
    if (platform) params.platform = platform
    if (type) params.type = type
    if (status) params.status = status
    if (openai_plan_type) params.openai_plan_type = openai_plan_type
    if (shadow_type) params.shadow_type = shadow_type
    if (group) params.group = group
    if (group_exclude) params.group_exclude = group_exclude
    if (group_match) params.group_match = group_match
    if (privacy_mode) params.privacy_mode = privacy_mode
    if (has_refresh_token) params.has_refresh_token = has_refresh_token
    if (search) params.search = search
    if (last_used_filter) params.last_used_filter = last_used_filter
    if (last_used_start_date) params.last_used_start_date = last_used_start_date
    if (last_used_end_date) params.last_used_end_date = last_used_end_date
    if (timezone) params.timezone = timezone
    if (sort_by) params.sort_by = sort_by
    if (sort_order) params.sort_order = sort_order
  }
  if (options?.includeProxies === false) {
    params.include_proxies = 'false'
  }
  const { data } = await apiClient.get<AdminDataPayload>('/admin/accounts/data', { params })
  return data
}

export async function importData(payload: {
  data: AdminDataPayload
  skip_default_group_bind?: boolean
}): Promise<AdminDataImportResult> {
  const { data } = await apiClient.post<AdminDataImportResult>('/admin/accounts/data', {
    data: payload.data,
    skip_default_group_bind: payload.skip_default_group_bind
  })
  return data
}

export async function importCodexSession(payload: CodexSessionImportRequest): Promise<CodexSessionImportResult> {
  const { data } = await apiClient.post<CodexSessionImportResult>('/admin/accounts/import/codex-session', payload, {
    timeout: 120000 // 120s timeout for large session imports
  })
  return data
}

export async function createOpenAICodexPAT(payload: OpenAICodexPATCreateRequest): Promise<Account> {
  const { data } = await apiClient.post<Account>('/admin/openai/create-from-codex-pat', payload)
  return data
}

/**
 * Get Antigravity default model mapping from backend
 * @returns Default model mapping (from -> to)
 */
export async function getAntigravityDefaultModelMapping(): Promise<Record<string, string>> {
  const { data } = await apiClient.get<Record<string, string>>(
    '/admin/accounts/antigravity/default-model-mapping'
  )
  return data
}

/**
 * Get Kiro default model mapping from backend
 * @returns Default model mapping (from -> to)
 */
export async function getKiroDefaultModelMapping(): Promise<Record<string, string>> {
  const { data } = await apiClient.get<Record<string, string>>('/admin/accounts/kiro/default-model-mapping')
  return data
}

/**
 * Refresh OpenAI token using refresh token
 * @param refreshToken - The refresh token
 * @param proxyId - Optional proxy ID
 * @returns Token information including access_token, email, etc.
 */
export async function refreshOpenAIToken(
  refreshToken: string,
  proxyId?: number | null,
  endpoint: string = '/admin/openai/refresh-token',
  clientId?: string
): Promise<Record<string, unknown>> {
  const payload: { refresh_token: string; proxy_id?: number; client_id?: string } = {
    refresh_token: refreshToken
  }
  if (proxyId) {
    payload.proxy_id = proxyId
  }
  if (clientId) {
    payload.client_id = clientId
  }
  const { data } = await apiClient.post<Record<string, unknown>>(endpoint, payload)
  return data
}

/**
 * Batch operation result type
 */
export interface BatchOperationResult {
  total: number
  success: number
  failed: number
  success_ids?: number[]
  failed_ids?: number[]
  errors?: Array<{ account_id: number; error: string }>
  warnings?: Array<{ account_id: number; warning: string }>
}

/**
 * Revert account proxy to original before fallback
 * @param id - Account ID
 * @returns Success confirmation
 */
export async function revertProxyFallback(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>(`/admin/accounts/${id}/revert-proxy-fallback`)
  return data
}

/**
 * Delete multiple accounts with bounded server-side concurrency.
 */
export async function batchDelete(accountIds: number[]): Promise<BatchOperationResult> {
  const { data } = await apiClient.post<BatchOperationResult>('/admin/accounts/batch-delete', {
    account_ids: accountIds
  })
  return data
}

export async function previewBatchDelete(filters: BulkAccountFilters): Promise<AccountBatchDeletePreview> {
  const { data } = await apiClient.post<AccountBatchDeletePreview>('/admin/accounts/batch-delete/preview', {
    filters
  })
  return data
}

export async function confirmBatchDelete(
  payload: AccountBatchDeleteConfirmPayload
): Promise<AccountBatchDeleteResult> {
  const { data } = await apiClient.post<AccountBatchDeleteResult>('/admin/accounts/batch-delete', payload)
  return data
}

/**
 * Batch clear account errors
 * @param accountIds - Array of account IDs
 * @returns Batch operation result
 */
export async function batchClearError(accountIds: number[]): Promise<BatchOperationResult> {
  const { data } = await apiClient.post<BatchOperationResult>('/admin/accounts/batch-clear-error', {
    account_ids: accountIds
  })
  return data
}

/**
 * Batch refresh account credentials
 * @param accountIds - Array of account IDs
 * @returns Batch operation result
 */
export async function batchRefresh(accountIds: number[]): Promise<BatchOperationResult> {
  const { data } = await apiClient.post<BatchOperationResult>(
    '/admin/accounts/batch-refresh',
    { account_ids: accountIds },
    { timeout: 120000 } // 120s timeout for large batch refreshes
  )
  return data
}

/**
 * Set privacy for an Antigravity OAuth account
 * @param id - Account ID
 * @returns Updated account
 */
export async function setPrivacy(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/set-privacy`)
  assertPrivacySetSuccessfully(data)
  return data
}

/**
 * OpenAI / Codex rate-limit reset feature: query and reset upstream usage.
 */
export interface OpenAIRateLimitWindow {
  used_percent: number
  limit_window_seconds: number
  reset_after_seconds: number
  reset_at: number
}

export interface OpenAIRateLimit {
  allowed: boolean
  limit_reached: boolean
  primary_window?: OpenAIRateLimitWindow | null
  secondary_window?: OpenAIRateLimitWindow | null
}

export interface OpenAIAdditionalRateLimit {
  limit_name: string
  metered_feature: string
  rate_limit?: OpenAIRateLimit | null
}

export interface OpenAIRateLimitResetCreditDetail {
  expires_at?: string
}

export interface OpenAIRateLimitResetCredits {
  available_count: number
  credits?: OpenAIRateLimitResetCreditDetail[]
}

export interface OpenAICodexCredits {
  has_credits: boolean
  unlimited: boolean
  balance: string | null
}

export interface OpenAIQuotaUsage {
  user_id?: string
  account_id?: string
  email?: string
  plan_type?: string
  rate_limit?: OpenAIRateLimit | null
  additional_rate_limits?: OpenAIAdditionalRateLimit[]
  rate_limit_reset_credits?: OpenAIRateLimitResetCredits | null
  credits?: OpenAICodexCredits | null
  fetched_at: number
  observed_at_unix_nano?: string
}

export interface OpenAIQuotaResetCredit {
  id?: string
  reset_type?: string
  status?: string
  granted_at?: string
  expires_at?: string
  redeem_started_at?: string
  redeemed_at?: string
}

export interface OpenAIQuotaResetResult {
  code: string
  credit?: OpenAIQuotaResetCredit | null
  windows_reset: number
  quota?: OpenAIQuotaUsage | null
  account?: Account | null
  cache_refreshed: boolean
  account_state_recovered: boolean
  warning_code?:
    | 'reset_credit_cache_refresh_failed'
    | 'account_state_recovery_failed'
    | 'account_state_refresh_failed'
}

/** Usage payload plus whether the reset-credit snapshot was persisted. */
export interface OpenAIQuotaRefreshResult extends OpenAIQuotaUsage {
  cache_persisted: boolean
  credits_cache_persisted?: boolean
}

/** Atomically update only the local Codex credit-usage permission. */
export function setOpenAIAllowCredits(id: number, allowCredits: boolean): Promise<Account>
export function setOpenAIAllowCredits(id: number, allowCredits: boolean, shadowID: number): Promise<{ allow_credits: boolean }>
export async function setOpenAIAllowCredits(id: number, allowCredits: boolean, shadowID?: number): Promise<Account | { allow_credits: boolean }> {
  const path = `/admin/accounts/${id}/openai-credits${siwcUsageSourceQuery(shadowID)}`
  const { data } = await apiClient.put<Account | { allow_credits: boolean }>(path, { allow_credits: allowCredits })
  return data
}

/**
 * Query the upstream quota AND persist the reset-credit snapshot on the account
 * so the card can be rehydrated without an upstream round-trip. It is a POST
 * because it writes account state (and must therefore be audited).
 *
 * The read-only `GET /admin/openai/accounts/:id/quota` endpoint still exists for
 * API consumers; the panel always wants the snapshot persisted, so it has no
 * client binding here.
 */
function siwcUsageSourceQuery(shadowID?: number): string {
  return shadowID === undefined ? '' : `?siwc_shadow_id=${encodeURIComponent(shadowID)}`
}

export async function refreshOpenAIQuota(id: number, shadowID?: number): Promise<OpenAIQuotaRefreshResult> {
  const { data } = await apiClient.post<OpenAIQuotaRefreshResult>(
    `/admin/openai/accounts/${id}/quota/refresh${siwcUsageSourceQuery(shadowID)}`
  )
  return data
}

/**
 * Consume one rate-limit-reset credit for an OpenAI/Codex OAuth account.
 *
 * The credit is non-refundable and the endpoint chains an upstream reset with an
 * upstream re-query, so it needs a larger budget than the default client
 * timeout: aborting locally would report a successful consumption as a failure
 * and invite a retry that spends a second credit.
 */
export async function resetOpenAIQuota(id: number, shadowID?: number): Promise<OpenAIQuotaResetResult> {
  const { data } = await apiClient.post<OpenAIQuotaResetResult>(
    `/admin/openai/accounts/${id}/reset-quota${siwcUsageSourceQuery(shadowID)}`,
    undefined,
    { timeout: 90_000 }
  )
  return data
}

export interface SparkShadowCreatePayload {
  name?: string
  priority?: number
  concurrency?: number
  group_ids?: number[]
}

export async function createSparkShadow(parentId: number, payload: SparkShadowCreatePayload): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${parentId}/shadow`, payload)
  return data
}

export interface ExcelShadowCreatePayload {
  name?: string
  group_ids?: number[]
  proxy_id?: number
  proxy_pool_config?: { count: number; concurrency: number }
}

export async function createExcelShadow(parentId: number, payload: ExcelShadowCreatePayload): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${parentId}/shadow`, {
    name: payload.name,
    group_ids: payload.group_ids,
    proxy_id: payload.proxy_id,
    proxy_pool_config: payload.proxy_pool_config === undefined ? undefined : {
      count: payload.proxy_pool_config.count,
      concurrency: payload.proxy_pool_config.concurrency
    },
    shadow_type: 'excel'
  })
  return data
}

export async function getUpstreamBillingProbeSettings(): Promise<UpstreamBillingProbeSettings> {
  const { data } = await apiClient.get<UpstreamBillingProbeSettings>('/admin/accounts/upstream-billing-probe/settings')
  return data
}

export async function updateUpstreamBillingProbeSettings(
  settings: UpstreamBillingProbeSettings
): Promise<UpstreamBillingProbeSettings> {
  const { data } = await apiClient.put<UpstreamBillingProbeSettings>(
    '/admin/accounts/upstream-billing-probe/settings',
    settings
  )
  return data
}

export async function setUpstreamBillingProbeEnabled(id: number, enabled: boolean): Promise<void> {
  await apiClient.put(`/admin/accounts/${id}/upstream-billing-probe`, { enabled })
}

export async function probeUpstreamBilling(id: number): Promise<UpstreamBillingProbeResult> {
  const { data } = await apiClient.post<UpstreamBillingProbeResult>(`/admin/accounts/${id}/upstream-billing-probe`)
  return data
}

export type UpstreamGroupSource = { account_id: number } | {
  platform: string
  base_url: string
  api_key: string
  proxy_id?: number | null
}

export async function previewUpstreamGroup(source: UpstreamGroupSource, signal?: AbortSignal) {
  const { data } = await apiClient.post<{ group_name?: string; group_description?: string }>(
    '/admin/accounts/upstream-billing-probe/group-preview', source, { signal }
  )
  const fields: { name?: string; notes?: string } = {}
  if (data.group_name?.trim()) fields.name = data.group_name
  if (data.group_description?.trim()) fields.notes = data.group_description
  return fields
}

export async function probeUpstreamBillingBatch(accountIds: number[]): Promise<UpstreamBillingProbeResult[]> {
  const { data } = await apiClient.post<{ results: UpstreamBillingProbeResult[] }>(
    '/admin/accounts/upstream-billing-probe/batch',
    { account_ids: accountIds }
  )
  return data.results
}

export async function getOllamaCloudUsageSettings(): Promise<OllamaCloudUsageSettings> {
  const { data } = await apiClient.get<OllamaCloudUsageSettings>('/admin/accounts/ollama-cloud-usage/settings')
  return data
}

export async function updateOllamaCloudUsageSettings(
  settings: OllamaCloudUsageSettings
): Promise<OllamaCloudUsageSettings> {
  const { data } = await apiClient.put<OllamaCloudUsageSettings>(
    '/admin/accounts/ollama-cloud-usage/settings',
    settings
  )
  return data
}

export async function getOllamaCloudUsage(id: number): Promise<OllamaCloudUsageState> {
  const { data } = await apiClient.get<OllamaCloudUsageState>(`/admin/accounts/${id}/ollama-cloud-usage`)
  return data
}

export async function saveOllamaCloudUsageSession(id: number, session: string): Promise<OllamaCloudUsageState> {
  const { data } = await apiClient.put<OllamaCloudUsageState>(`/admin/accounts/${id}/ollama-cloud-usage/session`, {
    session
  })
  return data
}

export async function deleteOllamaCloudUsageSession(id: number): Promise<OllamaCloudUsageState> {
  const { data } = await apiClient.delete<OllamaCloudUsageState>(`/admin/accounts/${id}/ollama-cloud-usage/session`)
  return data
}

export async function setOllamaCloudUsageAutoRefresh(id: number, enabled: boolean): Promise<OllamaCloudUsageState> {
  const { data } = await apiClient.put<OllamaCloudUsageState>(`/admin/accounts/${id}/ollama-cloud-usage/auto-refresh`, {
    enabled
  })
  return data
}

export async function refreshOllamaCloudUsage(id: number): Promise<OllamaCloudUsageState> {
  const { data } = await apiClient.post<OllamaCloudUsageState>(`/admin/accounts/${id}/ollama-cloud-usage/refresh`)
  return data
}

export async function getOpenCodeGoUsageSettings(): Promise<OpenCodeGoUsageSettings> {
  const { data } = await apiClient.get<OpenCodeGoUsageSettings>('/admin/accounts/opencode-go-usage/settings')
  return data
}

export async function updateOpenCodeGoUsageSettings(
  settings: OpenCodeGoUsageSettings
): Promise<OpenCodeGoUsageSettings> {
  const { data } = await apiClient.put<OpenCodeGoUsageSettings>('/admin/accounts/opencode-go-usage/settings', settings)
  return data
}

export async function getOpenCodeGoUsage(id: number): Promise<OpenCodeGoUsageState> {
  const { data } = await apiClient.get<OpenCodeGoUsageState>(`/admin/accounts/${id}/opencode-go-usage`)
  return data
}

export async function setOpenCodeGoUsageAutoRefresh(id: number, enabled: boolean): Promise<OpenCodeGoUsageState> {
  const { data } = await apiClient.put<OpenCodeGoUsageState>(
    `/admin/accounts/${id}/opencode-go-usage/auto-refresh`,
    { enabled }
  )
  return data
}

export async function refreshOpenCodeGoUsage(id: number): Promise<OpenCodeGoUsageState> {
  const { data } = await apiClient.post<OpenCodeGoUsageState>(`/admin/accounts/${id}/opencode-go-usage/refresh`)
  return data
}

export async function refreshOpenAIReferrals(id: number, shadowID?: number): Promise<OpenAIReferralRefreshResult> {
  const { data } = await apiClient.post<OpenAIReferralRefreshResult>(`/admin/openai/accounts/${id}/referrals/refresh${siwcUsageSourceQuery(shadowID)}`)
  return data
}

export async function sendOpenAIReferralInvite(
  id: number,
  payload: { email: string; program_id: string; confirmed: boolean },
  shadowID?: number
): Promise<OpenAIReferralSendResult> {
  const { data } = await apiClient.post<OpenAIReferralSendResult>(
    `/admin/openai/accounts/${id}/referrals/invite${siwcUsageSourceQuery(shadowID)}`,
    payload,
    { timeout: 90_000 }
  )
  return data
}

export const accountsAPI = {
  list,
  listWithEtag,
  getUpstreamBillingRatesWithEtag,
  getById,
  prepareOpenAISiwcParent,
  create,
  duplicate,
  update,
  getGrokMediaEligibility,
  updateGrokMediaEligibility,
  checkMixedChannelRisk,
  delete: deleteAccount,
  toggleStatus,
  testAccount,
  refreshCredentials,
  applyOAuthCredentials,
  getStats,
  clearError,
  getUsage,
  getBatchUsage,
  getTodayStats,
  getBatchTodayStats,
  clearRateLimit,
  recoverState,
  resetAccountQuota,
  getTempUnschedulableStatus,
  resetTempUnschedulable,
  setSchedulable,
  getAvailableModels,

  syncUpstreamModels,
  syncUpstreamModelsPreview,
  getBatchAvailableModels,
  generateAuthUrl,
  exchangeCode,
  exchangeOpenAIWebOAuthCode,
  generateOpenAISiwcAuthUrl,
  exchangeOpenAISiwcCode,
  importOpenAISiwcRefreshToken,
  revokeOpenAISiwcAuthorization,
  refreshOpenAIToken,
  batchCreate,
  batchUpdateCredentials,
  bulkUpdate,
  previewBulkUpdateTargets,
  resolveBulkUpdateTargets,
  previewFromCrs,
  syncFromCrs,
  exportData,
  importData,
  importCodexSession,
  createOpenAICodexPAT,
  getAntigravityDefaultModelMapping,
  getKiroDefaultModelMapping,
  batchDelete,
  previewBatchDelete,
  confirmBatchDelete,
  batchClearError,
  batchRefresh,
  setPrivacy,
  revertProxyFallback,
  refreshOpenAIQuota,
  resetOpenAIQuota,
  setOpenAIAllowCredits,
  createSparkShadow,
  createExcelShadow,
  getUpstreamBillingProbeSettings,
  updateUpstreamBillingProbeSettings,
  setUpstreamBillingProbeEnabled,
  probeUpstreamBilling,
  previewUpstreamGroup,
  probeUpstreamBillingBatch,
  getOllamaCloudUsageSettings,
  updateOllamaCloudUsageSettings,
  getOpenCodeGoUsageSettings,
  updateOpenCodeGoUsageSettings,
  getOpenCodeGoUsage,
  setOpenCodeGoUsageAutoRefresh,
  refreshOpenCodeGoUsage,
  getOllamaCloudUsage,
  saveOllamaCloudUsageSession,
  deleteOllamaCloudUsageSession,
  setOllamaCloudUsageAutoRefresh,
  refreshOllamaCloudUsage,
  refreshOpenAIReferrals,
  sendOpenAIReferralInvite
}

export default accountsAPI
