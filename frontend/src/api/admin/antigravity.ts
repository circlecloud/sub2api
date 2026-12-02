/**
 * Admin Antigravity API endpoints
 * Handles Antigravity (Google Cloud AI Companion) OAuth flows for administrators
 */

import { apiClient } from '../client'
import type { AntigravityRequestMode } from '@/types'

export interface AntigravityAuthUrlResponse {
  auth_url: string
  session_id: string
  state: string
}

export interface AntigravityAuthUrlRequest {
  proxy_id?: number
  request_mode?: AntigravityRequestMode
}

export interface AntigravityExchangeCodeRequest {
  session_id: string
  state: string
  code: string
  proxy_id?: number
  request_mode?: AntigravityRequestMode
}

export interface AntigravityTokenInfo {
  access_token?: string
  refresh_token?: string
  token_type?: string
  expires_at?: number | string
  expires_in?: number
  project_id?: string
  plan_type?: string
  email?: string
  [key: string]: unknown
}

export async function generateAuthUrl(
  payload: AntigravityAuthUrlRequest
): Promise<AntigravityAuthUrlResponse> {
  const { data } = await apiClient.post<AntigravityAuthUrlResponse>(
    '/admin/antigravity/oauth/auth-url',
    payload
  )
  return data
}

export async function exchangeCode(
  payload: AntigravityExchangeCodeRequest
): Promise<AntigravityTokenInfo> {
  const { data } = await apiClient.post<AntigravityTokenInfo>(
    '/admin/antigravity/oauth/exchange-code',
    payload
  )
  return data
}

export async function refreshAntigravityToken(
  refreshToken: string,
  proxyId?: number | null,
  requestMode: AntigravityRequestMode = 'default'
): Promise<AntigravityTokenInfo> {
  const payload: { refresh_token: string; proxy_id?: number; request_mode?: AntigravityRequestMode } = {
    refresh_token: refreshToken
  }
  if (proxyId) payload.proxy_id = proxyId
  if (requestMode === 'ide') payload.request_mode = requestMode

  const { data } = await apiClient.post<AntigravityTokenInfo>(
    '/admin/antigravity/oauth/refresh-token',
    payload
  )
  return data
}

export default { generateAuthUrl, exchangeCode, refreshAntigravityToken }
