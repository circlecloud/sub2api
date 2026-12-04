import { afterEach, describe, expect, it, vi } from 'vitest'
import type { IntelligenceLinkedSource, IntelligenceStatus, LMDetectorModel, LMDetectorResult } from '@/types'
import { hasVisibleIntelligenceStatus, intelligenceHistory, intelligenceLinkedResult, intelligenceModelAttempt, intelligenceModelLatest, intelligenceModelHistoryView, intelligenceSharedHistorySource, intelligenceResultHistory, isVisibleIntelligenceModel, preserveIntelligenceHistory, sameIntelligenceRound } from '@/utils/intelligenceHistory'

function result(id: number, status: 'match' | 'mismatch' | 'prediction_only' | 'failed' = 'match'): LMDetectorResult {
  const failed = status === 'failed'
  return { engine: 'lm-detector', round_id: `round-${id}`, checked_at: new Date(id * 1000).toISOString(), request_model: 'model', upstream_model: 'route', execution: { status: failed ? 'failed' : 'completed', total_samples: 3, completed_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: null }, comparison: { status: failed ? 'unknown' : status }, policy: { applied: false }, source: {} }
}
const model = (history: LMDetectorResult[] = [result(1)], patch: Partial<LMDetectorModel> = {}): LMDetectorModel => ({ request_model: 'model', model: 'route', blocked: false, history, ...patch })
const status = (models: LMDetectorModel[] = [model()]): IntelligenceStatus => ({ engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models })
afterEach(() => vi.restoreAllMocks())

describe('shared manual history views', () => {
  function fixture(failed = false) {
    const attempt = { ...result(2, failed ? 'failed' : 'match'), request_model: 'A', upstream_model: 'upstream-A', evidence_key: 'evidence-A', policy: { applied: false, reason: 'disabled' } }
    const source: IntelligenceLinkedSource = { group_id: 'group', request_model: 'A', upstream_model: 'upstream-A', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true, latest_attempt: attempt }
    const origin = model([attempt], { request_model: 'A', model: 'upstream-A', evidence_key: 'evidence-A', latest_attempt: attempt, linked_sources: [source] })
    const member = model([], { request_model: 'B', model: 'upstream-B', linked_sources: [source] })
    const value = { ...status([origin, member]), history_available: true, runtime_available: true }
    return { value, origin, member, source, attempt }
  }

  it('uses current published evidence after an invalid old period while rejecting its old attempt', () => {
    const { value, source, origin, attempt } = fixture()
    source.period = { group_id: 'group', task_id: 'old-task', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'B', source: 'manual', status: 'completed', started_at: '', next_allowed_at: '', config_valid: false }
    source.latest = { ...attempt, evidence_key: 'old-evidence', policy: { applied: false, reason: 'observe_only' } }
    const current = { ...attempt, round_id: 'current-policy', policy: { applied: false, reason: 'observe_only' } }
    origin.latest = current
    expect(intelligenceLinkedResult(source, 'latest', value)).toBe(current)
    expect(intelligenceLinkedResult(source, 'latest_attempt', value)).toBeUndefined()
    expect(intelligenceSharedHistorySource(value, 'B')?.model).toBe(origin)
    origin.latest = undefined
    expect(intelligenceLinkedResult(source, 'latest', value)).toBeUndefined()
    source.latest = current
    expect(intelligenceLinkedResult(source, 'latest', value)).toBeUndefined()
    origin.latest = current
    expect(intelligenceLinkedResult(source, 'latest', value)).toBe(current)
    origin.evidence_key = 'foreign-evidence'
    expect(intelligenceLinkedResult(source, 'latest', value)).toBeUndefined()
  })

  it('uses the authoritative current policy when an invalid period reference retains the same evidence', () => {
    const { value, source, origin, attempt } = fixture()
    source.period = { group_id: 'group', task_id: 'old-task', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'B', source: 'manual', status: 'completed', started_at: '', next_allowed_at: '', config_valid: false }
    source.latest = { ...attempt, round_id: 'old-policy', comparison: { status: 'mismatch' }, policy: { applied: false, reason: 'observe_only' } }
    origin.latest = { ...attempt, round_id: 'current-policy', policy: { applied: false, reason: 'condition_healthy' } }
    expect(intelligenceLinkedResult(source, 'latest', value)).toBe(origin.latest)
    origin.latest = undefined
    expect(intelligenceLinkedResult(source, 'latest', value)).toBeUndefined()
  })

  it.each(['duplicate', 'wrong-route', 'missing-evidence', 'unpublished', 'wrong-source'] as const)('rejects %s current policy fallback after an invalid old period', invalid => {
    const { value, source, origin, attempt } = fixture()
    source.period = { group_id: 'group', task_id: 'old-task', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'B', source: 'manual', status: 'completed', started_at: '', next_allowed_at: '', config_valid: false }
    origin.latest = { ...attempt, policy: { applied: false, reason: 'observe_only' } }
    if (invalid === 'duplicate') value.models.push({ ...origin })
    if (invalid === 'wrong-route') origin.model = 'other-route'
    if (invalid === 'missing-evidence') origin.evidence_key = undefined
    if (invalid === 'unpublished') origin.latest.policy.reason = 'disabled'
    if (invalid === 'wrong-source') source.request_model = 'other-source'
    expect(intelligenceLinkedResult(source, 'latest', value)).toBeUndefined()
    expect(intelligenceLinkedResult(source, 'latest_attempt', value)).toBeUndefined()
  })

  it.each([false, true])('reads recorded source facts without promoting policy, failed=%s', failed => {
    const { value, member, origin, attempt } = fixture(failed)
    const before = structuredClone(value)
    const view = intelligenceModelHistoryView(value, 'B')
    expect(view.entries.map(entry => entry.item)).toEqual([attempt])
    expect(view.available).toBe(true)
    expect(intelligenceModelLatest(value, origin)).toBeUndefined()
    expect(member.history).toEqual([])
    expect(value).toEqual(before)
  })

  it('reads a linked point attempt for both the source and member when local history is absent', () => {
    const { value, origin, attempt } = fixture()
    origin.history = []; origin.latest_attempt = undefined
    for (const request of ['A', 'B']) expect(intelligenceModelHistoryView(value, request).entries.map(entry => entry.item)).toEqual([attempt])
  })

  it.each([1, 5, 10])('keeps each origin within its own %s-round budget without dropping shared history', count => {
    const { value, origin, member, source, attempt } = fixture()
    value.history_count = count
    origin.history = Array.from({ length: count + 2 }, (_, index) => ({ ...attempt, round_id: `A-${index}`, checked_at: new Date((index + 1) * 1000).toISOString() }))
    origin.latest_attempt = origin.history.at(-1)
    source.latest_attempt = origin.latest_attempt
    member.history = Array.from({ length: count + 2 }, (_, index) => ({ ...attempt, request_model: 'B', upstream_model: 'upstream-B', round_id: `B-${index}`, checked_at: new Date((count + index + 3) * 1000).toISOString() }))
    const before = structuredClone(value)
    const view = intelligenceModelHistoryView(value, 'B')
    expect(view.entries).toHaveLength(count * 2)
    expect(view.sourceEntries.map(entry => entry.item)).toEqual(origin.history.slice(-count))
    expect(view.entries.filter(entry => entry.item.request_model === 'B').map(entry => entry.item)).toEqual(member.history.slice(-count))
    expect(intelligenceModelHistoryView(value, 'A').entries).toHaveLength(count)
    expect(new Set(view.entries.map(entry => entry.key)).size).toBe(count * 2)
    expect(value).toEqual(before)
  })

  it('filters foreign source routes before applying the shared history budget', () => {
    const { value, origin, source, attempt } = fixture()
    const valid = Array.from({ length: 6 }, (_, index) => ({ ...attempt, round_id: `source-${index}`, checked_at: new Date((index + 1) * 1000).toISOString() }))
    const foreign = valid.map((item, index) => ({ ...item, round_id: `foreign-${index}`, upstream_model: 'archived-route', checked_at: new Date((index + 7) * 1000).toISOString() }))
    origin.history = [...valid, ...foreign]
    origin.latest_attempt = undefined; source.latest_attempt = undefined
    const view = intelligenceModelHistoryView(value, 'B')
    expect(view.entries.map(entry => entry.item)).toEqual(valid.slice(-5))
    expect(view.sourceEntries).toEqual(view.entries)
  })

  it('retains a known source attempt after its read fails without a reference copy', () => {
    const { value, origin, source, attempt } = fixture()
    origin.history = []; origin.latest_attempt_available = false; source.latest_attempt = undefined
    for (const request of ['A', 'B']) {
      const view = intelligenceModelHistoryView(value, request)
      expect(view.entries.map(entry => entry.item)).toEqual([attempt])
      expect(view.available).toBe(false)
    }
  })

  it('uses the loaded source attempt when a reference still holds another round', () => {
    const { value, origin, source, attempt } = fixture()
    origin.history = []
    source.latest_attempt = { ...attempt, round_id: 'stale-reference' }
    for (const request of ['A', 'B']) expect(intelligenceModelHistoryView(value, request).entries.map(entry => entry.item)).toEqual([attempt])
  })

  it('deduplicates the same round across history, automatic policy and the manual source reference', () => {
    const { value, origin, source, attempt } = fixture()
    const automatic = { ...attempt, policy: { applied: false, reason: 'observe_only' } }
    origin.history = [automatic, attempt]
    origin.latest = automatic
    source.latest_attempt = { ...attempt }
    expect(intelligenceModelHistoryView(value, 'B').entries).toHaveLength(1)
    expect(intelligenceModelLatest(value, origin)).toBe(automatic)
  })

  it('keeps the prior blocked policy while exposing a newer record-only match', () => {
    const { value, origin, source, member, attempt } = fixture()
    const policy = { ...result(1, 'mismatch'), request_model: 'A', upstream_model: 'upstream-A', evidence_key: 'evidence-A', policy: { applied: true, reason: 'applied' } }
    Object.assign(origin, { latest: policy, blocked: true, history: [policy, attempt] })
    Object.assign(source, { latest: policy, blocked: true })
    member.blocked = true
    const before = structuredClone(value)
    expect(intelligenceModelHistoryView(value, 'B').entries.map(entry => entry.item.round_id)).toEqual(['round-1', 'round-2'])
    expect(intelligenceModelLatest(value, origin)).toBe(policy)
    expect(value).toEqual(before)
  })

  it.each([false, true])('preserves distinct legacy occurrences without duplicating point layers, local point=%s', localPoint => {
    const { value, origin, source, attempt } = fixture()
    const legacy = { ...attempt, round_id: '' }
    origin.history = [legacy, { ...legacy }]; origin.latest_attempt = localPoint ? legacy : undefined; source.latest_attempt = legacy
    for (const request of ['A', 'B']) {
      const view = intelligenceModelHistoryView(value, request)
      expect(view.entries).toHaveLength(2)
      expect(new Set(view.entries.map(entry => entry.key)).size).toBe(2)
    }
  })

  it('shares archived source rounds when current evidence has no latest result', () => {
    const { value, origin, source, attempt } = fixture()
    const archived = { ...attempt, policy: { applied: true, reason: 'applied' } }
    source.period = { group_id: 'group', task_id: 'old-task', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'B', source: 'manual', status: 'completed', started_at: '', next_allowed_at: '', config_valid: false }
    source.latest_attempt = undefined
    origin.history = [archived]
    origin.evidence_key = 'current-evidence'
    origin.latest_attempt = undefined
    for (const request of ['A', 'B']) {
      expect(intelligenceSharedHistorySource(value, request)?.model).toBe(origin)
      const view = intelligenceModelHistoryView(value, request)
      expect(view.sourceEntries.map(entry => entry.item)).toEqual([archived])
      expect(view.available).toBe(true)
    }
    expect(intelligenceModelLatest(value, origin)).toBeUndefined()
    expect(intelligenceLinkedResult(source, 'latest', value)).toBeUndefined()
  })

  it.each(['missing', 'unsupported', 'compact', 'changed-route', 'duplicate-route', 'group-conflict', 'source-conflict'])('does not borrow an ambiguous or unavailable source: %s', reason => {
    const { value, origin, member, source } = fixture()
    if (reason === 'missing') value.models = [member]
    if (reason === 'unsupported') origin.paused_reason = 'unsupported_model'
    if (reason === 'compact') origin.require_compact = true
    if (reason === 'changed-route') origin.model = 'new-route'
    if (reason === 'duplicate-route') value.models.push({ ...origin })
    if (reason === 'group-conflict') member.linked_sources!.push({ ...source, request_model: 'other-source', upstream_model: 'other-route' })
    if (reason === 'source-conflict') member.linked_sources!.push({ ...source, group_id: 'other-group' })
    expect(intelligenceSharedHistorySource(value, 'B')).toBeUndefined()
    expect(intelligenceModelHistoryView(value, 'B')).toMatchObject({ entries: [], available: false })
  })

  it.each([{ upstream_model: 'other-route' }, { request_model: 'other-request' }, { evidence_key: 'other-evidence' }, { engine: 'foreign' }, { require_compact: true }])('keeps an untrusted point attempt out of history and policy: %j', patch => {
    const { value, origin, source, attempt } = fixture()
    origin.history = []; origin.latest_attempt = undefined
    source.latest_attempt = { ...attempt, ...patch } as LMDetectorResult
    expect(intelligenceModelHistoryView(value, 'B')).toMatchObject({ entries: [], available: false })
    expect(intelligenceLinkedResult({ ...source, latest: source.latest_attempt }, 'latest', value)).toBeUndefined()
  })

  it.each(['history', 'origin', 'reference'])('retains already known records while reflecting %s read failures', failure => {
    const { value, origin, source, attempt } = fixture()
    if (failure === 'history') value.history_available = false
    if (failure === 'origin') origin.latest_attempt_available = false
    if (failure === 'reference') source.latest_attempt_available = false
    expect(intelligenceModelHistoryView(value, 'B').entries.map(entry => entry.item)).toEqual([attempt])
    expect(intelligenceModelHistoryView(value, 'B').available).toBe(false)
    origin.history = []; origin.latest_attempt = undefined; source.latest_attempt = undefined
    expect(intelligenceModelHistoryView(value, 'B')).toMatchObject({ entries: [], available: false })
  })
})

describe('intelligenceHistory', () => {
  it.each(['match', 'mismatch', 'failed'] as const)('keeps policy separate from the latest %s attempt with a one-entry archive', outcome => {
    const latest = result(1, 'mismatch')
    const attempt = result(2, outcome)
    Object.assign(attempt.analysis, { status: 'partial', calibrated: false, valid_samples: 1, probability_status: 'partial_estimated', probability: 0.97 })
    const target = model([attempt], { latest, latest_attempt: attempt, blocked: true })
    const value = { ...status([target]), history_count: 1 }
    expect(intelligenceModelLatest(value, target)).toBe(latest)
    expect(intelligenceModelAttempt(value, target)).toBe(attempt)
    expect(intelligenceResultHistory(value, 'model').map(entry => entry.item)).toEqual([attempt])
    expect(target.blocked).toBe(true)
  })

  it.each([
    { request_model: 'other' }, { upstream_model: 'other' }, { require_compact: true },
    { evidence_key: 'other-evidence' }, { engine: 'foreign-engine' },
  ])('rejects a latest/attempt from a different target %j', patch => {
    const latest = { ...result(1), ...patch } as LMDetectorResult
    const target = model([], { latest, latest_attempt: latest, evidence_key: 'evidence' })
    const value = status([target])
    expect(intelligenceModelLatest(value, target)).toBeUndefined()
    expect(intelligenceModelAttempt(value, target)).toBeUndefined()
  })

  it.each(['failed', 'cancelled', 'partial'] as const)('accepts server-published %s policy and never promotes its attempt', state => {
    const latest = result(1)
    Object.assign(latest.analysis, { status: 'partial', calibrated: false, valid_samples: 1 })
    if (state !== 'partial') latest.execution.status = state
    const target = model([], { latest, latest_attempt: latest })
    expect(intelligenceModelLatest(status([target]), target)).toBe(latest)
    expect(intelligenceModelAttempt(status([target]), target)).toBe(latest)
    delete target.latest
    expect(intelligenceModelLatest(status([target]), target)).toBeUndefined()
  })

  it.each(['prediction_only', 'unknown', 'zero', 'unscorable', 'not_model', 'policy_error'] as const)('rejects %s policy while preserving the attempt', state => {
    const latest = result(1)
    if (state === 'prediction_only' || state === 'unknown') latest.comparison.status = state
    else if (state === 'zero') latest.analysis.valid_samples = 0
    else if (state === 'unscorable' || state === 'not_model') latest.analysis.status = state
    else latest.policy.reason = state
    const target = model([], { latest, latest_attempt: latest })
    expect(intelligenceModelLatest(status([target]), target)).toBeUndefined()
    expect(intelligenceModelAttempt(status([target]), target)).toBe(latest)
  })

  it.each(['', 'applied', 'observe_only', 'condition_healthy', 'condition_recovered', 'condition_degraded'])('accepts complete policy evidence with publishable reason %s independently of applied', reason => {
    const latest = result(1)
    latest.policy = { applied: false, reason }
    const target = model([], { latest })
    expect(intelligenceModelLatest(status([target]), target)).toBe(latest)
  })

  it.each(['disabled', 'configuration_invalid', 'policy_unconfirmed', 'cooldown_apply_failed', 'storage_error', 'unknown_policy_failure'])('keeps %s evidence as an attempt without promoting policy', reason => {
    const attempt = result(1)
    attempt.policy = { applied: false, reason }
    const target = model([], { latest: attempt, latest_attempt: attempt })
    expect(intelligenceModelLatest(status([target]), target)).toBeUndefined()
    expect(intelligenceModelAttempt(status([target]), target)).toBe(attempt)
  })

  it.each([1, 2, 3])('reads published uncalibrated policy with %s valid samples on local and linked targets', valid_samples => {
    const latest = result(1)
    latest.execution.status = 'failed'
    Object.assign(latest.analysis, { status: 'partial', calibrated: false, valid_samples })
    latest.policy = { applied: false, reason: 'policy_unconfirmed', linked_cooldown_applied: true }
    const target = model([], { latest, latest_attempt: latest })
    expect(intelligenceModelLatest(status([target]), target)).toBe(latest)
    const source = { group_id: 'group', request_model: 'model', upstream_model: 'route', is_member: true, blocked: true, latest_available: true, latest_attempt_available: true, latest, latest_attempt: latest }
    expect(intelligenceLinkedResult(source, 'latest')).toBe(latest)
    expect(intelligenceLinkedResult({ ...source, latest: undefined }, 'latest')).toBeUndefined()
    expect(intelligenceLinkedResult({ ...source, request_model: 'different' }, 'latest')).toBeUndefined()
    latest.policy.linked_cooldown_applied = false
    expect(intelligenceModelLatest(status([target]), target)).toBeUndefined()
    expect(intelligenceLinkedResult(source, 'latest')).toBeUndefined()
    expect(intelligenceLinkedResult(source, 'latest_attempt')).toBe(latest)
  })

  it('reads a first partial attempt without inventing policy or requiring a history entry', () => {
    const attempt = result(1)
    Object.assign(attempt.analysis, { status: 'partial', calibrated: false, valid_samples: 1 })
    const target = model([], { latest_attempt: attempt })
    expect(intelligenceModelLatest(status([target]), target)).toBeUndefined()
    expect(intelligenceResultHistory(status([target]), 'model').map(entry => entry.item)).toEqual([attempt])
  })

  it('deduplicates rounds within the complete target only', () => {
    const first = result(1)
    const other = { ...first, upstream_model: 'route-b' }
    const compact = { ...first, require_compact: true }
    expect(sameIntelligenceRound(first, { ...first })).toBe(true)
    expect(sameIntelligenceRound(first, other)).toBe(false)
    expect(sameIntelligenceRound(first, compact)).toBe(false)
    expect(intelligenceHistory([first, { ...first }, other, compact], 10).map(entry => entry.item)).toEqual([first, other, compact])
  })

  it.each([
    { oldEvidence: 'same', newEvidence: 'same', age: 1000, retained: true },
    { oldEvidence: 'old', newEvidence: 'new', age: 1000, retained: false },
    { oldEvidence: undefined, newEvidence: undefined, age: 1000, retained: false },
    { oldEvidence: 'same', newEvidence: 'same', age: 14 * 86400000 - 1, retained: true },
    { oldEvidence: 'same', newEvidence: 'same', age: 14 * 86400000, retained: false },
    { oldEvidence: 'same', newEvidence: 'same', age: 14 * 86400000 + 1, retained: false },
    { oldEvidence: 'same', newEvidence: 'same', age: -1000, retained: false },
  ])('retains cached policy only with current evidence and an unexpired result: %j', ({ oldEvidence, newEvidence, age, retained }) => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-11-24T12:00:00Z'))
    const latest = { ...result(1, 'mismatch'), checked_at: new Date(Date.now() - age).toISOString(), evidence_key: oldEvidence }
    const previous = status([model([latest], { latest, latest_attempt: latest, evidence_key: oldEvidence, blocked: true, running: true, task_id: 'old-task', cooldown_until: new Date(Date.now() + 60000).toISOString() })])
    const freshHistory = [result(2, 'failed')]
    const cooldownUntil = new Date(Date.now() + 30000).toISOString()
    const next = { ...status([model(freshHistory, { evidence_key: newEvidence, latest_available: false, latest_attempt_available: false, blocked: true, cooldown_reason: 'intelligence_degraded' as const, cooldown_until: cooldownUntil })]), history_available: true, runtime_available: false }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(intelligenceModelLatest(merged, merged.models[0])).toEqual(retained ? latest : undefined)
    expect(intelligenceModelAttempt(merged, merged.models[0])).toEqual(retained ? latest : undefined)
    expect(merged.models[0]!.blocked).toBe(true)
    expect(merged.models[0]!.cooldown_until).toBe(cooldownUntil)
    expect(merged.models[0]!.running).toBeUndefined()
    expect(merged.models[0]!.task_id).toBeUndefined()
    expect(merged.models[0]!.history).toBe(freshHistory)
  })

  it.each([
    { latestAvailable: false, attemptAvailable: false, policy: true, attempt: true },
    { latestAvailable: false, attemptAvailable: true, policy: true, attempt: false },
    { latestAvailable: true, attemptAvailable: false, policy: false, attempt: true },
    { latestAvailable: true, attemptAvailable: true, policy: false, attempt: false },
    { latestAvailable: undefined, attemptAvailable: false, policy: false, attempt: true },
    { latestAvailable: false, attemptAvailable: undefined, policy: true, attempt: false },
    { latestAvailable: undefined, attemptAvailable: undefined, policy: false, attempt: false },
  ])('fills only the result field whose own read failed: %j', ({ latestAvailable, attemptAvailable, policy, attempt }) => {
    const latest = { ...result(1, 'mismatch'), checked_at: new Date(Date.now() - 1000).toISOString(), evidence_key: 'target' }
    const previous = status([model([latest], { latest, latest_attempt: latest, evidence_key: 'target', blocked: true, running: true, task_id: 'old-task' })])
    const history = [result(2, 'failed')]
    const next = { ...status([model(history, { evidence_key: 'target', latest_available: latestAvailable, latest_attempt_available: attemptAvailable })]), history_available: true, runtime_available: false }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models[0]!.latest).toBe(policy ? latest : undefined)
    expect(merged.models[0]!.latest_attempt).toBe(attempt ? latest : undefined)
    expect(merged.models[0]!.history).toBe(history)
    expect(merged.models[0]!.blocked).toBe(false)
    expect(merged.models[0]!.task_id).toBeUndefined()
    expect(merged.models[0]!.running).toBeUndefined()
  })

  it('retains archive data while respecting authoritative empty policy and attempt reads', () => {
    const latest = { ...result(1, 'mismatch'), checked_at: new Date(Date.now() - 1000).toISOString(), evidence_key: 'target' }
    const previous = status([model([latest], { latest, latest_attempt: latest, evidence_key: 'target' })])
    const next = { ...status([model([], { evidence_key: 'target', latest_available: true, latest_attempt_available: true })]), history_available: false, runtime_available: true }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models[0]!.history).toEqual([latest])
    expect(merged.models[0]!.latest).toBeUndefined()
    expect(merged.models[0]!.latest_attempt).toBeUndefined()
  })

  it.each(['empty', 'healthy'] as const)('respects a model’s authoritative %s policy when its attempt and another model read fail', state => {
    const latest = { ...result(1, 'mismatch'), checked_at: new Date(Date.now() - 1000).toISOString(), evidence_key: 'target' }
    const otherLatest = { ...latest, upstream_model: 'route-b', evidence_key: 'other-target' }
    const previous = status([model([latest], { latest, latest_attempt: latest, evidence_key: 'target', blocked: true }), model([otherLatest], { model: 'route-b', latest: otherLatest, evidence_key: 'other-target', blocked: true })])
    const healthy = { ...latest, round_id: 'recovery-round', comparison: { status: 'match' as const }, policy: { applied: true, reason: 'condition_recovered' } }
    const cooldownUntil = new Date(Date.now() + 30000).toISOString()
    const next = { ...status([
      model([], { latest: state === 'healthy' ? healthy : undefined, latest_available: true, latest_attempt_available: false, evidence_key: 'target', blocked: false }),
      model([], { model: 'route-b', latest_available: false, latest_attempt_available: true, evidence_key: 'other-target', blocked: true, cooldown_until: cooldownUntil }),
    ]), history_available: true, runtime_available: false }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models[0]!.latest).toBe(state === 'healthy' ? healthy : undefined)
    expect(merged.models[0]!.latest_attempt).toBe(latest)
    expect(merged.models[0]!.blocked).toBe(false)
    expect(merged.models[0]!.cooldown_until).toBeUndefined()
    expect(merged.models[1]!.latest).toBe(otherLatest)
    expect(merged.models[1]!.latest_attempt).toBeUndefined()
    expect(merged.models[1]!.blocked).toBe(true)
    expect(merged.models[1]!.cooldown_until).toBe(cooldownUntil)
  })

  it.each([{ request_model: 'other' }, { model: 'route-b' }, { require_compact: true }, { evidence_key: 'other-target' }])('isolates cached fields after target changes %j while keeping the readable archive', patch => {
    const latest = { ...result(1, 'mismatch'), checked_at: new Date(Date.now() - 1000).toISOString(), evidence_key: 'target' }
    const previous = status([model([latest], { latest, latest_attempt: latest, evidence_key: 'target' })])
    const history = [result(2)]
    const next = { ...status([model(history, { evidence_key: 'target', latest_available: false, latest_attempt_available: false, ...patch })]), history_available: true, runtime_available: false }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models).toHaveLength(1)
    expect(merged.models[0]!.latest).toBeUndefined()
    expect(merged.models[0]!.latest_attempt).toBeUndefined()
    expect(merged.models[0]!.history).toBe(history)
  })

  it.each(['ModelTrace', 'unsupported-engine', undefined])('filters unsupported engine %s without interpreting its results', engine => {
    const foreign = { ...result(1), engine } as unknown as LMDetectorResult
    const value = { ...status([model([foreign])]), engine } as unknown as IntelligenceStatus
    const original = structuredClone(value)
    expect(intelligenceHistory([foreign], 5)).toEqual([])
    expect(intelligenceResultHistory(value, 'model')).toEqual([])
    expect(hasVisibleIntelligenceStatus(value)).toBe(false)
    expect(value).toEqual(original)
  })

  it('sorts by checked_at, deduplicates round IDs, bounds output, and does not mutate input', () => {
    const first = result(1); const second = result(2, 'mismatch'); const duplicate = { ...second }; const input = [second, first, duplicate]
    const original = structuredClone(input)
    expect(intelligenceHistory(input, 10).map(entry => entry.item)).toEqual([first, second])
    expect(intelligenceHistory(input, 1).map(entry => entry.item)).toEqual([second])
    expect(input).toEqual(original)
  })

  it('hides failed badge entries while running and keeps the latest failed entry while idle', () => {
    const history = [result(1), result(2, 'failed'), result(3, 'mismatch'), result(4, 'failed')]
    expect(intelligenceHistory(history, 10, { badge: { running: true } }).map(entry => entry.item)).toEqual([history[0], history[2]])
    expect(intelligenceHistory(history, 10, { badge: { running: false } }).map(entry => entry.item)).toEqual([history[0], history[2], history[3]])
  })

  it('projects only the selected request, route, and non-compact model', () => {
    const selected = result(1); const alternate = { ...result(2), upstream_model: 'route-b' }; const other = { ...result(3), request_model: 'other' }
    const value = status([model([selected]), model([alternate], { model: 'route-b' }), model([other], { request_model: 'other' }), model([result(4)], { require_compact: true })])
    expect(intelligenceResultHistory(value, 'model', 'route').map(entry => entry.item)).toEqual([selected])
    expect(intelligenceResultHistory(value, 'model').map(entry => entry.item)).toEqual([selected, alternate])
    expect(intelligenceResultHistory(value, 'other').map(entry => entry.item)).toEqual([other])
  })

  it('retains historical facts but clears stale ownership after archive failure', () => {
    const previous = status([model([result(1)], { blocked: true, running: true, task_id: 'expired' })])
    const next = { ...status([model([], { blocked: false, running: true, task_id: 'new' })]), history_available: false }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models[0]!.history).toEqual(previous.models[0]!.history)
    expect(merged.models[0]!.blocked).toBe(false)
    expect(merged.models[0]!.running).toBe(true)
  })

  it('retains removed capability history while hiding its row', () => {
    const previous = status([model([result(1)])])
    const merged = preserveIntelligenceHistory({ ...status([]), supported_models: [], history_available: false }, previous)!
    expect(merged.models[0]!.history).toEqual(previous.models[0]!.history)
    expect(merged.models[0]!.paused_reason).toBe('unsupported_model')
    expect(isVisibleIntelligenceModel(merged.models[0]!)).toBe(false)
    expect(hasVisibleIntelligenceStatus(merged)).toBe(false)
    expect(intelligenceResultHistory(merged, 'model')).toEqual([])
  })

  it('retains partial, unscorable, uncalibrated and invalid-output analysis independently from probabilities', () => {
    const partial = result(1); partial.analysis.status = 'partial'
    const unscorable = result(2); unscorable.analysis.status = 'unscorable'
    const uncalibrated = result(3); uncalibrated.analysis.calibrated = false
    const invalid = result(4, 'failed'); invalid.analysis.status = 'not_model'
    const cancelled = result(5); cancelled.execution.status = 'cancelled'
    const history = [partial, unscorable, uncalibrated, invalid, cancelled]
    const value = { ...status([model(history)]), history_count: 10 }
    expect(intelligenceResultHistory(value, 'model').map(entry => entry.item)).toEqual(history)
    expect(intelligenceResultHistory(value, 'model', undefined, { running: false }).map(entry => entry.item)).toEqual([partial, unscorable, uncalibrated, cancelled])
    expect(intelligenceResultHistory(value, 'model', undefined, { running: true }).map(entry => entry.item)).toEqual([partial, unscorable, uncalibrated, cancelled])
    expect(history.every(item => item.analysis.probability === null)).toBe(true)
  })

  it('preserves standard and compact histories separately after archive failure', () => {
    const standard = model([result(1)])
    const compact = model([{ ...result(2), require_compact: true }], { require_compact: true })
    const previous = status([standard, compact])
    const next = { ...previous, history_available: false, models: [standard, compact].map(item => ({ ...item, history: [] })) }
    expect(preserveIntelligenceHistory(next, previous)?.models.map(item => item.history)).toEqual([standard.history, compact.history])
  })

  it.each([true, false])('retains removed capability history without displaying it with configured target %s', configured => {
    const previous = status([model([result(1)])])
    const next = { ...status(configured ? [model([], { paused_reason: 'unsupported_model' })] : []), history_available: false, supported_models: ['other'] }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models[0]!.history).toEqual(previous.models[0]!.history)
    expect(merged.models[0]!.paused_reason).toBe('unsupported_model')
    expect(hasVisibleIntelligenceStatus(merged)).toBe(false)
    expect(intelligenceResultHistory(merged, 'model')).toEqual([])
  })

  it.each(['unsupported_model', 'unsupported_account', 'compact_unsupported'])('preserves %s on retained routes after archive failure', paused_reason => {
    const previous = status([model([result(1)], { paused_reason, task_id: 'old-task', running: true })])
    const original = structuredClone(previous)
    const merged = preserveIntelligenceHistory({ ...status([]), history_available: false }, previous)!
    expect(merged.models[0]!.history).toEqual(previous.models[0]!.history)
    expect(merged.models[0]!.paused_reason).toBe(paused_reason)
    expect(hasVisibleIntelligenceStatus(merged)).toBe(false)
    expect(intelligenceResultHistory(merged, 'model')).toEqual([])
    expect(previous).toEqual(original)
  })

  it.each(['model', 'mod*', '*'])('retains archived aliases supported by %s', pattern => {
    const previous = status([model([result(1)])])
    const merged = preserveIntelligenceHistory({ ...status([]), supported_models: [pattern], history_available: false }, previous)!
    expect(merged.models[0]!.paused_reason).toBe('configuration_unavailable')
    expect(hasVisibleIntelligenceStatus(merged)).toBe(true)
  })

  it('keeps current routes independent from retained historical routes', () => {
    const previous = status([model([result(1)], { model: 'old-route', running: true, task_id: 'expired', blocked: true })])
    const next = { ...status([model([], { model: 'new-route', paused_reason: 'no_history' })]), history_available: false }
    const merged = preserveIntelligenceHistory(next, previous)!
    expect(merged.models).toHaveLength(2)
    expect(merged.models[0]).toEqual(next.models[0])
    expect(merged.models[1]).toMatchObject({ model: 'old-route', blocked: false, paused_reason: 'configuration_changed', history: previous.models[0]!.history })
    expect(merged.models[1]!.task_id).toBeUndefined()
    expect(merged.models[1]!.running).toBeUndefined()
  })

  it.each(['unsupported_model', 'unsupported_account', 'compact_unsupported'])('hides %s models regardless of histories and tasks without mutating status', paused_reason => {
    const models = [model([], { paused_reason }), model([result(1)], { paused_reason }), model([], { paused_reason, task_id: 'accepted', running: true })]
    const value = status(models)
    const original = structuredClone(value)
    expect(models.map(isVisibleIntelligenceModel)).toEqual([false, false, false])
    expect(hasVisibleIntelligenceStatus(value)).toBe(false)
    expect(intelligenceResultHistory(value, 'model')).toEqual([])
    expect(value).toEqual(original)
  })

  it.each(['disabled', 'account_disabled'])('keeps idle %s models available for manual detection alongside histories and tasks', paused_reason => {
    const idle = model([], { paused_reason })
    expect(isVisibleIntelligenceModel(idle)).toBe(true)
    expect(hasVisibleIntelligenceStatus({ ...status([idle]), enabled: false })).toBe(true)
    expect(isVisibleIntelligenceModel({ ...idle, history: [result(1)] })).toBe(true)
    expect(hasVisibleIntelligenceStatus({ ...status([{ ...idle, task_id: 'accepted', running: true }]), enabled: false })).toBe(true)
  })

  it.each(['model_disabled', 'bank_unavailable', 'configuration_changed', 'configuration_invalid', 'configuration_unavailable'])('keeps %s history visible', paused_reason => {
    const value = status([model([result(1, 'failed')], { paused_reason })])
    expect(hasVisibleIntelligenceStatus(value)).toBe(true)
    expect(intelligenceResultHistory(value, 'model').map(entry => entry.item)).toEqual(value.models[0]!.history)
  })

  it.each([false, true])('filters failures before badge limits while running=%s', running => {
    const valid = [result(1), result(2, 'mismatch'), result(3, 'prediction_only')]
    const failures = Array.from({ length: 12 }, (_, index) => result(index + 4, 'failed'))
    expect(intelligenceHistory([...valid, ...failures], 3, { badge: { running } }).map(entry => entry.item)).toEqual(running ? valid : [valid[1], valid[2], failures[11]])
    expect(intelligenceHistory(failures, 3).map(entry => entry.item)).toEqual(failures.slice(-3))
  })

  it('keeps stable keys for duplicated historical records without round IDs', () => {
    const match = { ...result(1), round_id: '' }
    const history = [match, { ...match }, { ...result(2), round_id: '' }]
    const original = intelligenceHistory(history, 10)
    expect(original[0]!.key).not.toBe(original[1]!.key)
    expect(intelligenceHistory(history, 2)[0]!.key).toBe(original[1]!.key)
    expect(intelligenceHistory([match], 10)[0]!.key).toBe(original[1]!.key)
  })

  it('treats enabled and running lm-detector status as visible', () => {
    expect(hasVisibleIntelligenceStatus(status([model([])]))).toBe(true)
    expect(hasVisibleIntelligenceStatus({ ...status([model([], { task_id: 'task', running: true })]), enabled: false, applicable: false })).toBe(true)
  })
})
