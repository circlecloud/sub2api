import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import AccountIntelligenceTestModal from '../AccountIntelligenceTestModal.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import IntelligenceResultView from '@/components/account/IntelligenceResultView.vue'
import AccountIntelligenceStatus from '@/components/account/AccountIntelligenceStatus.vue'
import IntelligenceSampleProgress from '@/components/account/IntelligenceSampleProgress.vue'
import { activeIntelligenceEngine, setActiveIntelligenceEngine } from '@/utils/intelligenceEngine'
import { intelligenceRun, intelligenceRunForLinkedSource, intelligenceRunForRequest, reconcileIntelligenceRuns, releaseIntelligenceRun } from '@/utils/intelligenceRuntime'
import { refreshIntelligenceAccount } from '@/utils/intelligenceObserver'
import { cancelIntelligence, getById, observeIntelligence, testIntelligence } from '@/api/admin/accounts'
import type { Account, LMDetectorResult, IntelligenceTaskSnapshot, IntelligenceTestEvent } from '@/types'
import en from '@/i18n/locales/en/admin/accounts'

vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
vi.mock('@/api/admin/accounts', () => ({ testIntelligence: vi.fn(), observeIntelligence: vi.fn(), cancelIntelligence: vi.fn(), getById: vi.fn() }))
let taskSequence = 0
let taskA = ''
const result: LMDetectorResult = {
  engine: 'lm-detector', round_id: '', checked_at: '2026-01-01T00:00:00Z', request_model: 'model-a', upstream_model: 'routed-a', expected_model_id: 'model-a', prediction: 'model-a', duration_ms: 123, usage: { input_tokens: 12, output_tokens: 34, total_tokens: 46 },
  execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 },
  analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: 0.9 },
  comparison: { status: 'match' }, policy: { applied: false }, source: {},
}
const account = (): Account => ({ id: 1, name: 'Test account', intelligence_status: { engine: 'lm-detector', runtime_available: true, enabled: true, applicable: true, global_enabled: true, history_count: 5, models: [{ request_model: 'model-a', model: 'routed-a', mode: 'observe',   blocked: false, history: [result] }] } } as Account)
const liveAccount = () => {
  const value = account()
  Object.assign(value.intelligence_status!.models[0]!, { running: true, running_until: new Date(Date.now() + 660_000).toISOString(), task_id: taskA })
  return value
}
const i18n = () => createI18n({ legacy: false, locale: 'en', messages: { en: { admin: en, common: { close: 'Close' } } } })
const render = (value = account()) => mount(AccountIntelligenceTestModal, { props: { show: true, account: value, requestModel: 'model-a' }, global: { plugins: [i18n()], stubs: { BaseDialog: { template: '<div><button data-testid="close" @click="$emit(\'close\')">close</button><slot /><slot name="footer" /></div>' } } } })
let event: (message: IntelligenceTestEvent) => void
let signal: AbortSignal
let finish: () => void
const pendingRequests: (() => void)[] = []
const snapshot = (patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', task_id: taskA, version: 1, source: 'manual', account_id: 1, request_model: 'model-a', upstream_model: 'routed-a', expected_model_id: 'model-a', mode: 'observe', total: 3, status: 'running', samples: [], saved: false, started_at: '', updated_at: '', ...patch })
const sample = (index: number, answer = `answer ${index}`, status: 'running' | 'completed' | 'failed' = 'running') => ({ index, prompt: `real prompt ${index}`, answer, status, valid: status === 'completed' })
const publish = (patch: Partial<IntelligenceTaskSnapshot> = {}) => event({ event: 'snapshot', data: snapshot(patch) })
const start = async (wrapper: ReturnType<typeof render>) => { await flushPromises(); await wrapper.get('[data-testid="intelligence-start"]').trigger('click') }
enableAutoUnmount(afterEach)
afterEach(async () => {
  pendingRequests.splice(0).forEach(resolve => resolve())
  await flushPromises()
  for (const id of [1, 2]) {
    const accepted = intelligenceRunForRequest(id, 'model-a')
    if (accepted?.taskId && accepted.upstreamModel) releaseIntelligenceRun(id, accepted.taskId, accepted.upstreamModel)
    const model = account().intelligence_status!.models[0]!
    const run = intelligenceRun(id, model)
    if (run?.taskId) releaseIntelligenceRun(id, run.taskId, model.model)
    reconcileIntelligenceRuns(id, [])
  }
  vi.useRealTimers()
  activeIntelligenceEngine.value = undefined
})
beforeEach(() => {
  vi.resetAllMocks()
  activeIntelligenceEngine.value = undefined
  taskA = `task-a-${++taskSequence}`
  vi.mocked(getById).mockResolvedValue(account())
  vi.mocked(cancelIntelligence).mockResolvedValue()
  const stream = (_id: number, _target: string, abort: AbortSignal, callback: (message: IntelligenceTestEvent) => void) => {
    signal = abort; event = callback
    return new Promise<void>(resolve => {
      finish = resolve
      pendingRequests.push(resolve)
      abort.addEventListener('abort', () => resolve(), { once: true })
    })
  }
  vi.mocked(testIntelligence).mockImplementation(stream)
  vi.mocked(observeIntelligence).mockImplementation(stream)
})

describe('terminal snapshot details', () => {
  it.each([false, true])('pins running details to the selected snapshot after a replacement task appears, linked=%s', async linked => {
    const value = liveAccount()
    value.intelligence_status!.models[0]!.task_id = 'replacement-task'
    const requestModel = linked ? 'member' : 'model-a'
    const initial = snapshot(linked ? { linked_group_id: 'selected-group', linked_request_model: 'member' } : {})
    if (linked) value.intelligence_status!.models.push({ request_model: 'member', model: 'member-route', blocked: false, history: [], linked_sources: [{ group_id: 'selected-group', request_model: 'model-a', upstream_model: 'routed-a', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true }] })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = mount(AccountIntelligenceTestModal, { props: { show: true, account: value, requestModel, upstreamModel: initial.upstream_model, initialSnapshot: initial }, global: { plugins: [i18n()], stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } } })
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledWith(1, taskA, expect.any(AbortSignal), expect.any(Function))
    expect(observeIntelligence).not.toHaveBeenCalledWith(1, 'replacement-task', expect.anything(), expect.anything())
    await wrapper.get('[data-testid="intelligence-cancel"]').trigger('click')
    expect(cancelIntelligence).toHaveBeenLastCalledWith(1, taskA)
    await wrapper.setProps({ show: false }); await wrapper.setProps({ show: true }); await flushPromises()
    await wrapper.get('[data-testid="intelligence-cancel"]').trigger('click')
    expect(cancelIntelligence).toHaveBeenLastCalledWith(1, taskA)
    expect(observeIntelligence).not.toHaveBeenCalledWith(1, 'replacement-task', expect.anything(), expect.anything())
  })

  it('keeps an invalid running detail snapshot unavailable instead of following the current task', async () => {
    const value = liveAccount()
    const wrapper = mount(AccountIntelligenceTestModal, { props: { show: true, account: value, requestModel: 'model-a', initialSnapshot: snapshot({ account_id: 2 }) }, global: { plugins: [i18n()], stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } } })
    await flushPromises()
    expect(observeIntelligence).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="intelligence-cancel"]').exists()).toBe(false)
    const replacement = account()
    Object.assign(replacement.intelligence_status!.models[0]!, { model: 'new-route', running: true, task_id: 'replacement-task' })
    vi.mocked(getById).mockResolvedValue(replacement)
    await wrapper.setProps({ account: replacement }); await flushPromises()
    expect(observeIntelligence).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="intelligence-cancel"]').exists()).toBe(false)
  })

  it('keeps a source model’s own published policy and actual cooldown when its linked group excludes itself', async () => {
    const value = account()
    const until = new Date(Date.now() + 60_000).toISOString()
    const own = { ...result, round_id: 'own-policy', comparison: { status: 'mismatch' as const }, prediction: 'other' }
    const sourcePolicy = { ...result, round_id: 'source-policy' }
    const primary = value.intelligence_status!.models[0]!
    Object.assign(primary, { latest: own, history: [own], blocked: true, cooldown_until: until, cooldown_reason: 'intelligence_degraded', linked_sources: [{ group_id: 'group', request_model: 'model-a', upstream_model: 'routed-a', is_member: true, blocked: false, latest: sourcePolicy, latest_available: true, latest_attempt_available: true }] })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-current-result"]').text()).toContain('Mismatch')
    expect(wrapper.get('[data-testid="intelligence-active-restriction"]').text()).toContain(new Date(until).toLocaleString('en'))
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toContain(new Date(until).toLocaleString('en'))
    expect(primary.blocked).toBe(true)
  })

  it('ignores the discarded linked period when an account refresh fails and the details reopen', async () => {
    const value = liveAccount()
    const primary = value.intelligence_status!.models[0]!
    primary.linked_sources = [{ group_id: 'group', request_model: 'model-a', upstream_model: 'routed-a', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true,
      period: { group_id: 'group', task_id: taskA, request_model: 'model-a', upstream_model: 'routed-a', trigger_request_model: 'model-a', source: 'manual', status: 'running', config_valid: true, started_at: '', next_allowed_at: new Date(Date.now() + 60_000).toISOString() } }]
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    publish({ linked_group_id: 'group', linked_request_model: 'model-a' })
    await flushPromises()
    vi.mocked(getById).mockRejectedValue(new Error('refresh unavailable'))
    publish({ version: 2, status: 'completed', discarded: true, saved: false, linked_group_id: 'group', linked_request_model: 'model-a', reason: 'account_rate_limited' })
    await flushPromises()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-cancel"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-start"]').text()).not.toBe(en.accounts.intelligence.viewRound)
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('title')).toBeUndefined()
    expect(wrapper.find('[data-testid="intelligence-save-status"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(primary.linked_sources[0]!.period!.task_id).toBe(taskA)
  })

  it.each([1, 2].flatMap(valid => (['completed', 'failed', 'cancelled'] as const).flatMap(status => (['match', 'mismatch'] as const).map(verdict => ({ valid, status, verdict })))))(
    'opens $verdict from $valid valid samples after $status without replacing the published policy', async ({ valid, status, verdict }) => {
      const value = account()
      const previous = { ...result, round_id: 'published', comparison: { status: 'mismatch' as const } }
      Object.assign(value.intelligence_status!.models[0]!, { latest: previous, history: [previous], blocked: true })
      vi.mocked(getById).mockResolvedValue(value)
      const native: LMDetectorResult = { ...result, round_id: 'unsaved-terminal', prediction: verdict === 'match' ? 'model-a' : 'other', comparison: { status: verdict }, analysis: { ...result.analysis, status: 'partial', calibrated: false, probability_status: 'partial_estimated', valid_samples: valid, probability: 0.4 } }
      const initial = snapshot({ status, saved: false, reason: status === 'cancelled' ? 'cancelled' : 'storage_error', result: { result: native, saved: false } })
      const wrapper = render(value)
      await wrapper.setProps({ initialSnapshot: initial, upstreamModel: 'routed-a' })
      await flushPromises()
      expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe(verdict === 'match' ? 'Match' : 'Mismatch')
      expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe(status === 'completed' ? 'Completed' : status === 'failed' ? 'Detection failed' : 'Cancelled')
      expect(wrapper.get('[data-testid="intelligence-execution-status"]').text()).toContain(status === 'completed' ? 'Completed' : status === 'failed' ? 'Execution failed' : 'Cancelled')
      expect(wrapper.get('[data-testid="intelligence-save-status"]').text()).toBe(en.accounts.intelligence.notSaved)
      expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain(status === 'cancelled' ? 'cancelled' : 'saving is unconfirmed')
      expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('40%')
      expect(value.intelligence_status!.models[0]!.latest).toBe(previous)
      expect(value.intelligence_status!.models[0]!.history).toEqual([previous])
      expect(testIntelligence).not.toHaveBeenCalled()
      expect(observeIntelligence).not.toHaveBeenCalled()
      expect(wrapper.emitted('saved')).toBeUndefined()
    },
  )

  it.each(['snapshot', 'done', 'result'] as const)('discards a zero-sample rate-limited round through %s and retains the existing result and limit', async eventType => {
    const value = account()
    const previous = { ...result, round_id: 'previous-policy' }
    Object.assign(value.intelligence_status!.models[0]!, { history: [previous], latest: previous, blocked: true })
    value.rate_limit_reset_at = new Date(Date.now() + 60_000).toISOString()
    const before = structuredClone(value)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await start(wrapper)
    publish({ samples: [{ ...sample(1, 'received partial output'), status: 'running' }] })
    await flushPromises()
    if (eventType === 'snapshot') publish({ version: 2, status: 'completed', discarded: true, saved: false, samples: [], reason: 'account_rate_limited' })
    else event({ event: eventType, data: { discarded: true, saved: false, reason: 'account_rate_limited' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-progress"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-task-status"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-save-status"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-samples"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Match')
    expect(value).toEqual(before)
    expect(wrapper.emitted('saved')).toBeUndefined()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
})

describe('lm-detector completed sampling', () => {
  const detectorResult = (completed = 1, valid = completed): LMDetectorResult => ({ engine: 'lm-detector', round_id: 'partial-round', checked_at: '2026-11-19T00:00:00Z', request_model: 'model-a', upstream_model: 'routed-a', expected_model_id: 'model-a', prediction: 'model-a', execution: { status: 'completed', completed_samples: completed, total_samples: 3, requests: completed }, analysis: { status: 'partial', calibrated: false, probability_status: 'partial_estimated', valid_samples: valid, probability: 0.972, candidates: [{ model_id: 'model-a', rank: 1, score: 2.1, probability: 0.972 }, { model_id: 'other', rank: 2, score: 0.9, probability: 0.028 }] }, comparison: { status: 'match' }, policy: { applied: false }, source: { bank_hash: 'bank' } })
  const detectorAccount = (running = false) => {
    const value = account()
    value.intelligence_status!.engine = 'lm-detector'
    value.intelligence_status!.models[0]!.history = []
    if (running) Object.assign(value.intelligence_status!.models[0]!, { running: true, task_id: taskA })
    return value
  }
  const placeholders = (): IntelligenceTaskSnapshot['samples'] => [1, 2, 3].map(index => ({ index, prompt: '', answer: '', status: index === 2 ? 'queued' : 'pending', valid: false }))
  const states = (wrapper: ReturnType<typeof render>) => wrapper.getComponent(IntelligenceSampleProgress).props('samples').map(sample => sample.status)
  const executed = (wrapper: ReturnType<typeof render>) => (wrapper.vm as unknown as { current: number }).current
  beforeEach(() => {
    setActiveIntelligenceEngine('lm-detector')
    vi.mocked(getById).mockResolvedValue(detectorAccount())
  })
  it.each(['completed', 'failed', 'cancelled'] as const)('keeps the previous policy and this round diagnostics when %s arrives before account refresh', async status => {
    const value = detectorAccount()
    const latest = { ...result, round_id: 'policy-round', evidence_key: 'target-evidence', comparison: { status: 'mismatch' as const } }
    Object.assign(value.intelligence_status!.models[0]!, { latest, evidence_key: 'target-evidence', blocked: true })
    value.intelligence_status!.history_count = 1
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await start(wrapper)
    publish()
    await flushPromises()
    let resolve!: (account: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const native = { ...detectorResult(1), evidence_key: 'target-evidence' }
    publish({ status, version: 2, reason: status === 'failed' ? 'storage_error' : status === 'cancelled' ? 'cancelled' : undefined, saved: status === 'completed', result: { result: native, saved: status === 'completed' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-progress"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-cancel"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe(status === 'completed' ? 'Completed' : status === 'failed' ? 'Detection failed' : 'Cancelled')
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Match')
    expect(wrapper.get('[data-testid="intelligence-execution-status"]').text()).toContain(status === 'completed' ? 'Completed' : status === 'failed' ? 'Execution failed' : 'Cancelled')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('97.2%')
    expect(wrapper.get('[data-testid="intelligence-current-result"]').text()).toContain('Mismatch')
    expect(wrapper.get('[data-testid="intelligence-active-restriction"]').text()).toContain('restricted')
    expect(wrapper.emitted('terminal')).toBeUndefined()
    expect(wrapper.props('show')).toBe(true)
    const fresh = structuredClone(value)
    Object.assign(fresh.intelligence_status!.models[0]!, { latest_attempt: native, history: [native], running: false })
    resolve(fresh)
    await flushPromises()
    expect(wrapper.emitted('terminal')).toHaveLength(1)
    expect(wrapper.get('[data-testid="intelligence-current-result"]').text()).toContain('Mismatch')
    expect(wrapper.findAll('[data-testid="lm-detector-result"]')).toHaveLength(1)
  })

  it('keeps completed saved analysis and the previous policy when policy publication is unconfirmed', async () => {
    const value = detectorAccount()
    const latest = { ...result, round_id: 'confirmed-policy', comparison: { status: 'mismatch' as const } }
    Object.assign(value.intelligence_status!.models[0]!, { latest, blocked: true })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await start(wrapper)
    const native = { ...result, round_id: 'unconfirmed-policy-round', policy: { applied: false, reason: 'policy_unconfirmed' } }
    publish({ status: 'completed', saved: true, result: { result: native, saved: true } })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe('Completed')
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Match')
    expect(wrapper.get('[data-testid="intelligence-current-result"]').text()).toContain('Mismatch')
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain(en.accounts.intelligence.reasons.policy_unconfirmed)
    expect(wrapper.get('[data-testid="intelligence-active-restriction"]').text()).toContain('restricted')
    expect(wrapper.find('[data-testid="intelligence-save-status"]').exists()).toBe(false)
    expect(wrapper.emitted('saved')).toEqual([[1]])
  })

  it.each([1, 2, 3])('keeps only %s executed samples after completion and shows the matching result', async count => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    const native = detectorResult(count)
    const samples = placeholders().map(record => record.index <= count ? sample(record.index, `answer ${record.index}`, 'completed') : record)
    const completed = snapshot({ engine: 'lm-detector', status: 'completed', saved: true, samples, result: { result: native, saved: true } })
    const before = structuredClone(completed)
    event({ event: 'snapshot', data: completed }); await flushPromises()
    expect(states(wrapper)).toEqual([1, 2, 3].map(index => index <= count ? 'completed' : 'notRun'))
    expect(executed(wrapper)).toBe(count)
    expect(wrapper.get('[data-testid="intelligence-metric-samples"] dd').text()).toBe(String(count))
    expect(wrapper.find('[data-testid="lm-detector-counts"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Match')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('Estimated match probability')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('97.2%')
    expect(wrapper.get('[data-testid="intelligence-samples"]').element.tagName).toBe('DETAILS')
    expect(wrapper.get('[data-testid="intelligence-samples"]').attributes('open')).toBeUndefined()
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(completed).toEqual(before)
  })
  it('uses received sample count rather than valid sample count or pending positions', async () => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    const native = detectorResult(2, 1)
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status: 'completed', samples: placeholders(), result: { result: native, saved: true } }) }); await flushPromises()
    expect(executed(wrapper)).toBe(2)
    expect(wrapper.get('[data-testid="intelligence-metric-samples"] dd').text()).toBe('1')
    expect(wrapper.find('[data-testid="lm-detector-counts"]').exists()).toBe(false)
  })
  it('preserves queued output, integer progress and native completed records', async () => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    const native = detectorResult(3, 2)
    native.samples = [{ index: 3, prompt: 'third prompt', answer: '', status: 'completed', valid: false }]
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status: 'completed', samples: placeholders().map(record => record.index === 1 ? { ...record, answer: 'kept output' } : record.index === 2 ? { ...record, received_count: 1 } : record), result: { result: native, saved: true } }) }); await flushPromises()
    expect(states(wrapper)).toEqual(['pending', 'queued', 'pending'])
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('kept output')
  })
  it('preserves running and failed records in a completed snapshot', async () => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status: 'completed', samples: [sample(1, '', 'running'), sample(2, '', 'failed'), placeholders()[2]!], result: { result: detectorResult(2, 1), saved: true } }) }); await flushPromises()
    expect(states(wrapper)).toEqual(['running', 'failed', 'notRun'])
  })
  it.each([0, 2])('uses %s actual completed/failed records for a truncated completion without inventing a failure', async count => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    const samples = placeholders().map(record => record.index <= count ? sample(record.index, '', record.index === 1 ? 'completed' : 'failed') : record)
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status: 'completed', truncated: true, saved: true, samples }) }); await flushPromises()
    expect(executed(wrapper)).toBe(count)
    expect(states(wrapper)).toEqual(count ? ['completed', 'failed', 'notRun'] : ['notRun', 'notRun', 'notRun'])
    expect(wrapper.get('[data-testid="intelligence-truncated"]').text()).toContain('size limit')
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe('Completed')
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="lm-detector-result"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-save-status"]').exists()).toBe(false)
  })
  it.each(['running', 'failed', 'cancelled'] as const)('preserves pending cards and execution errors while the task is %s', async status => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status, truncated: true, samples: placeholders() }) }); await flushPromises()
    expect(states(wrapper)).toEqual(['pending', 'queued', 'pending'])
    if (status !== 'running') expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(true)
  })
  it.each(['reconnect', 'reopen'] as const)('applies completed mapping through %s observation without another POST', async mode => {
    vi.useFakeTimers()
    const value = detectorAccount(true)
    vi.mocked(getById).mockResolvedValue(value)
    let wrapper = render(value); await flushPromises()
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', samples: placeholders() }) }); await flushPromises()
    expect(states(wrapper)).toEqual(['pending', 'queued', 'pending'])
    if (mode === 'reconnect') { finish(); await flushPromises(); await vi.advanceTimersByTimeAsync(1000) }
    else { wrapper.unmount(); wrapper = render(value); await flushPromises() }
    const native = detectorResult(1)
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', version: 2, status: 'completed', samples: [sample(1, 'final output', 'completed'), ...placeholders().slice(1)], result: { result: native, saved: true } }) }); await flushPromises()
    expect(states(wrapper)).toEqual(['completed', 'notRun', 'notRun'])
    expect(executed(wrapper)).toBe(1)
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('final output')
    expect(observeIntelligence).toHaveBeenCalledTimes(2)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('keeps the displayed round expanded when its historical record arrives after completion', async () => {
    const wrapper = render(detectorAccount()); await start(wrapper)
    const native = detectorResult(1)
    event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status: 'completed', result: { result: native, saved: true }, saved: true, samples: [sample(1, 'stable answer', 'completed')] }) }); await flushPromises()
    const resultNode = wrapper.get('[data-testid="lm-detector-result"]').element
    const technical = wrapper.get('[data-testid="lm-detector-source"]').element as HTMLDetailsElement
    const candidates = wrapper.get('[data-testid="intelligence-candidates"]').element as HTMLDetailsElement
    technical.open = true; candidates.open = true
    await wrapper.get('[data-testid="intelligence-confidence-info"]').trigger('click')
    const refreshed = detectorAccount()
    refreshed.intelligence_status!.models[0]!.history = [structuredClone(native)]
    vi.mocked(getById).mockResolvedValue(refreshed)
    await wrapper.setProps({ account: refreshed }); await flushPromises()
    expect(wrapper.get('[data-testid="lm-detector-result"]').element).toBe(resultNode)
    expect(technical.open).toBe(true)
    expect(candidates.open).toBe(true)
    expect(wrapper.get('[data-testid="intelligence-confidence-info"]').attributes('aria-expanded')).toBe('true')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it('retains one sample disclosure through repeated terminal states and shows clipped missing results explicitly', async () => {
    const wrapper = render(detectorAccount())
    for (const [index, terminal] of ['match', 'failed', 'cancelled', 'not_model', 'truncated'].entries()) {
      await start(wrapper)
      const native = detectorResult(1)
      native.analysis.probability = 1
      if (terminal === 'failed' || terminal === 'cancelled') native.execution.status = terminal
      if (terminal === 'not_model') native.analysis.status = 'not_model'
      const status = terminal === 'failed' || terminal === 'cancelled' ? terminal : 'completed'
      event({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', task_id: `${taskA}-${index}`, status, truncated: terminal === 'truncated', result: terminal === 'truncated' ? undefined : { result: native, saved: true }, saved: true, samples: [sample(1, 'retained answer', 'completed')] }) }); await flushPromises()
      expect(wrapper.findAll('[data-testid="intelligence-samples"]')).toHaveLength(1)
      expect(wrapper.get('[data-testid="intelligence-samples"]').attributes('open')).toBeUndefined()
      if (terminal === 'truncated') {
        expect(wrapper.find('[data-testid="lm-detector-result"]').exists()).toBe(false)
        expect(wrapper.get('[data-testid="intelligence-no-conclusion"]').text()).toBe('No conclusion')
        expect(wrapper.get('[data-testid="intelligence-truncated"]').element.closest('details')).toBeNull()
      } else {
        expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe(terminal === 'not_model' ? 'No conclusion' : 'Match')
      }
    }
    expect(testIntelligence).toHaveBeenCalledTimes(5)
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
  it('applies completed mapping when opening an existing completed task', async () => {
    const value = detectorAccount(true)
    vi.mocked(getById).mockResolvedValue(value)
    vi.mocked(observeIntelligence).mockImplementation(async (_id, _task, _signal, receive) => {
      receive({ event: 'snapshot', data: snapshot({ engine: 'lm-detector', status: 'completed', samples: [sample(1, 'restored answer', 'completed'), ...placeholders().slice(1)], result: { result: detectorResult(1), saved: true } }) })
    })
    const wrapper = render(value); await flushPromises()
    expect(states(wrapper)).toEqual(['completed', 'notRun', 'notRun'])
    expect(executed(wrapper)).toBe(1)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
})

describe('detection details accessibility and disclosure', () => {
  const round = (id = 'detail-round'): LMDetectorResult => ({ engine: 'lm-detector', round_id: id, checked_at: '2026-11-19T00:00:00Z', request_model: 'model-a', upstream_model: 'model-a', expected_model_id: 'model-a', prediction: 'model-a', execution: { status: 'completed', completed_samples: 1, total_samples: 3, requests: 1 }, analysis: { status: 'partial', calibrated: false, valid_samples: 1, probability_status: 'partial_estimated', probability: 1, candidates: [{ model_id: 'model-a', rank: 1, score: 1, probability: 1 }] }, comparison: { status: 'match' }, policy: { applied: false }, source: { sdk_version: 'fixture-sdk' } })
  const realModal = async (blocked = false) => {
    const value = account()
    value.name = 'A long account name that remains separate from the dialog title'
    value.intelligence_status!.engine = 'lm-detector'
    Object.assign(value.intelligence_status!.models[0]!, { history: [round('older'), { ...round('newer'), checked_at: '2026-11-20T00:00:00Z' }], blocked, cooldown_until: blocked ? '2099-01-01T00:00:00Z' : undefined })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = mount(AccountIntelligenceTestModal, { attachTo: document.body, props: { show: true, account: value, requestModel: 'model-a' }, global: { plugins: [i18n()] } })
    await flushPromises()
    return { wrapper, value }
  }
  const page = () => new DOMWrapper(document.body)
  const disclosure = (testId: string) => page().get(`[data-testid="${testId}"]`).element as HTMLDetailsElement
  const escape = async (target: HTMLElement) => { target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); await flushPromises() }

  it('keeps the first screen compact, disclosure defaults closed and real restrictions visible', async () => {
    const { wrapper, value } = await realModal(true)
    expect(wrapper.getComponent(BaseDialog).props('title')).toBe('Detection details')
    expect(page().get('[data-testid="intelligence-context"]').text()).toContain(value.name)
    const comparison = page().get('[data-testid="intelligence-comparison"]')
    expect(comparison.text()).toContain('Match')
    expect(comparison.text()).toContain('100%')
    expect(comparison.text()).not.toContain('model-a')
    expect(page().get('[data-testid="intelligence-active-restriction"]').text()).toContain('2099')
    expect(page().get('[data-testid="intelligence-active-restriction"]').element.closest('details')).toBeNull()
    expect(disclosure('intelligence-candidates').open).toBe(false)
    expect(disclosure('lm-detector-source').open).toBe(false)
    expect(page().get('[data-testid="intelligence-current-status"]').element.closest('details')).toBe(disclosure('lm-detector-source'))
    expect(page().get('[data-testid="intelligence-current-status"]').element.closest('.sticky')).toBeNull()
    expect(page().get('[data-testid="intelligence-metric-tokens"]').element.closest('details')).toBe(disclosure('lm-detector-source'))
    await page().get('[data-testid="intelligence-tab-history"]').trigger('click')
    expect(page().get('[data-testid="intelligence-active-restriction"]').text()).toContain('2099')
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
  it('keeps long account and model context compact while preserving route selection', async () => {
    const value = account()
    value.intelligence_status!.engine = 'lm-detector'
    const longAccount = 'very-long-account-name-that-should-stay-readable-without-pushing-the-modal-layout@example.invalid'
    const longRequest = 'team/long-request-model-hydrogen-route-hydrogen-route-gpt-6-luna'
    value.name = longAccount
    value.intelligence_status!.models = [
      { ...value.intelligence_status!.models[0]!, request_model: longRequest, model: 'route-hydrogen-a', history: [round('long-context')] },
      { ...value.intelligence_status!.models[0]!, request_model: longRequest, model: 'route-hydrogen-b', history: [] },
    ]
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = mount(AccountIntelligenceTestModal, { attachTo: document.body, props: { show: true, account: value, requestModel: longRequest }, global: { plugins: [i18n()] } })
    await flushPromises()

    const accountContext = page().get('[data-testid="intelligence-account-context"]')
    const modelContext = page().get('[data-testid="intelligence-model-context"]')
    const route = page().get('[data-testid="intelligence-route"]')
    expect(accountContext.text()).toBe(longAccount)
    expect(accountContext.attributes('title')).toBe(longAccount)
    expect(accountContext.classes()).toContain('truncate')
    expect(modelContext.text()).toBe(longRequest)
    expect(modelContext.attributes('title')).toBe(longRequest)
    expect(modelContext.classes()).toContain('truncate')
    expect(route.findAll('option')).toHaveLength(3)
    await route.setValue('route-hydrogen-b')
    expect((route.element as HTMLSelectElement).value).toBe('route-hydrogen-b')
    expect(wrapper.getComponent(BaseDialog).props('title')).toBe('Detection details')
  })

  it('closes the information layer before the modal with Escape and restores trigger focus', async () => {
    const { wrapper } = await realModal()
    const button = page().get('[data-testid="intelligence-confidence-info"]').element as HTMLButtonElement
    button.dispatchEvent(new Event('touchstart', { bubbles: true }))
    button.focus(); button.click(); await flushPromises()
    const popover = document.getElementById(button.getAttribute('aria-controls')!)!
    expect(button.getAttribute('aria-expanded')).toBe('true')
    expect(popover.getAttribute('aria-labelledby')).toBe(button.id)
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(false)
    await escape(button)
    expect(popover.style.display).toBe('none')
    expect(document.activeElement).toBe(button)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(true)
    await escape(button)
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
  it('aggregates independently opened hints so closing one does not unlock Escape', async () => {
    const { wrapper } = await realModal()
    vi.useFakeTimers()
    const button = page().get('[data-testid="intelligence-confidence-info"]').element as HTMLButtonElement
    button.focus(); await flushPromises()
    const actions = wrapper.findAllComponents(HelpTooltip).find(hint => hint.find('[data-testid="intelligence-actions-info"]').exists())!
    await actions.trigger('mouseenter')
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(false)
    expect(page().get('[data-testid="intelligence-actions-info"]').attributes('aria-expanded')).toBe('true')
    await actions.trigger('mouseleave')
    await vi.advanceTimersByTimeAsync(200)
    expect(page().get('[data-testid="intelligence-actions-info"]').attributes('aria-expanded')).toBe('false')
    expect(button.getAttribute('aria-expanded')).toBe('true')
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(false)
    await escape(button)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(true)
  })
  it('resets hints and disclosures on record, tab and close transitions while retaining same-round polling state', async () => {
    const { wrapper, value } = await realModal()
    const ranking = disclosure('intelligence-candidates')
    const technical = disclosure('lm-detector-source')
    ranking.open = true; technical.open = true
    const hint = page().get('[data-testid="intelligence-confidence-info"]')
    await hint.trigger('click')
    const before = wrapper.getComponent(IntelligenceResultView).element
    const fresh = structuredClone(value)
    vi.mocked(getById).mockResolvedValue(fresh)
    await wrapper.setProps({ account: fresh }); await flushPromises()
    expect(wrapper.getComponent(IntelligenceResultView).element).toBe(before)
    expect(ranking.open).toBe(true)
    expect(technical.open).toBe(true)
    expect(hint.attributes('aria-expanded')).toBe('true')
    await page().get('[data-testid="intelligence-tab-history"]').trigger('click')
    expect(disclosure('intelligence-candidates').open).toBe(false)
    expect(disclosure('lm-detector-source').open).toBe(false)
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(true)
    disclosure('lm-detector-source').open = true
    await page().get('[data-testid="intelligence-confidence-info"]').trigger('click')
    await page().get('[data-round-key="older"]').trigger('click')
    expect(disclosure('lm-detector-source').open).toBe(false)
    expect(page().get('[data-testid="intelligence-confidence-info"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(true)
    await page().get('[data-testid="intelligence-actions-info"]').trigger('click')
    await wrapper.setProps({ show: false }); await flushPromises()
    await wrapper.setProps({ show: true }); await flushPromises()
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(true)
    expect(page().get('[data-testid="intelligence-actions-info"]').attributes('aria-expanded')).toBe('false')
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
})

describe('intelligence task observation', () => {
  it('keeps an expired cancelled round separate from the source previous attempt', async () => {
    const value = account()
    const previous = { ...result, round_id: 'previous-source-round', request_model: 'source-A', upstream_model: 'source-route', prediction: 'previous-prediction' }
    const period = { group_id: 'group', task_id: taskA, source: 'manual' as const, trigger_request_model: 'model-a', request_model: 'source-A', upstream_model: 'source-route', status: 'cancelled' as const, started_at: new Date().toISOString(), next_allowed_at: new Date(Date.now() + 60000).toISOString(), config_valid: true }
    value.intelligence_status!.models[0]!.linked_sources = [{ group_id: 'group', request_model: 'source-A', upstream_model: 'source-route', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true, latest_attempt: previous, period }]
    value.intelligence_status!.models.push({ request_model: 'source-A', model: 'source-route', mode: 'observe', blocked: false, history: [] })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    publish({ request_model: 'source-A', upstream_model: 'source-route', linked_group_id: 'group', status: 'cancelled', snapshot_expired: true, samples: [] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe('Cancelled')
    expect(wrapper.get('[data-testid="intelligence-snapshot-expired"]').text()).toContain('expired')
    expect(wrapper.findComponent(IntelligenceResultView).exists()).toBe(false)
    expect(wrapper.text()).not.toContain('previous-prediction')
  })
  it('restores admission when navigating away before the first POST frame and returning to idle status', async () => {
    const original = render()
    await start(original)
    const admissionSignal = signal
    const admissionEvent = event
    original.unmount()
    expect(admissionSignal.aborted).toBe(false)
    const returned = render()
    await flushPromises()
    expect(returned.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(intelligenceRun(1, account().intelligence_status!.models[0])?.pending).toBe(true)
    admissionEvent({ event: 'snapshot', data: snapshot() })
    await flushPromises()
    expect(admissionSignal.aborted).toBe(true)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    publish({ version: 2, samples: [sample(1, 'restored output')] })
    await flushPromises()
    expect(returned.get('[data-testid="intelligence-answer"]').text()).toBe('restored output')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(original.emitted('terminal')).toBeUndefined()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it('shares one GET across two visible tooltips and the modal without list refresh, then releases only the last observer', async () => {
    vi.useFakeTimers()
    const value = liveAccount()
    vi.mocked(getById).mockResolvedValue(value)
    const tag = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { accountId: 1, status: value.intelligence_status }, global: { plugins: [i18n()] } })
    expect(getById).not.toHaveBeenCalled()
    const modelTip = tag.get('[data-testid="intelligence-model-name"]')
    const runningTip = tag.get('[data-testid="intelligence-running"]')
    await modelTip.trigger('mouseenter')
    await runningTip.trigger('mouseenter')
    const wrapper = render(value)
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    const sharedSignal = signal
    publish({ samples: [sample(1, 'private output', 'completed'), sample(2)] })
    await flushPromises()
    const panel = () => new DOMWrapper(document.querySelector('[data-testid="intelligence-tip"]')!)
    {
      const progress = panel().get('[role="status"]')
      expect(progress.text().replace(/\s/g, '')).toContain('2/3')
      expect(progress.text()).toContain('1 valid')
      expect(progress.text()).not.toContain('private output')
    }
    expect(tag.props('status')).toEqual(value.intelligence_status)
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('private output')
    await modelTip.trigger('mouseleave')
    await vi.advanceTimersByTimeAsync(160)
    expect(sharedSignal.aborted).toBe(false)
    expect(panel().isVisible()).toBe(true)
    // Hide through the parent prop without an outside click dismissing both tips.
    await wrapper.setProps({ show: false })
    expect(sharedSignal.aborted).toBe(false)
    await panel().get('[data-testid="intelligence-view-details"]').trigger('click')
    expect(sharedSignal.aborted).toBe(true)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it('refreshes a shared terminal snapshot once and forwards completion to the tooltip and modal', async () => {
    const value = liveAccount()
    vi.mocked(getById).mockResolvedValue(value)
    const tag = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { accountId: 1, status: value.intelligence_status }, global: { plugins: [i18n()] } })
    await tag.get('[data-testid="intelligence-running"]').trigger('mouseenter')
    const wrapper = render(value)
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    const reads = vi.mocked(getById).mock.calls.length
    vi.mocked(getById).mockResolvedValue(account())
    publish({ version: 2, status: 'completed', result: { result, saved: true }, saved: true, samples: [sample(1, 'final answer', 'completed')] })
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(reads + 1)
    expect(tag.emitted('terminal')).toEqual([[1, account(), undefined, value.intelligence_status]])
    expect(tag.emitted('refresh')).toBeUndefined()
    expect(wrapper.emitted('saved')).toEqual([[1]])
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('final answer')
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeUndefined()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it('emits the refreshed terminal account only after a preterminal read and a fresh read complete', async () => {
    const value = liveAccount()
    const fresh = account()
    fresh.intelligence_status!.models[0]!.history = [{ ...result, round_id: 'fresh-terminal-round' }]
    let resolveOld!: (value: Account) => void
    let resolveFresh!: (value: Account) => void
    vi.mocked(getById)
      .mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
      .mockImplementationOnce(() => new Promise(resolve => { resolveFresh = resolve }))
    const oldRead = refreshIntelligenceAccount(1)
    const wrapper = render(value)
    try {
      await flushPromises()
      publish({ status: 'completed', saved: true, result: { result, saved: true } })
      await flushPromises()
      expect(getById).toHaveBeenCalledTimes(1)
      expect(wrapper.emitted('terminal')).toBeUndefined()
      expect(wrapper.emitted('saved')).toBeUndefined()
      resolveOld(value)
      await oldRead
      await flushPromises()
      expect(getById).toHaveBeenCalledTimes(2)
      expect(wrapper.emitted('terminal')).toBeUndefined()
      resolveFresh(fresh)
      await flushPromises()
      expect(wrapper.emitted('terminal')).toEqual([[1, fresh, undefined, value.intelligence_status]])
      expect(getById).toHaveBeenCalledTimes(2)
      expect(testIntelligence).not.toHaveBeenCalled()
    } finally {
      resolveOld(value)
      await flushPromises()
      resolveFresh?.(fresh)
      wrapper.unmount()
      await flushPromises()
    }
  })

  it('ignores a delayed account lookup after switching the selected account', async () => {
    let resolveOld!: (value: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
    const wrapper = render()
    const next = { ...liveAccount(), id: 2 }
    next.intelligence_status!.models[0]!.task_id = 'next-account-task'
    vi.mocked(getById).mockResolvedValue(next)
    await wrapper.setProps({ account: next })
    await flushPromises()
    const currentEvent = event
    resolveOld(liveAccount())
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalledWith(2, 'next-account-task', expect.any(AbortSignal), expect.any(Function))
    currentEvent({ event: 'snapshot', data: snapshot({ account_id: 2, task_id: 'next-account-task', samples: [sample(1, 'account two')] }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('account two')
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it.each(['queued', 'pending', 'running'] as const)('shows %s samples without a premature validity decision, then preserves terminal invalidity', async status => {
    const wrapper = render(); await start(wrapper)
    publish({ samples: [{ ...sample(1), status, valid: false }] })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-sample-validity"]').exists()).toBe(false)
    publish({ version: 2, samples: [{ ...sample(1, 'wrong format', 'completed'), valid: false, reason: 'invalid_sample' }, sample(2)] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-sample-validity"]').text()).toBe('Invalid sample')
    expect(wrapper.get('[data-testid="intelligence-samples"]').text()).toContain('Sample validation failed')
    publish({ version: 3, status: 'completed', samples: [{ ...sample(1, 'wrong format', 'completed'), valid: false, reason: 'invalid_sample' }, sample(2, 'proper format', 'completed')], saved: false })
    await flushPromises()
    expect(wrapper.findAll('[data-testid="intelligence-sample-validity"]').map(item => item.text())).toEqual(['Invalid sample', 'Valid sample'])
  })

  it.each([
    { reason: 'cancelled', verdict: 'match', used: 1, status: 'cancelled', source: 'manual', saved: true },
    { reason: 'timeout', verdict: 'mismatch', used: 2, status: 'failed', source: 'background', saved: false },
    { reason: 'http_429_retry_exhausted', verdict: 'prediction_only', used: 3, status: 'completed', source: 'manual', saved: false },
    { reason: 'match', verdict: 'match', used: 1, status: 'completed', source: 'background', saved: true },
    { reason: 'cooldown_apply_failed', sampleReason: 'timeout', verdict: 'mismatch', used: 3, status: 'completed', source: 'background', saved: true },
    { reason: 'cooldown_apply_failed', sampleReason: 'http_500', verdict: 'mismatch', used: 3, status: 'completed', source: 'manual', saved: true },
    { reason: 'cooldown_context_done', sampleReason: 'cancelled', verdict: 'mismatch', used: 3, status: 'completed', source: 'background', saved: true },
    { reason: 'target_changed', sampleReason: 'timeout', verdict: 'mismatch', used: 3, status: 'completed', source: 'manual', saved: true },
    { reason: 'superseded', sampleReason: 'http_500', verdict: 'mismatch', used: 3, status: 'completed', source: 'background', saved: true },
    { reason: 'evidence_expired', sampleReason: 'cancelled', verdict: 'mismatch', used: 3, status: 'completed', source: 'manual', saved: true },
  ] as const)('keeps $source $verdict with $used valid outputs after $reason and saved=$saved', async (entry) => {
    const { reason, verdict, used, status, saved, source } = entry
    const value = account()
    Object.assign(value.intelligence_status!.models[0]!, {  blocked: true })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await start(wrapper)
    const resultReason = 'sampleReason' in entry ? entry.sampleReason : reason
    const conclusion = { ...result, comparison: { status: verdict || "unknown" }, execution: { ...result.execution, reason: ["match", "mismatch", "prediction_only"].includes(resultReason || "") ? undefined : resultReason }, analysis: { ...result.analysis, valid_samples: used } }
    publish({ source, status, reason: saved ? reason : 'storage_error', result: { result: conclusion, saved }, saved, samples: Array.from({ length: used }, (_, index) => sample(index + 1, 'complete answer', 'completed')) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe(status === 'cancelled' ? 'Cancelled' : status === 'failed' ? 'Detection failed' : 'Completed')
    expect(wrapper.get('[data-testid="intelligence-task-source"]').text()).toBe(source === 'background' ? en.accounts.intelligence.progressBackground : en.accounts.intelligence.progressManual)
    const execution = verdict
    const diagnostic = status === 'failed' && !saved ? 'storage_error' : reason
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe(en.accounts.intelligence.lmDetector[execution])
    expect(wrapper.get('[data-testid="intelligence-metric-samples"] dd').text()).toBe(String(used))
    if (status === 'failed' && !saved) expect(wrapper.get('[data-testid="intelligence-native-reason"]').text()).toContain(en.accounts.intelligence.reasons[resultReason])
    if (reason === 'match') expect(wrapper.find('[data-testid="intelligence-ending-reason"]').exists()).toBe(false)
    else expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain(en.accounts.intelligence.reasons[diagnostic])
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    if (saved) expect(wrapper.find('[data-testid="intelligence-save-status"]').exists()).toBe(false)
    else expect(wrapper.get('[data-testid="intelligence-save-status"]').text()).toBe(en.accounts.intelligence.notSaved)
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toBe('Scheduling restricted for degradation')
    expect(wrapper.emitted('saved')).toEqual(saved ? [[1]] : undefined)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it.each([
    { reason: 'cancelled', cause: 'cancelled', source: 'manual' },
    { reason: 'service_stopped', cause: 'Detection executor stopped', source: 'background' },
    { reason: 'unknown', cause: 'no detailed reason was recorded', source: 'manual' },
  ] as const)('shows no valid $source result and the safe cause after $reason', async ({ reason, cause, source }) => {
    const wrapper = render(); await start(wrapper)
    publish({ source, status: reason === 'cancelled' ? 'cancelled' : 'failed', reason, samples: [{ ...sample(1, 'partial output', 'failed'), reason }] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe(reason === 'cancelled' ? 'Cancelled' : 'Detection failed')
    expect(wrapper.get('[data-testid="intelligence-failure"]').text()).toContain(cause)
    expect(wrapper.find('[data-testid="intelligence-comparison"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-metrics"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('user stopped')
  })

  it.each([
    'stream_error', 'response_error', 'response_incomplete', 'version_changed', 'stream_read_error',
    'configuration_error', 'test_failed', 'upstream_http_error', 'request_cancelled', 'upstream_cancelled',
    'http_429', 'http_529', 'unrecognized Bearer secret <script>',
  ])('shows safe %s diagnostics in live samples and retained history without replacing sample causes', async reason => {
    const wrapper = render(); await start(wrapper)
    const samples = [
      { ...sample(1, 'partial answer', 'failed'), reason, completion: 'interrupted' },
      { ...sample(2, '', 'failed'), completion: 'interrupted' },
      sample(3, 'valid answer', 'completed'),
    ]
    publish({ samples })
    await flushPromises()
    const reasons = wrapper.findAll('[data-testid="intelligence-sample-reason"]')
    const expected = en.accounts.intelligence.reasons[reason as keyof typeof en.accounts.intelligence.reasons] || en.accounts.intelligence.diagnosticUnavailable
    expect(reasons).toHaveLength(2)
    expect(reasons[0]!.text()).toContain(expected)
    expect(reasons[1]!.text()).toContain(en.accounts.intelligence.diagnosticUnavailable)
    expect(wrapper.get('[data-testid="intelligence-samples"]').text()).toContain('Sample completion status: Not validly completed')
    publish({ version: 2, status: 'failed', reason: 'service_stopped', samples })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-failure"]').text()).toContain(en.accounts.intelligence.reasons.service_stopped)
    expect(wrapper.findAll('[data-testid="intelligence-sample-reason"]').map(row => row.text())).toEqual(reasons.map(row => row.text()))
    await wrapper.setProps({ selectedRound: { ...result, execution: { ...result.execution, status: 'failed', reason }, comparison: { status: 'unknown' } } })
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain(expected)
    expect(wrapper.text()).not.toContain('Bearer secret')
    expect(wrapper.find('script').exists()).toBe(false)
  })

  it('waits for a server conclusion instead of deriving one from completed valid samples', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ status: 'completed', reason: 'timeout', samples: [sample(1, 'valid answer', 'completed')] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe('No valid result obtained')
    expect(wrapper.get('[data-testid="intelligence-failure"]').text()).toContain('timed out')
    expect(wrapper.find('[data-testid="intelligence-comparison"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-metrics"]').exists()).toBe(false)
    expect(wrapper.emitted('saved')).toBeUndefined()
  })

  it('uses the terminal diagnostic when the valid conclusion has no supplemental reason', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ source: 'background', status: 'failed', reason: 'timeout', result: { result, saved: false } })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe('Detection failed')
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain('timed out')
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Match')
    expect(wrapper.get('[data-testid="intelligence-execution-status"]').text()).toContain('Execution failed')
    expect(wrapper.get('[data-testid="intelligence-save-status"]').text()).toContain('Failed to save')
  })
  it('does not label cancelled transport output as an invalid sample', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ samples: [sample(1)] }); await flushPromises()
    publish({ version: 2, status: 'cancelled', reason: 'cancelled', samples: [{ ...sample(1, 'partial', 'failed'), reason: 'cancelled' }] })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-sample-validity"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-failure"]').text()).toContain('cancelled')
    expect(wrapper.find('[data-testid="intelligence-comparison"]').exists()).toBe(false)
  })

  it('uses each saved mismatch action for historical colors and preserves the prediction', async () => {
    const value = account()
    const rounds: LMDetectorResult[] = [undefined, 'block', 'warn'].map((action, index) => ({ ...result, round_id: `mismatch-${index}`, checked_at: `2026-01-0${index + 1}T00:00:00Z`, prediction: 'actual-model', comparison: { status: 'mismatch', ...(action ? { mismatch_action: action as 'block' | 'warn' } : {}) } }))
    value.intelligence_status!.models[0]!.history = rounds
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click')
    for (const round of rounds) {
      const entry = wrapper.get(`[data-round-key="${round.round_id}"]`)
      expect(entry.get('.font-semibold').text()).toBe('Mismatch')
      expect(entry.get('.font-semibold').classes()).toContain('text-red-700')
      await entry.trigger('click')
      expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Mismatch')
      expect(wrapper.get('[data-testid="lm-detector-conclusion"]').classes()).toContain('bg-red-100')
      expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('actual-model')
    }
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('reopens prediction-only history with probabilities and cost, and distinguishes mapped expectations', async () => {
    const value = account()
    const prediction: LMDetectorResult = { engine: 'lm-detector', ...result, round_id: 'prediction', expected_model_id: '', prediction: 'candidate', total_cost: 0.125, checked_at: '2026-01-02T00:00:00Z', execution: { ...result.execution, status: 'completed' }, analysis: { ...result.analysis, candidates: [{ model_id: 'candidate', probability: 0.9, rank: 1, score: 1 }] }, comparison: { status: 'prediction_only' } }
    const mapped: LMDetectorResult = { ...result, round_id: 'mapped', expected_model_id: 'candidate', prediction: 'candidate', response_model: 'self-reported' }
    value.intelligence_status!.models[0]!.history = [prediction, mapped]
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Prediction only')
    const verdict = wrapper.get('[data-testid="intelligence-comparison"] > div > span')
    expect(verdict.classes()).toContain('bg-gray-100')
    expect(verdict.classes()).toContain('dark:bg-gray-800')
    expect(wrapper.get('[data-testid="intelligence-context"]').text()).toContain('model-a')
    expect(wrapper.find('[data-testid="intelligence-ending-reason"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('90%')
    expect(wrapper.get('[data-testid="lm-detector-cost"]').text()).toContain('$0.13')
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click')
    await wrapper.get('[data-round-key="mapped"]').trigger('click')
    const summary = wrapper.get('[data-testid="intelligence-comparison"]').text()
    expect(summary).toContain('Expected fingerprint / Predicted model: candidate')
    expect(summary.match(/candidate/g)).toHaveLength(1)
    expect(summary).toContain('self-reported')
    expect(wrapper.find('[data-testid="intelligence-mapping-warning"]').exists()).toBe(false)
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it('keeps prior records when archive refresh is unavailable and distinguishes an unknown empty history', async () => {
    const value = account()
    const failed = { ...value, intelligence_status: { ...value.intelligence_status!, history_available: false, models: [{ ...value.intelligence_status!.models[0]!, history: [] }] } }
    vi.mocked(getById).mockResolvedValue(failed)
    const wrapper = render(value); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Match')
    await wrapper.setProps({ show: false })
    const empty = render(failed); await flushPromises()
    expect(empty.get('[data-testid="intelligence-overview-empty"]').text()).toContain('temporarily unavailable')
    await empty.get('[data-testid="intelligence-tab-history"]').trigger('click')
    expect(empty.get('[data-testid="intelligence-history-empty"]').text()).toContain('temporarily unavailable')
  })

  it('uses the latest timestamp when append order differs', async () => {
    const value = account()
    value.intelligence_status!.history_count = 1
    value.intelligence_status!.models[0]!.history = [
      { ...result, checked_at: '2026-01-01T00:05:00Z', execution: { ...result.execution, status: 'failed', reason: ["match", "mismatch", "prediction_only"].includes('timeout' || "") ? undefined : 'timeout' }, analysis: { ...result.analysis }, comparison: { status: 'unknown' } },
      { ...result, checked_at: '2026-01-01T00:10:00Z' },
    ]
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Match')
    expect(wrapper.find('[data-testid="intelligence-ending-reason"]').exists()).toBe(false)
  })

  it.each([false, true])('keeps results visible with detection enabled=%s', async enabled => {
    const value = account()
    value.intelligence_status!.enabled = enabled
    Object.assign(value.intelligence_status!.models[0]!, {  paused_reason: 'no_history', history: [{ ...result, execution: { ...result.execution, status: 'completed' }, analysis: { ...result.analysis }, comparison: { status: 'mismatch' } }] })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Mismatch')
    expect(wrapper.get('[data-testid="intelligence-current-status"]').text()).toContain('Idle')
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toBe('Not restricted for degradation')
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click')
    expect(wrapper.findAll('[data-testid="intelligence-history-item"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Mismatch')
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeUndefined()
  })

  it.each(['unsupported_expected_model', 'unsupported_model', 'configuration_conflict', 'model_catalog_unavailable'])('shows %s reason and disables manual sampling', async paused_reason => {
    const value = account(); Object.assign(value.intelligence_status!.models[0]!, { paused_reason, history: [] })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-ineligible"]').text()).not.toBe('Execution failed')
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it('keeps manual sampling disabled after a capability is removed with existing history', async () => {
    const value = account()
    value.intelligence_status!.models[0]!.paused_reason = 'unsupported_model'
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await start(wrapper)
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="intelligence-comparison"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-ineligible"]').text()).toContain('unsupported')
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click')
    expect(wrapper.findAll('[data-testid="intelligence-history-item"]')).toHaveLength(0)
    expect(wrapper.get('[data-testid="intelligence-history-empty"]').text()).toContain('No detection history')
    expect(value.intelligence_status!.models[0]!.history).toEqual([result])
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it('refreshes before attaching to background output without a POST', async () => {
    vi.mocked(getById).mockResolvedValue(liveAccount())
    const wrapper = render()
    expect(observeIntelligence).not.toHaveBeenCalled()
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledWith(1, taskA, expect.any(AbortSignal), expect.any(Function))
    publish({ source: 'background', samples: [sample(1, 'already generated')] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('already generated')
    expect(wrapper.get('[data-testid="intelligence-progress"]').text()).toContain('1/3')
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('shares progress with the yellow tag and finishes manual detection only on terminal snapshot', async () => {
    const value = account()
    const tag = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { accountId: 1, status: value.intelligence_status }, global: { plugins: [i18n()] } })
    const wrapper = render(value)
    await start(wrapper)
    publish({ samples: [sample(1)] })
    await flushPromises()
    await tag.get('[data-testid="intelligence-running"]').trigger('focus')
    await flushPromises()
    const tooltip = new DOMWrapper(document.querySelector('[data-testid="intelligence-tip"]')!)
    expect(tooltip.get('[data-testid="intelligence-running-progress"]').text().replace(/\s/g, '')).toContain('1/3')
    await wrapper.get('[data-testid="intelligence-start"]').trigger('click')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    publish({ version: 2, status: 'completed', samples: [sample(1, '<script>answer</script>', 'completed')], result: { result, saved: true }, saved: true })
    publish({ version: 3, samples: [sample(1, 'late')] })
    finish(); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('<script>answer</script>')
    expect(wrapper.find('script').exists()).toBe(false)
    expect(wrapper.emitted('saved')).toEqual([[1]])
    expect(wrapper.get('[data-testid="intelligence-context"]').text()).toContain('model-a')
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Match')
    expect(wrapper.get('[data-testid="intelligence-metric-tokens"]').text()).toContain('12 / 34')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('90%')
    expect(tag.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeUndefined()
  })
  it.each(['close', 'unmount'])('keeps the task running through %s and restores it on reopen', async action => {
    const wrapper = render()
    await start(wrapper)
    publish({ samples: [sample(2, 'partial')] })
    await flushPromises()
    const previousSignal = signal; const previousEvent = event
    if (action === 'close') await wrapper.get('[data-testid="close"]').trigger('click')
    wrapper.unmount()
    expect(previousSignal.aborted).toBe(true)
    expect(intelligenceRun(1, account().intelligence_status!.models[0])?.taskId).toBe(taskA)
    finish(); await flushPromises()
    expect(intelligenceRun(1, account().intelligence_status!.models[0])?.taskId).toBe(taskA)
    vi.mocked(getById).mockResolvedValue(liveAccount())
    const reopened = render()
    await flushPromises()
    publish({ version: 5, samples: [sample(2, 'partial continued')] })
    previousEvent({ event: 'snapshot', data: snapshot({ version: 9, status: 'completed', result: { result, saved: true }, saved: true }) })
    await flushPromises()
    expect(reopened.findAll('[data-testid="intelligence-answer"]')[1]!.text()).toBe('partial continued')
    expect(reopened.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it.each((['manual', 'background'] as const).flatMap(source => (['route', 'removed', 'unsupported'] as const).map(change => ({ source, change }))))('keeps the original $source task and identity after current target $change changes', async ({ source, change }) => {
    const value = source === 'background' ? liveAccount() : account()
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    if (source === 'manual') await start(wrapper)
    else await flushPromises()
    publish({ source, expected_model_id: 'original-fingerprint', samples: [sample(1, 'original task output')] })
    await flushPromises()
    const originalSignal = signal
    const changed = account()
    if (change === 'removed') changed.intelligence_status!.models = []
    else Object.assign(changed.intelligence_status!.models[0]!, change === 'route' ? { model: 'new-route', expected_model_id: 'new-fingerprint' } : { paused_reason: 'unsupported_model' })
    vi.mocked(getById).mockResolvedValue(changed)
    await wrapper.setProps({ account: changed })
    await flushPromises()
    expect(originalSignal.aborted).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('original task output')
    expect(wrapper.attributes('title')).toBe('Detection details')
    expect(wrapper.get('[data-testid="intelligence-context"]').text()).toContain('model-a')
    expect(wrapper.get('[data-testid="intelligence-task-identity"]').text()).toContain('routed-a')
    expect(wrapper.get('[data-testid="intelligence-task-identity"]').text()).toContain('original-fingerprint')
    expect(wrapper.get('[data-testid="intelligence-task-identity"]').text()).not.toContain('new-fingerprint')
    const originalResult = { ...result, expected_model_id: 'original-fingerprint', upstream_model: 'routed-a' }
    publish({ source, version: 2, expected_model_id: 'original-fingerprint', status: 'completed', result: { result: originalResult, saved: true }, saved: true, samples: [sample(1, 'original completed output', 'completed')] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('original-fingerprint')
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).not.toContain('new-fingerprint')
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('original completed output')
    expect(wrapper.find('[data-testid="intelligence-save-status"]').exists()).toBe(false)
    expect(testIntelligence).toHaveBeenCalledTimes(source === 'manual' ? 1 : 0)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
  })
  it('accepts the original admission snapshot after routing changes before the first frame', async () => {
    const wrapper = render(); await start(wrapper)
    const admissionEvent = event
    const changed = account()
    changed.intelligence_status!.models[0]!.model = 'new-route'
    vi.mocked(getById).mockResolvedValue(changed)
    await wrapper.setProps({ account: changed })
    admissionEvent({ event: 'snapshot', data: snapshot({ samples: [sample(1, 'original admission')] }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('original admission')
    expect(wrapper.get('[data-testid="intelligence-task-identity"]').text()).toContain('routed-a')
    expect(observeIntelligence).toHaveBeenCalledWith(1, taskA, expect.any(AbortSignal), expect.any(Function))
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it.each([false, true])('adopts the server-admitted route when the client projection is updated=%s', async updatedProjection => {
    const original = account()
    const resolved = account()
    Object.assign(resolved.intelligence_status!.models[0]!, { model: 'server-route', expected_model_id: 'server-fingerprint' })
    const wrapper = render(original); await start(wrapper)
    const admissionEvent = event
    if (updatedProjection) await wrapper.setProps({ account: resolved })
    vi.mocked(getById).mockResolvedValue(resolved)
    admissionEvent({ event: 'snapshot', data: snapshot({ upstream_model: 'server-route', expected_model_id: 'server-fingerprint', samples: [sample(1, 'accepted on server route')] }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-task-identity"]').text()).toContain('server-route')
    expect(wrapper.get('[data-testid="intelligence-task-identity"]').text()).toContain('server-fingerprint')
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('accepted on server route')
    expect(intelligenceRun(1, original.intelligence_status!.models[0])).toBeUndefined()
    expect(intelligenceRun(1, resolved.intelligence_status!.models[0])?.taskId).toBe(taskA)
    expect(observeIntelligence).toHaveBeenCalledWith(1, taskA, expect.any(AbortSignal), expect.any(Function))
    const conclusion = { ...result, upstream_model: 'server-route', expected_model_id: 'server-fingerprint' }
    publish({ version: 2, upstream_model: 'server-route', expected_model_id: 'server-fingerprint', status: 'completed', saved: true, result: { result: conclusion, saved: true } })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('server-fingerprint')
    expect(intelligenceRun(1, resolved.intelligence_status!.models[0])).toBeUndefined()
    expect(intelligenceRun(1, original.intelligence_status!.models[0])).toBeUndefined()
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it.each(['hidden', 'unmount'] as const)('resumes the same task after %s and model removal without starting again', async action => {
    const wrapper = render(); await start(wrapper)
    publish({ version: 4, samples: [sample(1, 'before closing')] }); await flushPromises()
    const staleEvent = event
    if (action === 'hidden') await wrapper.setProps({ show: false })
    else wrapper.unmount()
    const removed = account()
    removed.intelligence_status!.models = []
    vi.mocked(getById).mockResolvedValue(removed)
    const reopened = action === 'hidden' ? wrapper : render(removed)
    if (action === 'hidden') await wrapper.setProps({ account: removed, show: true })
    await flushPromises()
    expect(observeIntelligence).toHaveBeenLastCalledWith(1, taskA, expect.any(AbortSignal), expect.any(Function))
    expect(reopened.get('[data-testid="intelligence-answer"]').text()).toBe('before closing')
    publish({ version: 3, samples: [sample(1, 'stale reconnect')] })
    staleEvent({ event: 'snapshot', data: snapshot({ version: 9, status: 'failed' }) })
    await flushPromises()
    expect(reopened.get('[data-testid="intelligence-answer"]').text()).toBe('before closing')
    publish({ version: 5, samples: [sample(1, 'resumed output')] }); await flushPromises()
    expect(reopened.get('[data-testid="intelligence-answer"]').text()).toBe('resumed output')
    expect(reopened.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
  it('ignores browser visibility changes while following the same task', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ samples: [sample(1, 'visible output')] }); await flushPromises()
    const observerSignal = signal
    for (const visibility of ['hidden', 'visible']) {
      vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(visibility as DocumentVisibilityState)
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
    }
    expect(observerSignal.aborted).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('visible output')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    vi.restoreAllMocks()
  })
  it('uses explicit cancel and keeps observing until cancellation is confirmed', async () => {
    const wrapper = render()
    await start(wrapper); publish({ samples: [sample(1, 'partial')] }); await flushPromises()
    await wrapper.get('[data-testid="intelligence-cancel"]').trigger('click')
    expect(cancelIntelligence).toHaveBeenCalledWith(1, taskA)
    expect(signal.aborted).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    publish({ version: 2, status: 'cancelled', reason: 'cancelled', samples: [sample(1, 'partial', 'failed')] })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('partial')
    expect(wrapper.get('[data-testid="intelligence-failure"]').text()).toContain('cancelled')
    expect(wrapper.find('[data-testid="intelligence-cancel"]').exists()).toBe(false)
  })
  it('reconnects a bounded number of times with GET only and preserves running cards', async () => {
    vi.useFakeTimers()
    const wrapper = render()
    await start(wrapper); publish({ samples: [sample(1, 'partial')] })
    vi.mocked(getById).mockResolvedValue(liveAccount())
    vi.mocked(observeIntelligence).mockRejectedValue(new Error('stream_incomplete'))
    finish(); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-connection"]').text()).toContain('reconnecting')
    await vi.advanceTimersByTimeAsync(10_000)
    expect(observeIntelligence).toHaveBeenCalledTimes(3)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('partial')
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="intelligence-connection"]').text()).toContain('may still be running')
    wrapper.unmount()
  })
  it('restores GET confirmation after reconnect exhaustion when explicit cancellation succeeds', async () => {
    vi.useFakeTimers()
    const wrapper = render(); await start(wrapper)
    publish({ samples: [sample(1, 'retained')] })
    vi.mocked(observeIntelligence).mockRejectedValue(new Error('stream_incomplete'))
    finish(); await flushPromises(); await vi.advanceTimersByTimeAsync(10_000)
    expect(observeIntelligence).toHaveBeenCalledTimes(3)
    vi.mocked(getById).mockResolvedValue(liveAccount())
    vi.mocked(observeIntelligence).mockImplementation(async (_id, _task, _signal, callback) => {
      callback({ event: 'snapshot', data: snapshot({ version: 2, status: 'cancelled', reason: 'cancelled', samples: [sample(1, 'retained', 'failed')] }) })
    })
    await wrapper.get('[data-testid="intelligence-cancel"]').trigger('click'); await flushPromises()
    expect(cancelIntelligence).toHaveBeenCalledWith(1, taskA)
    expect(observeIntelligence).toHaveBeenCalledTimes(4)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="intelligence-cancel"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('retained')
    wrapper.unmount()
  })
  it.each([false, undefined])('retains known task ownership when runtime availability is %s until its bounded lease expires', async availability => {
    vi.useFakeTimers()
    const value = account()
    const tag = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { accountId: 1, status: value.intelligence_status }, global: { plugins: [i18n()] } })
    const wrapper = render(value); await start(wrapper)
    publish({ samples: [sample(1, 'retained')] }); await flushPromises()
    const unknown = account()
    unknown.intelligence_status!.runtime_available = availability
    unknown.intelligence_status!.models[0]!.running = false
    vi.mocked(getById).mockResolvedValue(unknown)
    event({ event: 'observation_error', data: { reason: 'observation_unavailable' } })
    finish(); await flushPromises()
    await tag.setProps({ status: unknown.intelligence_status })
    expect(intelligenceRun(1, value.intelligence_status!.models[0])?.taskId).toBe(taskA)
    expect(tag.find('[data-testid="intelligence-running"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="intelligence-connection"]').text()).toContain('may still be running')
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('retained')
    const restoredIdle = account()
    await tag.setProps({ status: restoredIdle.intelligence_status })
    expect(intelligenceRun(1, value.intelligence_status!.models[0])?.taskId).toBe(taskA)
    expect(tag.find('[data-testid="intelligence-running"]').exists()).toBe(true)
    await vi.advanceTimersByTimeAsync(600_001)
    expect(intelligenceRun(1, value.intelligence_status!.models[0])).toBeUndefined()
    expect(tag.find('[data-testid="intelligence-running"]').exists()).toBe(false)
  })
  it('restores a same-version snapshot after reconnect without appending its answer', async () => {
    vi.useFakeTimers()
    const wrapper = render(); await start(wrapper)
    publish({ samples: [sample(1, '完整输出')] }); finish(); await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    publish({ samples: [sample(1, '完整输出')] }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-connection"]').text()).toBe('Live output connected')
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('完整输出')
    expect(observeIntelligence).toHaveBeenCalledTimes(2)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
  it('keeps admission capacity separate from failed detections and history', async () => {
    const wrapper = render(); await start(wrapper)
    event({ event: 'done', data: { saved: false, reason: 'concurrency_full' } })
    finish(); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-start"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Match')
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(wrapper.emitted('saved')).toBeUndefined()
  })
  it('discovers a task after losing the POST response without starting it twice', async () => {
    vi.mocked(testIntelligence).mockRejectedValue(new Error('network'))
    const wrapper = render(); await flushPromises()
    vi.mocked(getById).mockResolvedValue(liveAccount())
    await start(wrapper); await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it.each(['busy', 'already_running'])('attaches on %s admission contention', async reason => {
    vi.mocked(testIntelligence).mockRejectedValue(new Error(reason))
    const wrapper = render(); await flushPromises()
    vi.mocked(getById).mockResolvedValue(liveAccount())
    await start(wrapper); await flushPromises()
    publish({ source: 'background', samples: [sample(1)] }); await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('answer 1')
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
  })
  it('attaches after a busy done envelope without retrying POST', async () => {
    const wrapper = render(); await start(wrapper)
    vi.mocked(getById).mockResolvedValue(liveAccount())
    event({ event: 'result', data: { saved: false, reason: 'busy' } })
    event({ event: 'done', data: { saved: false, reason: 'busy' } })
    finish(); await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    publish({ samples: [sample(1, 'existing task')] }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('existing task')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it('marks truncated full output and preserves it when observation becomes unavailable', async () => {
    vi.useFakeTimers()
    const wrapper = render(); await start(wrapper)
    publish({ samples: [{ ...sample(1, 'bounded'), truncated: true }] }); await flushPromises()
    vi.mocked(getById).mockResolvedValue(liveAccount())
    event({ event: 'observation_error', data: { reason: 'storage_unavailable' } })
    finish(); await flushPromises(); await vi.advanceTimersByTimeAsync(10_000)
    expect(wrapper.get('[data-testid="intelligence-truncated"]').text()).toContain('size limit')
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('bounded')
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
  it('refreshes expired output and shows the confirmed ended task without a detection failure', async () => {
    vi.mocked(getById).mockResolvedValueOnce(liveAccount()).mockResolvedValue(account())
    vi.mocked(observeIntelligence).mockRejectedValue(new Error('task_expired'))
    const wrapper = render(); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-connection"]').text()).toContain('ended')
    expect(getById).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('replaces full versioned snapshots, rejects stale versions and caps cards at five', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ version: 3, total: 5, samples: [sample(1, 'full answer'), sample(4)] }); await flushPromises()
    publish({ version: 3, samples: [sample(1, 'duplicate')] })
    publish({ version: 2, samples: [sample(1, 'old')] }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('full answer')
    expect(wrapper.findAll('[data-testid="intelligence-sample"]')).toHaveLength(4)
    publish({ version: 4, total: 9, samples: [sample(1, 'replacement'), sample(5), sample(6), sample(0), sample(1.5)] }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('replacement')
    expect(wrapper.findAll('[data-testid="intelligence-sample"]')).toHaveLength(5)
    expect(wrapper.get('[data-testid="intelligence-progress"]').text()).toContain('5/5')
  })
  it('shows the actual task alias consistently in its heading and result', async () => {
    const actual = liveAccount()
    actual.intelligence_status!.models[0]!.task_request_model = 'other-alias'
    vi.mocked(getById).mockResolvedValue(actual)
    const wrapper = render(); await flushPromises()
    publish({ request_model: 'other-alias', samples: [sample(1)] }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-context"]').text()).toContain('other-alias')
    expect(wrapper.attributes('title')).toBe('Detection details')
    publish({ version: 2, request_model: 'other-alias', status: 'completed', result: { result: { ...result, request_model: 'other-alias', prediction: 'alias-only' }, saved: true }, saved: true }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('alias-only')
    expect(wrapper.get('[data-testid="intelligence-context"]').text()).toContain('other-alias')
    expect(wrapper.get('[data-testid="intelligence-task-status"]').text()).toBe('Completed')
  })
  it('rejects other task and account frames without advancing the accepted task version', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ version: 3, samples: [sample(1, 'accepted task')] }); await flushPromises()
    publish({ version: 50, account_id: 2, status: 'completed', result: { result, saved: true }, saved: true })
    publish({ version: 50, task_id: 'another-task', status: 'completed', result: { result, saved: true }, saved: true })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('accepted task')
    expect(wrapper.emitted('saved')).toBeUndefined()
    publish({ version: 4, samples: [sample(1, 'accepted next version')] }); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('accepted next version')
  })
  it('starts a new task with its own version sequence and ignores the previous task callbacks', async () => {
    const wrapper = render(); await start(wrapper)
    publish({ version: 7, status: 'completed', result: { result, saved: true }, saved: true }); await flushPromises()
    const previousEvent = event
    await wrapper.get('[data-testid="intelligence-start"]').trigger('click')
    publish({ task_id: 'explicit-restart', version: 1, samples: [sample(1, 'new task output')] }); await flushPromises()
    previousEvent({ event: 'snapshot', data: snapshot({ version: 100, status: 'failed', reason: 'lease_lost' }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-answer"]').text()).toBe('new task output')
    expect(wrapper.find('[data-testid="intelligence-failure"]').exists()).toBe(false)
    expect(intelligenceRun(1, account().intelligence_status!.models[0])?.taskId).toBe('explicit-restart')
    expect(testIntelligence).toHaveBeenCalledTimes(2)
  })
  it('does not let a prior account subscription finish the current runtime', async () => {
    const wrapper = render(); await start(wrapper); publish()
    const oldEvent = event
    const next = { ...account(), id: 2 }
    vi.mocked(getById).mockResolvedValue(next)
    await wrapper.setProps({ account: next }); await start(wrapper)
    publish({ account_id: 2, task_id: 'task-b', samples: [sample(2)] })
    oldEvent({ event: 'snapshot', data: snapshot({ version: 2, status: 'completed' }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress"]').text()).toContain('2/3')
    expect(intelligenceRun(2, next.intelligence_status!.models[0])?.taskId).toBe('task-b')
  })
  it('keeps historical selection and answer DOM independent from live updates and terminal refresh', async () => {
    const value = account()
    const older = { ...result, round_id: 'old', prediction: 'old-prediction', checked_at: '2025-12-01T00:00:00Z' }
    value.intelligence_status!.models[0]!.history.push(older)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    await wrapper.setProps({ selectedRound: older }); await start(wrapper)
    publish({ samples: [sample(1, 'first')] }); await flushPromises()
    const answer = wrapper.get('[data-testid="intelligence-answer"]').element
    answer.scrollTop = 41
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click')
    const completed = { ...result, round_id: 'new', prediction: 'new-prediction' }
    publish({ version: 2, samples: [sample(1, 'first second', 'completed')], status: 'completed', result: { result: completed, saved: true }, saved: true }); await flushPromises()
    expect(signal.aborted).toBe(true)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('old-prediction')
    expect(wrapper.get('[data-testid="intelligence-samples"]').isVisible()).toBe(false)
    await wrapper.get('[data-testid="intelligence-tab-overview"]').trigger('click')
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('new-prediction')
    expect(wrapper.get('[data-testid="intelligence-answer"]').element).toBe(answer)
    expect(answer.scrollTop).toBe(41)
    expect(answer.textContent).toBe('first second')
  })
})

describe('intelligence summary presentation', () => {
  it('opens the latest overview without sampling and keeps an expired selected round explicit', async () => {
    const wrapper = render(); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-tab-overview"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-testid="intelligence-sample"]').exists()).toBe(false)
    const selected = { ...result, round_id: 'selected', prediction: 'selected-prediction' }
    await wrapper.setProps({ selectedRound: selected })
    const empty = account(); empty.intelligence_status!.models[0]!.history = []
    await wrapper.setProps({ account: empty })
    expect(wrapper.get('[data-testid="intelligence-history-empty"]').text()).toContain('No detection history')
    expect(wrapper.get('[data-testid="intelligence-history-missing"]').text()).toContain('no longer')
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('selected-prediction')
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('keydown', { key: 'Home' })
    expect(wrapper.get('[data-testid="intelligence-tab-overview"]').attributes('tabindex')).toBe('0')
    await wrapper.get('[data-testid="intelligence-tab-overview"]').trigger('keydown', { key: 'ArrowRight' })
    expect(wrapper.get('[data-testid="intelligence-tab-history"]').attributes('aria-selected')).toBe('true')
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it.each([[undefined, '$—'], [0, '$0'], [0.000004, '$0.000004'], [0.00000001, '$1e-8']])('renders raw cost %s and three compact metrics', async (cost, expected) => {
    const wrapper = render(); await flushPromises()
    await wrapper.setProps({ selectedRound: { ...result, total_cost: cost as number | undefined } })
    expect(wrapper.get('[data-testid="intelligence-metrics"]').element.children).toHaveLength(3)
    expect(wrapper.get('[data-testid="intelligence-metric-tokens"]').element.closest('details')).not.toBeNull()
    expect(wrapper.get('[data-testid="lm-detector-cost"]').text()).toContain(expected)
    expect(wrapper.get('[data-testid="intelligence-metric-tokens"]').text()).toContain('12 / 34')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('90%')
  })
  it('keeps current policy separate from safe historical diagnostics and returned model metadata', async () => {
    const value = account(); value.intelligence_status!.models[0]!.blocked = true
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    await wrapper.setProps({ selectedRound: { ...result, response_model: '<script>declared</script>', execution: { ...result.execution, status: 'failed', reason: ["match", "mismatch", "prediction_only"].includes('Bearer secret https://private.example' || "") ? undefined : 'Bearer secret https://private.example' }, analysis: { ...result.analysis }, comparison: { status: 'unknown' } } })
    expect(wrapper.get('[data-testid="intelligence-current-status"]').text()).toContain('Idle')
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Execution failed')
    expect(wrapper.get('[data-testid="intelligence-response-model"]').text()).toContain('<script>declared</script>')
    expect(wrapper.text()).not.toContain('Bearer secret')
    expect(wrapper.find('script').exists()).toBe(false)
  })
  it('keeps the historical classification reason out of supplemental diagnostics', async () => {
    const wrapper = render(); await flushPromises()
    await wrapper.setProps({ selectedRound: { ...result, execution: { ...result.execution, reason: ["match", "mismatch", "prediction_only"].includes('match' || "") ? undefined : 'match' }, analysis: { ...result.analysis } } })
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain(en.accounts.intelligence.match)
    expect(wrapper.find('[data-testid="intelligence-ending-reason"]').exists()).toBe(false)
  })

  it('shows a historical ending reason alongside its retained conclusion without exposing unknown bodies', async () => {
    const wrapper = render(); await flushPromises()
    await wrapper.setProps({ selectedRound: { ...result, execution: { ...result.execution, reason: ["match", "mismatch", "prediction_only"].includes('http_529_retry_exhausted' || "") ? undefined : 'http_529_retry_exhausted' }, analysis: { ...result.analysis, valid_samples: 1 } } })
    expect(wrapper.get('[data-testid="intelligence-comparison"]').text()).toContain('Match')
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain('overloaded (HTTP 529); retry limit exhausted.')
    await wrapper.setProps({ selectedRound: { ...result, execution: { ...result.execution, reason: ["match", "mismatch", "prediction_only"].includes('http_429_retry_exhausted Bearer secret upstream body' || "") ? undefined : 'http_429_retry_exhausted Bearer secret upstream body' }, analysis: { ...result.analysis } } })
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain(en.accounts.intelligence.diagnosticUnavailable)
    expect(wrapper.text()).not.toContain('Bearer secret')
    expect(wrapper.text()).not.toContain('after 3 retries')
  })

  it('ranks candidates, retains the expected model and expands technical details', async () => {
    const wrapper = render(); await flushPromises()
    const candidates = Array.from({ length: 17 }, (_, index) => ({ model_id: index === 16 ? 'model-a' : `candidate-${index}`, rank: index + 1, score: 17 - index, probability: index < 2 ? 0.9 : index === 16 ? 0 : 0.8 - index / 100 }))
    await wrapper.setProps({ selectedRound: { ...result, round_id: 'round-17', analysis: { ...result.analysis, candidates }, source: { bank_hash: 'full-bank-hash' } } })
    const rows = () => wrapper.findAll('[data-testid="intelligence-candidate-row"]')
    expect(rows()).toHaveLength(4)
    expect(rows()[0]!.text()).toContain('candidate-0')
    expect(rows()[3]!.text()).toContain('model-a')
    expect(wrapper.get('[data-testid="lm-detector-source"]').attributes('open')).toBeUndefined()
    expect(wrapper.get('[data-testid="lm-detector-source"]').text()).toContain('full-bank-hash')
    await wrapper.get('[data-testid="intelligence-expand-candidates"]').trigger('click')
    expect(rows()).toHaveLength(17)
    await wrapper.get('[data-testid="intelligence-expand-candidates"]').trigger('click')
    expect(rows()).toHaveLength(4)
  })
  it('manually detects disabled models and retains their history and real mode', async () => {
    const value = account()
    value.intelligence_status!.models[0]!.mode = 'disabled'
    value.intelligence_status!.models[0]!.paused_reason = 'model_disabled'
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await start(wrapper)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(value.intelligence_status!.models[0]!.mode).toBe('disabled')
    expect(value.intelligence_status!.models[0]!.history).toHaveLength(1)
  })
  it.each([
    { schedulable: false, paused_reason: undefined },
    { schedulable: true, paused_reason: 'unschedulable' },
    { schedulable: false, paused_reason: 'unschedulable' },
  ])('allows explicit manual detection with scheduling state $schedulable / $paused_reason', async ({ schedulable, paused_reason }) => {
    const value = account()
    value.schedulable = schedulable
    value.intelligence_status!.models[0]!.paused_reason = paused_reason
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await flushPromises()
    expect(testIntelligence).not.toHaveBeenCalled()
    await start(wrapper)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(testIntelligence).toHaveBeenCalledWith(1, 'model-a', expect.any(AbortSignal), expect.any(Function), 'routed-a')
  })
  it.each(['disabled', 'global', 'account', 'invalid', 'unsupported', 'compact', 'rule'])('checks manual %s eligibility independently of scheduling', async kind => {
    const value = account()
    value.schedulable = false
    value.intelligence_status!.models[0]!.paused_reason = 'unschedulable'
    if (kind === 'disabled') value.intelligence_status!.enabled = false
    if (kind === 'global') value.intelligence_status!.global_enabled = false
    if (kind === 'account') value.intelligence_status!.mode = 'disabled'
    if (kind === 'invalid') value.intelligence_status!.mode_valid = false
    if (kind === 'unsupported') value.intelligence_status!.applicable = false
    if (kind === 'compact') value.intelligence_status!.models[0]!.require_compact = true
    if (kind === 'rule') value.intelligence_status!.models[0]!.paused_reason = 'unsupported_expected_model'
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value); await start(wrapper)
    if (['disabled', 'global', 'account'].includes(kind)) {
      expect(testIntelligence).toHaveBeenCalledWith(1, 'model-a', expect.any(AbortSignal), expect.any(Function), 'routed-a')
    } else {
      expect(testIntelligence).not.toHaveBeenCalled()
    }
  })
})

describe('linked result detection actions and model relationship', () => {
  function linkedAccount(configValid = true) {
    const value = account()
    const native: LMDetectorResult = { ...result, round_id: 'source-result', request_model: 'source-A', upstream_model: 'source-route', prediction: 'detected-source', comparison: { status: 'mismatch' }, policy: { applied: false, reason: 'disabled' } }
    Object.assign(value.intelligence_status!, { enabled: false, global_enabled: false, mode: 'disabled' })
    const linked = { group_id: 'group', request_model: 'source-A', upstream_model: 'source-route', is_member: true, blocked: false, paused_reason: 'disabled', latest_available: true, latest_attempt_available: true, latest_attempt: native,
      period: { group_id: 'group', task_id: taskA, request_model: 'source-A', upstream_model: 'source-route', trigger_request_model: 'trigger-C', source: 'manual' as const, status: 'completed' as const, config_valid: configValid, started_at: '', next_allowed_at: new Date(Date.now() + 60000).toISOString() } }
    value.intelligence_status!.models[0]!.mode = undefined
    value.intelligence_status!.models[0]!.linked_sources = [linked]
    value.intelligence_status!.models.push({ request_model: 'source-A', model: 'source-route', mode: 'disabled', paused_reason: 'disabled', blocked: false, history: [native], latest_attempt: native, linked_sources: [linked] })
    const full = snapshot({ request_model: 'source-A', upstream_model: 'source-route', linked_group_id: 'group', linked_request_model: 'model-a', trigger_request_model: 'trigger-C', status: 'completed', version: 2, result: { result: native, saved: false }, reused: true, next_allowed_at: linked.period.next_allowed_at })
    return { value, native, full }
  }

  it.each([true, false])('shares pending member admission only for a verified source, valid=%s', async valid => {
    const { value } = linkedAccount()
    const linked = value.intelligence_status!.models[0]!.linked_sources![0]!
    if (!valid) value.intelligence_status!.models.push({ ...value.intelligence_status!.models[1]! })
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await start(wrapper)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(intelligenceRunForLinkedSource(1, linked)?.pending).toBe(valid ? true : undefined)
    event({ event: 'done', data: { reason: 'concurrency_full', saved: false } })
    await flushPromises()
    expect(intelligenceRunForLinkedSource(1, linked)).toBeUndefined()
  })

  function restrictionAccount(ownBlocked = false, sharedBlocked = true) {
    const fixture = linkedAccount()
    const primary = fixture.value.intelligence_status!.models[0]!
    const origin = fixture.value.intelligence_status!.models[1]!
    const shared = { ...primary.linked_sources![0]!, period: { ...primary.linked_sources![0]!.period! }, blocked: sharedBlocked, cooldown_until: '2099-02-01T00:00:00Z', cooldown_reason: 'intelligence_degraded' }
    Object.assign(primary, { blocked: ownBlocked, cooldown_until: '2099-01-01T00:00:00Z', cooldown_reason: 'intelligence_degraded', linked_sources: [shared] })
    Object.assign(origin, { blocked: sharedBlocked, cooldown_until: shared.cooldown_until, linked_sources: [{ ...shared, period: { ...shared.period } }] })
    fixture.native.comparison.status = 'match'
    fixture.native.prediction = fixture.native.request_model
    return { ...fixture, primary, origin, shared }
  }

  it.each((['overview', 'history'] as const).flatMap(tab => [
    { tab, ownBlocked: false, sharedBlocked: true, laterOwn: false },
    { tab, ownBlocked: true, sharedBlocked: false, laterOwn: false },
    { tab, ownBlocked: true, sharedBlocked: true, laterOwn: false },
    { tab, ownBlocked: true, sharedBlocked: true, laterOwn: true },
    { tab, ownBlocked: false, sharedBlocked: false, laterOwn: false },
  ]))('keeps the effective member restriction in $tab, own=$ownBlocked, shared=$sharedBlocked, later own=$laterOwn', async ({ tab, ownBlocked, sharedBlocked, laterOwn }) => {
    const { value, native, primary, shared } = restrictionAccount(ownBlocked, sharedBlocked)
    if (laterOwn) primary.cooldown_until = '2099-03-01T00:00:00Z'
    const before = structuredClone(value)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    if (tab === 'history') { await wrapper.setProps({ selectedRound: native }); await flushPromises() }
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Match')
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'source-A', upstream_model: 'source-route', policy: { applied: false, reason: 'disabled' } })
    const restricted = ownBlocked || sharedBlocked
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(restricted)
    const restriction = wrapper.get('[data-testid="intelligence-restriction"]').text()
    if (restricted) {
      const until = ownBlocked && (!sharedBlocked || laterOwn) ? primary.cooldown_until! : shared.cooldown_until
      expect(restriction).toContain(new Date(until).toLocaleString('en'))
      expect(wrapper.get('[data-testid="intelligence-active-restriction"]').text()).toBe(restriction)
    } else expect(restriction).toBe(en.accounts.intelligence.notDegradedRestricted)
    expect(value).toEqual(before)
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it.each((['overview', 'history'] as const).flatMap(tab => ['member-period', 'source-period', 'conflict', 'wrong-route', 'missing-current-ref'].flatMap(changed => [false, true].map(ownBlocked => ({ tab, changed, ownBlocked })))))('keeps the current member restriction in $tab when $changed changes, own=$ownBlocked', async ({ tab, changed, ownBlocked }) => {
    const { value, native, primary, origin, shared } = restrictionAccount(ownBlocked)
    if (changed === 'member-period') shared.period.config_valid = false
    if (changed === 'source-period') origin.linked_sources![0]!.period!.config_valid = false
    if (changed === 'conflict') primary.linked_sources!.push({ ...shared, group_id: 'conflicting-group' })
    if (changed === 'wrong-route') shared.upstream_model = 'other-source-route'
    if (changed === 'missing-current-ref') {
      primary.linked_sources = []
      value.intelligence_status!.models.push({ ...primary, model: 'other-member-route', linked_sources: [shared] })
    }
    const before = structuredClone(value)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    if (tab === 'history') { await wrapper.setProps({ selectedRound: native }); await flushPromises() }
    const sharedBlocked = changed === 'member-period' || changed === 'source-period'
    const until = sharedBlocked ? shared.cooldown_until : ownBlocked ? primary.cooldown_until : undefined
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(!!until)
    const restriction = wrapper.get('[data-testid="intelligence-restriction"]').text()
    if (until) expect(restriction).toContain(new Date(until).toLocaleString('en'))
    else expect(restriction).toBe(en.accounts.intelligence.notDegradedRestricted)
    expect(value).toEqual(before)
  })

  it.each([
    { currentBlocked: false, sharedBlocked: false, olderBlocked: true },
    { currentBlocked: true, sharedBlocked: false, olderBlocked: false },
    { currentBlocked: false, sharedBlocked: true, olderBlocked: false },
  ])('keeps the selected old member route policy, current=$currentBlocked, shared=$sharedBlocked, old=$olderBlocked', async ({ currentBlocked, sharedBlocked, olderBlocked }) => {
    const { value, primary } = restrictionAccount(currentBlocked, sharedBlocked)
    const older: LMDetectorResult = { ...result, round_id: 'old-member-route', upstream_model: 'old-member-route', checked_at: '2025-01-01T00:00:00Z' }
    const until = '2099-04-01T00:00:00Z'
    value.intelligence_status!.models.push({ ...primary, model: older.upstream_model, history: [older], latest_attempt: older, linked_sources: [], paused_reason: 'configuration_changed', blocked: olderBlocked, cooldown_until: until })
    const before = structuredClone(value)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await wrapper.setProps({ selectedRound: older }); await flushPromises()
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'model-a', upstream_model: 'old-member-route' })
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(olderBlocked)
    const restriction = wrapper.get('[data-testid="intelligence-restriction"]').text()
    if (olderBlocked) expect(restriction).toContain(new Date(until).toLocaleString('en'))
    else expect(restriction).toBe(en.accounts.intelligence.notDegradedRestricted)
    expect(value).toEqual(before)
  })

  it.each([false, true])('keeps the selected old source route outside the current shared restriction, native member=%s', async ownBlocked => {
    const { value, native, primary, origin } = restrictionAccount(ownBlocked, true)
    const older: LMDetectorResult = { ...native, round_id: 'old-source-route', upstream_model: 'old-source-route', checked_at: '2025-01-01T00:00:00Z' }
    value.intelligence_status!.models.push({ ...origin, model: older.upstream_model, history: [older], latest_attempt: older, linked_sources: [], paused_reason: 'configuration_changed', blocked: false })
    const before = structuredClone(value)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await wrapper.setProps({ selectedRound: older }); await flushPromises()
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'source-A', upstream_model: 'old-source-route' })
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(ownBlocked)
    const restriction = wrapper.get('[data-testid="intelligence-restriction"]').text()
    if (ownBlocked) expect(restriction).toContain(new Date(primary.cooldown_until!).toLocaleString('en'))
    else expect(restriction).toBe(en.accounts.intelligence.notDegradedRestricted)
    expect(value).toEqual(before)
  })

  it('keeps the current member route under its shared restriction when selecting its own matching record', async () => {
    const { value, primary, shared } = restrictionAccount()
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await wrapper.setProps({ selectedRound: primary.history[0] }); await flushPromises()
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'model-a', upstream_model: 'routed-a' })
    expect(wrapper.get('[data-testid="intelligence-active-restriction"]').text()).toContain(new Date(shared.cooldown_until).toLocaleString('en'))
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toContain(new Date(shared.cooldown_until).toLocaleString('en'))
  })

  it('keeps source history and current restrictions separate after restoring inheritance', async () => {
    const { value, native, origin } = restrictionAccount(false, false)
    value.intelligence_status!.global_enabled = true
    const older: LMDetectorResult = { ...native, round_id: 'old-blocked-round', checked_at: '2025-01-01T00:00:00Z', evidence_key: 'old-evidence', comparison: { status: 'mismatch' }, policy: { applied: true, reason: 'applied' } }
    origin.evidence_key = older.evidence_key
    origin.history = [older, native]
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toEqual(native)

    const inherited = structuredClone(value)
    Object.assign(inherited.intelligence_status!, { enabled: true, mode: 'inherit' })
    for (const model of inherited.intelligence_status!.models) {
      Object.assign(model, { mode: 'observe', paused_reason: 'no_history', latest_attempt: undefined })
      for (const source of model.linked_sources!) {
        Object.assign(source, { paused_reason: 'no_history', latest_attempt: undefined })
        source.period!.config_valid = false
      }
    }
    inherited.intelligence_status!.models[1]!.evidence_key = 'current-evidence'
    const before = structuredClone(inherited)
    vi.mocked(getById).mockResolvedValue(inherited)
    await wrapper.setProps({ account: inherited }); await flushPromises()
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toEqual(native)
    expect(wrapper.find('[data-testid="intelligence-current-result"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(false)

    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click')
    const history = wrapper.findAll('[data-testid="intelligence-history-item"]')
    expect(history).toHaveLength(3)
    await history.at(-1)!.trigger('click')
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('Mismatch')
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toEqual(older)
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toBe(en.accounts.intelligence.notDegradedRestricted)
    expect(inherited).toEqual(before)
  })

  it.each(['overview', 'history'] as const)('keeps the member unrestricted in %s when only the source native model is blocked', async tab => {
    const { value, native, origin } = restrictionAccount(false, false)
    origin.blocked = true
    origin.linked_sources![0]!.blocked = true
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await flushPromises()
    if (tab === 'history') { await wrapper.setProps({ selectedRound: native }); await flushPromises() }
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toBe(en.accounts.intelligence.notDegradedRestricted)
  })

  it.each(['overview', 'history'] as const)('keeps the source unrestricted in %s when only another member has a projected reference', async tab => {
    const { value, native, origin } = restrictionAccount(false, true)
    origin.blocked = false
    origin.linked_sources = []; origin.history = []; origin.latest_attempt = undefined
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await wrapper.setProps({ requestModel: 'source-A' }); await flushPromises()
    if (tab === 'history') { await wrapper.setProps({ selectedRound: native }); await flushPromises() }
    expect(wrapper.find('[data-testid="intelligence-overview-empty"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain(en.accounts.intelligence.pending)
    expect(wrapper.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'source-A', upstream_model: 'source-route' })
    expect(wrapper.find('[data-testid="intelligence-active-restriction"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-restriction"]').text()).toBe(en.accounts.intelligence.notDegradedRestricted)
    expect(origin.history).toEqual([])
    expect(origin.latest_attempt).toBeUndefined()
    expect(origin.linked_sources).toEqual([])
    expect(origin.blocked).toBe(false)
    expect(value.intelligence_status!.models[0]!.linked_sources![0]!.blocked).toBe(true)
  })

  it.each(['overview', 'history'] as const)('posts the current member from %s while the completed source period remains valid', async tab => {
    const { value, native, full } = linkedAccount()
    vi.mocked(getById).mockResolvedValue(value)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: full }) })
    const wrapper = render(value)
    await wrapper.setProps({ initialSnapshot: full }); await flushPromises()
    if (tab === 'history') await wrapper.setProps({ selectedRound: native })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-start"]').text()).toBe(en.accounts.intelligence.restart)
    expect(wrapper.get<HTMLButtonElement>('[data-testid="intelligence-start"]').element.disabled).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-linked-summary"]').text()).toBe('trigger-Csource-A')
    expect(wrapper.get('[data-testid="intelligence-linked-summary"]').findAll('p')).toHaveLength(0)
    await wrapper.get('[data-testid="intelligence-start"]').trigger('click'); await flushPromises()
    expect(testIntelligence).toHaveBeenCalledWith(1, 'model-a', expect.any(AbortSignal), expect.any(Function), 'routed-a')
    expect(wrapper.get('[data-testid="intelligence-tab-overview"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="intelligence-model-context"]').text()).toBe('source-A')
    expect(wrapper.text()).toContain('detected-source')
    expect(wrapper.get('[data-testid="intelligence-linked-models"]').text()).toBe('trigger-Csource-A')
  })

  it.each(['model-a', undefined])('shows a new admitted result independently of the old invalid period, trigger=%s', async trigger => {
    const { value, full } = linkedAccount(false)
    vi.mocked(getById).mockResolvedValue(value)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: { ...full, task_id: `${taskA}-new`, reused: false, trigger_request_model: trigger } }) })
    const wrapper = render(value); await flushPromises(); await start(wrapper); await flushPromises()
    expect(testIntelligence).toHaveBeenCalledWith(1, 'model-a', expect.any(AbortSignal), expect.any(Function), 'routed-a')
    expect(wrapper.text()).toContain('detected-source')
    expect(wrapper.find('[data-testid="intelligence-no-conclusion"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-linked-models"]').text()).toBe('model-asource-A')
    expect(wrapper.get('[data-testid="intelligence-linked-models"] [role="img"]').attributes('aria-label')).not.toContain('trigger-C')
    const info = wrapper.get('[data-testid="intelligence-linked-info"]')
    expect(document.getElementById(info.attributes('aria-controls'))!.textContent).not.toContain('trigger-C')
  })

  it.each([true, false])('reacts to same-task configuration validity while history remains independent, initial=%s', async initiallyValid => {
    const { value, full } = linkedAccount(initiallyValid)
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = render(value)
    await wrapper.setProps({ initialSnapshot: full }); await flushPromises()
    if (initiallyValid) expect(wrapper.text()).toContain('detected-source')
    else expect(wrapper.findComponent(IntelligenceResultView).exists()).toBe(false)
    const invalid = structuredClone(value)
    invalid.intelligence_status!.models.forEach(model => model.linked_sources!.forEach(source => { source.period!.config_valid = false }))
    await wrapper.setProps({ account: invalid }); await flushPromises()
    expect(wrapper.findComponent(IntelligenceResultView).exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-no-conclusion"]').exists()).toBe(true)
    await wrapper.get('[data-testid="intelligence-tab-history"]').trigger('click'); await flushPromises()
    expect(wrapper.findComponent(IntelligenceResultView).exists()).toBe(true)
    await wrapper.get('[data-testid="intelligence-tab-overview"]').trigger('click')
    const valid = structuredClone(value)
    valid.intelligence_status!.models.forEach(model => model.linked_sources!.forEach(source => { source.period!.config_valid = true }))
    await wrapper.setProps({ account: valid }); await flushPromises()
    expect(wrapper.text()).toContain('detected-source')
    expect(wrapper.find('[data-testid="intelligence-no-conclusion"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-ending-reason"]').exists()).toBe(false)
  })

  it('opens accessible linked information and closes only that information with the first Escape', async () => {
    const { value, full } = linkedAccount()
    vi.mocked(getById).mockResolvedValue(value)
    const wrapper = mount(AccountIntelligenceTestModal, { attachTo: document.body, props: { show: true, account: value, requestModel: 'model-a', initialSnapshot: full }, global: { plugins: [i18n()] } })
    await flushPromises()
    const body = new DOMWrapper(document.body)
    const info = body.get<HTMLButtonElement>('[data-testid="intelligence-linked-info"]')
    info.element.focus(); await info.trigger('click'); await flushPromises()
    const popup = document.getElementById(info.attributes('aria-controls'))!
    expect(info.attributes('aria-expanded')).toBe('true')
    expect(info.attributes('aria-label')).toBe('View linked information for source-A')
    expect(popup.textContent).toContain('Automatic detection is disabled.')
    expect(popup.textContent).toContain('Next detection:')
    expect(wrapper.getComponent(BaseDialog).props('closeOnEscape')).toBe(false)
    await info.trigger('keydown', { key: 'Escape' }); await flushPromises()
    expect(info.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(info.element)
    expect(wrapper.emitted('close')).toBeUndefined()
    await info.trigger('keydown', { key: 'Escape' }); await flushPromises()
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
})
