import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import type { IntelligenceModelStatus, IntelligenceTaskSnapshot } from '@/types'
import { beginIntelligenceRun, intelligenceRun, intelligenceRunForLinkedSource, isIntelligenceTaskDiscarded, reconcileIntelligenceRuns, recordIntelligenceTerminal, useIntelligenceProjection } from '../intelligenceRuntime'

const model = (patch: Partial<IntelligenceModelStatus> = {}): IntelligenceModelStatus => ({ model: 'upstream', request_model: 'alias', running: true, blocked: false, history: [], ...patch })
const snapshot = (accountId: number, taskId: string, patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', account_id: accountId, task_id: taskId, request_model: 'alias', upstream_model: 'upstream', expected_model_id: 'alias', mode: 'observe', total: 3, source: 'manual', status: 'completed', version: 2, samples: [], saved: false, discarded: true, started_at: '', updated_at: '', ...patch })

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  vi.runOnlyPendingTimers()
  vi.useRealTimers()
})

describe('linked admission ownership', () => {
  const linked = { group_id: 'group', request_model: 'source', upstream_model: 'source-route' }

  it('shares a confirmed pending identity, isolates other groups and binds the actual source route', () => {
    const slot = beginIntelligenceRun(3120, model(), undefined, linked)!
    expect(intelligenceRunForLinkedSource(3120, linked)?.pending).toBe(true)
    for (const other of [{ ...linked, group_id: 'other' }, { ...linked, request_model: 'other' }, { ...linked, upstream_model: 'other' }]) expect(intelligenceRunForLinkedSource(3120, other)).toBeUndefined()
    expect(intelligenceRunForLinkedSource(3121, linked)).toBeUndefined()
    slot.bind('source-task', 'source', 'source-route')
    expect(intelligenceRun(3120, model())).toBeUndefined()
    expect(intelligenceRunForLinkedSource(3120, linked)?.taskId).toBe('source-task')
    recordIntelligenceTerminal(snapshot(3120, 'source-task', { discarded: false, request_model: 'source', upstream_model: 'source-route' }))
    expect(intelligenceRunForLinkedSource(3120, linked)).toBeUndefined()
  })

  it('binds a known task to its accepted route when the initial model only supplies a route hint', () => {
    const slot = beginIntelligenceRun(3125, model(), 'known-task')!
    slot.bind('known-task', 'actual-source', 'actual-route')
    expect(intelligenceRun(3125, model())).toBeUndefined()
    expect(intelligenceRun(3125, model({ model: 'actual-route' }))).toMatchObject({ taskId: 'known-task', requestModel: 'actual-source', upstreamModel: 'actual-route' })
    slot.finish()
  })

  it.each(['independent', 'foreign-group', 'expiry'] as const)('stops sharing after %s admission', async ending => {
    const id = 3122 + ['independent', 'foreign-group', 'expiry'].indexOf(ending)
    const slot = beginIntelligenceRun(id, model(), undefined, linked)!
    if (ending === 'independent') slot.bind('own-task', 'alias', 'upstream')
    if (ending === 'foreign-group') slot.bind('source-task', 'source', 'source-route', 'other-group')
    if (ending === 'expiry') await vi.advanceTimersByTimeAsync(30_001)
    expect(intelligenceRunForLinkedSource(id, linked)).toBeUndefined()
    slot.finish()
  })
})

describe('discarded intelligence runtime', () => {
  it('releases every alias owned by the task while retaining other tasks and accounts', () => {
    const id = 3101
    const source = model({ task_id: 'shared-task', blocked: true })
    const member = model({ task_id: 'shared-task', model: 'member-upstream', request_model: 'member-alias' })
    const replacement = model({ task_id: 'replacement', model: 'new-upstream' })
    const scope = effectScope()
    const projected = scope.run(() => useIntelligenceProjection(() => [source, member, replacement], undefined, () => id))!
    beginIntelligenceRun(id, source, 'shared-task')!.bind('shared-task', 'alias', source.model)
    beginIntelligenceRun(id, member, 'shared-task')!.bind('shared-task', 'member-alias', member.model)
    beginIntelligenceRun(id, replacement, 'replacement')!.bind('replacement', 'alias', replacement.model)
    beginIntelligenceRun(id + 1, source, 'shared-task')!.bind('shared-task', 'alias', source.model)
    expect(projected.value).toHaveLength(3)
    recordIntelligenceTerminal(snapshot(id, 'shared-task'))
    expect(intelligenceRun(id, source)).toBeUndefined()
    expect(intelligenceRun(id, member)).toBeUndefined()
    expect(intelligenceRun(id, replacement)?.taskId).toBe('replacement')
    expect(intelligenceRun(id + 1, source)?.taskId).toBe('shared-task')
    expect(projected.value).toEqual([replacement])
    expect(source.blocked).toBe(true)
    expect(isIntelligenceTaskDiscarded(id + 1, 'shared-task')).toBe(false)
    scope.stop()
  })

  it('protects a newer run from older discarded projections and late binding', () => {
    const id = 3103
    const target = model()
    recordIntelligenceTerminal(snapshot(id, 'old-task'))
    const slot = beginIntelligenceRun(id, target, 'new-task')!
    slot.bind('new-task', 'alias', 'upstream')
    reconcileIntelligenceRuns(id, [model({ task_id: 'old-task' })])
    slot.bind('old-task', 'alias', 'upstream')
    recordIntelligenceTerminal(snapshot(id, 'old-task', { version: 3 }))
    expect(intelligenceRun(id, target)?.taskId).toBe('new-task')
    expect(beginIntelligenceRun(id, target, 'old-task')).toBeUndefined()
  })

  it('settles a pending slot when a delayed bind names an already discarded task', () => {
    const id = 3104
    recordIntelligenceTerminal(snapshot(id, 'old-task'))
    const slot = beginIntelligenceRun(id, model())!
    slot.bind('old-task', 'alias', 'upstream')
    expect(intelligenceRun(id, model())).toBeUndefined()
  })

  it.each([undefined, false])('requires explicit discarded=true rather than the diagnostic reason, marker=%s', discarded => {
    const id = discarded === false ? 3105 : 3106
    recordIntelligenceTerminal(snapshot(id, 'normal-result', { discarded, reason: 'account_rate_limited' }))
    expect(isIntelligenceTaskDiscarded(id, 'normal-result')).toBe(false)
    expect(beginIntelligenceRun(id, model(), 'normal-result')).toBeDefined()
  })

  it('keeps an active discarded projection suppressed after 257 completions and marker expiry', async () => {
    const id = 3110
    const target = model({ task_id: 'held-task', running_until: new Date(Date.now() + 3_600_000).toISOString() })
    const scope = effectScope()
    const projected = scope.run(() => useIntelligenceProjection(() => [target], undefined, () => id))!
    expect(projected.value).toHaveLength(1)
    recordIntelligenceTerminal(snapshot(id, 'held-task'))
    for (let index = 0; index < 256; index++) recordIntelligenceTerminal(snapshot(3200 + index, `other-${index}`))
    expect(isIntelligenceTaskDiscarded(id, 'held-task')).toBe(true)
    expect(projected.value).toHaveLength(0)
    expect(beginIntelligenceRun(id, target, 'held-task')).toBeUndefined()
    await vi.advanceTimersByTimeAsync(600_001)
    recordIntelligenceTerminal(snapshot(3500, 'after-lease'))
    expect(isIntelligenceTaskDiscarded(id, 'held-task')).toBe(true)
    expect(projected.value).toHaveLength(0)
    expect(beginIntelligenceRun(id, target, 'held-task')).toBeUndefined()
    const retry = beginIntelligenceRun(id, target)!
    expect(retry).toBeDefined()
    retry.bind('new-task', 'alias', 'upstream')
    expect(intelligenceRun(id, target)?.taskId).toBe('new-task')
    scope.stop()
    expect(isIntelligenceTaskDiscarded(id, 'held-task')).toBe(false)
    retry.finish()
    expect(beginIntelligenceRun(id, target, 'held-task')).toBeUndefined()
  })

  it('retains discarded linked-period identities until their active projection replaces them', async () => {
    const id = 3111
    const period = { group_id: 'group', task_id: 'linked-task', source: 'manual' as const, trigger_request_model: 'alias', request_model: 'source', upstream_model: 'upstream-source', status: 'running' as const, started_at: '', next_allowed_at: new Date(Date.now() + 3_600_000).toISOString(), config_valid: true }
    const member = model({ running: false, linked_sources: [{ group_id: 'group', request_model: 'source', upstream_model: 'upstream-source', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true, period }] })
    const models = ref([member])
    const scope = effectScope()
    scope.run(() => useIntelligenceProjection(() => models.value, undefined, () => id))
    recordIntelligenceTerminal(snapshot(id, period.task_id, { request_model: 'source', upstream_model: 'upstream-source', linked_group_id: 'group' }))
    await vi.advanceTimersByTimeAsync(600_001)
    expect(isIntelligenceTaskDiscarded(id, period.task_id)).toBe(true)
    models.value = [model({ running: false })]
    await nextTick()
    expect(isIntelligenceTaskDiscarded(id, period.task_id)).toBe(false)
    scope.stop()
  })

  it('rejects malformed discard markers, versions and non-completed statuses', () => {
    const id = 3107
    const taskId = 'running-task'
    beginIntelligenceRun(id, model(), taskId)!.bind(taskId, 'alias', 'upstream')
    for (const patch of [{ version: 0 }, { version: 1.5 }, { status: 'running' as const }, { status: 'failed' as const }, { discarded: 'true' as unknown as boolean }]) {
      recordIntelligenceTerminal(snapshot(id, taskId, patch))
      expect(isIntelligenceTaskDiscarded(id, taskId)).toBe(false)
      expect(intelligenceRun(id, model())?.taskId).toBe(taskId)
    }
  })
})
