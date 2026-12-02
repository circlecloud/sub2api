import { describe, expect, it } from 'vitest'
import { buildIntelligenceConditionRules, defaultIntelligenceConditionForm, intelligenceConditionForm, isValidIntelligenceConditionRule, buildTempUnschedRules, parseTempUnschedErrorCodes, splitTempUnschedKeywords } from '../tempUnschedRules'
describe('condition detection rules', () => {
  it('expands codes and preserves condition fields independently of ordinary rules', () => {
    const form = { ...defaultIntelligenceConditionForm(), error_code: '429,503,429', scope: 'account' as const, on_trigger: 'pause' as const }
    const rules = buildIntelligenceConditionRules([form])!
    expect(rules).toEqual([429, 503].map(error_code => ({ error_code, keywords: ['Rate limit exceeded'], scope: 'account', duration_minutes: 30, window_minutes: 5, threshold: 10, on_trigger: 'pause' })))
    expect(intelligenceConditionForm(rules)[0]).toMatchObject({ keywords: 'Rate limit exceeded', scope: 'account', on_trigger: 'pause' })
    expect(buildTempUnschedRules([form])[0]).not.toHaveProperty('window_minutes')
  })

  it.each([{ error_code: 399 }, { error_code: 600 }, { window_minutes: 0 }, { window_minutes: 1441 }, { duration_minutes: 1441 }, { threshold: 0 }, { threshold: 1001 }, { threshold: 1.5 }, { keywords: Array.from({ length: 21 }, () => 'word').join(',') }, { keywords: 'x'.repeat(201) }])('rejects invalid condition %j', patch => {
    expect(buildIntelligenceConditionRules([{ ...defaultIntelligenceConditionForm(), ...patch }])).toBeNull()
  })

  it('allows status-only conditions and counts expanded rows toward the limit', () => {
    const form = { ...defaultIntelligenceConditionForm(), keywords: '' }
    expect(buildIntelligenceConditionRules([form])![0]!.keywords).toEqual([])
    expect(buildIntelligenceConditionRules(Array.from({ length: 11 }, () => ({ ...form, error_code: '429,503' })))).toBeNull()
    expect(isValidIntelligenceConditionRule({ ...buildIntelligenceConditionRules([form])![0]!, threshold: 1000, window_minutes: 1440, duration_minutes: 1440 })).toBe(true)
  })
})

describe('temporary unschedulable rules', () => {
  const valid = { error_code: 0, keywords: ' timeout; tls, ', duration_minutes: 10, description: ' transport ' }
  it('expands trimmed unique codes in order and preserves all shared fields', () => {
    expect(parseTempUnschedErrorCodes(' 0,429, 503,429, 0 ')).toEqual([0, 429, 503])
    const rules = buildTempUnschedRules([{ ...valid, error_code: ' 0,429,503,429 ', scope: 'account' }])
    expect(rules).toEqual([0, 429, 503].map(error_code => ({ error_code, keywords: ['timeout', 'tls'], duration_minutes: 10, description: 'transport', scope: 'account' })))
    expect(parseTempUnschedErrorCodes('100,599')).toEqual([100, 599])
  })
  it.each(['', ' ', ',', '429,', ',503', '429,,503', '429, ,503', '429,nope', '429,503.5', '429,503.0', '429,-1', '429,99', '429,600', '4e2', '0x1ad', '429，503'])('rejects the entire form for invalid code input %j', error_code => {
    expect(parseTempUnschedErrorCodes(error_code)).toBeNull()
    expect(buildTempUnschedRules([valid, { ...valid, error_code }])).toEqual([])
  })
  it('preserves transport error zero and normalizes keyword separators', () => {
    expect(splitTempUnschedKeywords(valid.keywords)).toEqual(['timeout', 'tls'])
    expect(buildTempUnschedRules([valid])).toEqual([{ error_code: 0, keywords: ['timeout', 'tls'], duration_minutes: 10, description: 'transport', scope: 'model' }])
  })
  it('allows status-only rules and preserves explicit and historical scopes', () => {
    expect(buildTempUnschedRules([
      { ...valid, keywords: '', scope: 'account' },
      { ...valid, error_code: 401, keywords: '' },
      { ...valid, error_code: 401, keywords: '', scope: 'model' }
    ])).toEqual([
      expect.objectContaining({ error_code: 0, keywords: [], scope: 'account' }),
      expect.objectContaining({ error_code: 401, keywords: [], scope: 'account' }),
      expect.objectContaining({ error_code: 401, keywords: [], scope: 'model' })
    ])
  })
  it.each(['', ' ', '\t\n'])('rejects a runtime blank code %j instead of treating it as zero', errorCode => {
    expect(buildTempUnschedRules([{ ...valid, error_code: errorCode as unknown as number, keywords: '' }])).toEqual([])
  })
  it.each([{ error_code: 99 }, { error_code: 600 }, { duration_minutes: 0 }, { duration_minutes: 0.1 }, { error_code: null }, { error_code: 429.5 }])('filters an invalid rule %j', patch => {
    expect(buildTempUnschedRules([{ ...valid, ...patch }])).toEqual([])
  })
})
