import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { effectScope, ref } from 'vue'
import { beginIntelligenceRun, intelligenceRun, isIntelligenceTaskDiscarded, reconcileIntelligenceRuns, recordIntelligenceTerminal, useIntelligenceProjection } from '../intelligenceRuntime'
import { launchIntelligence } from '../intelligenceActions'
import { getById, observeIntelligence, testIntelligence } from '@/api/admin/accounts'
import { acquireIntelligenceObserver, refreshIntelligenceAccount, type IntelligenceObserver, type IntelligenceObserverOptions } from '../intelligenceObserver'
import type { Account, IntelligenceModelStatus, IntelligenceTaskSnapshot, IntelligenceTestEvent, LMDetectorResult } from '@/types'

vi.mock('@/api/admin/accounts', () => ({ getById: vi.fn(), observeIntelligence: vi.fn(), testIntelligence: vi.fn() }))
const model = (patch: Partial<IntelligenceModelStatus> = {}): IntelligenceModelStatus => ({ model: 'upstream', request_model: 'alias', task_id: 'task-a', running: true,   blocked: false, history: [], ...patch })
const account = (patch: Partial<IntelligenceModelStatus> = {}, id = 7) => ({ id, intelligence_status: { engine: 'lm-detector', runtime_available: true, models: [model(patch)] } }) as Account
const snapshot = (patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', account_id: 7, task_id: 'task-a', upstream_model: 'upstream', request_model: 'alias', expected_model_id: 'alias', mode: 'observe', total: 3, source: 'background', status: 'running', version: 1, samples: [], saved: false, started_at: '', updated_at: '', ...patch })
interface Stream { signal: AbortSignal; emit: (event: IntelligenceTestEvent) => void; resolve: () => void; reject: (error: Error) => void }
let streams: Stream[]
let handles: IntelligenceObserver[]
let clock = Date.now()
const acquire = (patch: Partial<IntelligenceObserverOptions> = {}) => {
  const handle = acquireIntelligenceObserver({ accountId: 7, requestModel: 'alias', upstreamModel: 'upstream', ...patch })
  handles.push(handle)
  return handle
}
const publish = (patch: Partial<IntelligenceTaskSnapshot> = {}, stream = streams.at(-1)!) => stream.emit({ event: 'snapshot', data: snapshot(patch) })
beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(clock += 120_000)
  vi.resetAllMocks()
  streams = []
  handles = []
  vi.mocked(getById).mockResolvedValue(account())
  vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, emit) => new Promise<void>((resolve, reject) => { streams.push({ signal, emit, resolve, reject }) }))
})
afterEach(async () => {
  handles.forEach(handle => handle.release())
  streams.forEach(stream => stream.resolve())
  await flushPromises()
  await vi.advanceTimersByTimeAsync(600_001)
  vi.useRealTimers()
})

describe('manual admission across navigation', () => {
  it('authorizes a shared source only for the confirmed request and keeps the group identity across observation', async () => {
    const id = 1801
    const seed = snapshot({ account_id: id, request_model: 'A', linked_group_id: 'group', linked_request_model: 'B', trigger_request_model: 'C', next_allowed_at: new Date(Date.now() + 60000).toISOString() })
    const slot = beginIntelligenceRun(id, model({ running: false, request_model: 'B' }))!
    const attached = vi.fn()
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => {
      emit({ event: 'snapshot', data: { ...seed, linked_request_model: 'unconfirmed' } })
      emit({ event: 'snapshot', data: seed })
    })
    await launchIntelligence(id, 'B', new AbortController(), vi.fn(), attached, () => true, { slot, upstreamModel: 'upstream' })
    expect(attached).toHaveBeenCalledTimes(1)
    const handle = acquire({ accountId: id, requestModel: 'B', taskId: seed.task_id, initialSnapshot: seed })
    publish({ ...seed, version: 2, linked_group_id: 'unrelated' })
    expect(handle.snapshot.value?.version).toBe(1)
    publish({ ...seed, version: 2, status: 'cancelled' })
    await flushPromises()
    expect(handle.snapshot.value).toMatchObject({ request_model: 'A', trigger_request_model: 'C', status: 'cancelled', next_allowed_at: seed.next_allowed_at })
  })
  const idle = model({ running: false, task_id: undefined })
  it('keeps admission through release and an idle read, then restores the task without another POST', async () => {
    const id = 1701
    vi.mocked(getById).mockResolvedValue(account({ running: false, task_id: undefined }, id))
    let admission!: Stream
    vi.mocked(testIntelligence).mockImplementation((_id, _model, signal, emit) => new Promise<void>((resolve, reject) => { admission = { signal, emit, resolve, reject } }))
    const slot = beginIntelligenceRun(id, idle)!
    const view = new AbortController()
    const receive = vi.fn()
    const attach = vi.fn()
    const launch = launchIntelligence(id, 'alias', view, receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    view.abort()
    expect(admission.signal.aborted).toBe(false)
    const returned = acquire({ accountId: id, onAccount: value => reconcileIntelligenceRuns(id, value.intelligence_status!.models) })
    await flushPromises()
    expect(returned.state.value).toBe('loading')
    expect(intelligenceRun(id, idle)?.pending).toBe(true)
    admission.emit({ event: 'snapshot', data: snapshot({ account_id: id }) })
    admission.resolve()
    await launch
    await flushPromises()
    expect(admission.signal.aborted).toBe(true)
    expect(receive).not.toHaveBeenCalled()
    expect(attach).not.toHaveBeenCalled()
    expect(observeIntelligence).toHaveBeenCalledWith(id, 'task-a', expect.anything(), expect.anything())
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    returned.release()
    expect(streams.at(-1)!.signal.aborted).toBe(true)
  })
  it('keeps a bound task across late idle projections and expires its ownership lease', async () => {
    const id = 1710
    const slot = beginIntelligenceRun(id, idle)!
    slot.bind('new-task', 'alias', 'upstream')
    reconcileIntelligenceRuns(id, [idle])
    reconcileIntelligenceRuns(id, [model({ running: false, task_id: 'old-task' })])
    expect(intelligenceRun(id, idle)?.taskId).toBe('new-task')
    await vi.advanceTimersByTimeAsync(600_001)
    expect(intelligenceRun(id, idle)).toBeUndefined()
  })
  it('keeps bound ownership through capability edits and isolates a running replacement', () => {
    const id = 1713
    beginIntelligenceRun(id, idle)!.bind('old-task', 'alias', 'upstream')
    reconcileIntelligenceRuns(id, [model({ task_id: 'replacement' })])
    expect(intelligenceRun(id, idle)).toBeUndefined()
    beginIntelligenceRun(id, idle)!.bind('replacement', 'alias', 'upstream')
    recordIntelligenceTerminal(snapshot({ account_id: id, task_id: 'old-task', status: 'completed' }))
    expect(intelligenceRun(id, idle)?.taskId).toBe('replacement')
    for (const models of [[], [{ ...idle, paused_reason: 'unsupported_model' }], [{ ...idle, paused_reason: 'compact_unsupported' }]]) {
      reconcileIntelligenceRuns(id, models)
      expect(intelligenceRun(id, idle)?.taskId).toBe('replacement')
    }
    recordIntelligenceTerminal(snapshot({ account_id: id, task_id: 'replacement', status: 'completed' }))
    expect(intelligenceRun(id, idle)).toBeUndefined()
  })
  it('releases bound ownership when its task is confirmed expired', async () => {
    const id = 1712
    const slot = beginIntelligenceRun(id, idle)!
    slot.bind('task-a', 'alias', 'upstream')
    vi.mocked(getById).mockResolvedValue(account({ running: false, task_id: undefined }, id))
    const handle = acquire({ accountId: id, taskId: 'task-a' })
    streams.at(-1)!.emit({ event: 'observation_error', data: { reason: 'task_expired' } })
    await flushPromises()
    expect(intelligenceRun(id, idle)).toBeUndefined()
    expect(handle.state.value).toBe('ended')
  })
  it('adopts discovery after a lost POST response and replaces the pending deadline', async () => {
    const id = 1711
    vi.mocked(getById).mockResolvedValue(account({}, id))
    vi.mocked(testIntelligence).mockRejectedValue(new Error('network'))
    const slot = beginIntelligenceRun(id, idle)!
    await expect(launchIntelligence(id, 'alias', new AbortController(), vi.fn(), vi.fn(), () => true, { slot, upstreamModel: 'upstream' })).rejects.toThrow('network')
    const handle = acquire({ accountId: id, onAccount: value => reconcileIntelligenceRuns(id, value.intelligence_status!.models) })
    await flushPromises()
    publish({ account_id: id })
    await flushPromises()
    expect(handle.snapshot.value?.status).toBe('running')
    expect(intelligenceRun(id, idle)).toMatchObject({ pending: false, taskId: 'task-a' })
    handle.release()
    reconcileIntelligenceRuns(id, [idle])
    await vi.advanceTimersByTimeAsync(31_000)
    expect(intelligenceRun(id, idle)?.taskId).toBe('task-a')
    const returned = acquire({ accountId: id })
    await flushPromises()
    expect(returned.snapshot.value?.status).toBe('running')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    publish({ account_id: id, status: 'completed', version: 2 })
    await flushPromises()
    expect(intelligenceRun(id, idle)).toBeUndefined()
  })
  it.each([false, true])('finds the exact upstream among shared aliases, reversed=%s', async reverse => {
    const models = [model({ model: 'other', task_id: 'other-task' }), model()]
    if (reverse) models.reverse()
    const value = account()
    value.intelligence_status!.models = models
    vi.mocked(getById).mockResolvedValue(value)
    const handle = acquire()
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledWith(7, 'task-a', expect.anything(), expect.anything())
    publish()
    expect(handle.snapshot.value?.upstream_model).toBe('upstream')
  })
  it('bounds unknown POST failures and discovery retries without leaving a ghost run', async () => {
    const id = 1702
    vi.mocked(getById).mockResolvedValue(account({ running: false }, id))
    vi.mocked(testIntelligence).mockRejectedValue(new Error('network'))
    const slot = beginIntelligenceRun(id, idle)!
    await expect(launchIntelligence(id, 'alias', new AbortController(), vi.fn(), vi.fn(), () => true, { slot, upstreamModel: 'upstream' })).rejects.toThrow('network')
    const handle = acquire({ accountId: id })
    await flushPromises()
    expect(handle.state.value).toBe('loading')
    await vi.advanceTimersByTimeAsync(31_000)
    await flushPromises()
    expect(intelligenceRun(id, idle)).toBeUndefined()
    expect(handle.state.value).toBe('ended')
    const reads = vi.mocked(getById).mock.calls.length
    await vi.advanceTimersByTimeAsync(10_000)
    expect(getById).toHaveBeenCalledTimes(reads)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it('closes a stalled admission after its bounded deadline', async () => {
    const id = 1703
    let signal!: AbortSignal
    vi.mocked(testIntelligence).mockImplementation((_id, _model, input) => new Promise<void>(resolve => {
      signal = input
      input.addEventListener('abort', () => resolve(), { once: true })
    }))
    const slot = beginIntelligenceRun(id, idle)!
    const launch = launchIntelligence(id, 'alias', new AbortController(), vi.fn(), vi.fn(), () => true, { slot, upstreamModel: 'upstream' })
    await vi.advanceTimersByTimeAsync(30_000)
    await launch
    expect(signal.aborted).toBe(true)
    expect(intelligenceRun(id, idle)).toBeUndefined()
  })
  it('settles explicit rejection after the originating view has gone', async () => {
    const id = 1704
    const slot = beginIntelligenceRun(id, idle)!
    const view = new AbortController()
    view.abort()
    vi.mocked(testIntelligence).mockRejectedValue(new Error('forbidden'))
    await expect(launchIntelligence(id, 'alias', view, vi.fn(), vi.fn(), () => true, { slot, upstreamModel: 'upstream' })).rejects.toThrow('forbidden')
    expect(intelligenceRun(id, idle)).toBeUndefined()
  })
  it.each(['completed', 'cancelled'] as const)('restores a task that became %s while away and refreshes idle history', async status => {
    const id = status === 'completed' ? 1705 : 1706
    const slot = beginIntelligenceRun(id, idle)!
    slot.bind('task-a', 'alias', 'upstream')
    const fresh = account({ running: false, history: [{ engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: { status: "completed", completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: "match" } }] }, id)
    vi.mocked(getById).mockResolvedValue(fresh)
    const terminal = vi.fn()
    const handle = acquire({ accountId: id, onAccount: value => reconcileIntelligenceRuns(id, value.intelligence_status!.models), onTerminal: terminal })
    await flushPromises()
    publish({ account_id: id, status })
    await flushPromises()
    expect(handle.state.value).toBe('terminal')
    expect(terminal).toHaveBeenCalledWith(expect.objectContaining({ status }), fresh)
    expect(intelligenceRun(id, idle)).toBeUndefined()
  })
  it('restores the accepted task independently of replacement projections and removed capabilities', async () => {
    const id = 1707
    const slot = beginIntelligenceRun(id, idle)!
    slot.bind('old-task', 'alias', 'upstream')
    vi.mocked(getById).mockResolvedValue(account({ task_id: 'replacement' }, id))
    const handle = acquire({ accountId: id })
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledWith(id, 'old-task', expect.anything(), expect.anything())
    publish({ account_id: id, task_id: 'old-task', version: 4 })
    handle.release()
    const removed = account({}, id)
    removed.intelligence_status!.models = []
    vi.mocked(getById).mockResolvedValue(removed)
    const next = acquire({ accountId: id, upstreamModel: 'new-route', onAccount: value => reconcileIntelligenceRuns(id, value.intelligence_status!.models) })
    await flushPromises()
    expect(next.snapshot.value).toMatchObject({ task_id: 'old-task', upstream_model: 'upstream', version: 4 })
    expect(intelligenceRun(id, idle)?.taskId).toBe('old-task')
    publish({ account_id: id, task_id: 'old-task', version: 5, status: 'completed' })
    await flushPromises()
    expect(next.state.value).toBe('terminal')
    expect(observeIntelligence).toHaveBeenCalledTimes(2)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
})

describe('linked period snapshot upgrades', () => {
  const reference = (id: number): IntelligenceTaskSnapshot => snapshot({ account_id: id, task_id: `period-${id}`, request_model: 'source', upstream_model: 'source-route', linked_group_id: 'group', linked_request_model: 'alias', status: 'completed', snapshot_expired: true })
  const complete = (id: number): IntelligenceTaskSnapshot => ({ ...reference(id), snapshot_expired: undefined, samples: [{ index: 1, status: 'completed', valid: true, prompt: 'prompt', answer: 'answer' }] })

  it.each([false, true])('upgrades an expired period reference with the full same-task admission, retained=%s', async retained => {
    const id = retained ? 6101 : 6102
    const fresh = account({ running: false, task_id: undefined }, id)
    vi.mocked(getById).mockResolvedValue(fresh)
    const first = acquire({ accountId: id, taskId: `period-${id}`, initialSnapshot: reference(id) })
    await flushPromises()
    if (!retained) first.release()
    const full = complete(id)
    const terminal = vi.fn()
    const second = acquire({ accountId: id, taskId: full.task_id, initialSnapshot: full, onTerminal: terminal })
    await flushPromises()
    expect(second.state.value).toBe('terminal')
    expect(second.snapshot.value).toEqual(full)
    expect(second.snapshot.value?.snapshot_expired).not.toBe(true)
    expect(second.snapshot.value?.samples[0]?.answer).toBe('answer')
    expect(terminal).toHaveBeenCalledTimes(1)
    expect(terminal).toHaveBeenCalledWith(full, fresh)
    expect(observeIntelligence).not.toHaveBeenCalled()
  })

  it('keeps a complete terminal snapshot when the same period summary is reopened', async () => {
    const id = 6103
    vi.mocked(getById).mockResolvedValue(account({ running: false, task_id: undefined }, id))
    const full = complete(id)
    const first = acquire({ accountId: id, taskId: full.task_id, initialSnapshot: full })
    await flushPromises(); first.release()
    const second = acquire({ accountId: id, taskId: full.task_id, initialSnapshot: reference(id) })
    await flushPromises()
    expect(second.snapshot.value).toEqual(full)
    expect(second.snapshot.value?.samples[0]?.answer).toBe('answer')
  })

  it.each(['request', 'upstream', 'group', 'engine', 'discarded'] as const)('does not upgrade a cached reference with %s identity changes', async field => {
    const id = 6110 + ['request', 'upstream', 'group', 'engine', 'discarded'].indexOf(field)
    vi.mocked(getById).mockResolvedValue(account({ running: false, task_id: undefined }, id))
    const first = acquire({ accountId: id, taskId: `period-${id}`, initialSnapshot: reference(id) })
    await flushPromises(); first.release()
    const full = complete(id)
    if (field === 'request') full.request_model = 'other-source'
    if (field === 'upstream') full.upstream_model = 'other-route'
    if (field === 'group') full.linked_group_id = 'other-group'
    if (field === 'engine') full.engine = 'unknown' as IntelligenceTaskSnapshot['engine']
    if (field === 'discarded') full.discarded = true
    const second = acquire({ accountId: id, taskId: full.task_id, initialSnapshot: full })
    await flushPromises()
    expect(second.snapshot.value?.snapshot_expired === true || second.state.value === 'unavailable' || second.state.value === 'ended').toBe(true)
    expect(second.snapshot.value?.samples || []).toEqual([])
  })
})

describe('discarded intelligence tasks', () => {
  const result = (comparison: 'match' | 'mismatch' = 'mismatch'): LMDetectorResult => ({ engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', round_id: 'published-round', upstream_model: 'upstream', policy: { applied: true }, source: {}, execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: null }, comparison: { status: comparison } })

  it('clears only the discarded round and refreshes published history, blocking and account limits', async () => {
    const id = 2101
    const taskId = 'discarded-round'
    const oldResult = result()
    const fresh = account({ running: false, task_id: undefined, blocked: true, latest: oldResult, latest_attempt: oldResult, history: [oldResult] }, id)
    fresh.rate_limited_at = new Date().toISOString()
    fresh.rate_limit_reset_at = new Date(Date.now() + 60_000).toISOString()
    vi.mocked(getById).mockResolvedValue(fresh)
    const terminal = vi.fn()
    const pending = vi.fn()
    const onAccount = vi.fn()
    beginIntelligenceRun(id, model(), taskId)!.bind(taskId, 'alias', 'upstream')
    const handle = acquire({ accountId: id, taskId, onTerminal: terminal, onTerminalPending: pending, onAccount })
    const staleStream = streams.at(-1)!
    const sample = { index: 1, status: 'failed' as const, valid: false, prompt: 'temporary prompt', answer: 'temporary answer' }
    publish({ account_id: id, task_id: taskId, version: 4, samples: [sample] })
    publish({ account_id: id, task_id: taskId, version: 5, status: 'completed', discarded: true, samples: [sample], result: { result: oldResult, saved: false }, reason: 'account_rate_limited' })
    expect(handle.state.value).toBe('terminal')
    expect(handle.snapshot.value).toMatchObject({ status: 'completed', discarded: true, saved: false, samples: [] })
    expect(handle.snapshot.value?.result).toBeUndefined()
    expect(intelligenceRun(id, model())).toBeUndefined()
    expect(staleStream.signal.aborted).toBe(true)
    expect(pending).toHaveBeenCalledWith(handle.snapshot.value)
    await flushPromises()
    expect(terminal).toHaveBeenCalledTimes(1)
    expect(terminal).toHaveBeenCalledWith(handle.snapshot.value, fresh)
    expect(onAccount).toHaveBeenCalledWith(fresh)
    expect(fresh.intelligence_status!.models[0]).toMatchObject({ blocked: true, latest: oldResult, latest_attempt: oldResult, history: [oldResult] })
    expect(fresh.rate_limit_reset_at).toBeTruthy()
    publish({ account_id: id, task_id: taskId, version: 6, samples: [sample] }, staleStream)
    expect(handle.snapshot.value?.discarded).toBe(true)
    handle.release()
    const reopened = acquire({ accountId: id, taskId, initialSnapshot: snapshot({ account_id: id, task_id: taskId, version: 4, samples: [sample] }) })
    expect(reopened.state.value).toBe('ended')
    expect(reopened.snapshot.value).toBeUndefined()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })

  it('verifies identity, boolean marker and version before discarding a shared task', async () => {
    const id = 2102
    const seed = snapshot({ account_id: id, task_id: 'verified-discard', version: 5, request_model: 'source', linked_request_model: 'alias', linked_group_id: 'group' })
    const terminal = vi.fn()
    const handle = acquire({ accountId: id, taskId: seed.task_id, initialSnapshot: seed, onTerminal: terminal })
    for (const invalid of [{ account_id: 99 }, { task_id: 'other' }, { request_model: 'other' }, { upstream_model: 'other' }, { linked_group_id: 'other' }, { version: 4 }, { version: 5 }, { version: 4, snapshot_expired: true }, { status: 'running' as const }, { discarded: 'true' as unknown as boolean }]) {
      publish({ ...seed, version: 6, status: 'completed', discarded: true, ...invalid })
    }
    expect(handle.state.value).toBe('connected')
    expect(handle.snapshot.value).toBe(seed)
    expect(isIntelligenceTaskDiscarded(id, seed.task_id)).toBe(false)
    expect(intelligenceRun(id, model())?.taskId).toBe(seed.task_id)
    publish({ ...seed, version: 6, status: 'completed', discarded: true })
    await flushPromises()
    expect(handle.snapshot.value?.discarded).toBe(true)
    expect(terminal).toHaveBeenCalledTimes(1)
  })

  it.each(['result', 'done'] as const)('accepts a %s discard envelope on the verified task stream', async event => {
    const id = event === 'result' ? 2110 : 2111
    const taskId = `stream-${event}`
    const terminal = vi.fn()
    const handle = acquire({ accountId: id, taskId, onTerminal: terminal })
    const stream = streams.at(-1)!
    publish({ account_id: id, task_id: taskId, version: 4, samples: [{ index: 1, status: 'failed', valid: false, prompt: 'temporary', answer: 'temporary' }] }, stream)
    stream.emit({ event, data: { discarded: true, saved: false, reason: 'account_rate_limited' } })
    expect(handle.snapshot.value).toMatchObject({ task_id: taskId, version: 5, status: 'completed', discarded: true, saved: false, samples: [] })
    expect(handle.snapshot.value?.result).toBeUndefined()
    expect(intelligenceRun(id, model())).toBeUndefined()
    expect(stream.signal.aborted).toBe(true)
    await flushPromises()
    expect(terminal).toHaveBeenCalledWith(handle.snapshot.value, undefined)
    publish({ account_id: id, task_id: taskId, version: 6 }, stream)
    expect(handle.snapshot.value?.discarded).toBe(true)
  })

  it('accepts a linked discard receipt after reconnect without changing source identity', async () => {
    const id = 2112
    const seed = snapshot({ account_id: id, task_id: 'linked-receipt', version: 8, request_model: 'source', linked_request_model: 'alias', linked_group_id: 'group', trigger_request_model: 'alias' })
    const handle = acquire({ accountId: id, taskId: seed.task_id, initialSnapshot: seed })
    streams.at(-1)!.reject(new Error('stream_incomplete'))
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    publish({ ...seed, version: 9, status: 'completed', discarded: true, samples: [], result: undefined })
    await flushPromises()
    expect(handle.snapshot.value).toMatchObject({ task_id: seed.task_id, linked_group_id: 'group', request_model: 'source', linked_request_model: 'alias', status: 'completed', discarded: true })
    expect(handle.state.value).toBe('terminal')
    expect(intelligenceRun(id, model())).toBeUndefined()
    expect(observeIntelligence).toHaveBeenCalledTimes(2)
  })

  it('isolates an older discarded task from its running replacement', async () => {
    const id = 2103
    const previous = acquire({ accountId: id, taskId: 'discard-old' })
    publish({ account_id: id, task_id: 'discard-old', version: 4 })
    const oldStream = streams.at(-1)!
    reconcileIntelligenceRuns(id, [model({ task_id: 'replacement' })])
    beginIntelligenceRun(id, model(), 'replacement')!.bind('replacement', 'alias', 'upstream')
    const next = acquire({ accountId: id, taskId: 'replacement' })
    publish({ account_id: id, task_id: 'replacement', version: 3 })
    const currentSnapshot = next.snapshot.value
    publish({ account_id: id, task_id: 'discard-old', version: 5, status: 'completed', discarded: true }, oldStream)
    await flushPromises()
    expect(previous.snapshot.value?.discarded).toBe(true)
    expect(next.snapshot.value).toBe(currentSnapshot)
    expect(next.state.value).toBe('connected')
    expect(streams.at(-1)!.signal.aborted).toBe(false)
    expect(intelligenceRun(id, model())?.taskId).toBe('replacement')
  })

  it('rejects late account discovery and cached snapshots for a discarded task', async () => {
    const id = 2104
    const taskId = 'discarded-cache'
    const seed = snapshot({ account_id: id, task_id: taskId, version: 3 })
    const handle = acquire({ accountId: id, taskId, initialSnapshot: seed })
    handle.release()
    recordIntelligenceTerminal({ ...seed, version: 4, status: 'completed', discarded: true })
    const explicit = acquire({ accountId: id, taskId })
    expect(explicit.snapshot.value).toBeUndefined()
    expect(explicit.state.value).toBe('ended')
    vi.mocked(getById).mockResolvedValue(account({ task_id: taskId }, id))
    const discovered = acquire({ accountId: id })
    await flushPromises()
    expect(discovered.state.value).toBe('ended')
    expect(discovered.snapshot.value).toBeUndefined()
    discovered.retry()
    await flushPromises()
    expect(discovered.snapshot.value).toBeUndefined()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(intelligenceRun(id, model())).toBeUndefined()
  })

  it.each(['match', 'mismatch'] as const)('retains a valid completed %s result with a diagnostic rate-limit reason', async comparison => {
    const id = comparison === 'match' ? 2105 : 2106
    const taskId = `valid-${comparison}`
    const native = result(comparison)
    vi.mocked(getById).mockResolvedValue(account({ running: false, task_id: undefined, latest: native, latest_attempt: native, history: [native] }, id))
    const terminal = vi.fn()
    const handle = acquire({ accountId: id, taskId, onTerminal: terminal })
    publish({ account_id: id, task_id: taskId, status: 'completed', discarded: false, result: { result: native, saved: true }, saved: true, reason: 'account_rate_limited', samples: [{ index: 1, status: 'completed', valid: true, prompt: 'valid', answer: 'answer' }] })
    await flushPromises()
    expect(handle.snapshot.value?.discarded).toBe(false)
    expect(handle.snapshot.value?.result?.result).toBe(native)
    expect(handle.snapshot.value?.samples).toHaveLength(1)
    expect(terminal).toHaveBeenCalledWith(handle.snapshot.value, expect.anything())
    expect(isIntelligenceTaskDiscarded(id, taskId)).toBe(false)
    handle.release()
    const reopened = acquire({ accountId: id, taskId })
    expect(reopened.snapshot.value?.result?.result).toBe(native)
    expect(reopened.state.value).toBe('terminal')
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
})

describe('shared intelligence observer', () => {
  it.each(['completed', 'failed', 'cancelled'] as const)('immediately masks %s runtime and delivers terminal once after the view releases during refresh', async status => {
    const id = status === 'completed' ? 1901 : status === 'failed' ? 1902 : 1903
    const scope = effectScope()
    const target = model({ task_id: `delayed-${id}` })
    const projected = scope.run(() => useIntelligenceProjection(() => [target], undefined, () => id))!
    beginIntelligenceRun(id, target, target.task_id)!.bind(target.task_id!, 'alias', 'upstream')
    let resolve!: (value: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const terminal = vi.fn()
    const pending = vi.fn()
    const handle = acquire({ accountId: id, taskId: target.task_id, onTerminalPending: pending, onTerminal: terminal })
    const stream = streams.at(-1)!
    publish({ account_id: id, task_id: target.task_id, status }, stream)
    expect(projected.value).toHaveLength(0)
    expect(intelligenceRun(id, target)).toBeUndefined()
    expect(pending).toHaveBeenCalledTimes(1)
    expect(terminal).not.toHaveBeenCalled()
    handle.release()
    const replacement = model({ task_id: `replacement-${id}` })
    beginIntelligenceRun(id, replacement, replacement.task_id)!.bind(replacement.task_id!, 'alias', 'upstream')
    const next = scope.run(() => useIntelligenceProjection(() => [replacement], undefined, () => id))!
    const fresh = account({ running: false }, id)
    resolve(fresh)
    await flushPromises()
    expect(terminal).toHaveBeenCalledTimes(1)
    expect(terminal).toHaveBeenCalledWith(expect.objectContaining({ status }), fresh)
    expect(next.value).toHaveLength(1)
    expect(intelligenceRun(id, replacement)?.taskId).toBe(replacement.task_id)
    publish({ account_id: id, task_id: target.task_id, status, version: 2 }, stream)
    expect(terminal).toHaveBeenCalledTimes(1)
    scope.stop()
  })

  it.each([false, true])('preserves terminal observers when older discovery returns running=%s', async running => {
    let resolveOld!: (value: Account) => void
    let resolveFresh!: (value: Account) => void
    vi.mocked(getById)
      .mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
      .mockImplementationOnce(() => new Promise(resolve => { resolveFresh = resolve }))
    const completed = [vi.fn(), vi.fn(), vi.fn()]
    const onAccount = vi.fn()
    const first = acquire({ taskId: 'task-a', onTerminal: completed[0] })
    const second = acquire({ onTerminal: completed[1], onAccount })
    const third = acquire({ onTerminal: completed[2] })
    expect(getById).toHaveBeenCalledTimes(1)
    publish({ status: 'completed' })
    for (const handle of [first, second, third]) expect(handle.state.value).toBe('terminal')
    expect(getById).toHaveBeenCalledTimes(1)
    resolveOld(account({ running }))
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(2)
    expect(onAccount).not.toHaveBeenCalled()
    for (const handle of [first, second, third]) expect(handle.state.value).toBe('terminal')
    for (const callback of completed) expect(callback).not.toHaveBeenCalled()
    const fresh = account({ running: false, history: [{ engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: { status: "completed", completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: "match" } }] })
    resolveFresh(fresh)
    await flushPromises()
    for (const handle of [first, second, third]) {
      expect(handle.state.value).toBe('terminal')
      expect(handle.snapshot.value?.status).toBe('completed')
      expect(handle.account.value).toBe(fresh)
    }
    for (const callback of completed) {
      expect(callback).toHaveBeenCalledTimes(1)
      expect(callback).toHaveBeenCalledWith(expect.objectContaining({ status: 'completed' }), fresh)
    }
    expect(onAccount).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it('still makes a post-terminal read when older discovery rejects', async () => {
    let rejectOld!: (error: Error) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectOld = reject }))
    acquire({ taskId: 'task-a' })
    const onTerminal = vi.fn()
    const handle = acquire({ onTerminal })
    publish({ status: 'failed' })
    rejectOld(new Error('old read failed'))
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(2)
    expect(handle.state.value).toBe('terminal')
    expect(onTerminal).toHaveBeenCalledTimes(1)
  })
  it('merges post-terminal reads for tasks that finish during the same older account read', async () => {
    let resolveOld!: (value: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
    const oldRead = refreshIntelligenceAccount(7)
    const first = vi.fn()
    const second = vi.fn()
    acquire({ taskId: 'task-a', onTerminal: first })
    acquire({ taskId: 'task-b', onTerminal: second })
    publish({ status: 'completed' }, streams[0]!)
    publish({ task_id: 'task-b', status: 'completed' }, streams[1]!)
    resolveOld(account())
    await oldRead
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(2)
    expect(first).toHaveBeenCalledTimes(1)
    expect(second).toHaveBeenCalledTimes(1)
  })
  it('only verified terminal identity supersedes stale runtime ownership and projections', () => {
    const scope = effectScope()
    const models = ref([model({ task_id: 'terminal-runtime-a' })])
    const id = ref(900)
    const projected = scope.run(() => useIntelligenceProjection(() => models.value, undefined, () => id.value))!
    beginIntelligenceRun(900, models.value[0]!, 'terminal-runtime-a')
    recordIntelligenceTerminal(snapshot({ account_id: 900, task_id: 'other-task', status: 'completed' }))
    expect(projected.value).toHaveLength(1)
    expect(intelligenceRun(900, models.value[0])).toBeDefined()
    recordIntelligenceTerminal(snapshot({ account_id: 900, task_id: 'terminal-runtime-a', status: 'completed' }))
    expect(projected.value).toHaveLength(0)
    expect(intelligenceRun(900, models.value[0])).toBeUndefined()
    id.value = 901
    expect(projected.value).toHaveLength(1)
    id.value = 900
    models.value = [model({ task_id: 'terminal-runtime-b' })]
    expect(projected.value).toHaveLength(1)
    scope.stop()
  })
  it('records a terminal projection even if its account refresh fails', async () => {
    const scope = effectScope()
    const projected = scope.run(() => useIntelligenceProjection(() => [model({ task_id: 'terminal-failed-refresh' })], undefined, () => 902))!
    vi.mocked(getById).mockRejectedValue(new Error('offline'))
    acquire({ accountId: 902, taskId: 'terminal-failed-refresh' })
    publish({ account_id: 902, task_id: 'terminal-failed-refresh', status: 'failed' })
    await flushPromises()
    expect(projected.value).toHaveLength(0)
    scope.stop()
  })
  it('merges account GET and reuses one stream until the final reference releases', async () => {
    const first = acquire()
    const second = acquire()
    expect(getById).toHaveBeenCalledTimes(1)
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    publish({ samples: [{ index: 3, status: 'running', valid: false, prompt: '', answer: '' }] })
    expect(first.snapshot.value).toBe(second.snapshot.value)
    expect(first.snapshot.value?.samples[0].status).toBe('running')
    first.release()
    first.release()
    expect(streams[0]!.signal.aborted).toBe(false)
    second.release()
    expect(streams[0]!.signal.aborted).toBe(true)
  })
  it('shares the active route snapshot synchronously while confirming its account status', async () => {
    acquire({ taskId: 'task-a' })
    publish({ version: 4 })
    const detail = acquire()
    expect(detail.snapshot.value?.version).toBe(4)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    await flushPromises()
    expect(detail.snapshot.value?.version).toBe(4)
    expect(getById).toHaveBeenCalledTimes(1)
  })
  it('retains a short-lived snapshot across final release without retaining the stream', async () => {
    const first = acquire({ taskId: 'task-a' })
    publish({ version: 4 })
    first.release()
    expect(streams[0]!.signal.aborted).toBe(true)
    const reopened = acquire({ taskId: 'task-a' })
    expect(reopened.snapshot.value?.version).toBe(4)
    expect(observeIntelligence).toHaveBeenCalledTimes(2)
    reopened.release()
    await vi.advanceTimersByTimeAsync(60_001)
    expect(acquire({ taskId: 'task-a' }).snapshot.value).toBeUndefined()
  })
  it('bounds released snapshot retention to 32 tasks', () => {
    for (let index = 0; index < 33; index++) {
      const taskId = `cache-${index}`
      const handle = acquire({ taskId })
      publish({ task_id: taskId })
      handle.release()
    }
    expect(acquire({ taskId: 'cache-0' }).snapshot.value).toBeUndefined()
    expect(acquire({ taskId: 'cache-32' }).snapshot.value?.task_id).toBe('cache-32')
  })
  it('seeds a manual snapshot synchronously and shares it with later observers', () => {
    const initialSnapshot = snapshot({ version: 4 })
    const first = acquire({ taskId: 'task-a', initialSnapshot })
    const second = acquire({ taskId: 'task-a', initialSnapshot: snapshot({ version: 2 }) })
    expect(first.snapshot.value).toBe(initialSnapshot)
    expect(second.snapshot.value).toBe(initialSnapshot)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(getById).not.toHaveBeenCalled()
  })
  it('seeds terminal snapshots without opening a stream and rejects invalid seeds', async () => {
    const completed = acquire({ taskId: 'task-a', initialSnapshot: snapshot({ status: 'completed' }) })
    expect(completed.state.value).toBe('terminal')
    expect(observeIntelligence).not.toHaveBeenCalled()
    await flushPromises()
    const invalid = acquire({ taskId: 'task-b', initialSnapshot: snapshot() })
    expect(invalid.snapshot.value).toBeUndefined()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it('reports restored connectivity for an unchanged reconnect snapshot', async () => {
    const handle = acquire({ taskId: 'task-a' })
    publish({ version: 4 })
    const previous = handle.snapshot.value
    streams[0]!.resolve()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(handle.state.value).toBe('reconnecting')
    publish({ version: 4 })
    expect(handle.state.value).toBe('connected')
    expect(handle.snapshot.value).toBe(previous)
  })
  it('retries a failed account discovery without caching the failed read', async () => {
    vi.mocked(getById).mockRejectedValueOnce(new Error('offline'))
    const handle = acquire()
    await flushPromises()
    expect(handle.state.value).toBe('unavailable')
    handle.retry()
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(2)
    expect(handle.state.value).toBe('connecting')
  })
  it('keeps account identities isolated even when task IDs match', () => {
    const first = acquire({ taskId: 'task-a' })
    const second = acquire({ taskId: 'task-a', accountId: 8 })
    publish({}, streams[0]!)
    expect(first.snapshot.value?.account_id).toBe(7)
    expect(second.snapshot.value).toBeUndefined()
    first.release()
    expect(streams[0]!.signal.aborted).toBe(true)
    expect(streams[1]!.signal.aborted).toBe(false)
  })
  it('merges reads from callers independently of observer acquisition', async () => {
    const first = refreshIntelligenceAccount(7)
    expect(refreshIntelligenceAccount(7)).toBe(first)
    await first
    await refreshIntelligenceAccount(7)
    expect(getById).toHaveBeenCalledTimes(2)
  })
  it('does not attach after closing during discovery, while a new handle can use its pending GET', async () => {
    let resolve!: (value: Account) => void
    vi.mocked(getById).mockImplementation(() => new Promise(done => { resolve = done }))
    const first = acquire()
    first.release()
    const second = acquire()
    resolve(account())
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(first.snapshot.value).toBeUndefined()
    publish()
    expect(second.state.value).toBe('connected')
  })
  it('ignores callbacks from released connection generations', async () => {
    const first = acquire({ taskId: 'task-a' })
    const stale = streams[0]!
    first.release()
    const second = acquire({ taskId: 'task-a' })
    publish({ version: 20 }, stale)
    expect(second.snapshot.value).toBeUndefined()
    publish({ version: 1 })
    expect(second.snapshot.value?.version).toBe(1)
  })
  it('validates account, task, original identity and monotonically increasing safe versions', async () => {
    const handle = acquire({ taskId: 'task-a' })
    for (const patch of [{ account_id: 8 }, { task_id: 'other' }, { version: 0 }, { version: 1.5 }, { version: NaN }]) publish(patch)
    expect(handle.snapshot.value).toBeUndefined()
    publish({ version: 4 })
    publish({ version: 3, total: 5 })
    publish({ version: 4, status: 'failed' })
    publish({ version: 5, upstream_model: 'other', total: 5 })
    publish({ version: 5, request_model: 'other', total: 5 })
    expect(handle.snapshot.value?.total).toBe(3)
    expect(handle.snapshot.value?.version).toBe(4)
    expect(handle.state.value).toBe('connected')
  })
  it('accepts an expired server period reference after a higher task version only within the authorized source group', async () => {
    const seed = snapshot({ version: 9, request_model: 'A', linked_group_id: 'group', linked_request_model: 'B' })
    const handle = acquire({ requestModel: 'B', taskId: seed.task_id, initialSnapshot: seed })
    const expired = { ...seed, version: 1, linked_request_model: undefined, snapshot_expired: true, status: 'cancelled' as const, samples: [] }
    publish({ ...expired, linked_group_id: 'other-group' })
    expect(handle.snapshot.value?.version).toBe(9)
    publish({ ...expired, snapshot_expired: false })
    expect(handle.snapshot.value?.version).toBe(9)
    publish(expired)
    await flushPromises()
    expect(handle.snapshot.value).toMatchObject({ request_model: 'A', linked_group_id: 'group', status: 'cancelled', snapshot_expired: true })
    expect(handle.state.value).toBe('terminal')
  })
  it('refreshes an unobservable running period and releases it when the server confirms expiry without an active task', async () => {
    const period = { group_id: 'running-period', task_id: 'running-task', source: 'manual' as const, trigger_request_model: 'B', request_model: 'A', upstream_model: 'upstream-A', status: 'running' as const, started_at: new Date().toISOString(), next_allowed_at: new Date(Date.now() + 1000).toISOString(), config_valid: true }
    const linked = { group_id: period.group_id, request_model: 'A', upstream_model: 'upstream-A', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true, period }
    const active = account({ request_model: 'B', running: false, task_id: undefined, linked_sources: [linked] })
    const ended = account({ request_model: 'B', running: false, task_id: undefined, linked_sources: [{ ...linked, period: undefined }] })
    vi.mocked(getById).mockResolvedValue(active)
    const handle = acquire({ requestModel: 'B' })
    await flushPromises()
    publish({ task_id: period.task_id, request_model: 'A', upstream_model: 'upstream-A', linked_group_id: period.group_id, version: 9 })
    expect(intelligenceRun(7, model({ model: 'upstream-A' }))).toBeDefined()
    streams.at(-1)!.emit({ event: 'observation_error', data: { reason: 'task_expired' } })
    await flushPromises()
    expect(intelligenceRun(7, model({ model: 'upstream-A' }))).toBeUndefined()
    expect(handle.state.value).toBe('unavailable')
    expect(handle.snapshot.value).toMatchObject({ status: 'running', snapshot_expired: true })
    vi.mocked(getById).mockRejectedValueOnce(new Error('temporary read failure')).mockResolvedValue(ended)
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(handle.state.value).toBe('unavailable')
    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()
    expect(handle.state.value).toBe('ended')
    expect(handle.snapshot.value).toBeUndefined()
    expect(intelligenceRun(7, model({ model: 'upstream-A' }))).toBeUndefined()
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('retains shared period status when the source task snapshot has expired', async () => {
    const period = { group_id: 'period-group', task_id: 'period-task', source: 'manual' as const, trigger_request_model: 'C', request_model: 'A', upstream_model: 'upstream-A', status: 'cancelled' as const, started_at: new Date().toISOString(), next_allowed_at: new Date(Date.now() + 60000).toISOString(), config_valid: true }
    const linked = { group_id: 'period-group', request_model: 'A', upstream_model: 'upstream-A', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true, period }
    vi.mocked(getById).mockResolvedValue(account({ request_model: 'B', running: false, task_id: undefined, linked_sources: [linked] }))
    const handle = acquire({ requestModel: 'B' })
    await flushPromises()
    publish({ task_id: 'period-task', request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'period-group', version: 9 })
    expect(handle.snapshot.value?.version).toBe(9)
    streams.at(-1)!.emit({ event: 'observation_error', data: { reason: 'task_expired' } })
    await flushPromises()
    expect(handle.snapshot.value).toMatchObject({ task_id: 'period-task', request_model: 'A', status: 'cancelled', next_allowed_at: period.next_allowed_at, snapshot_expired: true, samples: [] })
    expect(handle.state.value).toBe('terminal')
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('shares a server-confirmed linked task across current route hints and displays its actual alias', () => {
    const seed = snapshot({ request_model: 'another-alias', linked_group_id: 'group', linked_request_model: 'alias' })
    const first = acquire({ taskId: 'task-a', upstreamModel: 'new-route', initialSnapshot: seed })
    const otherRoute = acquire({ taskId: 'task-a', upstreamModel: 'other', initialSnapshot: seed })
    publish({ version: 2, request_model: 'another-alias', linked_group_id: 'group' })
    expect(first.snapshot.value?.request_model).toBe('another-alias')
    expect(otherRoute.state.value).toBe('connected')
    expect(otherRoute.snapshot.value).toBe(first.snapshot.value)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(getById).not.toHaveBeenCalled()
  })
  it('observes an explicit task without a current upstream or model entry', async () => {
    const updated = account()
    updated.intelligence_status!.models = []
    vi.mocked(getById).mockResolvedValue(updated)
    const handle = acquire({ taskId: 'task-a', upstreamModel: undefined })
    publish({ version: 4 })
    expect(handle.snapshot.value).toMatchObject({ task_id: 'task-a', upstream_model: 'upstream' })
    expect(getById).not.toHaveBeenCalled()
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('rejects changed routes and mismatched account GET results', async () => {
    vi.mocked(getById).mockResolvedValueOnce(account({ model: 'changed-route' }))
    const route = acquire()
    await flushPromises()
    expect(route.state.value).toBe('unavailable')
    vi.mocked(getById).mockResolvedValueOnce(account({}, 8))
    const identity = acquire()
    await flushPromises()
    expect(identity.state.value).toBe('unavailable')
    expect(observeIntelligence).not.toHaveBeenCalled()
  })
  it('retains the last snapshot through bounded reconnects and allows an explicit retry', async () => {
    const handle = acquire({ taskId: 'task-a' })
    publish({ version: 5 })
    streams[0]!.reject(new Error('stream_incomplete'))
    await flushPromises()
    expect(handle.state.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(1000)
    publish({ version: 4 })
    expect(handle.snapshot.value?.version).toBe(5)
    streams[1]!.resolve()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    streams[2]!.reject(new Error('stream_incomplete'))
    await flushPromises()
    expect(handle.state.value).toBe('unavailable')
    expect(handle.snapshot.value?.version).toBe(5)
    await vi.advanceTimersByTimeAsync(10000)
    expect(observeIntelligence).toHaveBeenCalledTimes(3)
    handle.retry()
    handle.retry()
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(4)
    publish({ version: 6 })
    expect(handle.state.value).toBe('connected')
  })
  it('retries the original task after routing disappears without another discovery or POST', async () => {
    const handle = acquire({ taskId: 'task-a' })
    publish({ version: 7 })
    streams[0]!.emit({ event: 'observation_error', data: { reason: 'storage_unavailable' } })
    const removed = account({ model: 'new-route', paused_reason: 'unsupported_model' })
    removed.intelligence_status!.runtime_available = false
    removed.intelligence_status!.models = []
    vi.mocked(getById).mockResolvedValue(removed)
    handle.retry()
    handle.retry()
    expect(observeIntelligence).toHaveBeenCalledTimes(2)
    expect(observeIntelligence).toHaveBeenLastCalledWith(7, 'task-a', expect.anything(), expect.anything())
    publish({ version: 6 })
    expect(handle.snapshot.value?.version).toBe(7)
    publish({ version: 8, status: 'completed' })
    await flushPromises()
    expect(handle.snapshot.value).toMatchObject({ task_id: 'task-a', version: 8, status: 'completed' })
    expect(getById).toHaveBeenCalledTimes(1)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('clears pending reconnect timers on final release', async () => {
    const handle = acquire({ taskId: 'task-a' })
    streams[0]!.resolve()
    await flushPromises()
    handle.release()
    await vi.advanceTimersByTimeAsync(10000)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it.each(['task_expired', 'task_not_found', 'not_found'])('calibrates %s once with GET and reports ended when idle', async reason => {
    const handle = acquire({ taskId: 'task-a' })
    publish()
    vi.mocked(getById).mockResolvedValue(account({ running: false, task_id: undefined }))
    streams[0]!.reject(new Error(reason))
    await flushPromises()
    expect(handle.state.value).toBe('ended')
    expect(handle.snapshot.value?.version).toBe(1)
    expect(getById).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(10000)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it('keeps an expired task isolated from a replacement until another task is explicitly selected', async () => {
    const first = acquire({ taskId: 'task-a' })
    const second = acquire({ taskId: 'task-a' })
    const stale = streams[0]!
    publish({ version: 8 })
    vi.mocked(getById).mockResolvedValue(account({ task_id: 'task-b' }))
    stale.emit({ event: 'observation_error', data: { reason: 'task_expired' } })
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(first.snapshot.value).toMatchObject({ task_id: 'task-a', version: 8 })
    expect(first.state.value).toBe('unavailable')
    publish({ version: 10 }, stale)
    const replacement = acquire({ taskId: 'task-b' })
    publish({ task_id: 'task-b' })
    expect(replacement.snapshot.value?.task_id).toBe('task-b')
    expect(first.snapshot.value).toMatchObject({ task_id: 'task-a', version: 8 })
    expect(second.snapshot.value).toBe(first.snapshot.value)
  })
  it('does not reconnect indefinitely when an expired task is still projected as running', async () => {
    const handle = acquire({ taskId: 'task-a' })
    streams[0]!.emit({ event: 'observation_error', data: { reason: 'task_expired' } })
    await flushPromises()
    expect(handle.state.value).toBe('unavailable')
    await vi.advanceTimersByTimeAsync(10000)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it.each(['completed', 'failed', 'cancelled'] as const)('shares terminal %s refresh and notifies each active observer once', async status => {
    const onTerminal = vi.fn()
    const secondTerminal = vi.fn()
    const first = acquire({ taskId: 'task-a', onTerminal })
    acquire({ taskId: 'task-a', onTerminal: secondTerminal })
    publish({ status })
    expect(first.state.value).toBe('terminal')
    expect(streams[0]!.signal.aborted).toBe(true)
    publish({ status, version: 2 })
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(1)
    expect(onTerminal).toHaveBeenCalledTimes(1)
    expect(secondTerminal).toHaveBeenCalledTimes(1)
    const late = vi.fn()
    acquire({ taskId: 'task-a', onTerminal: late })
    expect(late).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it('does not publish another account returned by a terminal refresh', async () => {
    vi.mocked(getById).mockResolvedValue(account({}, 8))
    const onTerminal = vi.fn()
    const onAccount = vi.fn()
    const handle = acquire({ taskId: 'task-a', onTerminal, onAccount })
    publish({ version: 4, status: 'completed' })
    await flushPromises()
    expect(handle.account.value).toBeUndefined()
    expect(handle.snapshot.value?.account_id).toBe(7)
    expect(onAccount).not.toHaveBeenCalled()
    expect(onTerminal).toHaveBeenCalledWith(expect.objectContaining({ account_id: 7, task_id: 'task-a' }), undefined)
  })
  it('retains terminal results and completes reserved delivery after release when refresh fails', async () => {
    vi.mocked(getById).mockRejectedValue(new Error('offline'))
    const onTerminal = vi.fn()
    const released = vi.fn()
    const first = acquire({ taskId: 'task-a', onTerminal })
    const second = acquire({ taskId: 'task-a', onTerminal: released })
    publish({ status: 'completed' })
    second.release()
    await flushPromises()
    expect(first.state.value).toBe('terminal')
    expect(onTerminal).toHaveBeenCalledWith(expect.objectContaining({ status: 'completed' }), undefined)
    expect(released).toHaveBeenCalledTimes(1)
    expect(released).toHaveBeenCalledWith(expect.objectContaining({ status: 'completed' }), undefined)
  })
})
