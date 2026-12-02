/**
 * Admin Proxies API endpoints
 * Handles proxy server management for administrators
 */

import { apiClient } from '../client'
import type {
  Proxy,
  ProxyAccountSummary,
  ProxyQualityCheckResult,
  CreateProxyRequest,
  UpdateProxyRequest,
  PaginatedResponse,
  AdminDataPayload,
  AdminDataImportResult,
  ProxyPoolObservabilitySnapshot,
  ProxyPoolObservabilityMemberPage,
  ProxyPoolObservabilityMemberQuery,
  ProxyPoolObservabilityLogPage,
  ProxyPoolObservabilityMemberDetail,
  ProxyPoolMemberGeo,
  ProxyTestResult,
  FetchOptions
} from '@/types'

function assertProxyArray(value: unknown): asserts value is Proxy[] {
  if (!Array.isArray(value)) {
    throw new Error('Invalid proxy list response')
  }
}

/**
 * List all proxies with pagination
 * @param page - Page number (default: 1)
 * @param pageSize - Items per page (default: 20)
 * @param filters - Optional filters
 * @returns Paginated list of proxies
 */
export async function list(
  page: number = 1,
  pageSize: number = 20,
  filters?: {
    protocol?: string
    status?: 'active' | 'inactive' | 'expired'
    search?: string
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: {
    signal?: AbortSignal
  }
): Promise<PaginatedResponse<Proxy>> {
  const { data } = await apiClient.get<PaginatedResponse<Proxy>>('/admin/proxies', {
    params: {
      page,
      page_size: pageSize,
      ...filters
    },
    signal: options?.signal
  })
  assertProxyArray(data?.items)
  return data
}

/**
 * Get all active proxies (without pagination)
 * @returns List of all active proxies
 */
export async function getAll(): Promise<Proxy[]> {
  const { data } = await apiClient.get<Proxy[]>('/admin/proxies/all')
  assertProxyArray(data)
  return data
}

/**
 * Get all active proxies with account count (sorted by creation time desc)
 * @returns List of all active proxies with account count
 */
export async function getAllWithCount(): Promise<Proxy[]> {
  const { data } = await apiClient.get<Proxy[]>('/admin/proxies/all', {
    params: { with_count: 'true' }
  })
  assertProxyArray(data)
  return data
}

/**
 * Get proxy by ID
 * @param id - Proxy ID
 * @returns Proxy details
 */
export async function getById(id: number): Promise<Proxy> {
  const { data } = await apiClient.get<Proxy>(`/admin/proxies/${id}`)
  return data
}

/**
 * Create new proxy
 * @param proxyData - Proxy data
 * @returns Created proxy
 */
export async function create(proxyData: CreateProxyRequest): Promise<Proxy> {
  const { data } = await apiClient.post<Proxy>('/admin/proxies', proxyData)
  return data
}

/**
 * Update proxy
 * @param id - Proxy ID
 * @param updates - Fields to update
 * @returns Updated proxy
 */
export async function update(id: number, updates: UpdateProxyRequest): Promise<Proxy> {
  const { data } = await apiClient.put<Proxy>(`/admin/proxies/${id}`, updates)
  return data
}

/**
 * Delete proxy
 * @param id - Proxy ID
 * @returns Success confirmation
 */
export async function deleteProxy(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/proxies/${id}`)
  return data
}

/**
 * Toggle proxy status
 * @param id - Proxy ID
 * @param status - New status
 * @returns Updated proxy
 */
export async function toggleStatus(id: number, status: 'active' | 'inactive'): Promise<Proxy> {
  return update(id, { status })
}

/**
 * Test proxy connectivity
 * @param id - Proxy ID
 * @returns Test result with IP info
 */
export async function testProxy(id: number): Promise<{
  success: boolean
  message: string
  latency_ms?: number
  ip_address?: string
  city?: string
  region?: string
  country?: string
  country_code?: string
}> {
  const { data } = await apiClient.post<{
    success: boolean
    message: string
    latency_ms?: number
    ip_address?: string
    city?: string
    region?: string
    country?: string
    country_code?: string
  }>(`/admin/proxies/${id}/test`)
  return data
}

/**
 * Check proxy quality across common AI targets
 * @param id - Proxy ID
 * @returns Quality check result
 */
export async function checkProxyQuality(id: number): Promise<ProxyQualityCheckResult> {
  const { data } = await apiClient.post<ProxyQualityCheckResult>(`/admin/proxies/${id}/quality-check`)
  return data
}

/**
 * Get proxy usage statistics
 * @param id - Proxy ID
 * @returns Proxy usage statistics
 */
export async function getStats(id: number): Promise<{
  total_accounts: number
  active_accounts: number
  total_requests: number
  success_rate: number
  average_latency: number
}> {
  const { data } = await apiClient.get<{
    total_accounts: number
    active_accounts: number
    total_requests: number
    success_rate: number
    average_latency: number
  }>(`/admin/proxies/${id}/stats`)
  return data
}

/**
 * Get accounts using a proxy
 * @param id - Proxy ID
 * @returns List of accounts using the proxy
 */
export async function getProxyAccounts(id: number): Promise<ProxyAccountSummary[]> {
  const { data } = await apiClient.get<ProxyAccountSummary[]>(`/admin/proxies/${id}/accounts`)
  return data
}

export async function getPoolObservability(
  proxyId: number,
  options?: FetchOptions
): Promise<ProxyPoolObservabilitySnapshot> {
  const { data } = await apiClient.get<ProxyPoolObservabilitySnapshot>(
    `/admin/proxies/${proxyId}/pool-observability`,
    { signal: options?.signal }
  )
  return data
}

export async function listPoolObservabilityMembers(
  proxyId: number,
  params: ProxyPoolObservabilityMemberQuery = {},
  options?: FetchOptions
): Promise<ProxyPoolObservabilityMemberPage> {
  const { data } = await apiClient.get<ProxyPoolObservabilityMemberPage>(
    `/admin/proxies/${proxyId}/pool-observability/members`,
    {
      params,
      signal: options?.signal
    }
  )
  return data
}

export async function getPoolObservabilityMemberGeos(
  proxyId: number,
  memberIds: number[],
  options?: FetchOptions
): Promise<ProxyPoolMemberGeo[]> {
  const { data } = await apiClient.post<ProxyPoolMemberGeo[]>(
    `/admin/proxies/${proxyId}/pool-observability/member-geos`,
    { member_ids: memberIds },
    { signal: options?.signal }
  )
  return data
}

export async function getPoolObservabilityLogs(
  proxyId: number,
  limit?: number,
  options?: FetchOptions
): Promise<ProxyPoolObservabilityLogPage> {
  const { data } = await apiClient.get<ProxyPoolObservabilityLogPage>(
    `/admin/proxies/${proxyId}/pool-observability/logs`,
    {
      params: typeof limit === 'number' ? { limit } : undefined,
      signal: options?.signal
    }
  )
  return data
}

export async function getPoolObservabilityMemberDetail(
  proxyId: number,
  memberId: number,
  limit?: number,
  options?: FetchOptions
): Promise<ProxyPoolObservabilityMemberDetail> {
  const { data } = await apiClient.get<ProxyPoolObservabilityMemberDetail>(
    `/admin/proxies/${proxyId}/pool-observability/members/${memberId}`,
    {
      params: typeof limit === 'number' ? { limit } : undefined,
      signal: options?.signal
    }
  )
  return data
}

export async function testPoolObservabilityMember(
  proxyId: number,
  memberId: number,
  options?: FetchOptions
): Promise<ProxyTestResult> {
  const { data } = await apiClient.post<ProxyTestResult>(
    `/admin/proxies/${proxyId}/pool-observability/members/${memberId}/test`,
    undefined,
    { signal: options?.signal }
  )
  return data
}

export async function checkPoolObservabilityMemberQuality(
  proxyId: number,
  memberId: number,
  options?: FetchOptions
): Promise<ProxyQualityCheckResult> {
  const { data } = await apiClient.post<ProxyQualityCheckResult>(
    `/admin/proxies/${proxyId}/pool-observability/members/${memberId}/quality-check`,
    undefined,
    { signal: options?.signal }
  )
  return data
}

export async function deletePoolObservabilityMember(
  proxyId: number,
  memberId: number,
  options?: FetchOptions
): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/admin/proxies/${proxyId}/pool-observability/members/${memberId}`,
    { signal: options?.signal }
  )
  return data
}

/**
 * Batch create proxies
 * @param proxies - Array of proxy data to create
 * @returns Creation result with count of created and skipped
 */
export async function batchCreate(
  proxies: Array<{
    name?: string
    protocol: string
    host: string
    port: number
    username?: string
    password?: string
  }>
): Promise<{
  created: number
  skipped: number
}> {
  const { data } = await apiClient.post<{
    created: number
    skipped: number
  }>('/admin/proxies/batch', { proxies })
  return data
}

export async function batchDelete(ids: number[]): Promise<{
  deleted_ids: number[]
  skipped: Array<{ id: number; reason: string }>
}> {
  const { data } = await apiClient.post<{
    deleted_ids: number[]
    skipped: Array<{ id: number; reason: string }>
  }>('/admin/proxies/batch-delete', { ids })
  return data
}

export async function exportData(options?: {
  ids?: number[]
  filters?: {
    protocol?: string
    status?: 'active' | 'inactive' | 'expired'
    search?: string
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  }
}): Promise<AdminDataPayload> {
  const params: Record<string, string> = {}
  if (options?.ids && options.ids.length > 0) {
    params.ids = options.ids.join(',')
  } else if (options?.filters) {
    const { protocol, status, search, sort_by, sort_order } = options.filters
    if (protocol) params.protocol = protocol
    if (status) params.status = status
    if (search) params.search = search
    if (sort_by) params.sort_by = sort_by
    if (sort_order) params.sort_order = sort_order
  }
  const { data } = await apiClient.get<AdminDataPayload>('/admin/proxies/data', { params })
  return data
}

export async function importData(payload: {
  data: AdminDataPayload
}): Promise<AdminDataImportResult> {
  const { data } = await apiClient.post<AdminDataImportResult>('/admin/proxies/data', payload)
  return data
}

export const proxiesAPI = {
  list,
  getAll,
  getAllWithCount,
  getById,
  create,
  update,
  delete: deleteProxy,
  toggleStatus,
  testProxy,
  checkProxyQuality,
  getStats,
  getProxyAccounts,
  getPoolObservability,
  listPoolObservabilityMembers,
  getPoolObservabilityMemberGeos,
  getPoolObservabilityLogs,
  getPoolObservabilityMemberDetail,
  testPoolObservabilityMember,
  checkPoolObservabilityMemberQuality,
  deletePoolObservabilityMember,
  batchCreate,
  batchDelete,
  exportData,
  importData
}

export default proxiesAPI
