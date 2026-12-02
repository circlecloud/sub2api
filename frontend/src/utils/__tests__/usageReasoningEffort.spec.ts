import { describe, expect, it } from 'vitest'

import { formatReasoningEffort } from '@/utils/format'

describe('formatReasoningEffort', () => {
  it('formats image quality values for usage display', () => {
    expect(formatReasoningEffort('auto')).toBe('Auto')
    expect(formatReasoningEffort('standard')).toBe('Standard')
    expect(formatReasoningEffort('hd')).toBe('HD')
    expect(formatReasoningEffort('high')).toBe('High')
    expect(formatReasoningEffort('medium')).toBe('Medium')
    expect(formatReasoningEffort('low')).toBe('Low')
  })
})
