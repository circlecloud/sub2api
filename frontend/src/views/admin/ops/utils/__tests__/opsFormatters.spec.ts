import { describe, expect, it } from 'vitest'

import { formatMemorySizeMB, opsRequestTypeLabelKey } from '../opsFormatters'

describe('opsRequestTypeLabelKey', () => {
  it.each([
    [1, 'requestTypeSync'],
    [2, 'requestTypeStream'],
    [3, 'requestTypeWs'],
    [4, 'requestTypeCyberBlocked'],
  ] as const)('maps request_type=%s to %s', (type, key) => {
    expect(opsRequestTypeLabelKey(type)).toBe(key)
  })

  it.each([0, 5, 99, null, undefined])('keeps request_type=%s unknown', (type) => {
    expect(opsRequestTypeLabelKey(type)).toBeNull()
  })
})

describe('formatMemorySizeMB', () => {
  it('keeps capacities below one GiB in MB', () => {
    expect(formatMemorySizeMB(61)).toBe('61 MB')
    expect(formatMemorySizeMB(1023)).toBe('1023 MB')
  })

  it('converts capacities at or above one GiB to GB', () => {
    expect(formatMemorySizeMB(1024)).toBe('1 GB')
    expect(formatMemorySizeMB(1536)).toBe('1.5 GB')
    expect(formatMemorySizeMB(32768)).toBe('32 GB')
  })

  it('handles zero and invalid values without producing a misleading unit', () => {
    expect(formatMemorySizeMB(0)).toBe('0 MB')
    expect(formatMemorySizeMB(-1)).toBe('-')
    expect(formatMemorySizeMB(Number.NaN)).toBe('-')
    expect(formatMemorySizeMB(Number.POSITIVE_INFINITY)).toBe('-')
    expect(formatMemorySizeMB(null)).toBe('-')
    expect(formatMemorySizeMB(undefined)).toBe('-')
  })
})
