import { describe, expect, it } from 'vitest'

import {
  getExpirationDateRelation,
  getRemainingExpiryDuration,
  getSubscriptionResetTime
} from '../subscriptionQuota'

describe('subscription expiry timing', () => {
  it('uses local calendar dates for today and tomorrow', () => {
    const now = new Date(2026, 2, 7, 23, 30)

    expect(getExpirationDateRelation(new Date(2026, 2, 7, 23, 45), now)).toBe('today')
    expect(getExpirationDateRelation(new Date(2026, 2, 8, 3, 30), now)).toBe('tomorrow')
  })

  it('treats the exact expiry instant and elapsed expiries as expired', () => {
    const now = new Date(2026, 6, 30, 9, 0)

    expect(getExpirationDateRelation(now, now)).toBe('expired')
    expect(getRemainingExpiryDuration(now, now)).toBeNull()
    expect(getExpirationDateRelation(new Date(2026, 6, 30, 8, 59), now)).toBe('expired')
    expect(getRemainingExpiryDuration(new Date(2026, 6, 30, 8, 59), now)).toBeNull()
  })

  it('rejects invalid target and current dates', () => {
    const invalid = new Date('invalid')
    const valid = new Date(2026, 6, 30, 9, 0)

    expect(getExpirationDateRelation(invalid, valid)).toBeNull()
    expect(getExpirationDateRelation(valid, invalid)).toBeNull()
    expect(getRemainingExpiryDuration(invalid, valid)).toBeNull()
    expect(getRemainingExpiryDuration(valid, invalid)).toBeNull()
  })

  it('returns rounded-up hours and minutes for an expiry under 24 hours away', () => {
    const now = new Date(2026, 6, 30, 9, 0)

    expect(getRemainingExpiryDuration(new Date(2026, 6, 31, 8, 30), now)).toEqual({
      unit: 'hoursMinutes',
      hours: 23,
      minutes: 30
    })
    expect(getRemainingExpiryDuration(new Date(now.getTime() + 1), now)).toEqual({
      unit: 'hoursMinutes',
      hours: 0,
      minutes: 1
    })
    expect(getRemainingExpiryDuration(new Date(now.getTime() + 23 * 60 * 60 * 1000 + 1), now)).toEqual({
      unit: 'hoursMinutes',
      hours: 23,
      minutes: 1
    })
  })

  it('preserves rounded-up day display from 24 hours onward', () => {
    const now = new Date(2026, 6, 30, 9, 0)

    expect(getRemainingExpiryDuration(new Date(now.getTime() + 24 * 60 * 60 * 1000), now)).toEqual({
      unit: 'days',
      days: 1
    })
    expect(getRemainingExpiryDuration(new Date(now.getTime() + 24 * 60 * 60 * 1000 + 1), now)).toEqual({
      unit: 'days',
      days: 2
    })
  })
})

describe('subscription reset timing', () => {
  const baseTiming = {
    daily_window_start: null,
    weekly_window_start: null,
    monthly_window_start: null
  }

  it.each([
    {
      mode: 'request',
      period: 'daily' as const,
      timing: {
        ...baseTiming,
        daily_window_start: '2026-03-07T15:30:00Z',
        daily_reset_time: '2026-03-08T15:30:00Z'
      },
      expected: '2026-03-08T15:30:00.000Z'
    },
    {
      mode: 'calendar',
      period: 'monthly' as const,
      timing: {
        ...baseTiming,
        monthly_window_start: '2026-02-01T05:00:00Z',
        monthly_reset_time: '2026-03-01T05:00:00Z'
      },
      expected: '2026-03-01T05:00:00.000Z'
    },
    {
      mode: 'purchase',
      period: 'weekly' as const,
      timing: {
        ...baseTiming,
        weekly_window_start: '2026-03-07T05:00:00Z',
        weekly_reset_time: '2026-03-14T04:00:00Z'
      },
      expected: '2026-03-14T04:00:00.000Z'
    }
  ])('uses the authoritative $mode reset time', ({ timing, period, expected }) => {
    expect(getSubscriptionResetTime(timing, period)?.toISOString()).toBe(expected)
  })

  it('keeps the fixed-hour fallback for older subscription responses', () => {
    const timing = {
      ...baseTiming,
      monthly_window_start: '2026-02-01T05:00:00Z'
    }

    expect(getSubscriptionResetTime(timing, 'monthly')?.toISOString()).toBe('2026-03-03T05:00:00.000Z')
  })
})
