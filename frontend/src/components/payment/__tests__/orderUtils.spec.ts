import { afterEach, describe, expect, it, vi } from 'vitest'

import { formatOrderDateTime } from '../orderUtils'

describe('orderUtils', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each([
    '2026-05-22T01:01:34Z',
    '2026-05-22T09:01:34+08:00',
  ])('delegates %s to the runtime locale without overriding options', (value) => {
    const localized = 'runtime-localized order timestamp'
    const toLocaleString = vi.spyOn(Date.prototype, 'toLocaleString')
      .mockImplementation(function (this: Date) {
        expect(this.getTime()).toBe(Date.UTC(2026, 4, 22, 1, 1, 34))
        return localized
      })

    expect(formatOrderDateTime(value)).toBe(localized)
    expect(toLocaleString).toHaveBeenCalledTimes(1)
    expect(toLocaleString).toHaveBeenCalledWith()
  })

  it('returns the native localized date and time unchanged', () => {
    const value = '2026-05-22T01:01:34Z'

    expect(formatOrderDateTime(value)).toBe(new Date(value).toLocaleString())
  })

  it('returns a dash for an empty timestamp without formatting a date', () => {
    const toLocaleString = vi.spyOn(Date.prototype, 'toLocaleString')

    expect(formatOrderDateTime('')).toBe('-')
    expect(toLocaleString).not.toHaveBeenCalled()
  })

  it('preserves the native output for an invalid timestamp', () => {
    const value = 'not-a-date'

    expect(formatOrderDateTime(value)).toBe(new Date(value).toLocaleString())
  })
})
