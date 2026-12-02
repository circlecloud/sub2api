import { formatDateLocalInput, formatDateTimeLocalInput, getBrowserTimeZone, parseDateTimeLocalInput } from '@/utils/format'

export interface AdminUsageTimeQuery {
  start_date: string
  end_date: string
  start_time: string
  end_time: string
  timezone: string
}

export interface AdminUsageRange {
  start: string
  end: string
  query: AdminUsageTimeQuery
}

const MINUTE = 60 * 1000
const DAY = 24 * 60 * MINUTE

export function isValidUsageDate(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false
  const timestamp = parseDateTimeLocalInput(`${value}T00:00`)
  return timestamp !== null && formatDateLocalInput(new Date(timestamp * 1000)) === value
}

function fromDates(start: Date, end: Date): AdminUsageRange | null {
  if (!Number.isFinite(start.getTime()) || !Number.isFinite(end.getTime()) || start >= end) return null
  return {
    start: formatDateTimeLocalInput(start.getTime() / 1000),
    end: formatDateTimeLocalInput(end.getTime() / 1000),
    query: {
      start_date: formatDateLocalInput(start),
      // These dates are display/legacy metadata; exact queries always use the time pair.
      end_date: formatDateLocalInput(new Date(end.getTime() - 1)),
      start_time: start.toISOString(),
      end_time: end.toISOString(),
      timezone: getBrowserTimeZone(),
    },
  }
}

export function localUsageTimeRange(start: string, end: string): AdminUsageRange | null {
  const parse = (value: string) => {
    if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(value)) return null
    const timestamp = parseDateTimeLocalInput(value)
    if (timestamp === null || formatDateTimeLocalInput(timestamp) !== value) return null
    return new Date(timestamp * 1000)
  }
  const startDate = parse(start)
  const endDate = parse(end)
  return startDate && endDate ? fromDates(startDate, endDate) : null
}

export function legacyUsageDateRange(start: string, end: string): AdminUsageRange | null {
  if (!isValidUsageDate(start) || !isValidUsageDate(end) || start > end) return null
  const startDate = new Date(`${start}T00:00:00`)
  const endDate = new Date(`${end}T00:00:00`)
  // Calendar arithmetic keeps whole local days correct across DST changes.
  endDate.setDate(endDate.getDate() + 1)
  return fromDates(startDate, endDate)
}

export function exactUsageTimeRange(start: string, end: string): AdminUsageRange | null {
  const parse = (value: string) => {
    const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.0+)?(Z|[+-](\d{2}):(\d{2}))$/.exec(value)
    if (!match) return null
    const [, year, month, day, hour, minute, second, , offsetHour, offsetMinute] = match
    const calendar = new Date(`${year}-${month}-${day}T00:00:00Z`)
    if (!Number.isFinite(calendar.getTime()) || calendar.getUTCMonth() + 1 !== Number(month) || calendar.getUTCDate() !== Number(day)) return null
    if (Number(hour) > 23 || Number(minute) > 59 || Number(second) > 59 || Number(offsetHour ?? 0) > 23 || Number(offsetMinute ?? 0) > 59) return null
    const date = new Date(value)
    return Number.isFinite(date.getTime()) ? date : null
  }
  const startDate = parse(start)
  const endDate = parse(end)
  return startDate && endDate ? fromDates(startDate, endDate) : null
}

export function last24HoursUsageRange(now = new Date()): AdminUsageRange {
  const end = new Date(Math.floor(now.getTime() / MINUTE) * MINUTE)
  return fromDates(new Date(end.getTime() - DAY), end)!
}

/** Preserve each unchanged endpoint's known instant when editing an ambiguous local DST hour. */
export function editUsageTimeRange(current: AdminUsageTimeQuery, start: string, end: string): AdminUsageRange | null {
  const previous = exactUsageTimeRange(current.start_time, current.end_time)
  const edited = localUsageTimeRange(start, end)
  if (!previous || !edited) return null
  return exactUsageTimeRange(
    start === previous.start ? current.start_time : edited.query.start_time,
    end === previous.end ? current.end_time : edited.query.end_time,
  )
}

export function formatUsageTimeBoundary(value: string): string {
  const date = new Date(value)
  const offset = -date.getTimezoneOffset()
  const hours = String(Math.floor(Math.abs(offset) / 60)).padStart(2, '0')
  const minutes = String(Math.abs(offset) % 60).padStart(2, '0')
  return `${formatDateTimeLocalInput(date.getTime() / 1000).replace('T', ' ')} (UTC${offset < 0 ? '-' : '+'}${hours}:${minutes})`
}

/** Resolve a rolling preset by its 24-hour duration, including a repeated local DST hour. */
export function last24HoursUsageRangeFromLocal(start: string, end: string): AdminUsageRange | null {
  const timestamp = parseDateTimeLocalInput(end)
  if (timestamp === null) return null
  const parsedEnd = new Date(timestamp * 1000)
  const offset = parsedEnd.getTimezoneOffset()
  const offsets = new Set([-2, 0, 2].map(days => new Date(parsedEnd.getTime() + days * DAY).getTimezoneOffset()))
  for (const possibleOffset of offsets) {
    const endDate = new Date(parsedEnd.getTime() + (possibleOffset - offset) * MINUTE)
    const startDate = new Date(endDate.getTime() - DAY)
    if (formatDateTimeLocalInput(endDate.getTime() / 1000) === end && formatDateTimeLocalInput(startDate.getTime() / 1000) === start) {
      return fromDates(startDate, endDate)
    }
  }
  return null
}

export function usageRangeGranularity(range: AdminUsageTimeQuery): 'hour' | 'day' {
  return new Date(range.end_time).getTime() - new Date(range.start_time).getTime() <= DAY ? 'hour' : 'day'
}
