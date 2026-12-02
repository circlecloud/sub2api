import { describe, expect, it } from 'vitest'
import {
  calculateEffectiveProxyPoolConcurrency,
  normalizeProxyPoolConfigValue
} from '../proxyPoolConcurrency'

describe('normalizeProxyPoolConfigValue', () => {
  it.each([
    [-1, 0],
    [0, 0],
    [256, 256],
    [257, 256],
    [Number.NaN, 0],
    [Number.POSITIVE_INFINITY, 0]
  ])('normalizes %s to %s', (value, expected) => {
    expect(normalizeProxyPoolConfigValue(value)).toBe(expected)
  })
})

const calculate = (
  assignment?: { assigned_count?: number },
  overrides: Partial<Parameters<typeof calculateEffectiveProxyPoolConcurrency>[0]> = {}
) => calculateEffectiveProxyPoolConcurrency({
  accountConcurrency: 20,
  perIPConcurrency: 3,
  targetCount: 2,
  assignment,
  ...overrides
})

describe('calculateEffectiveProxyPoolConcurrency', () => {
  it('uses a valid assigned count', () => {
    expect(calculate({ assigned_count: 4 })).toBe(12)
  })

  it('keeps zero assigned count authoritative', () => {
    expect(calculate({ assigned_count: 0 })).toBe(0)
  })

  it.each([
    ['missing', undefined],
    ['negative', { assigned_count: -1 }],
    ['NaN', { assigned_count: Number.NaN }],
    ['infinite', { assigned_count: Number.POSITIVE_INFINITY }]
  ])('falls back to the target count for a %s assigned count', (_name, assignment) => {
    expect(calculate(assignment)).toBe(6)
  })

  it('uses the smaller finite capacity', () => {
    expect(calculate(undefined, { accountConcurrency: 5 })).toBe(5)
    expect(calculate(undefined, { accountConcurrency: 0 })).toBe(6)
  })

  it('preserves unlimited concurrency semantics', () => {
    expect(calculate(undefined, { accountConcurrency: 7, perIPConcurrency: 0 })).toBe(7)
    expect(calculate(undefined, { accountConcurrency: 0, perIPConcurrency: 0 })).toBe('∞')
  })
})
