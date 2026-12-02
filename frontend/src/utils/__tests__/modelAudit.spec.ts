import { describe, expect, it } from 'vitest'
import { isLikelyModelVariant } from '../modelAudit'

describe('model audit variant classification', () => {
  it.each([
    ['model', 'model-2026-01-01', true],
    ['model-latest', 'model-20260101', true],
    [' MODEL ', 'model', true],
    ['model', 'different', false],
    ['model-mini', 'model', false],
    ['', 'model', false],
    ['model', undefined, false],
    [null, null, false]
  ])('compares %s with %s', (sent, response, expected) => {
    expect(isLikelyModelVariant(sent, response)).toBe(expected)
  })
})
