import type {
  DashboardActivityItem,
  DashboardActivityResponse,
} from '@/api/usage'

export interface DashboardActivityCalendarDay extends DashboardActivityItem {
  dateValue: Date
  weekIndex: number
  weekdayIndex: number
  level: 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9
}

export interface DashboardActivityMonthLabel {
  key: string
  dateValues: Date[]
  weekIndex: number
}

export interface DashboardActivityCalendar {
  days: DashboardActivityCalendarDay[]
  months: DashboardActivityMonthLabel[]
  weekCount: number
  levelCount: number
  activeDays: number
  startDate: string
  endDate: string
}

const DATE_PATTERN = /^(\d{4})-(\d{2})-(\d{2})$/

export function parseLocalDate(value: string): Date | null {
  const match = DATE_PATTERN.exec(value)
  if (!match) return null

  const year = Number(match[1])
  const month = Number(match[2]) - 1
  const day = Number(match[3])
  const date = new Date(year, month, day, 12)

  if (
    date.getFullYear() !== year ||
    date.getMonth() !== month ||
    date.getDate() !== day
  ) {
    return null
  }

  return date
}

export function formatLocalDateKey(date: Date): string {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

export function addLocalDays(date: Date, amount: number): Date {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + amount, 12)
}

function dateOrdinal(date: Date): number {
  return Date.UTC(date.getFullYear(), date.getMonth(), date.getDate()) / 86_400_000
}

function daysBetween(start: Date, end: Date): number {
  return Math.round(dateOrdinal(end) - dateOrdinal(start))
}

function sundayIndex(date: Date): number {
  return date.getDay()
}

function startOfSundayWeek(date: Date): Date {
  return addLocalDays(date, -sundayIndex(date))
}

function finiteNonNegative(value: unknown): number {
  const numberValue = Number(value)
  return Number.isFinite(numberValue) ? Math.max(0, numberValue) : 0
}

export function getDashboardActivityLevel(
  value: number,
  minimum: number,
  maximum: number,
  positiveLevelCount: number,
): DashboardActivityCalendarDay['level'] {
  if (
    !Number.isFinite(value) || value <= 0 ||
    !Number.isFinite(minimum) || minimum <= 0 ||
    !Number.isFinite(maximum) || maximum < minimum
  ) {
    return 0
  }
  if (minimum === maximum) return 2

  const normalized = Math.min(1, Math.max(0, (value - minimum) / (maximum - minimum)))
  return Math.min(positiveLevelCount, Math.floor(normalized * positiveLevelCount) + 1) as DashboardActivityCalendarDay['level']
}

function fallbackRange(): { start: Date; end: Date } {
  const now = new Date()
  const end = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 12)
  return { start: addLocalDays(end, -364), end }
}

function resolveRange(response: DashboardActivityResponse | null): { start: Date; end: Date } {
  const metadataStart = response ? parseLocalDate(response.start_date) : null
  const metadataEnd = response ? parseLocalDate(response.end_date) : null
  if (metadataStart && metadataEnd && metadataStart <= metadataEnd) {
    return { start: metadataStart, end: metadataEnd }
  }

  const validItemDates = (response?.items ?? [])
    .map((item) => parseLocalDate(item.date))
    .filter((date): date is Date => date !== null)
    .sort((a, b) => a.getTime() - b.getTime())

  if (validItemDates.length > 0) {
    return {
      start: validItemDates[0],
      end: validItemDates[validItemDates.length - 1],
    }
  }

  return fallbackRange()
}

export function buildDashboardActivityCalendar(
  response: DashboardActivityResponse | null,
): DashboardActivityCalendar {
  const { start, end } = resolveRange(response)
  const startDate = formatLocalDateKey(start)
  const endDate = formatLocalDateKey(end)
  const firstWeekStart = startOfSundayWeek(start)
  const itemByDate = new Map((response?.items ?? []).map((item) => [item.date, item]))
  const totalDays = Math.max(1, daysBetween(start, end) + 1)
  const values = Array.from({ length: totalDays }, (_, index) => {
    const dateValue = addLocalDays(start, index)
    const date = formatLocalDateKey(dateValue)
    const item = itemByDate.get(date)
    return {
      date,
      dateValue,
      requests: finiteNonNegative(item?.requests),
      total_tokens: finiteNonNegative(item?.total_tokens),
      actual_cost: finiteNonNegative(item?.actual_cost),
    }
  })
  const positiveValues = values.map((item) => item.total_tokens).filter((value) => value > 0)
  const positiveLevelCount = Math.min(9, Math.max(2, new Set(positiveValues).size))
  const minimum = positiveValues.length > 0 ? Math.min(...positiveValues) : 0
  const maximum = Math.max(0, ...positiveValues)
  const days = values.map((item) => ({
    ...item,
    weekIndex: Math.floor(daysBetween(firstWeekStart, item.dateValue) / 7),
    weekdayIndex: sundayIndex(item.dateValue),
    level: getDashboardActivityLevel(item.total_tokens, minimum, maximum, positiveLevelCount),
  }))
  const monthStarts = days.filter((day, index) => index === 0 || day.dateValue.getDate() === 1)
  const months = Array.from(
    monthStarts.reduce((labelsByWeek, day) => {
      const existing = labelsByWeek.get(day.weekIndex)
      if (existing) {
        existing.dateValues.push(day.dateValue)
      } else {
        labelsByWeek.set(day.weekIndex, {
          key: `${day.weekIndex}-${formatLocalDateKey(day.dateValue)}`,
          dateValues: [day.dateValue],
          weekIndex: day.weekIndex,
        })
      }
      return labelsByWeek
    }, new Map<number, DashboardActivityMonthLabel>()).values(),
  )

  return {
    days,
    months,
    levelCount: positiveLevelCount + 1,
    weekCount: Math.max(1, ...days.map((day) => day.weekIndex + 1)),
    activeDays: days.filter(
      (day) => day.requests > 0 || day.total_tokens > 0 || day.actual_cost > 0,
    ).length,
    startDate,
    endDate,
  }
}
