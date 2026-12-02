import { afterEach, describe, expect, it } from 'vitest'
import type { IntelligenceResult, IntelligenceStatus, IntelligenceTaskSnapshot, LMDetectorResult } from '@/types'
import { activeIntelligenceEngine, findIntelligenceEngine, intelligenceAccountConfigKey, intelligenceEngine, intelligenceEngines, selectedIntelligenceEngine, setActiveIntelligenceEngine } from '../intelligenceEngine'
import { intelligenceConfidence, intelligenceResultView, intelligenceTaskResult, intelligenceTaskStatusLabel } from '../intelligencePresentation'
import { defaultIntelligenceDetection, intelligenceDetectionPayload, normalizeIntelligenceDetection, validateIntelligenceDetection } from '../openaiIntelligenceDetection'

const detector = (patch: Partial<LMDetectorResult> = {}): LMDetectorResult => ({
  engine: 'lm-detector', round_id: 'detector-round', checked_at: '2026-11-19T00:00:01Z', request_model: 'alias', upstream_model: 'actual-route', expected_model_id: 'expected', prediction: 'other',
  execution: { status: 'completed', requests: 3, total_samples: 3, completed_samples: 3 },
  analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: 0.25, candidates: [{ model_id: 'other', rank: 1, score: 2, probability: 0.25 }, { model_id: 'expected', rank: 2, score: 1, probability: 0.75 }] },
  comparison: { status: 'mismatch' }, policy: { applied: false, reason: 'observe' }, source: { sdk_version: 'sdk-v0.8', bank_hash: 'detector-bank', engine_commit: 'native-revision' }, ...patch,
})
const snapshot = (result: IntelligenceResult = detector()): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', task_id: 'task', version: 8, account_id: 1, request_model: 'alias', upstream_model: 'actual-route', expected_model_id: 'expected', mode: 'observe', total: 3, source: 'manual', status: 'completed', samples: [], result: { result, saved: true }, saved: true, started_at: '', updated_at: '' })
const status = (history: IntelligenceResult[] = [detector()]): IntelligenceStatus => ({ engine: 'lm-detector', enabled: true, applicable: true, runtime_available: true, history_count: 5, models: [{ model: 'actual-route', request_model: 'alias', blocked: false, history }] })

afterEach(() => { activeIntelligenceEngine.value = 'lm-detector' })

describe('lm-detector engine registry', () => {
  it('registers exactly one adapter with the lm-detector configuration key', () => {
    expect(intelligenceEngines.map(adapter => [adapter.id, adapter.name, adapter.repository, adapter.configKey])).toEqual([
      ['lm-detector', 'lm-detector', 'Ikaleio/lm-detector', 'intelligence_detection_lm_detector_config'],
    ])
    expect(selectedIntelligenceEngine()).toBe(intelligenceEngines[0])
    expect(intelligenceEngine('lm-detector')).toBe(intelligenceEngines[0])
    expect(findIntelligenceEngine('legacy-engine')).toBeUndefined()
    expect(findIntelligenceEngine('lm-detector')).toBe(intelligenceEngines[0])
  })

  it('uses lm-detector as the only default and account configuration key', () => {
    expect(activeIntelligenceEngine.value).toBe('lm-detector')
    setActiveIntelligenceEngine('lm-detector')
    expect(intelligenceAccountConfigKey()).toBe('intelligence_detection_lm_detector_config')
    expect(intelligenceAccountConfigKey('lm-detector')).toBe('intelligence_detection_lm_detector_config')
  })

  it('keeps only ZIP reference-bank handling', async () => {
    const bank = intelligenceEngine('lm-detector').bank
    expect(bank.accept).toBe('application/zip,.zip')
    const file = new File(['bundle'], 'reference.zip', { type: 'application/zip' })
    expect(await bank.prepare(file)).toBe(file)
    await expect(bank.prepare({ name: 'reference.zip', size: 128 * 1024 * 1024 + 1 } as File)).rejects.toThrow('bankInvalidZIP')
    await expect(bank.prepare(new File(['json'], 'reference.json'))).rejects.toThrow('bankInvalidZIP')
  })
})

describe('lm-detector result adapter', () => {
  it.each(['failed', 'cancelled'] as const)('retains a partial match and the real task %s status', status => {
    const native = detector({ comparison: { status: 'match' } })
    Object.assign(native.analysis, { status: 'partial', calibrated: false, valid_samples: 1, probability_status: 'partial_estimated', probability: 0.972 })
    const task = { ...snapshot(native), status, saved: false, reason: status === 'failed' ? 'storage_error' : 'cancelled' }
    const before = structuredClone(task)
    const projected = intelligenceTaskResult(task)!
    expect(intelligenceResultView(projected)).toMatchObject({ conclusion: 'match', confidence: '97.2%', failed: false })
    expect(projected.execution).toMatchObject({ status, reason: task.reason })
    expect(intelligenceTaskStatusLabel(task)).toBe(status === 'failed' ? 'progressFailed' : 'progressCancelled')
    expect(task).toEqual(before)
    expect(native.execution.status).toBe('completed')
  })

  it('retains the native execution error when the task also reports a save failure', () => {
    const native = detector({ execution: { ...detector().execution, status: 'failed', reason: 'sample_timeout' } })
    const task = { ...snapshot(native), status: 'failed' as const, saved: false, reason: 'storage_error' }
    expect(intelligenceTaskResult(task)?.execution).toMatchObject({ status: 'failed', reason: 'sample_timeout' })
    expect(intelligenceResultView(intelligenceTaskResult(task)!)).toMatchObject({ conclusion: 'mismatch', failed: false })
  })

  it.each(['partial', 'unscorable', 'not_model'] as const)('projects %s output safely', state => {
    const result = detector({ analysis: { ...detector().analysis, status: state } })
    const view = intelligenceResultView(result)
    expect(view.conclusion).toBe(state === 'partial' ? 'mismatch' : 'unknown')
    expect(view.confidence).toBe('—')
    if (state !== 'partial') expect(view.candidates).toEqual([])
  })

  it('uses explicit comparison and calibrated confidence', () => {
    const result = detector({ comparison: { status: 'match' }, analysis: { ...detector().analysis, probability: 0.972 } })
    expect(intelligenceResultView(result)).toMatchObject({ conclusion: 'match', label: 'lmDetector.match', confidence: '97.2%' })
    expect(intelligenceConfidence(result, 0)).toBe('0%')
    expect(intelligenceConfidence(result, 1)).toBe('100%')
  })

  it.each(['failed', 'cancelled'] as const)('retains a usable mismatch after execution %s', execution => {
    const result = detector({ execution: { ...detector().execution, status: execution } })
    expect(intelligenceResultView(result)).toMatchObject({ conclusion: 'mismatch', failed: false })
  })

  it.each([1, 2, 3])('shows native comparisons and estimated probabilities from %s samples', validSamples => {
    const result = detector()
    Object.assign(result.analysis, { status: 'partial', calibrated: false, probability_status: 'partial_estimated', valid_samples: validSamples, probability: 0.972 })
    result.comparison.status = 'match'
    const before = structuredClone(result)
    expect(intelligenceResultView(result)).toMatchObject({ conclusion: 'match', label: 'lmDetector.match', confidence: '97.2%', probabilityLabel: 'lmDetector.estimatedConfidence', probabilityHint: 'lmDetector.uncalibratedConfidenceInfo' })
    expect(intelligenceResultView(result).candidates.map(candidate => candidate.model)).toEqual(['other', 'expected'])
    expect(intelligenceConfidence(result, 0)).toBe('0%')
    expect(intelligenceConfidence(result, 1)).toBe('100%')
    expect(intelligenceTaskResult(snapshot(result))).toBe(result)
    expect(intelligenceEngine('lm-detector').historySummary([result])).toEqual({ entries: [{ label: 'lmDetector.match', count: 1 }] })
    expect(result).toEqual(before)
  })

  it.each([1, 2, 3])('keeps comparisons independent from sample count %s and rounded percentages', validSamples => {
    const history = (['match', 'mismatch', 'prediction_only'] as const).map(status => {
      const result = detector()
      Object.assign(result.analysis, { status: 'partial', calibrated: false, probability_status: 'partial_estimated', valid_samples: validSamples, probability: 0.99999 })
      result.comparison.status = status
      expect(intelligenceResultView(result)).toMatchObject({ conclusion: status, confidence: '100%' })
      return result
    })
    expect(intelligenceEngine('lm-detector').historySummary(history)).toEqual({ entries: ['match', 'mismatch', 'prediction_only'].map(label => ({ label: `lmDetector.${label}`, count: 1 })) })
  })

  it.each(['failed', 'cancelled'])('uses comparison after %s only when analysis is usable', execution => {
    for (const state of ['partial', 'scored', 'not_model', 'unscorable'] as const) {
      const result = detector()
      result.execution.status = execution
      Object.assign(result.analysis, { status: state, probability_status: 'partial_estimated', probability: 1 })
      result.comparison.status = 'match'
      const usable = state === 'partial' || state === 'scored'
      expect(intelligenceResultView(result)).toMatchObject({ conclusion: usable ? 'match' : execution, failed: !usable })
      result.analysis.valid_samples = 0
      expect(intelligenceResultView(result)).toMatchObject({ conclusion: execution, failed: true })
    }
  })

  it('uses no conclusion for missing comparison and tolerates clipped historical metadata', () => {
    const clipped = { engine: 'lm-detector', round_id: 'clipped', checked_at: '2026-01-01', request_model: 'alias', execution: { status: 'completed' } } as LMDetectorResult
    expect(intelligenceResultView(clipped)).toMatchObject({ conclusion: 'unknown', confidence: '—', candidates: [] })
    expect(intelligenceResultView({ ...clipped, execution: undefined } as unknown as LMDetectorResult).conclusion).toBe('unknown')
  })

  it.each([null, undefined, NaN, Infinity, -Infinity, -0.01, 1.01])('rejects invalid probability %s for calibrated and estimated sources', probability => {
    const result = detector()
    expect(intelligenceConfidence(result, probability)).toBe('—')
    Object.assign(result.analysis, { status: 'partial', calibrated: false, probability_status: 'partial_estimated' })
    expect(intelligenceConfidence(result, probability)).toBe('—')
  })

  it.each([
    { status: 'partial', calibrated: false },
    { status: 'partial', calibrated: false, probability_status: 'unavailable' },
    { status: 'partial', calibrated: true, probability_status: 'partial_estimated' },
    { status: 'scored', calibrated: false, probability_status: 'partial_estimated' },
    { status: 'not_model', calibrated: false, probability_status: 'partial_estimated' },
    { status: 'unscorable', calibrated: false, probability_status: 'partial_estimated' },
  ] as const)('requires the estimated probability contract %j', analysis => {
    const result = detector()
    Object.assign(result.analysis, analysis, { probability: 0.99 })
    expect(intelligenceConfidence(result, result.analysis.probability)).toBe('—')
    expect(intelligenceResultView(result)).toMatchObject({ confidence: '—', probabilityLabel: 'lmDetector.confidence' })
  })

  it('reads task results and reports task status', () => {
    const task = snapshot()
    expect(intelligenceTaskResult(task)).toBe(task.result?.result)
    expect(intelligenceTaskStatusLabel(task)).toBe(task.result?.result ? 'progressCompleted' : 'noValidResult')
    task.status = 'running'
    expect(intelligenceTaskResult(task)).toBeUndefined()
  })
})

describe('usable round evidence', () => {
  it.each([1, 2, 3].flatMap(valid => (['failed', 'cancelled', 'completed'] as const).flatMap(status => (['match', 'mismatch'] as const).map(comparison => ({ valid, status, comparison })))))(
    'uses the native $comparison with $valid samples after $status at 40%', ({ valid, status, comparison }) => {
      const native = detector({ execution: { ...detector().execution, status, reason: 'sample_timeout' }, analysis: { ...detector().analysis, status: 'partial', valid_samples: valid, calibrated: false, probability_status: 'partial_estimated', probability: 0.4 }, comparison: { status: comparison } })
      expect(intelligenceResultView(native)).toMatchObject({ conclusion: comparison, failed: false, confidence: '40%', reason: 'sample_timeout' })
      expect(intelligenceEngine('lm-detector').historySummary([native])).toEqual({ entries: [{ label: `lmDetector.${comparison}`, count: 1 }] })
    },
  )

  it.each(['failed', 'cancelled', 'completed'] as const)('requires a positive valid sample count after %s', status => {
    for (const valid_samples of [0, -1, 1.5, 4, NaN, Infinity]) {
      const native = detector({ execution: { ...detector().execution, status }, analysis: { ...detector().analysis, valid_samples }, comparison: { status: 'match' } })
      expect(intelligenceResultView(native)).toMatchObject({ conclusion: status === 'completed' ? 'unknown' : status, confidence: '—' })
    }
  })

  it('does not expose an explicitly discarded snapshot or envelope', () => {
    const task = snapshot()
    task.discarded = true
    expect(intelligenceTaskResult(task)).toBeUndefined()
    task.discarded = false
    task.result!.discarded = true
    expect(intelligenceTaskResult(task)).toBeUndefined()
  })
})

describe('lm-detector configuration normalization', () => {
  it('defaults and normalizes to lm-detector', () => {
    expect(defaultIntelligenceDetection().engine).toBe('lm-detector')
    const config = normalizeIntelligenceDetection({ ...defaultIntelligenceDetection(), engine: 'lm-detector', rules: [{ model: 'gpt-test', mode: '' }] })
    expect(config.engine).toBe('lm-detector')
    expect(config.rules).toEqual([{ model: 'gpt-test', mode: 'enable', attachments: [] }])
    expect(intelligenceDetectionPayload(config).engine).toBe('lm-detector')
  })

  it.each(['ModelTrace', 'unsupported-engine', undefined])('rejects unsupported engine %s without relabeling settings', engine => {
    const config = { ...defaultIntelligenceDetection(), engine } as unknown as ReturnType<typeof defaultIntelligenceDetection>
    expect(validateIntelligenceDetection(config)).toBe('invalidEngine')
    expect(() => normalizeIntelligenceDetection(config)).toThrow('invalid_intelligence_engine')
    expect(() => intelligenceDetectionPayload(config)).toThrow('invalid_intelligence_engine')
    expect(config.engine).toBe(engine)
    const task = { ...snapshot(), engine } as unknown as IntelligenceTaskSnapshot
    expect(intelligenceTaskResult(task)).toBeUndefined()
    expect(intelligenceTaskStatusLabel(task)).toBe('noValidResult')
  })

  it('summarizes lm-detector history by comparison', () => {
    const history = [detector(), detector({ comparison: { status: 'match' } }), detector({ comparison: { status: 'prediction_only' } })]
    expect(intelligenceEngine('lm-detector').historySummary(history)).toEqual({ entries: [
      { label: 'lmDetector.mismatch', count: 1 }, { label: 'lmDetector.match', count: 1 }, { label: 'lmDetector.prediction_only', count: 1 },
    ] })
    expect(status(history).engine).toBe('lm-detector')
  })
})
