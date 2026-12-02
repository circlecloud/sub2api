/**
 * Admin Kiro API endpoints
 * Handles Kiro Builder ID device OAuth and token import flows for administrators.
 */

import { apiClient } from '../client'

export interface KiroStartDeviceAuthRequest {
  region?: string
  proxy_id?: number | null
}

export interface KiroDeviceAuthSession {
  session_id: string
  user_code: string
  verification_uri: string
  verification_uri_complete?: string
  expires_in: number
  interval: number
  region: string
}

export type KiroDeviceAuthStatus = 'pending' | 'slow_down' | 'completed' | 'access_denied' | 'expired' | 'error' | string

export interface KiroPollDeviceAuthRequest {
  session_id: string
}

export interface KiroTokenSummary {
  token_type?: string
  expires_at?: number
  expires_in?: number
  region?: string
  auth_region?: string
  api_region?: string
  auth_method?: string
  profile_arn?: string
  scope?: string
  client_id?: string
  has_refresh_token: boolean
}

export interface KiroTokenResponse {
  token_info?: KiroTokenSummary | null
  credentials: Record<string, unknown>
}

export interface KiroPollDeviceAuthResponse {
  status: KiroDeviceAuthStatus
  interval?: number
  token_info?: KiroTokenSummary | null
  credentials?: Record<string, unknown>
  error?: string
}

export interface KiroRefreshTokenRequest {
  credentials?: Record<string, unknown>
  refresh_token?: string
  client_id?: string
  client_secret?: string
  region?: string
  auth_region?: string
  api_region?: string
  auth_method?: string
  profile_arn?: string
  machine_id?: string
  proxy_id?: number | null
}

export interface KiroImportTokenRequest {
  token_json: string
}

export interface KiroIAMSSOStartRequest {
  region?: string
  start_url?: string
  redirect_uri?: string
  proxy_id?: number | null
}

export interface KiroIAMSSOStartResponse {
  session_id: string
  authorize_url: string
  expires_in: number
  region: string
}

export interface KiroIAMSSOCompleteRequest {
  session_id: string
  callback_url: string
}

export async function startDeviceAuth(
  payload: KiroStartDeviceAuthRequest = {}
): Promise<KiroDeviceAuthSession> {
  const { data } = await apiClient.post<KiroDeviceAuthSession>('/admin/kiro/oauth/device/start', payload)
  return data
}

export async function pollDeviceAuth(
  payload: KiroPollDeviceAuthRequest
): Promise<KiroPollDeviceAuthResponse> {
  const { data } = await apiClient.post<KiroPollDeviceAuthResponse>('/admin/kiro/oauth/device/poll', payload)
  return data
}

export async function refreshToken(payload: KiroRefreshTokenRequest): Promise<KiroTokenResponse> {
  const { data } = await apiClient.post<KiroTokenResponse>('/admin/kiro/oauth/refresh-token', payload)
  return data
}

export async function importToken(payload: KiroImportTokenRequest): Promise<KiroTokenResponse> {
  const { data } = await apiClient.post<KiroTokenResponse>('/admin/kiro/oauth/import-token', payload)
  return data
}

export async function startIAMSSOLogin(payload: KiroIAMSSOStartRequest = {}): Promise<KiroIAMSSOStartResponse> {
  const { data } = await apiClient.post<KiroIAMSSOStartResponse>('/admin/kiro/oauth/iam-sso/start', payload)
  return data
}

export async function completeIAMSSOLogin(payload: KiroIAMSSOCompleteRequest): Promise<KiroTokenResponse> {
  const { data } = await apiClient.post<KiroTokenResponse>('/admin/kiro/oauth/iam-sso/complete', payload)
  return data
}

export default { startDeviceAuth, pollDeviceAuth, refreshToken, importToken, startIAMSSOLogin, completeIAMSSOLogin }
