import { describe, expect, it } from 'vitest'
import { editUsageTimeRange, exactUsageTimeRange, formatUsageTimeBoundary, isValidUsageDate, last24HoursUsageRange, last24HoursUsageRangeFromLocal, legacyUsageDateRange, localUsageTimeRange, usageRangeGranularity } from '../adminUsageRange'

const localIso = (value: string) => new Date(value).toISOString()

describe('admin usage query ranges', () => {
  it('uses a rolling 24 hours and truncates both boundaries to minutes', () => {
    const now = new Date('2026-09-03T13:27:59.999Z')
    const range = last24HoursUsageRange(now)
    expect(range.query.start_time).toBe('2026-09-02T13:27:00.000Z')
    expect(range.query.end_time).toBe('2026-09-03T13:27:00.000Z')
    expect(range.start).toMatch(/T\d{2}:\d{2}$/)
    expect(usageRangeGranularity(range.query)).toBe('hour')
  })

  it('converts local minutes to timezone-bearing instants without changing wall time', () => {
    const range = localUsageTimeRange('2026-09-01T08:35', '2026-09-01T09:15')!
    expect(range.query).toMatchObject({ start_time: localIso('2026-09-01T08:35'), end_time: localIso('2026-09-01T09:15'), start_date: '2026-09-01', end_date: '2026-09-01' })
    expect(range.start).toBe('2026-09-01T08:35')
    expect(usageRangeGranularity(range.query)).toBe('hour')
  })

  it('restores inclusive legacy days with an exclusive next-day local midnight', () => {
    const range = legacyUsageDateRange('2026-03-08', '2026-03-08')!
    expect(range.start).toBe('2026-03-08T00:00')
    expect(range.end).toBe('2026-03-09T00:00')
    expect(range.query.end_date).toBe('2026-03-08')
    const start = new Date(2026, 2, 8)
    const end = new Date(2026, 2, 9)
    expect(Date.parse(range.query.end_time) - Date.parse(range.query.start_time)).toBe(24 * 3600000 + (end.getTimezoneOffset() - start.getTimezoneOffset()) * 60000)
    if (Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York') {
      expect(Date.parse(range.query.end_time) - Date.parse(range.query.start_time)).toBe(23 * 3600000)
    }
    expect(usageRangeGranularity(legacyUsageDateRange('2026-03-08', '2026-03-09')!.query)).toBe('day')
  })

  it('preserves exact URL boundaries including offsets and whole seconds', () => {
    const range = exactUsageTimeRange('2026-09-01T08:35:12+08:00', '2026-09-01T09:15:14.000+08:00')!
    expect(range.query.start_time).toBe('2026-09-01T00:35:12.000Z')
    expect(range.query.end_time).toBe('2026-09-01T01:15:14.000Z')
  })

  it('resolves rolling preset local strings by the real 24-hour duration', () => {
    const original = last24HoursUsageRange(new Date('2026-09-03T13:27:00Z'))
    expect(last24HoursUsageRangeFromLocal(original.start, original.end)?.query).toEqual(original.query)
    expect(last24HoursUsageRangeFromLocal('2026-09-03T10:00', '2026-09-03T11:00')).toBeNull()
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York')('resolves both repeated-hour endpoints of rolling 24-hour presets', () => {
    for (const instant of ['2026-11-01T01:30:00-05:00', '2026-11-02T01:30:00-05:00']) {
      const original = last24HoursUsageRange(new Date(instant))
      expect(last24HoursUsageRangeFromLocal(original.start, original.end)?.query).toEqual(original.query)
    }
    expect(formatUsageTimeBoundary('2026-11-01T01:30:00-05:00')).toBe('2026-11-01 01:30 (UTC-05:00)')
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York')('preserves known DST instants per endpoint and rejects an instant-reversed edit', () => {
    const original = exactUsageTimeRange('2026-11-01T01:30:00-05:00', '2026-11-01T02:30:00-05:00')!
    expect(editUsageTimeRange(original.query, original.start, original.end)?.query).toEqual(original.query)
    expect(editUsageTimeRange(original.query, original.start, '2026-11-01T02:45')?.query.start_time).toBe('2026-11-01T06:30:00.000Z')
    expect(editUsageTimeRange(original.query, original.start, '2026-11-01T01:45')).toBeNull()
    const endRepeated = exactUsageTimeRange('2026-11-01T00:30:00-04:00', '2026-11-01T01:30:00-05:00')!
    expect(editUsageTimeRange(endRepeated.query, '2026-11-01T00:45', endRepeated.end)?.query.end_time).toBe('2026-11-01T06:30:00.000Z')
  })

  it.each([
    ['', '2026-09-01T09:15'],
    ['2026-02-30T08:35', '2026-09-01T09:15'],
    ['2026-09-01T09:15', '2026-09-01T09:15'],
    ['2026-09-01T10:15', '2026-09-01T09:15'],
    ['2026-09-01T08:35Z', '2026-09-01T09:15'],
  ])('rejects invalid local ranges %s / %s', (start, end) => {
    expect(localUsageTimeRange(start, end)).toBeNull()
  })

  it.each(['2026-02-30T00:00:00Z', '2026-13-01T00:00:00Z', '2026-09-01T00:00:00.001Z', '2026-09-01T24:00:00Z', '2026-09-01T00:00:00', '2026-09-01T00:00:00+25:00', ''])('rejects invalid exact URL boundaries %s', (start) => {
    expect(exactUsageTimeRange(start, '2026-09-03T00:00:00Z')).toBeNull()
  })

  it.each(['2026-02-30', '2026-13-01', '2026-09-01T00:00', ''])('rejects invalid cleanup dates %s', (date) => {
    expect(isValidUsageDate(date)).toBe(false)
    expect(legacyUsageDateRange(date, '2026-09-03')).toBeNull()
  })
})
