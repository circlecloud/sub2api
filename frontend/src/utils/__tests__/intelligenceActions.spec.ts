import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { IntelligenceModelStatus, IntelligenceTaskSnapshot, IntelligenceTestEvent } from '@/types'
import { testIntelligence } from '@/api/admin/accounts'
import { launchIntelligence } from '../intelligenceActions'
import { beginIntelligenceRun, intelligenceRun, isIntelligenceTaskDiscarded, reconcileIntelligenceRuns, recordIntelligenceTerminal } from '../intelligenceRuntime'

vi.mock('@/api/admin/accounts', () => ({ testIntelligence: vi.fn(), cancelIntelligence: vi.fn() }))
const model = (): IntelligenceModelStatus => ({ model: 'upstream', request_model: 'alias', running: false, blocked: false, history: [] })
const snapshot = (accountId: number, patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', account_id: accountId, task_id: 'task', request_model: 'alias', upstream_model: 'upstream', expected_model_id: 'alias', mode: 'observe', total: 3, source: 'manual', status: 'completed', version: 2, samples: [], saved: false, discarded: true, started_at: '', updated_at: '', ...patch })

beforeEach(() => {
  vi.useFakeTimers()
  vi.resetAllMocks()
})
afterEach(() => {
  vi.runOnlyPendingTimers()
  vi.useRealTimers()
})

describe('discarded manual intelligence admission', () => {
  it.each(['result', 'done'] as const)('accepts %s.discarded without a result and settles admission immediately', async event => {
    const id = event === 'result' ? 4101 : 4102
    const slot = beginIntelligenceRun(id, model())!
    const view = new AbortController()
    const receive = vi.fn()
    const attach = vi.fn()
    let emit!: (event: IntelligenceTestEvent) => void
    let signal!: AbortSignal
    vi.mocked(testIntelligence).mockImplementation((_id, _request, input, callback) => {
      signal = input
      emit = callback
      return new Promise(() => {})
    })
    const launch = launchIntelligence(id, 'alias', view, receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    emit({ event, data: { discarded: true, saved: false } })
    await expect(launch).resolves.toBeUndefined()
    expect(receive).toHaveBeenCalledWith({ event: 'done', data: { discarded: true, saved: false, result: undefined } })
    expect(attach).not.toHaveBeenCalled()
    expect(intelligenceRun(id, model())).toBeUndefined()
    expect(signal.aborted).toBe(true)
    expect(view.signal.aborted).toBe(true)
    emit({ event: 'snapshot', data: snapshot(id, { status: 'running', discarded: undefined, version: 3 }) })
    emit({ event: 'done', data: { saved: false, reason: 'request_failed' } })
    expect(receive).toHaveBeenCalledTimes(1)
    expect(intelligenceRun(id, model())).toBeUndefined()
  })

  it('releases a discarded task after its originating view has closed', async () => {
    const id = 4103
    const slot = beginIntelligenceRun(id, model())!
    const view = new AbortController()
    view.abort()
    const receive = vi.fn()
    const attach = vi.fn()
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => {
      emit({ event: 'snapshot', data: snapshot(id) })
    })
    await launchIntelligence(id, 'alias', view, receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    expect(receive).not.toHaveBeenCalled()
    expect(attach).not.toHaveBeenCalled()
    expect(intelligenceRun(id, model())).toBeUndefined()
    expect(isIntelligenceTaskDiscarded(id, 'task')).toBe(true)
  })

  it('delivers a verified discard snapshot with no temporary result or samples', async () => {
    const id = 4104
    const slot = beginIntelligenceRun(id, model())!
    const receive = vi.fn()
    const attach = vi.fn()
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => {
      emit({ event: 'snapshot', data: snapshot(id, { samples: [{ index: 1, status: 'failed', valid: false, prompt: 'temporary', answer: 'temporary' }], result: { saved: false }, next_allowed_at: '2026-01-01T00:00:00Z' }) })
    })
    await launchIntelligence(id, 'alias', new AbortController(), receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    expect(receive).toHaveBeenCalledWith({ event: 'snapshot', data: expect.objectContaining({ discarded: true, status: 'completed', samples: [], result: undefined, next_allowed_at: undefined }) })
    expect(attach).toHaveBeenCalledWith(expect.objectContaining({ discarded: true, samples: [] }))
    expect(intelligenceRun(id, model())).toBeUndefined()
  })

  it.each(['done', 'snapshot'] as const)('does not let an older admission %s discard reach a replacement run', async event => {
    const id = event === 'done' ? 4105 : 4109
    const slot = beginIntelligenceRun(id, model())!
    slot.bind('old-task', 'alias', 'upstream')
    let emit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, _signal, callback) => {
      emit = callback
      return new Promise(() => {})
    })
    const receive = vi.fn()
    const attach = vi.fn()
    const launch = launchIntelligence(id, 'alias', new AbortController(), receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    reconcileIntelligenceRuns(id, [{ ...model(), running: true, task_id: 'new-task' }])
    beginIntelligenceRun(id, model(), 'new-task')!.bind('new-task', 'alias', 'upstream')
    if (event === 'snapshot') emit({ event, data: snapshot(id, { task_id: 'old-task' }) })
    else emit({ event, data: { discarded: true, saved: false } })
    await launch
    expect(intelligenceRun(id, model())?.taskId).toBe('new-task')
    expect(receive).not.toHaveBeenCalled()
    expect(attach).not.toHaveBeenCalled()
  })

  it('turns stale discarded-task snapshots into a completed discard envelope', async () => {
    const id = 4106
    recordIntelligenceTerminal(snapshot(id))
    const slot = beginIntelligenceRun(id, model())!
    const receive = vi.fn()
    const attach = vi.fn()
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => {
      emit({ event: 'snapshot', data: snapshot(id, { status: 'running', discarded: undefined, version: 1 }) })
    })
    await launchIntelligence(id, 'alias', new AbortController(), receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    expect(receive).toHaveBeenCalledWith({ event: 'done', data: { discarded: true, saved: false } })
    expect(attach).not.toHaveBeenCalled()
    expect(intelligenceRun(id, model())).toBeUndefined()
  })

  it('preserves an ordinary completed snapshot and its explicit false marker', async () => {
    const id = 4107
    const slot = beginIntelligenceRun(id, model())!
    const receive = vi.fn()
    const attach = vi.fn()
    const completed = snapshot(id, { discarded: false, saved: true, result: { saved: true }, reason: 'account_rate_limited' })
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => {
      emit({ event: 'snapshot', data: completed })
    })
    await launchIntelligence(id, 'alias', new AbortController(), receive, attach, () => true, { slot, upstreamModel: 'upstream' })
    expect(receive).toHaveBeenCalledWith({ event: 'snapshot', data: completed })
    expect(attach).toHaveBeenCalledWith(completed)
    expect(isIntelligenceTaskDiscarded(id, 'task')).toBe(false)
  })

  it('keeps reason-only done failures on their existing path and ignores malformed discard fields', async () => {
    const id = 4108
    const slot = beginIntelligenceRun(id, model())!
    const receive = vi.fn()
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => {
      emit({ event: 'done', data: { discarded: 'true' as unknown as boolean, saved: false } })
      emit({ event: 'snapshot', data: snapshot(id, { version: 0 }) })
      emit({ event: 'done', data: { saved: false, reason: 'account_rate_limited' } })
    })
    await launchIntelligence(id, 'alias', new AbortController(), receive, vi.fn(), () => true, { slot, upstreamModel: 'upstream' })
    expect(receive).toHaveBeenCalledTimes(1)
    expect(receive).toHaveBeenCalledWith({ event: 'done', data: { saved: false, reason: 'account_rate_limited' } })
    expect(isIntelligenceTaskDiscarded(id, 'task')).toBe(false)
  })
})
