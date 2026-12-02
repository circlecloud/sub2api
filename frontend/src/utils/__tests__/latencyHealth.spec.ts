import { describe, expect, it } from 'vitest'

import { durationSeverity, firstTokenSeverity, formatUsageOutputRate, getUsageFirstLatency, getUsageOutputDuration, getUsageOutputRate, outputTpsSeverity } from '../latencyHealth'

describe('latencyHealth', () => {
  it('classifies first-token latency at 10s/30s/60s boundaries', () => {
    expect(firstTokenSeverity(0)).toBe('good')
    expect(firstTokenSeverity(9_999)).toBe('good')
    expect(firstTokenSeverity(10_000)).toBe('warn')
    expect(firstTokenSeverity(29_999)).toBe('warn')
    expect(firstTokenSeverity(30_000)).toBe('slow')
    expect(firstTokenSeverity(59_999)).toBe('slow')
    expect(firstTokenSeverity(60_000)).toBe('critical')
  })

  it('classifies total duration at 1min/3min/5min boundaries', () => {
    expect(durationSeverity(0)).toBe('good')
    expect(durationSeverity(59_999)).toBe('good')
    expect(durationSeverity(60_000)).toBe('warn')
    expect(durationSeverity(179_999)).toBe('warn')
    expect(durationSeverity(180_000)).toBe('slow')
    expect(durationSeverity(299_999)).toBe('slow')
    expect(durationSeverity(300_000)).toBe('critical')
  })

  it.each([
    [0, 'critical'],
    [7.9, 'critical'],
    [7.99, 'critical'],
    [8, 'warn'],
    [14.9, 'warn'],
    [14.99, 'warn'],
    [15, 'good'],
    [48.4, 'good'],
  ] as const)('classifies output TPS %s as %s using the unrounded rate', (tps, severity) => {
    expect(outputTpsSeverity(tps)).toBe(severity)
  })

  it.each([undefined, null, -1, NaN, Infinity, -Infinity])('does not classify invalid output TPS %s', (tps) => {
    expect(outputTpsSeverity(tps)).toBeNull()
  })
})

describe('getUsageFirstLatency', () => {
  const row = { request_type: 'sync' as const, first_token_ms: null, first_byte_ms: 32_100 }

  it.each([undefined, null, -1, NaN, Infinity, -Infinity, '', 'invalid'])('uses synchronous first-byte timing when first-token latency is %s', (first_token_ms) => {
    expect(getUsageFirstLatency({ ...row, first_token_ms })).toEqual({ ms: 32_100, source: 'first_byte' })
  })

  it.each([0, 100, '100'])('prefers valid first-token latency %s over first-byte timing', (first_token_ms) => {
    expect(getUsageFirstLatency({ ...row, first_token_ms })).toEqual({ ms: Number(first_token_ms), source: 'first_token' })
  })

  it.each([0, '0'])('preserves valid zero first-byte latency %s', (first_byte_ms) => {
    expect(getUsageFirstLatency({ ...row, first_byte_ms })).toEqual({ ms: 0, source: 'first_byte' })
  })

  it.each([undefined, null, -1, NaN, Infinity, -Infinity, '', 'invalid'])('does not invent a first latency for invalid first-byte timing %s', (first_byte_ms) => {
    const input = { ...row, first_byte_ms, duration_ms: 32_130, stream_first_event_ms: 100 }
    expect(getUsageFirstLatency(input)).toEqual({ ms: null, source: null })
  })

  it.each(['stream', 'ws_v2', 'cyber', 'live', 'unknown'] as const)('does not substitute first-byte timing for explicit %s requests', (request_type) => {
    expect(getUsageFirstLatency({ ...row, request_type, stream: false })).toEqual({ ms: null, source: null })
    expect(getUsageFirstLatency({ ...row, request_type, first_token_ms: 10 })).toEqual({ ms: 10, source: 'first_token' })
  })

  it.each([
    { fields: {}, ms: 32_100 },
    { fields: { stream: false }, ms: 32_100 },
    { fields: { request_type: null, stream: false }, ms: 32_100 },
    { fields: { request_type: 'legacy', stream: false }, ms: 32_100 },
    { fields: { stream: true }, ms: null },
    { fields: { stream: false, openai_ws_mode: true }, ms: null },
    { fields: { request_type: 'sync', stream: true, openai_ws_mode: true }, ms: 32_100 },
  ])('follows request-badge normalization for legacy fields $fields', ({ fields, ms }) => {
    const input = { first_token_ms: null, first_byte_ms: 32_100, ...fields }
    expect(getUsageFirstLatency(input)).toEqual({ ms, source: ms == null ? null : 'first_byte' })
  })

  it('preserves the input record while resolving the display value', () => {
    const input = Object.freeze({ ...row, duration_ms: 32_130, stream_first_event_ms: 100, output_tokens: 1000 })
    const original = { ...input }
    expect(getUsageFirstLatency(input)).toEqual({ ms: 32_100, source: 'first_byte' })
    expect(input).toEqual(original)
  })
})

describe('getUsageOutputDuration', () => {
  it('prefers the recorded first token over first-byte plus first-event timing', () => {
    expect(getUsageOutputDuration({ duration_ms: 1000, first_token_ms: 100, first_byte_ms: 200, stream_first_event_ms: 300 })).toBe(900)
  })

  it.each([undefined, null])('falls back to first byte plus first event for a missing first token %s', (first_token_ms) => {
    expect(getUsageOutputDuration({ duration_ms: 1000, first_token_ms, first_byte_ms: 200, stream_first_event_ms: 100 } as Parameters<typeof getUsageOutputDuration>[0])).toBe(700)
  })

  it.each([
    { duration_ms: 1000, first_token_ms: null, first_byte_ms: 200, stream_first_event_ms: null },
    { duration_ms: 1000, first_token_ms: null, first_byte_ms: null, stream_first_event_ms: 100 },
    { duration_ms: 1000, first_token_ms: 1001 },
    { duration_ms: 1000, first_token_ms: null, first_byte_ms: 800, stream_first_event_ms: 300 },
    { duration_ms: null, first_token_ms: 100 },
  ])('returns null when the output duration is unavailable %j', (row) => {
    expect(getUsageOutputDuration(row)).toBeNull()
  })
})

describe('formatUsageOutputRate', () => {
  const row = {
    output_tokens: 1000,
    duration_ms: 22_000,
    first_token_ms: 2_000,
    image_count: 0,
    image_output_tokens: 0,
    billing_mode: 'token',
  }

  it.each(['sync', 'stream', 'ws_v2', 'cyber', undefined] as const)(
    'uses output duration for %s requests', (request_type) => {
      expect(getUsageOutputRate({ ...row, request_type })).toBe(50)
      expect(formatUsageOutputRate({ ...row, request_type })).toBe('50.0 t/s')
    }
  )

  it('uses first byte plus first event as the first output without a recorded first token', () => {
    const fallbackRow = { ...row, first_token_ms: null, first_byte_ms: 1_500, stream_first_event_ms: 500 }
    expect(getUsageOutputRate(fallbackRow)).toBe(50)
    expect(formatUsageOutputRate(fallbackRow)).toBe('50.0 t/s')
  })

  it('rounds to one decimal place', () => {
    expect(formatUsageOutputRate({ ...row, output_tokens: 101, duration_ms: 5000 })).toBe('33.7 t/s')
  })

  it.each([undefined, null, 0, -1, NaN, Infinity, -Infinity])('does not invent a rate for duration %s', (duration_ms) => {
    expect(getUsageOutputRate({ ...row, duration_ms })).toBeNull()
    expect(formatUsageOutputRate({ ...row, duration_ms })).toBe('—')
  })

  it.each([
    { first_token_ms: null },
    { first_token_ms: null, first_byte_ms: 1_500 },
    { first_token_ms: null, stream_first_event_ms: 500 },
  ])('does not fall back to total duration when the output duration is unavailable %j', (fields) => {
    expect(getUsageOutputRate({ ...row, ...fields })).toBeNull()
    expect(formatUsageOutputRate({ ...row, ...fields })).toBe('—')
  })

  it.each([
    { first_token_ms: 22_001 },
    { first_token_ms: null, first_byte_ms: 20_000, stream_first_event_ms: 2_001 },
  ])('does not compute a rate when the first output is later than the total duration %j', (fields) => {
    expect(getUsageOutputRate({ ...row, ...fields })).toBeNull()
    expect(formatUsageOutputRate({ ...row, ...fields })).toBe('—')
  })

  it('does not compute a rate for a zero output duration', () => {
    expect(getUsageOutputRate({ ...row, first_token_ms: 22_000 })).toBeNull()
  })

  it.each([undefined, null, 0, -1, NaN, Infinity, -Infinity, 'invalid'])('does not invent a rate for output %s', (output_tokens) => {
    const invalidRow = { ...row, output_tokens } as Parameters<typeof getUsageOutputRate>[0]
    expect(getUsageOutputRate(invalidRow)).toBeNull()
    expect(formatUsageOutputRate(invalidRow)).toBe('—')
  })

  it.each(['sync', 'stream'] as const)('uses total output tokens for %s image requests', (request_type) => {
    const cases = [
      { fields: { image_count: 1 }, expected: 50 },
      { fields: { image_output_tokens: 100 }, expected: 50 },
      { fields: { billing_mode: 'image' }, expected: 50 },
      { fields: { output_tokens: 1200, text_output_tokens: 200, image_output_tokens: 1000 }, expected: 60 },
    ]
    for (const { fields, expected } of cases) {
      const imageRow = { ...row, request_type, ...fields }
      expect(getUsageOutputRate(imageRow)).toBe(expected)
      expect(formatUsageOutputRate(imageRow)).toBe(`${expected.toFixed(1)} t/s`)
    }
  })

  it.each([
    { image_count: 1 },
    { image_output_tokens: 100 },
    { billing_mode: 'image' },
  ])('requires total output tokens for image requests: %j', (fields) => {
    const imageRow = { ...row, request_type: 'sync' as const, ...fields, output_tokens: 0 }
    expect(getUsageOutputRate(imageRow)).toBeNull()
    expect(formatUsageOutputRate(imageRow)).toBe('—')
  })

  it.each([
    { request_type: 'live' as const },
    { request_type: 'unknown' as const },
  ])('omits unsupported request rates: %j', (fields) => {
    expect(getUsageOutputRate({ ...row, ...fields })).toBeNull()
    expect(formatUsageOutputRate({ ...row, ...fields })).toBe('—')
  })
})
