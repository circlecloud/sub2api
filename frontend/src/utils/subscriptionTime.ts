export interface SubscriptionRemainingParts {
  totalMinutes: number
  totalHours: number
  days: number
  hours: number
  minutes: number
}

const MINUTE_MS = 60 * 1000
const HOUR_MINUTES = 60
const DAY_MINUTES = 24 * HOUR_MINUTES

export function getSubscriptionRemainingParts(expiresAt: string): SubscriptionRemainingParts | null {
  const expiresTime = new Date(expiresAt).getTime()
  if (!Number.isFinite(expiresTime)) return null

  const diff = expiresTime - Date.now()
  if (diff < 0) return null

  const totalMinutes = Math.floor(diff / MINUTE_MS)
  const totalHours = Math.floor(totalMinutes / HOUR_MINUTES)

  return {
    totalMinutes,
    totalHours,
    days: Math.floor(totalMinutes / DAY_MINUTES),
    hours: totalHours % 24,
    minutes: totalMinutes % HOUR_MINUTES,
  }
}

export function getSubscriptionDaysRemaining(expiresAt: string): number | null {
  const parts = getSubscriptionRemainingParts(expiresAt)
  if (!parts) return null
  return Math.ceil(parts.totalMinutes / DAY_MINUTES)
}

export function isSubscriptionWithinHours(expiresAt: string, hours: number): boolean {
  const parts = getSubscriptionRemainingParts(expiresAt)
  if (!parts) return false
  return parts.totalMinutes <= hours * HOUR_MINUTES
}
