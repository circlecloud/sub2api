import { describe, expect, it } from 'vitest'

import { formatMultiplier } from '../formatters'

describe('formatMultiplier', () => {
  it('formats multipliers with adaptive precision', () => {
    expect(formatMultiplier(1)).toBe('1.00')
    expect(formatMultiplier(0.031)).toBe('0.031')
    expect(formatMultiplier(0.03125)).toBe('0.0313')
    expect(formatMultiplier(0.0001)).toBe('0.0001')
    expect(formatMultiplier(0.00005)).toBe('0.000050')
    expect(formatMultiplier(0)).toBe('0.0')
  })

  it('falls back for non-finite values', () => {
    expect(formatMultiplier(Number.NaN)).toBe('0.0000')
    expect(formatMultiplier(Number.POSITIVE_INFINITY)).toBe('0.0000')
    expect(formatMultiplier(Number.NEGATIVE_INFINITY)).toBe('0.0000')
  })
})
