export type RedeemQuotaEventType = 'quota_reset' | 'subscription_deduct' | 'subscription_compensation'
export type RedeemDurationAdjustmentEventType = 'admin_adjustment'
export type RedeemResetDimension = 'daily' | 'weekly' | 'monthly'

export interface ParsedRedeemQuotaNote {
  schema: 'subscription_quota_event/v1'
  event: RedeemQuotaEventType
  reason?: string
  plan_name?: string
  group_id?: number
  group_name?: string
  group_daily_limit_usd?: number | null
  group_weekly_limit_usd?: number | null
  group_monthly_limit_usd?: number | null
  reset_quota_usd?: number
  consumed_days?: number
  deducted_days?: number
  compensation_days?: number
  resets?: RedeemResetDimension[]
  previous_expires_at?: string
  new_expires_at?: string
  occurred_at?: string
}

export interface ParsedRedeemDurationAdjustmentNote {
  schema: 'subscription_duration_adjustment/v1'
  event: RedeemDurationAdjustmentEventType
  source?: string
  group_id?: number
  adjusted_days?: number
  previous_expires_at?: string
  new_expires_at?: string
  occurred_at?: string
}

const REDEEM_QUOTA_SCHEMA = 'subscription_quota_event/v1'
const REDEEM_DURATION_ADJUSTMENT_SCHEMA = 'subscription_duration_adjustment/v1'
const REDEEM_QUOTA_EVENTS: RedeemQuotaEventType[] = ['quota_reset', 'subscription_deduct', 'subscription_compensation']
const REDEEM_DURATION_ADJUSTMENT_EVENTS: RedeemDurationAdjustmentEventType[] = ['admin_adjustment']
const RESET_DIMENSIONS: RedeemResetDimension[] = ['daily', 'weekly', 'monthly']

const STRING_FIELDS = [
  'reason',
  'plan_name',
  'group_name',
  'previous_expires_at',
  'new_expires_at',
  'occurred_at',
] as const

const NUMBER_FIELDS = ['group_id', 'reset_quota_usd', 'consumed_days', 'deducted_days', 'compensation_days'] as const
const DURATION_ADJUSTMENT_NUMBER_FIELDS = ['group_id', 'adjusted_days'] as const

const LIMIT_FIELDS = [
  'group_daily_limit_usd',
  'group_weekly_limit_usd',
  'group_monthly_limit_usd',
] as const

type RedeemQuotaNoteRecord = Record<string, unknown>

function isRecord(value: unknown): value is RedeemQuotaNoteRecord {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isRedeemQuotaEventType(value: unknown): value is RedeemQuotaEventType {
  return typeof value === 'string' && REDEEM_QUOTA_EVENTS.includes(value as RedeemQuotaEventType)
}

function isRedeemDurationAdjustmentEventType(value: unknown): value is RedeemDurationAdjustmentEventType {
  return typeof value === 'string' && REDEEM_DURATION_ADJUSTMENT_EVENTS.includes(value as RedeemDurationAdjustmentEventType)
}

function parseResets(value: unknown): RedeemResetDimension[] {
  if (!Array.isArray(value)) return []
  return value.filter((item): item is RedeemResetDimension => (
    typeof item === 'string' && RESET_DIMENSIONS.includes(item as RedeemResetDimension)
  ))
}

function parseNoteRecord(notes?: string | null): RedeemQuotaNoteRecord | null {
  if (!notes) return null

  let parsed: unknown
  try {
    parsed = JSON.parse(notes)
  }
  catch {
    return null
  }

  if (!isRecord(parsed)) return null
  return parsed
}

export function parseRedeemQuotaNote(notes?: string | null): ParsedRedeemQuotaNote | null {
  const parsed = parseNoteRecord(notes)
  if (!parsed) return null
  if (parsed.schema !== REDEEM_QUOTA_SCHEMA) return null
  if (!isRedeemQuotaEventType(parsed.event)) return null

  const result: ParsedRedeemQuotaNote = {
    schema: REDEEM_QUOTA_SCHEMA,
    event: parsed.event,
    resets: parseResets(parsed.resets),
  }

  for (const field of STRING_FIELDS) {
    const value = parsed[field]
    if (typeof value === 'string') result[field] = value
  }

  for (const field of NUMBER_FIELDS) {
    const value = parsed[field]
    if (typeof value === 'number') result[field] = value
  }

  for (const field of LIMIT_FIELDS) {
    const value = parsed[field]
    if (typeof value === 'number' || value === null) result[field] = value
  }

  return result
}

export function parseRedeemDurationAdjustmentNote(notes?: string | null): ParsedRedeemDurationAdjustmentNote | null {
  const parsed = parseNoteRecord(notes)
  if (!parsed) return null
  if (parsed.schema !== REDEEM_DURATION_ADJUSTMENT_SCHEMA) return null
  if (!isRedeemDurationAdjustmentEventType(parsed.event)) return null

  const result: ParsedRedeemDurationAdjustmentNote = {
    schema: REDEEM_DURATION_ADJUSTMENT_SCHEMA,
    event: parsed.event,
  }

  if (typeof parsed.source === 'string') result.source = parsed.source

  for (const field of DURATION_ADJUSTMENT_NUMBER_FIELDS) {
    const value = parsed[field]
    if (typeof value === 'number') result[field] = value
  }

  for (const field of ['previous_expires_at', 'new_expires_at', 'occurred_at'] as const) {
    const value = parsed[field]
    if (typeof value === 'string') result[field] = value
  }

  return result
}
