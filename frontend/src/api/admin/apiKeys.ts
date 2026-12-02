/**
 * Admin API Keys API endpoints
 * Handles API key management for administrators
 */

import { apiClient } from '../client'
import type { ApiKey } from '@/types'

export interface UpdateApiKeyGroupResult {
  api_key: ApiKey
  auto_granted_group_access: boolean
  granted_group_id?: number
  granted_group_name?: string
}

export interface UpdateApiKeyRoutingRequest {
  group_id?: number | null
  multi_group_routing_enabled?: boolean
  billing_group_ids?: number[]
  reset_rate_limit_usage?: boolean
}

/**
 * Update an API key's routing configuration
 * @param id - API Key ID
 * @param groupOrPayload - Group ID shorthand or full routing payload
 * @returns Updated API key with auto-grant info
 */
export async function updateApiKeyGroup(
  id: number,
  groupOrPayload: number | null | UpdateApiKeyRoutingRequest,
  options?: { signal?: AbortSignal }
): Promise<UpdateApiKeyGroupResult> {
  const payload =
    typeof groupOrPayload === 'object' && groupOrPayload !== null && !Array.isArray(groupOrPayload)
      ? groupOrPayload
      : { group_id: groupOrPayload === null ? 0 : groupOrPayload }
  const { data } = await apiClient.put<UpdateApiKeyGroupResult>(`/admin/api-keys/${id}`, payload, options)
  return data
}

export const apiKeysAPI = {
  updateApiKeyGroup
}

export default apiKeysAPI
