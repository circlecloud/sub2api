import { describe, expect, it } from 'vitest'

import { parseRedeemDurationAdjustmentNote, parseRedeemQuotaNote } from '@/utils/redeemNotes'

describe('redeemNotes parser', () => {
  it('parses quota_reset notes with plan, group, reset amount, limits, consumed days, resets, and dates', () => {
    const note = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      plan_name: 'Pro',
      group_id: 42,
      group_name: 'Team A',
      group_daily_limit_usd: 10,
      group_weekly_limit_usd: 50,
      group_monthly_limit_usd: 200,
      reset_quota_usd: 50,
      consumed_days: 3,
      resets: ['daily', 'weekly', 'monthly'],
      previous_expires_at: '2026-05-01T00:00:00Z',
      new_expires_at: '2026-06-01T00:00:00Z',
      occurred_at: '2026-05-13T12:00:00Z',
    })

    expect(parseRedeemQuotaNote(note)).toEqual({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      plan_name: 'Pro',
      group_id: 42,
      group_name: 'Team A',
      group_daily_limit_usd: 10,
      group_weekly_limit_usd: 50,
      group_monthly_limit_usd: 200,
      reset_quota_usd: 50,
      consumed_days: 3,
      resets: ['daily', 'weekly', 'monthly'],
      previous_expires_at: '2026-05-01T00:00:00Z',
      new_expires_at: '2026-06-01T00:00:00Z',
      occurred_at: '2026-05-13T12:00:00Z',
    })
  })

  it('parses subscription_deduct notes with reason, deducted days, and resets', () => {
    const note = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_deduct',
      reason: 'overlap_adjustment',
      deducted_days: 7,
      resets: ['daily'],
    })

    expect(parseRedeemQuotaNote(note)).toEqual({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_deduct',
      reason: 'overlap_adjustment',
      deducted_days: 7,
      resets: ['daily'],
    })
  })

  it('returns null for empty and non-JSON notes', () => {
    expect(parseRedeemQuotaNote()).toBeNull()
    expect(parseRedeemQuotaNote(null)).toBeNull()
    expect(parseRedeemQuotaNote('')).toBeNull()
    expect(parseRedeemQuotaNote('not json')).toBeNull()
  })

  it('returns null when parsed JSON is not a supported schema/event object', () => {
    expect(parseRedeemQuotaNote('[]')).toBeNull()
    expect(parseRedeemQuotaNote(JSON.stringify({ schema: 'other/v1', event: 'quota_reset' }))).toBeNull()
    expect(parseRedeemQuotaNote(JSON.stringify({ schema: 'subscription_quota_event/v1', event: 'unknown' }))).toBeNull()
  })

  it('filters unsupported reset dimensions and ignores invalid field types', () => {
    const note = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      plan_name: 123,
      group_id: '42',
      group_name: false,
      reset_quota_usd: '10',
      consumed_days: '3',
      resets: ['daily', 'yearly', 'weekly', null, 'monthly'],
      occurred_at: 123,
    })

    expect(parseRedeemQuotaNote(note)).toEqual({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      resets: ['daily', 'weekly', 'monthly'],
    })
  })

  it('uses an empty resets array when resets is not an array', () => {
    const note = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_deduct',
      resets: 'daily',
    })

    expect(parseRedeemQuotaNote(note)).toEqual({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_deduct',
      resets: [],
    })
  })

  it('keeps null limit snapshot fields', () => {
    const note = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      group_daily_limit_usd: null,
      group_weekly_limit_usd: null,
      group_monthly_limit_usd: '200',
      resets: [],
    })

    expect(parseRedeemQuotaNote(note)).toEqual({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      group_daily_limit_usd: null,
      group_weekly_limit_usd: null,
      resets: [],
    })
  })
})

describe('redeem duration adjustment parser', () => {
  it('parses the complete admin adjustment note', () => {
    const note = {
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
      source: 'admin',
      group_id: 18,
      adjusted_days: 30,
      previous_expires_at: '2026-10-10T03:14:35.2222008Z',
      new_expires_at: '2026-11-09T03:14:35.2222008Z',
      occurred_at: '2026-10-10T03:14:35.258Z',
    }

    expect(parseRedeemDurationAdjustmentNote(JSON.stringify(note))).toEqual(note)
  })

  it.each([-3.25, 0, 0.5])('preserves signed and fractional adjusted_days: %s', (adjustedDays) => {
    const note = {
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
      adjusted_days: adjustedDays,
    }

    expect(parseRedeemDurationAdjustmentNote(JSON.stringify(note))).toEqual(note)
  })

  it('accepts an adjustment note without optional fields', () => {
    const note = { schema: 'subscription_duration_adjustment/v1', event: 'admin_adjustment' }

    expect(parseRedeemDurationAdjustmentNote(JSON.stringify(note))).toEqual(note)
  })

  it('ignores invalid optional field types and unknown fields', () => {
    const notes = JSON.stringify({
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
      source: 123,
      group_id: '18',
      adjusted_days: '30',
      previous_expires_at: null,
      new_expires_at: false,
      occurred_at: {},
      extra: 'unknown field',
    })

    expect(parseRedeemDurationAdjustmentNote(notes)).toEqual({
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
    })
  })

  it.each([
    undefined,
    null,
    '',
    'manual note',
    '{"schema":',
    'null',
    '[]',
    '42',
    '"duration"',
    '{}',
    JSON.stringify({ event: 'admin_adjustment' }),
    JSON.stringify({ schema: 'subscription_duration_adjustment/v1' }),
    JSON.stringify({ schema: 'subscription_duration_adjustment/v2', event: 'admin_adjustment' }),
    JSON.stringify({ schema: 'subscription_duration_adjustment/v1', event: 'unknown' }),
    JSON.stringify({ schema: 'subscription_quota_event/v1', event: 'quota_reset' }),
  ])('returns null for unsupported duration notes: %s', (notes) => {
    expect(parseRedeemDurationAdjustmentNote(notes)).toBeNull()
  })
})
