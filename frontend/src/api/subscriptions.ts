/**
 * User Subscription API
 * API for regular users to view their own subscriptions and progress
 */

import { apiClient } from './client'
import type { UserSubscription, SubscriptionProgress } from '@/types'

/**
 * Subscription summary for user dashboard
 */
export interface SubscriptionSummary {
  active_count: number
  subscriptions: Array<{
    id: number
    group_name: string
    status: string
    daily_progress: number | null
    weekly_progress: number | null
    monthly_progress: number | null
    expires_at: string | null
    days_remaining: number | null
  }>
}

/**
 * Get list of current user's subscriptions
 */
export async function getMySubscriptions(): Promise<UserSubscription[]> {
  const response = await apiClient.get<UserSubscription[]>('/subscriptions')
  return response.data
}

/**
 * Get current user's active subscriptions
 */
export async function getActiveSubscriptions(): Promise<UserSubscription[]> {
  const response = await apiClient.get<UserSubscription[]>('/subscriptions/active')
  return response.data
}

/**
 * Get progress for all user's active subscriptions
 */
export async function getSubscriptionsProgress(): Promise<SubscriptionProgress[]> {
  const response = await apiClient.get<SubscriptionProgress[]>('/subscriptions/progress')
  return response.data
}

/**
 * Get subscription summary for dashboard display
 */
export async function getSubscriptionSummary(): Promise<SubscriptionSummary> {
  const response = await apiClient.get<SubscriptionSummary>('/subscriptions/summary')
  return response.data
}

/**
 * Get progress for a specific subscription
 */
export async function getSubscriptionProgress(
  subscriptionId: number
): Promise<SubscriptionProgress> {
  const response = await apiClient.get<SubscriptionProgress>(
    `/subscriptions/${subscriptionId}/progress`
  )
  return response.data
}

/**
 * Reset option for a subscription group
 */
export interface ResetOption {
  plan_id: number
  plan_name: string
  cost_days: number
  required_remaining_days?: number
  resets: string[]
  available: boolean
  warning?: string
}

/**
 * Response for reset options query
 */
export interface ResetOptionsResponse {
  remaining_days: number
  expires_at: string
  reached_limits: string[]
  options: ResetOption[]
}

/**
 * Result of a quota reset operation
 */
export interface ResetQuotaResult {
  subscription: UserSubscription
  days_consumed: number
  resets: string[]
  previous_expires_at?: string
  new_expires_at?: string
  note?: string
}

/**
 * Get available reset options for a subscription group
 */
export async function getResetOptions(groupId: number): Promise<ResetOptionsResponse> {
  const response = await apiClient.get<ResetOptionsResponse>(
    `/subscriptions/reset-options?group_id=${groupId}`
  )
  return response.data
}

/**
 * Reset quota by consuming subscription days
 */
export async function resetQuota(groupId: number, planId: number): Promise<ResetQuotaResult> {
  const response = await apiClient.post<ResetQuotaResult>('/subscriptions/reset-quota', {
    group_id: groupId,
    plan_id: planId
  })
  return response.data
}

export default {
  getMySubscriptions,
  getActiveSubscriptions,
  getSubscriptionsProgress,
  getSubscriptionSummary,
  getSubscriptionProgress,
  getResetOptions,
  resetQuota
}
