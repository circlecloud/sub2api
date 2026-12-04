import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { defineComponent, nextTick, provide, ref } from 'vue'
import AccountIntelligenceStatus from '../AccountIntelligenceStatus.vue'
import IntelligenceTip from '../IntelligenceTip.vue'
import IntelligenceProgressSummary from '../IntelligenceProgressSummary.vue'
import { createIntelligenceTip, intelligenceTipKey } from '@/composables/useIntelligenceTip'
import zh from '@/i18n/locales/zh/admin/accounts'
import { beginIntelligenceRun, intelligenceRun } from '@/utils/intelligenceRuntime'
import * as intelligenceRuntime from '@/utils/intelligenceRuntime'
import { intelligenceModelLatest, preserveIntelligenceHistory } from '@/utils/intelligenceHistory'
import { getById, observeIntelligence, cancelIntelligence, testIntelligence } from '@/api/admin/accounts'
import type { Account, IntelligenceLinkedSource, IntelligenceModelStatus, LMDetectorResult, IntelligenceStatus, IntelligenceTestEvent, IntelligenceTaskSnapshot } from '@/types'

vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
vi.mock('@/api/admin/accounts', () => ({ getById: vi.fn(), observeIntelligence: vi.fn(), cancelIntelligence: vi.fn(), testIntelligence: vi.fn() }))
const wrappers: Array<ReturnType<typeof mount>> = []
beforeEach(() => vi.resetAllMocks())
afterEach(() => { wrappers.forEach(wrapper => wrapper.unmount()); wrappers.length = 0; document.body.innerHTML = ''; vi.useRealTimers() })
type Outcome = LMDetectorResult['comparison']['status'] | ''
const result = (verdict: Outcome = 'match'): LMDetectorResult => ({ engine: 'lm-detector', round_id: 'round', checked_at: '2026-01-01T00:00:00Z', request_model: 'alias', upstream_model: 'upstream', execution: { status: verdict ? 'completed' : 'failed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: null }, comparison: { status: verdict || 'unknown' }, policy: { applied: false }, source: {} })
const rounds = (...verdicts: Outcome[]) => verdicts.map((verdict, index) => ({ ...result(verdict), round_id: `round-${index}`, checked_at: new Date(1000 * (index + 1)).toISOString() }))
const model = (history: LMDetectorResult[] = []): IntelligenceModelStatus => ({ request_model: 'alias', model: 'upstream',   blocked: false, history })
const status = (models = [model()]): IntelligenceStatus => ({ engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, mode: 'inherit', mode_valid: true, models })
const plugins = () => [createI18n({ legacy: false, locale: 'zh', messages: { zh: { admin: zh } } })]
const render = (value = status(), accountId = 101) => {
  const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId }, global: { plugins: plugins() } })
  wrappers.push(wrapper); return wrapper
}
const panel = () => document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
const click = async (id: string) => { panel().querySelector<HTMLButtonElement>(`[data-testid="${id}"]`)!.click(); await flushPromises() }
const task = (id: number, overrides: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', task_id: `task-${id}`, version: 1, source: 'manual', account_id: id, request_model: 'alias', upstream_model: 'upstream', expected_model_id: 'alias', mode: 'observe', total: 3, status: 'running', samples: [], saved: false, started_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:10Z', ...overrides })

describe('shared intelligence tip', () => {
  it.each([
    { comparison: 'match', blocked: false, scheduling_state: 'normal', expected: '正常', color: 'emerald', running: false },
    { comparison: 'mismatch', blocked: false, scheduling_state: 'observation', expected: '降智', color: 'yellow', running: false },
    { comparison: 'mismatch', blocked: true, scheduling_state: 'blocked', expected: '阻断', color: 'red', running: false },
    { comparison: 'match', blocked: true, scheduling_state: 'blocked', expected: '阻断', color: 'red', running: false },
    { comparison: 'match', blocked: false, scheduling_state: 'normal', expected: '正常', color: 'emerald', running: true },
    { comparison: 'mismatch', blocked: true, scheduling_state: 'blocked', expected: '阻断', color: 'red', running: true },
  ] as const)('shows the latest scorable partial detection as $expected after a failed attempt while blocked=$blocked and running=$running', async ({ comparison, blocked, scheduling_state, expected, color, running }) => {
    const latest: LMDetectorResult = { ...result(comparison), round_id: 'published', expected_model_id: 'alias', prediction: comparison === 'match' ? 'alias' : 'detected', execution: { ...result().execution, status: 'cancelled', completed_samples: 1 }, analysis: { ...result().analysis, status: 'partial', calibrated: false, valid_samples: 1, probability: 0.4 }, policy: { applied: false, reason: 'observe_only' } }
    const failed = { ...result(''), round_id: 'last-failed-attempt', checked_at: '2026-01-02T00:00:00Z', analysis: { ...result().analysis, status: 'failed', valid_samples: 0 } }
    const value = status([{ ...model([latest, failed]), latest, latest_attempt: failed, blocked, scheduling_state, running, task_id: running ? 'policy-still-running' : undefined }])
    const before = structuredClone(value)
    const wrapper = render(value, 15500)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    const badge = panel().querySelector('[data-testid="intelligence-policy-state"]')!
    expect(badge.textContent).toBe(expected)
    expect([...badge.classList]).toEqual(expect.arrayContaining([`bg-${color}-100`, `text-${color}-700`, `dark:bg-${color}-900/30`, `dark:text-${color}-400`, 'absolute', 'right-0', 'top-0']))
    expect(panel().querySelector('[data-testid="intelligence-current-verdict"]')).toBeNull()
    expect(panel().querySelectorAll('[data-testid="intelligence-policy-state"]')).toHaveLength(1)
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.textContent).toBe(comparison === 'match' ? 'alias' : 'aliasdetected')
    expect(comparison === 'match' ? header.classList : header.children[2]!.classList).toContain(comparison === 'match' ? 'bg-emerald-100' : 'bg-red-100')
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-prediction"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain(`${comparison === 'match' ? '匹配' : '不匹配'}: 1`)
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('执行失败: 1')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(latest.checked_at).toLocaleString('zh'))
    expect(panel().querySelector('[data-field="schedulingState"], [data-field="currentVerdict"], [data-testid="intelligence-terminal-progress"]')).toBeNull()
    expect(value).toEqual(before)
  })

  it('keeps native history and latest attempts readable when policy is unpublished', async () => {
    const latest = { ...result(), evidence_key: 'current-target', prediction: 'alias', policy: { applied: false, reason: 'storage_error' } }
    const attempt = { ...result('mismatch'), prediction: 'unpublished-attempt', checked_at: '2026-01-02T00:00:00Z' }
    const value = status([{ ...model([attempt]), evidence_key: 'current-target', latest, latest_attempt: attempt }])
    expect(intelligenceModelLatest(value, value.models[0])).toBeUndefined()
    const wrapper = render(value, 15501)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('降智')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(attempt.checked_at).toLocaleString('zh'))
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('不匹配: 1')
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
    expect(panel().querySelector('[data-field="models"]')!.children[2]!.textContent).toBe('unpublished-attempt')
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click')
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('不匹配')
    expect(panel().querySelector('[data-field="prediction"]')!.textContent).toContain('unpublished-attempt')
  })

  it('pairs each upstream with its own conclusion and scheduling state', async () => {
    const models = ['normal-route', 'observation-route', 'blocked-route'].map((upstream, index) => {
      const latest = { ...result(index === 0 ? 'match' : 'mismatch'), upstream_model: upstream, prediction: index === 0 ? 'alias' : 'detected' }
      return { ...model([latest]), model: upstream, latest, blocked: index === 2, scheduling_state: index === 2 ? 'blocked' as const : index === 1 ? 'observation' as const : 'normal' as const }
    })
    const value = { ...status(models), history_count: 1 }
    const before = structuredClone(value)
    const wrapper = render(value, 15502)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    expect(rows).toHaveLength(3)
    expect(rows.map(row => row.querySelector('[data-testid="intelligence-policy-state"]')!.textContent)).toEqual(['正常', '降智', '阻断'])
    expect(rows.map(row => row.querySelector('[data-field="models"]')!.textContent)).toEqual(['alias', 'aliasdetected', 'aliasdetected'])
    expect(rows.map(row => row.querySelector('[data-testid="intelligence-scheduling-state"]'))).toEqual([null, null, null])
    for (const [index, row] of rows.entries()) expect(row.textContent).toContain(models[index]!.model)
    expect(panel().querySelectorAll('[data-testid="intelligence-history-summary"]')).toHaveLength(1)
    expect(value).toEqual(before)
  })

  it.each([false, true])('shows aggregate member blocking beside healthy shared evidence with own latest=%s', async hasOwnLatest => {
    const own = { ...result(), prediction: 'alias' }
    const linked = { ...result(), request_model: 'source', upstream_model: 'source-route', prediction: 'source' }
    const source: IntelligenceLinkedSource = { group_id: 'linked', request_model: 'source', upstream_model: 'source-route', is_member: true, blocked: false, scheduling_state: 'normal', latest_available: true, latest_attempt_available: true, latest: linked }
    const blockingSource: IntelligenceLinkedSource = { group_id: 'blocking', request_model: 'blocking-source', upstream_model: 'blocking-route', is_member: false, blocked: true, scheduling_state: 'blocked', latest_available: true, latest_attempt_available: true }
    const wrapper = render(status([{ ...model(), request_model: 'source', model: 'source-route', scheduling_state: 'normal', latest: linked }, { ...model(), blocked: true, scheduling_state: 'blocked', latest: hasOwnLatest ? own : undefined, linked_sources: [source, blockingSource] }]), 15503)
    await wrapper.findAll('[data-testid="intelligence-model-name"]')[1]!.trigger('click')
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    expect(rows).toHaveLength(1)
    expect(rows[0]!.querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    const header = rows[0]!.querySelector('[data-field="models"]')!
    expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', '', 'source'])
    expect(header.children[0]!.classList).toContain('bg-emerald-100')
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
  })

  it.each(['unknown', 'blocked'] as const)('shows the server aggregate %s for several source contributions', async scheduling_state => {
    const sources: IntelligenceLinkedSource[] = (['normal', scheduling_state] as const).map((state, index) => ({ group_id: `source-group-${index}`, request_model: `source-${index}`, upstream_model: `source-route-${index}`, is_member: index === 0, blocked: state === 'blocked', scheduling_state: state, latest_available: state !== 'unknown', latest_attempt_available: true }))
    const wrapper = render(status([{ ...model(), scheduling_state, blocked: scheduling_state === 'blocked', linked_sources: sources }]), 15505)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    expect(rows).toHaveLength(1)
    expect(rows[0]!.querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe(scheduling_state === 'blocked' ? '阻断' : '未知')
    expect(rows[0]!.querySelector('[data-field="models"]')!.textContent).toBe('alias')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')).toBeNull()
  })

  it('pairs linked policy with its source block and honors the own model block for the same target', async () => {
    const linked = { ...result('mismatch'), prediction: 'source-prediction' }
    const source = { group_id: 'own-linked', request_model: 'alias', upstream_model: 'upstream', is_member: false, blocked: false, latest: linked }
    const wrapper = render(status([{ ...model(), blocked: true, scheduling_state: 'blocked', linked_sources: [source] }]), 15504)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelectorAll('[data-testid="intelligence-policy-state"]')).toHaveLength(1)
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    expect(panel().querySelector('[data-field="models"]')!.children[2]!.textContent).toBe('source-prediction')
  })
  it.each(([1, 2] as const).flatMap(samples => (['match', 'mismatch'] as const).map(comparison => ({ samples, comparison }))))('shows $comparison from $samples valid samples when account rate limiting ends the round normally', async ({ samples, comparison }) => {
    const id = 15700 + samples * 2 + Number(comparison === 'mismatch')
    const value = status([{ ...model(), running: true, task_id: `task-${id}` }])
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      callback({ event: 'snapshot', data: task(id) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const round: LMDetectorResult = { ...result(comparison), prediction: comparison === 'match' ? 'alias' : 'detected', execution: { ...result().execution, status: 'completed', completed_samples: samples, reason: 'account_rate_limited' }, analysis: { ...result().analysis, status: 'partial', valid_samples: samples, calibrated: false, probability_status: 'partial_estimated', probability: 0.4 }, policy: { applied: false, reason: 'observe_only' } }
    const refreshed = { id, intelligence_status: status([{ ...model([round]), latest: round, latest_attempt: round }]), rate_limited_at: '2026-01-01T00:00:11Z', rate_limit_reset_at: '2026-01-01T00:01:11Z' } as Account
    const before = structuredClone(refreshed)
    vi.mocked(getById).mockResolvedValue(refreshed)
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-running"]').trigger('click')
    await flushPromises()
    receive({ event: 'snapshot', data: task(id, { version: 2, status: 'completed', saved: true, result: { result: round, saved: true } }) })
    await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe(comparison === 'match' ? '匹配' : '不匹配')
    expect(panel().querySelector('[data-field="tooltipSamples"]')!.textContent).toContain(String(samples))
    expect(panel().querySelector('[data-testid="intelligence-tooltip-confidence"]')!.textContent).toBe('40%')
    expect(panel().querySelector('[data-testid="intelligence-terminal-progress"], [data-field="endingReason"], [data-testid="intelligence-terminal-save-status"]')).toBeNull()
    expect(refreshed).toEqual(before)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![3]).toMatchObject({ status: 'completed', saved: true, result: { result: { execution: { status: 'completed' }, comparison: { status: comparison } } } })
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it.each((['model', 'running'] as const).flatMap(entry => [false, true].map(retained => ({ entry, retained }))))('discards an empty rate-limited round from $entry while retained=$retained', async ({ entry, retained }) => {
    const id = 15600 + Number(retained) + (entry === 'running' ? 2 : 0)
    const latest = { ...result('mismatch'), round_id: 'previous-policy', prediction: 'retained-prediction' }
    const previous = { ...model(retained ? [latest] : []), latest: retained ? latest : undefined, blocked: retained, scheduling_state: retained ? 'blocked' as const : 'normal' as const }
    const value = { ...status([{ ...previous, running: true, task_id: `task-${id}` }]), runtime_available: true }
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      callback({ event: 'snapshot', data: task(id) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const refreshed = { id, intelligence_status: status([previous]), rate_limited_at: '2026-01-01T00:00:11Z', rate_limit_reset_at: '2026-01-01T00:01:11Z' } as Account
    const before = structuredClone(refreshed)
    vi.mocked(getById).mockResolvedValue(refreshed)
    const wrapper = render(value, id)
    await wrapper.get(`[data-testid="${entry === 'model' ? 'intelligence-model-name' : 'intelligence-running'}"]`).trigger('click')
    await flushPromises()
    const snapshot = task(id, { version: 2, status: 'completed', discarded: true, saved: false, samples: [], result: undefined, reason: entry === 'running' ? 'http_429' : 'backend-stop' })
    receive({ event: 'snapshot', data: snapshot })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(item => item.text())).toEqual(retained ? ['×'] : [])
    expect(intelligenceRun(id, value.models[0])).toBeUndefined()
    expect(panel().querySelector('[data-testid="intelligence-terminal-progress"], [data-testid="intelligence-round-verdict"], [data-testid="intelligence-terminal-save-status"], [data-testid="intelligence-running-progress"]')).toBeNull()
    expect(panel().textContent).not.toContain('429')
    expect(panel().textContent).not.toContain(zh.accounts.intelligence.notSaved)
    await wrapper.setProps({ status: status([previous]) })
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('focus')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe(retained ? '阻断' : '未知')
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
    expect(panel().querySelectorAll('[data-testid="intelligence-current-result"]')).toHaveLength(retained ? 1 : 0)
    expect(value.models[0]!.history).toEqual(previous.history)
    expect(value.models[0]!.latest).toEqual(previous.latest)
    expect(value.models[0]!.blocked).toBe(retained)
    expect(refreshed).toEqual(before)
    expect(wrapper.emitted('terminal')?.[0]?.[1]).toBe(refreshed)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![3]).toBeUndefined()
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it.each(['unavailable', 'stale'] as const)('keeps a discarded linked period released after %s refresh and reopening while adopting a new period', async refresh => {
    const id = refresh === 'unavailable' ? 15800 : 15801
    const next = new Date(Date.now() + 60_000).toISOString()
    const latest = { ...result('mismatch'), request_model: 'source', upstream_model: 'source-route', prediction: 'retained-prediction' }
    const source = { group_id: 'discard-linked', request_model: 'source', upstream_model: 'source-route', is_member: true, blocked: true, scheduling_state: 'blocked' as const, latest, paused_reason: 'no_history', period: { group_id: 'discard-linked', task_id: `linked-old-${id}`, request_model: 'source', upstream_model: 'source-route', trigger_request_model: 'member', source: 'manual' as const, status: 'running' as const, started_at: new Date().toISOString(), next_allowed_at: next, config_valid: true } }
    const origin = { ...model([latest]), request_model: 'source', model: 'source-route', latest, blocked: true, scheduling_state: 'blocked' as const, running: true, task_id: source.period.task_id }
    const member = { ...model(), request_model: 'member', model: 'member-route', blocked: true, scheduling_state: 'blocked' as const, running: true, task_id: source.period.task_id, linked_sources: [source] }
    const value = status([origin, member])
    if (refresh === 'unavailable') vi.mocked(getById).mockRejectedValue(new Error('refresh unavailable'))
    else vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const callbacks = new Map<string, (event: IntelligenceTestEvent) => void>()
    const linkedSnapshot = (taskId: string, overrides: Partial<IntelligenceTaskSnapshot> = {}) => task(id, { task_id: taskId, request_model: 'source', upstream_model: 'source-route', linked_group_id: 'discard-linked', linked_request_model: 'member', trigger_request_model: 'member', next_allowed_at: next, ...overrides })
    vi.mocked(observeIntelligence).mockImplementation((_id, taskId, signal, callback) => {
      callbacks.set(taskId, callback)
      callback({ event: 'snapshot', data: linkedSnapshot(taskId) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    const memberName = () => wrapper.findAll('[data-testid="intelligence-model-name"]')[1]!
    await memberName().trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).not.toBeNull()
    callbacks.get(source.period.task_id)!({ event: 'snapshot', data: linkedSnapshot(source.period.task_id, { version: 2, status: 'completed', discarded: true, samples: [], saved: false }) })
    await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-cancel"], [data-testid="intelligence-terminal-progress"], [data-testid="intelligence-terminal-save-status"]')).toBeNull()
    document.body.click(); await nextTick()
    await wrapper.setProps({ status: structuredClone(value) })
    await memberName().trigger('click'); await flushPromises()
    const restart = panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!
    expect(restart.disabled).toBe(false)
    expect(restart.textContent).not.toBe('查看本轮')
    expect(restart.getAttribute('title')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    expect(panel().querySelector('[data-testid="intelligence-cancel"], [data-testid="intelligence-terminal-save-status"]')).toBeNull()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    const replacement = structuredClone(value)
    for (const target of replacement.models) target.task_id = `linked-new-${id}`
    replacement.models[1]!.linked_sources![0]!.period!.task_id = `linked-new-${id}`
    await wrapper.setProps({ status: replacement }); await flushPromises()
    expect(observeIntelligence).toHaveBeenLastCalledWith(id, `linked-new-${id}`, expect.any(AbortSignal), expect.any(Function))
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).not.toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-start"]')).toBeNull()
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, `linked-new-${id}`)
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it.each(['failed', 'completed'] as const)('posts the member action through an existing %s source period and retains its original identity', async state => {
    const id = state === 'failed' ? 5901 : 5902
    const next = new Date(Date.now() + 60_000).toISOString()
    const source = { group_id: 'group', request_model: 'A', upstream_model: 'upstream-A', is_member: true, blocked: true, scheduling_state: 'blocked' as const, paused_reason: 'no_history', latest_available: true, latest_attempt_available: true,
      latest_attempt: { ...result('mismatch'), request_model: 'A', upstream_model: 'upstream-A' },
      period: { group_id: 'group', task_id: 'source-task', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'C', source: 'manual' as const, status: state, started_at: new Date().toISOString(), next_allowed_at: next, config_valid: true } }
    const member: IntelligenceModelStatus = { ...model(), request_model: 'B', model: 'upstream-B', blocked: true, scheduling_state: 'blocked', linked_sources: [source] }
    const value = { ...status([{ ...model(), request_model: 'A', model: 'upstream-A' }, member, { ...model(), request_model: 'C', model: 'upstream-C' }]), runtime_available: true }
    const sourceResult = { ...source.latest_attempt, expected_model_id: 'A', prediction: 'detected-A' }
    const accepted = task(id, { task_id: source.period.task_id, request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'group', linked_request_model: 'B', trigger_request_model: 'C', next_allowed_at: next, status: state, reused: true, result: { saved: false, result: sourceResult } })
    let admission = accepted
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, callback) => { callback({ event: 'snapshot', data: admission }) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      callback({ event: 'snapshot', data: admission })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    expect(wrapper.findAll('[data-testid="intelligence-model-name"]').map(item => item.text())).toEqual(['A', 'B', 'C'])
    expect(wrapper.find('[data-testid="intelligence-linked-source"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]').map(item => item.attributes('aria-label'))).toEqual(['查看来源 A', '查看来源 A'])
    expect(member.latest).toBeUndefined()
    expect(member.history).toEqual([])
    const memberRow = wrapper.findAll('[data-testid="intelligence-model-tag"]')[1]!
    await memberRow.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('阻断')
    expect(panel().querySelector('[data-field="models"]')!.children[2]!.classList).toContain('bg-red-100')
    expect(panel().querySelector('[data-testid="intelligence-view-source"]')).toBeNull()
    expect(source.period).toMatchObject({ trigger_request_model: 'C', request_model: 'A', status: state })
    const restart = panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!
    expect(restart.textContent).toBe('重新检测')
    expect(restart.disabled).toBe(false)
    await click('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, 'B', expect.any(AbortSignal), expect.any(Function), 'upstream-B')
    expect(wrapper.getComponent(IntelligenceProgressSummary).props('initialSnapshot')).toMatchObject({ task_id: 'source-task', request_model: 'A', upstream_model: 'upstream-A', linked_request_model: 'B', trigger_request_model: 'C', status: state, result: { saved: false, result: sourceResult } })
    expect(panel().querySelector('[data-field="models"]')!.textContent).toContain('detected-A')
    expect(panel().querySelector('[data-testid="intelligence-view-source"]')).toBeNull()
    expect(source.period.trigger_request_model).toBe('C')
    expect(source.blocked).toBe(true)
    expect(member.latest).toBeUndefined()
    expect(member.history).toEqual([])
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')?.at(-1)).toEqual(['B', undefined, 'upstream-A', expect.objectContaining({ task_id: 'source-task', trigger_request_model: 'C', linked_request_model: 'B' })])
    source.period.next_allowed_at = new Date(Date.now() - 1000).toISOString()
    await wrapper.setProps({ status: { ...value } })
    await memberRow.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    admission = { ...accepted, task_id: 'next-source-task', reused: false, trigger_request_model: 'B' }
    await click('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledTimes(2)
    expect(testIntelligence).toHaveBeenLastCalledWith(id, 'B', expect.any(AbortSignal), expect.any(Function), 'upstream-B')
    expect(wrapper.getComponent(IntelligenceProgressSummary).props('initialSnapshot')).toMatchObject({ task_id: 'next-source-task', request_model: 'A', linked_request_model: 'B', trigger_request_model: 'B' })
    expect(source.period.trigger_request_model).toBe('C')
    expect(source.blocked).toBe(true)
    expect(member.history).toEqual([])
    await click('intelligence-view-details')
    await memberRow.get('[data-testid="intelligence-linked-chain"]').trigger('click')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'A', upstreamModel: 'upstream-A' })
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')?.at(-1)).toEqual(['A', undefined, 'upstream-A'])
  })
  it.each([
    { available: false, evidence: 'target', age: 1000, retained: true, blocked: true },
    { available: false, evidence: 'different-target', age: 1000, retained: false, blocked: true },
    { available: true, evidence: 'target', age: 1000, retained: false, blocked: false },
    { available: false, evidence: 'target', age: 14 * 86400000, retained: false, blocked: true },
  ])('shows readable new history and only verified cached policy after result reads: %j', async ({ available, evidence, age, retained, blocked }) => {
    const latest = { ...result('mismatch'), round_id: 'cached-policy', checked_at: new Date(Date.now() - age).toISOString(), evidence_key: 'target' }
    const fresh = { ...result(''), round_id: 'fresh-failure', checked_at: new Date().toISOString(), evidence_key: evidence }
    const previous = status([{ ...model([latest]), latest, evidence_key: 'target', blocked: true, scheduling_state: 'blocked' as const, running: true, task_id: 'stale-owner' }])
    const cooldownUntil = new Date(Date.now() + 30000).toISOString()
    const next = { ...status([{ ...model([fresh]), evidence_key: evidence, latest_available: available, latest_attempt_available: false, blocked, scheduling_state: blocked ? 'blocked' : 'unknown', cooldown_until: cooldownUntil }]), runtime_available: false, history_available: true, history_count: 1 }
    const merged = preserveIntelligenceHistory(next, previous)!
    const wrapper = render(merged, 5800)
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').text()).toBe('!')
    expect(wrapper.find('[data-testid="intelligence-current-result"]').exists()).toBe(retained)
    expect(merged.models[0]!.history).toBe(next.models[0]!.history)
    expect(merged.models[0]!.cooldown_until).toBe(cooldownUntil)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    const state = panel().querySelector('[data-testid="intelligence-policy-state"]')!
    expect(state.textContent).toBe(blocked ? '阻断' : '未知')
    expect(state.classList).toContain(blocked ? 'bg-red-100' : 'bg-gray-100')
    expect(panel().querySelector('[data-testid="intelligence-current-verdict"]')?.textContent).toBe(retained ? undefined : '执行失败')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(retained ? latest.checked_at : fresh.checked_at).toLocaleString('zh'))
    expect(intelligenceModelLatest(merged, merged.models[0]) !== undefined).toBe(retained)
  })

  it.each(['match', 'mismatch', 'failed', 'running'] as const)('keeps the saved mismatch alongside a %s attempt with one history slot', async state => {
    const latest = { ...result('mismatch'), round_id: 'policy-round', evidence_key: 'target-v1' }
    const attempt = { ...result(state === 'failed' ? '' : state === 'mismatch' ? 'mismatch' : 'match'), round_id: 'attempt-round', checked_at: '2026-01-02T00:00:00Z', evidence_key: 'target-v1' }
    Object.assign(attempt.analysis, { status: 'partial', calibrated: false, valid_samples: 1, probability_status: 'partial_estimated', probability: 0.972 })
    const target = { ...model([attempt]), latest, latest_attempt: attempt, blocked: true, scheduling_state: 'blocked' as const, evidence_key: 'target-v1', running: state === 'running' }
    const wrapper = render({ ...status([target]), history_count: 1 }, 5500 + ['match', 'mismatch', 'failed', 'running'].indexOf(state))
    expect(wrapper.get('[data-testid="intelligence-current-result"]').text()).toBe('×')
    if (state === 'running') {
      expect(wrapper.get('[data-testid="intelligence-running"]').text()).toBe('检测中')
    } else {
      await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click')
      expect(panel().querySelector('[data-testid="intelligence-current-result"]')).toBeNull()
      expect(panel().querySelector('[data-testid="intelligence-tooltip-confidence"]')!.textContent).toBe('97.2%')
      expect(panel().querySelector('[data-field="models"]')!.textContent).toBe(state === 'mismatch' ? 'alias—' : 'alias')
      if (state === 'failed') expect(panel().querySelector('[data-field="endingReason"]')!.textContent).toContain('执行失败')
      expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')?.textContent).toBe(state === 'failed' ? undefined : state === 'mismatch' ? '不匹配' : '匹配')
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
      expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
      expect(panel().querySelector('[data-testid="intelligence-current-verdict"]')).toBeNull()
      expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(state === 'failed' ? latest.checked_at : attempt.checked_at).toLocaleString('zh'))
    }
  })

  it.each(['mouseenter', 'click', 'focus'] as const)('settles immediately with a pending refresh after %s progress and still notifies after passive teardown', async interaction => {
    const id = 5600 + ['mouseenter', 'click', 'focus'].indexOf(interaction)
    const latest = { ...result('mismatch'), round_id: 'policy', evidence_key: 'evidence' }
    const value = { ...status([{ ...model([latest]), latest, blocked: true, scheduling_state: 'blocked' as const, evidence_key: 'evidence', running: true, task_id: `task-${id}` }]), runtime_available: true, history_count: 1 }
    const original = { id, intelligence_status: value } as Account
    vi.mocked(getById).mockResolvedValue(original)
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-running"]').trigger(interaction)
    await flushPromises()
    receive({ event: 'snapshot', data: task(id) })
    await nextTick()
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).not.toBeNull()
    let resolve!: (account: Account) => void
    vi.mocked(getById).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const attempt = { ...result(), round_id: `new-${id}`, analysis: { ...result().analysis, status: 'partial' as const, calibrated: false, valid_samples: 1, probability_status: 'partial_estimated', probability: 0.972 } }
    receive({ event: 'snapshot', data: task(id, { version: 2, status: 'completed', result: { result: attempt, saved: true }, saved: true }) })
    await nextTick()
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(wrapper.emitted('terminal-pending')).toHaveLength(1)
    expect(wrapper.emitted('terminal')).toBeUndefined()
    expect(panel().style.display === 'none').toBe(interaction === 'mouseenter')
    if (interaction === 'mouseenter') {
      const name = wrapper.get('[data-testid="intelligence-model-name"]')
      await name.trigger('mouseenter')
      expect(panel().style.display).toBe('none')
      const history = wrapper.get('[data-testid="intelligence-result-lm-detector"]')
      await history.trigger('pointermove', { pointerType: 'mouse' })
      expect(panel().style.display).not.toBe('none')
      expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).not.toBeNull()
      await name.trigger('focus')
      expect(panel().style.display).not.toBe('none')
    } else {
      expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
      expect(panel().querySelector('[data-testid="intelligence-terminal-progress"]')).toBeNull()
      expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').text()).toBe('×')
    }
    const fresh = { id, intelligence_status: { ...value, models: [{ ...value.models[0]!, running: false, history: [attempt], latest_attempt: attempt }] } } as Account
    resolve(fresh)
    await flushPromises()
    expect(wrapper.emitted('terminal')).toEqual([[id, fresh, undefined, value]])
    expect(wrapper.findAll('[data-testid="intelligence-current-result"], [data-testid="intelligence-result-lm-detector"]').some(badge => badge.text() === '×')).toBe(true)
  })

  it.each(['running', 'completed'] as const)('keeps the selected manual task %s through polling and an external replacement until its own button is clicked', async ending => {
    const id = ending === 'running' ? 5701 : 5702
    const value = { ...status(), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, callback) => callback({ event: 'snapshot', data: task(id) }))
    const callbacks = new Map<string, (event: IntelligenceTestEvent) => void>()
    vi.mocked(observeIntelligence).mockImplementation((_id, taskId, signal, callback) => {
      callbacks.set(taskId, callback)
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    await click('intelligence-start')
    if (ending === 'completed') callbacks.get(`task-${id}`)!({ event: 'snapshot', data: task(id, { status: ending, version: 2, result: { result: result(), saved: true }, saved: true }) })
    await flushPromises()
    const replacement = { ...structuredClone(value), models: [{ ...value.models[0]!, running: true, task_id: 'external-replacement' }] }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: replacement } as Account)
    await wrapper.setProps({ status: replacement })
    await flushPromises()
    expect(callbacks.has('external-replacement')).toBe(false)
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'running', taskId: `task-${id}` })
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    if (ending === 'running') {
      await click('intelligence-cancel')
      expect(cancelIntelligence).toHaveBeenLastCalledWith(id, `task-${id}`)
    } else {
      expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
      expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
      expect(wrapper.get('[data-testid="intelligence-model-name"]').attributes('aria-expanded')).toBe('false')
    }
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')?.at(-1)).toEqual(['alias', undefined, 'upstream', expect.objectContaining({ task_id: `task-${id}`, status: ending })])
    await wrapper.get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    callbacks.get('external-replacement')!({ event: 'snapshot', data: task(id, { task_id: 'external-replacement' }) })
    await flushPromises()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.taskId).toBe('external-replacement')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenLastCalledWith(id, 'external-replacement')
  })

  it.each(['model', 'waiting', 'running', 'history', 'compact'] as const)('keeps %s header model names single-line with their accessible full text', async source => {
    const request = `team/private-model-${'hydrogen-'.repeat(30)}`
    const prediction = `another/private-model-${'neon-'.repeat(30)}`
    const round = { ...result(source === 'compact' ? 'match' : 'mismatch'), request_model: request, expected_model_id: request, prediction: source === 'compact' ? request : prediction }
    const id = 18000 + ['model', 'waiting', 'running', 'history', 'compact'].indexOf(source)
    const target = { ...model(source === 'waiting' ? [] : [round]), request_model: request, running: source === 'running', task_id: source === 'running' ? `task-${id}` : undefined }
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status([target]), accountId: id }, global: { plugins: plugins() } })
    wrappers.push(wrapper)
    await wrapper.get(`[data-testid="${source === 'history' || source === 'compact' ? 'intelligence-result-lm-detector' : source === 'model' ? 'intelligence-model-name' : `intelligence-${source}`}"]`).trigger('click')
    const header = panel().querySelector<HTMLElement>('[data-field="models"]')!
    const names = [...(header.matches('[data-model-name]') ? [header] : []), ...header.querySelectorAll<HTMLElement>('[data-model-name]')]
    expect(header.classList).toContain('font-semibold')
    expect(names.map(name => name.textContent)).toEqual(source === 'history' || source === 'model' ? [request, prediction] : [request])
    for (const name of names) {
      expect(name.classList).not.toContain('truncate')
      expect(name.classList).not.toContain('break-all')
      expect(name.closest('.intelligence-model')).not.toBeNull()
      expect(name.title).toBe(name.textContent)
      expect(name.getAttribute('aria-label')).toBe(name.textContent)
    }
    expect(panel().classList).toContain('w-max')
    expect(panel().classList).toContain('max-w-[calc(100vw-24px)]')
    expect(panel().classList).toContain('overflow-auto')
    if (source === 'history' || source === 'model') {
      expect([...header.classList]).toEqual(expect.arrayContaining(['grid', 'intelligence-route']))
      expect(header.children[1]!.getAttribute('aria-label')).toBe('预测为')
      expect(header.children[1]!.querySelector('svg')?.getAttribute('width')).toBe('14')
      expect(header.children[0]!.classList).toContain('rounded-l')
      expect(header.children[2]!.classList).toContain('rounded-r')
    }
    if (source === 'compact') {
      expect(header.children).toHaveLength(1)
      expect(header.textContent).toBe(request)
      expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
      expect(header.classList).toContain('rounded')
      expect(header.classList).not.toContain('grid')
      expect(header.querySelector('.rounded-l, .rounded-r')).toBeNull()
    }
    if (source === 'history' || source === 'compact') {
      for (const name of names) expect(name.classList).toContain('whitespace-nowrap')
    }
    if (source === 'running') {
      expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.disabled).toBe(true)
      await click('intelligence-view-details')
      expect(wrapper.emitted('open-test')).toBeUndefined()
      const snapshot = task(id, { request_model: request, expected_model_id: request })
      receive({ event: 'snapshot', data: snapshot }); await flushPromises()
      expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.disabled).toBe(false)
      await click('intelligence-view-details')
      expect(wrapper.emitted('open-test')?.[0]).toEqual([request, undefined, 'upstream', snapshot])
    } else {
      await click('intelligence-view-details')
      expect(wrapper.emitted('open-test')?.[0]?.[0]).toBe(request)
      if (source === 'history' || source === 'compact') expect(wrapper.emitted('open-test')?.[0]?.[1]).toEqual(round)
    }
  })
  it.each(['mouseenter', 'touch', 'focus'] as const)('keeps rounded history mappings reachable through %s, Tab and Escape', async interaction => {
    const wrapper = render(status([model([{ ...result('mismatch'), expected_model_id: 'alias', prediction: 'other' }])]))
    const trigger = wrapper.get<HTMLButtonElement>('[data-testid="intelligence-result-lm-detector"]')
    if (interaction === 'touch') await trigger.trigger('touchstart')
    if (interaction === 'focus') trigger.element.focus()
    else await trigger.trigger(interaction === 'touch' ? 'click' : interaction)
    await flushPromises()
    expect(panel().style.display).not.toBe('none')
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.children[0]!.classList).toContain('rounded-l')
    expect(header.children[2]!.classList).toContain('rounded-r')
    if (interaction === 'focus') {
      const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
      trigger.element.dispatchEvent(tab)
      await flushPromises()
      expect(tab.defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(panel().querySelector('button:not(:disabled)'))
      if (document.activeElement!.getAttribute('aria-expanded') === 'true') {
        document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
        await flushPromises()
        expect(panel().style.display).not.toBe('none')
        expect(document.activeElement!.getAttribute('aria-expanded')).toBe('false')
      }
    }
    document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(panel().style.display).toBe('none')
    expect(document.activeElement).toBe(trigger.element)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('reuses one real Teleport DOM across records and accounts, cancels old leave callbacks, supports click and removal', async () => {
    vi.useFakeTimers()
    const List = defineComponent({ components: { AccountIntelligenceStatus, IntelligenceTip }, setup() { const tip = createIntelligenceTip(); provide(intelligenceTipKey, tip); return { tip, value: status([model([result()])]) } }, template: '<AccountIntelligenceStatus :account-id="1" :status="value"/><AccountIntelligenceStatus :account-id="2" :status="value"/><IntelligenceTip :tip="tip"/>' })
    const wrapper = mount(List, { attachTo: document.body, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const tags = wrapper.findAll('[data-testid="intelligence-model-name"]')
    await tags[0]!.trigger('mouseenter')
    const node = panel()
    await tags[0]!.trigger('mouseleave')
    await tags[1]!.trigger('mouseenter')
    await vi.advanceTimersByTimeAsync(160)
    expect(panel()).toBe(node)
    expect(document.querySelectorAll('[data-testid="intelligence-tip"]')).toHaveLength(1)
    expect(panel().style.display).not.toBe('none')
    await wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')[1]!.trigger('mouseenter')
    expect(panel()).toBe(node)
    await tags[1]!.trigger('click')
    await tags[1]!.trigger('mouseleave')
    await vi.advanceTimersByTimeAsync(160)
    expect(panel().style.display).not.toBe('none')
    document.body.click(); await nextTick()
    expect(panel().style.display).toBe('none')
    await tags[0]!.trigger('click')
    tags[0]!.element.remove(); await flushPromises()
    expect(panel().style.display).toBe('none')
  })

  it('clears the pending owner timer immediately when that row unmounts while preserving the current shared tip', async () => {
    vi.useFakeTimers()
    const showSecond = ref(true)
    const List = defineComponent({
      components: { AccountIntelligenceStatus, IntelligenceTip },
      setup() {
        const tip = createIntelligenceTip()
        provide(intelligenceTipKey, tip)
        return { tip, showSecond, value: status([model([result()])]) }
      },
      template: '<AccountIntelligenceStatus :account-id="1" :status="value"/><AccountIntelligenceStatus v-if="showSecond" :account-id="2" :status="value"/><IntelligenceTip :tip="tip"/>',
    })
    const wrapper = mount(List, { attachTo: document.body, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const [first, second] = wrapper.findAll('[data-testid="intelligence-model-name"]')
    await first!.trigger('mouseenter')
    const tip = wrapper.getComponent(IntelligenceTip).props('tip')
    const selected = tip.target.value
    const timerCount = vi.getTimerCount()
    await second!.trigger('mouseenter')
    expect(vi.getTimerCount()).toBe(timerCount + 1)
    showSecond.value = false
    await nextTick()
    expect(vi.getTimerCount()).toBe(timerCount)
    expect(tip.target.value).toBe(selected)
    expect(panel().style.display).not.toBe('none')
    await vi.advanceTimersByTimeAsync(300)
    expect(tip.target.value).toBe(selected)
    await click('intelligence-view-details')
    expect(wrapper.getComponent(AccountIntelligenceStatus).emitted('open-test')).toEqual([['alias', undefined, 'upstream']])
  })

  it('keeps the current task when crossing an adjacent model into its panel, but switches after a deliberate hover', async () => {
    vi.useFakeTimers()
    const id = 430
    const value = { ...status([
      { ...model([result()]), request_model: 'upper', model: 'upper-upstream', running: true, task_id: 'upper-task' },
      { ...model([result()]), running: true, task_id: `task-${id}` },
    ]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    vi.mocked(observeIntelligence).mockImplementation((_id, taskId, signal, callback) => {
      callback({ event: 'snapshot', data: task(id, taskId === 'upper-task' ? { task_id: taskId, request_model: 'upper', upstream_model: 'upper-upstream' } : {}) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    const [upper, lower] = wrapper.findAll('[data-testid="intelligence-model-name"]')
    await lower!.trigger('mouseenter'); await flushPromises()
    const node = panel()
    await lower!.trigger('mouseleave')
    await upper!.trigger('mouseenter')
    await vi.advanceTimersByTimeAsync(100)
    expect(panel().getAttribute('aria-label')).toBe('alias')
    await upper!.trigger('mouseleave')
    panel().dispatchEvent(new MouseEvent('mouseenter'))
    await vi.advanceTimersByTimeAsync(300)
    expect(panel()).toBe(node)
    expect(panel().getAttribute('aria-label')).toBe('alias')
    expect(panel().style.display).not.toBe('none')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, `task-${id}`)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['alias', undefined, 'upstream']])
    await lower!.trigger('mouseenter'); await flushPromises()
    await lower!.trigger('mouseleave')
    await upper!.trigger('mouseenter')
    await vi.advanceTimersByTimeAsync(201)
    expect(panel().getAttribute('aria-label')).toBe('upper')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenLastCalledWith(id, 'upper-task')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![1]).toEqual(['upper', undefined, 'upper-upstream'])
  })

  it.each(['focus', 'click', 'touch'] as const)('selects another model immediately through %s and cancels pending hover switches', async event => {
    vi.useFakeTimers()
    const wrapper = render(status([model([result()]), { ...model([result()]), request_model: 'other', model: 'other-upstream' }]))
    const [first, second] = wrapper.findAll('[data-testid="intelligence-model-name"]')
    await first!.trigger('mouseenter')
    await second!.trigger('mouseenter')
    expect(panel().getAttribute('aria-label')).toBe('alias')
    if (event === 'touch') {
      await second!.trigger('touchstart')
      await second!.trigger('focus')
      expect(panel().getAttribute('aria-label')).toBe('alias')
    }
    await second!.trigger(event === 'touch' ? 'click' : event)
    expect(panel().getAttribute('aria-label')).toBe('other')
    await vi.advanceTimersByTimeAsync(300)
    expect(panel().getAttribute('aria-label')).toBe('other')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['other', undefined, 'other-upstream']])
  })

  it('cancels a pending hover switch on panel entry, close and unmount', async () => {
    vi.useFakeTimers()
    const wrapper = render(status([model([result()]), { ...model([result()]), request_model: 'other', model: 'other-upstream' }]))
    const [first, second] = wrapper.findAll('[data-testid="intelligence-model-name"]')
    await first!.trigger('mouseenter')
    await second!.trigger('mouseenter')
    panel().dispatchEvent(new MouseEvent('mouseenter'))
    await vi.advanceTimersByTimeAsync(300)
    expect(panel().getAttribute('aria-label')).toBe('alias')
    await second!.trigger('mouseenter')
    document.body.click(); await nextTick()
    await vi.advanceTimersByTimeAsync(300)
    expect(panel().style.display).toBe('none')
    await first!.trigger('mouseenter')
    await second!.trigger('mouseenter')
    const tip = wrapper.getComponent(IntelligenceTip).props('tip')
    wrapper.unmount()
    wrappers.splice(wrappers.indexOf(wrapper), 1)
    await vi.advanceTimersByTimeAsync(300)
    expect(tip.target.value).toBeUndefined()
    expect(document.querySelector('[data-testid="intelligence-tip"]')).toBeNull()
  })

  it.each([1, 5, 10])('reserves one running slot within history limit %s', async count => {
    const history = Array.from({ length: 12 }, (_, i) => ({ ...result(), round_id: String(i), checked_at: new Date(1000 * i).toISOString() }))
    const target = model(history)
    const wrapper = render({ ...status([target]), history_count: count }, 200 + count)
    const run = beginIntelligenceRun(200 + count, target)!
    await nextTick()
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(count - 1)
    expect(wrapper.findAll('[data-testid="intelligence-running"]')).toHaveLength(1)
    run.finish(); await nextTick()
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(count)
  })

  it.each([
    { verdicts: ['match', '', 'mismatch'], running: false, expected: ['✓', '×'] },
    { verdicts: ['match', '', 'mismatch'], running: true, expected: ['✓', '×'] },
    { verdicts: ['match', '', 'mismatch', ''], running: false, expected: ['✓', '×', '!'] },
    { verdicts: ['match', '', 'mismatch', ''], running: true, expected: ['✓', '×'] },
    { verdicts: ['', '', ''], running: false, expected: ['!'] },
    { verdicts: ['', '', ''], running: true, expected: [] },
    { verdicts: ['match', '', 'prediction_only'], running: false, expected: ['✓', '≈'] },
    { verdicts: ['match', '', 'prediction_only'], running: true, expected: ['✓', '≈'] },
  ] as const)('shows valid badge conclusions and the latest idle failure for $verdicts while running=$running', ({ verdicts, running, expected }) => {
    const history = rounds(...verdicts)
    const wrapper = render(status([{ ...model(history), running }]))
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(button => button.text())).toEqual(expected)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(running ? [...expected, '检测中'] : expected)
    expect(wrapper.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    if (expected.some(symbol => symbol === '!')) {
      const buttons = wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')
      expect(buttons[buttons.length - 1]!.attributes('aria-label')).toContain(history[history.length - 1]!.checked_at)
    }
  })

  it.each([false, true])('filters failures before applying badge capacity while running=%s', running => {
    const history = rounds('match', 'mismatch', 'prediction_only', ...Array<Outcome>(12).fill(''))
    const wrapper = render({ ...status([{ ...model(history), running }]), history_count: 3 })
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(running ? ['×', '≈', '检测中'] : ['×', '≈', '!'])
  })

  it.each([false, true])('uses its single badge slot for the latest idle failure or the running state while running=%s', running => {
    const wrapper = render({ ...status([{ ...model(rounds('match', '', 'mismatch', '')), running }]), history_count: 1 })
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(running ? ['检测中'] : ['!'])
  })

  it.each([false, true])('selects badge failures after merging and deduplicating upstreams while running=%s', running => {
    const [match, failure, mismatch, latestFailure] = rounds('match', '', 'mismatch', '')
    const wrapper = render(status([
      model([mismatch!, match!, failure!]),
      { ...model([{ ...failure! }, latestFailure!, { ...mismatch! }]), model: 'other-upstream', running },
    ]))
    expect(wrapper.findAll('[data-testid="intelligence-model-tag"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(running ? ['✓', '×', '检测中'] : ['✓', '×', '!'])
  })

  it('isolates local running badge selection between request models in one account', async () => {
    const first = model(rounds('match', ''))
    const other = { ...model(rounds('mismatch', '').map(item => ({ ...item, request_model: 'other' }))), request_model: 'other', model: 'other-upstream' }
    const wrapper = render(status([first, other]), 710)
    const run = beginIntelligenceRun(710, first)!
    try {
      await nextTick()
      const groups = wrapper.findAll('[data-testid="intelligence-model-tag"]')
      expect(groups[0]!.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(['✓', '检测中'])
      expect(groups[1]!.findAll('[data-testid="intelligence-result-lm-detector"]').map(button => button.text())).toEqual(['×', '!'])
      expect(groups[1]!.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    } finally { run.finish() }
  })

  it('updates badges after a local run and successful history write, closing a removed failure trigger', async () => {
    const history = rounds('match', '')
    const target = model(history)
    const wrapper = render(status([target]), 711)
    const failure = wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')[1]!
    await failure.trigger('click')
    expect(panel().style.display).not.toBe('none')
    const run = beginIntelligenceRun(711, target)!
    try {
      await flushPromises()
      expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(['✓', '检测中'])
      expect(failure.element.isConnected).toBe(false)
      expect(panel().style.display).toBe('none')
      const complete = rounds('match', '', 'match')
      await wrapper.setProps({ status: status([model(complete)]) })
      run.finish(); await nextTick()
      expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(button => button.text())).toEqual(['✓', '✓'])
      expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
      expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('匹配: 2执行失败: 1')
    } finally { run.finish() }
  })

  it.each(['mouseenter', 'click'] as const)('keeps the historical tip anchored when its failure badge starts a run (%s)', async event => {
    vi.useFakeTimers()
    const id = event === 'click' ? 712 : 713
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      admit = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(status([model(rounds('match', ''))]), id)
    const failure = wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')[1]!
    await failure.trigger(event)
    const node = panel()
    await click('intelligence-start')
    await vi.advanceTimersByTimeAsync(200)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"], [data-testid="intelligence-running"]').map(button => button.text())).toEqual(['✓', '检测中'])
    expect(failure.element.isConnected).toBe(false)
    expect(panel()).toBe(node)
    expect(panel().style.display).not.toBe('none')
    expect(wrapper.get('[data-testid="intelligence-model-name"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="intelligence-running"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.source).toBe('running')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.round).toBeUndefined()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.run).toBe(intelligenceRun(id, model()))
    expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"], [data-testid="intelligence-history-summary"], [data-testid="intelligence-current-verdict"]')).toBeNull()
    expect(panel().textContent).toContain('检测中')
    if (event === 'click') {
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseleave')
      await vi.advanceTimersByTimeAsync(200)
      expect(panel().style.display).not.toBe('none')
    }
    admit({ event: 'done', data: { saved: false, reason: 'concurrency_full' } })
    await flushPromises()
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(button => button.text())).toEqual(['✓', '!'])
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(panel().style.display).not.toBe('none')
  })

  it.each(['intelligence-model-name', 'intelligence-result-lm-detector'])('hides the whole row and closes its %s tip when support expires, then restores it with support', async testId => {
    const value = status([model([result('mismatch')])])
    const original = structuredClone(value)
    const wrapper = render(value)
    await wrapper.get(`[data-testid="${testId}"]`).trigger('click')
    const node = panel()
    expect(node.style.display).not.toBe('none')
    const unsupported = { ...value, models: [{ ...value.models[0]!, paused_reason: 'unsupported_model' }] }
    await wrapper.setProps({ status: unsupported })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-model-tag"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-result-lm-detector"]').exists()).toBe(false)
    expect(node.style.display).toBe('none')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toBeUndefined()
    expect(unsupported.models[0]!.history).toEqual(original.models[0]!.history)
    expect(value).toEqual(original)
    await wrapper.setProps({ status: value })
    expect(wrapper.get('[data-testid="intelligence-model-name"]').text()).toBe('alias')
    expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').text()).toBe('×')
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it.each([
    ['alias', 'match'], ['alias', 'mismatch'], ['mapped', 'match'], ['mapped', 'mismatch'],
  ] as const)('keeps expected=%s %s verdict independent of upstream self-reported model', async (expected, verdict) => {
    const wrapper = render(status([model([{ ...result(verdict), expected_model_id: expected, prediction: verdict === 'match' ? expected : 'other', response_model: 'self-reported' }])]))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.classList.contains('grid')).toBe(verdict === 'mismatch')
    if (verdict === 'mismatch') {
      expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', '', 'other'])
      expect(header.children[1].getAttribute('aria-label')).toBe('预测为')
      expect(header.children[0].classList).toContain('bg-emerald-100')
      expect(header.children[2].classList).toContain('bg-red-100')
      expect(header.children[2].classList).toContain('dark:bg-red-900/30')
      expect(header.children[0].classList).toContain('rounded-l')
      expect(header.children[2].classList).toContain('rounded-r')
    } else {
      expect(header.children).toHaveLength(1)
      expect(header.textContent).toBe('alias')
      expect(header.classList).toContain('bg-emerald-100')
    }
    expect(panel().querySelector('[data-field="prediction"]')!.textContent).toContain(verdict === 'match' ? expected : 'other')
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe(verdict === 'match' ? '匹配' : '不匹配')
    expect(panel().querySelector('[data-field="expectedModel"], [data-field="responseModel"]')).toBeNull()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![1]).toMatchObject({ expected_model_id: expected, response_model: 'self-reported' })
  })

  it('uses the retained expected model for a confirmed mapped match without a prediction field', async () => {
    const wrapper = render(status([model([{ ...result(), expected_model_id: 'mapped', response_model: 'self-reported' }])]))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.classList).not.toContain('grid')
    expect(Array.from(header.children, child => child.textContent)).toEqual(['alias'])
    expect(header.classList).toContain('bg-emerald-100')
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
    expect(panel().querySelector('[data-field="prediction"], [data-field="expectedModel"], [data-field="responseModel"]')).toBeNull()
    for (const field of ['tooltipDuration', 'tooltipSamples', 'tooltipUsage', 'tooltipCheckedAt']) {
      expect(panel().querySelector(`[data-field="${field}"]`)).not.toBeNull()
    }
  })

  it.each([
    { verdict: 'match', prediction: 'other', mismatch_action: undefined },
    { verdict: 'match', prediction: '', mismatch_action: undefined },
    { verdict: 'mismatch', prediction: 'mapped', mismatch_action: undefined },
    { verdict: 'mismatch', prediction: 'mapped', mismatch_action: 'warn' },
    { verdict: 'mismatch', prediction: 'mapped', mismatch_action: 'block' },
    { verdict: 'prediction_only', prediction: 'mapped', mismatch_action: undefined },
  ] as const)('preserves the native comparison $verdict with prediction=$prediction and action=$mismatch_action', async ({ verdict, prediction, mismatch_action }) => {
    const wrapper = render(status([model([{ ...result(verdict), prediction, expected_model_id: 'mapped', comparison: { status: verdict, mismatch_action } }])]))
    const badge = wrapper.get('[data-testid="intelligence-result-lm-detector"]')
    if (verdict === 'mismatch') expect(badge.classes()).toEqual(expect.arrayContaining(['bg-red-100', 'text-red-700', 'dark:bg-red-900/30', 'dark:text-red-400']))
    await badge.trigger('mouseenter')
    const header = panel().querySelector('[data-field="models"]')!
    expect(panel().querySelector('[data-field="expectedModel"]')).toBeNull()
    if (verdict === 'match') {
      expect(header.textContent).toBe('alias')
      expect(header.classList).toContain('bg-emerald-100')
      expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.classList).toContain('bg-emerald-100')
    }
    if (prediction) expect(panel().querySelector('[data-field="prediction"]')!.textContent).toContain(prediction)
    if (verdict === 'mismatch' || verdict === 'prediction_only') {
      expect(header.classList).toContain('grid')
      expect(header.children[2].classList).toContain(verdict === 'mismatch' ? 'bg-red-100' : 'bg-gray-200')
      expect(header.children[2].textContent).toBe(prediction)
    }
  })

  it.each([
    ['', 'alias'], ['', 'candidate'], ['mapped', 'candidate'],
  ])('renders prediction expected=%s detected=%s as a neutral request-to-fingerprint grid', async (expected, prediction) => {
    const wrapper = render(status([model([{ ...result(), expected_model_id: expected, prediction, response_model: 'self-reported', execution: { ...result().execution, status: 'completed' }, analysis: { ...result().analysis }, comparison: { status: 'prediction_only' } }])]))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.classList.contains('grid')).toBe(true)
    expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', '', prediction])
    expect(header.children[1].getAttribute('aria-label')).toBe('预测为')
    expect(header.children[0].className).toContain('bg-emerald-100')
    expect(header.children[1].classList).toContain('bg-gray-100')
    expect(header.children[1].classList).toContain('dark:bg-gray-800')
    expect(header.children[2].classList).toContain('bg-gray-200')
    expect(header.children[2].classList).toContain('dark:bg-gray-700')
    expect(header.children[0].classList).toContain('rounded-l')
    expect(header.children[2].classList).toContain('rounded-r')
    expect(panel().querySelector('[data-field="expectedModel"], [data-field="responseModel"]')).toBeNull()
    expect(panel().querySelector('[data-field="prediction"]')!.textContent).toContain(prediction)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![1]).toMatchObject({ expected_model_id: expected, prediction, response_model: 'self-reported' })
  })

  it('renders unknown historical models on a distinct neutral background', async () => {
    const wrapper = render(status([model([{ ...result('unknown'), execution: { ...result('unknown').execution }, analysis: { ...result('unknown').analysis } }])]))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.classList).toContain('bg-gray-200')
    expect(header.classList).toContain('dark:bg-gray-700')
    expect(header.classList.contains('grid')).toBe(false)
    expect(header.children).toHaveLength(1)
    expect(header.textContent).toBe('alias')
    expect(panel().querySelector('[data-field="endingReason"]')!.textContent).toContain('暂无结论')
  })

  it('shows model counts and preserves selected historical facts after policy changes', async () => {
    const prediction: LMDetectorResult = { engine: 'lm-detector', ...result(), round_id: 'prediction', expected_model_id: '', prediction: 'candidate', checked_at: '2026-01-02T00:00:00Z', execution: { ...result().execution, status: 'completed' }, analysis: { ...result().analysis }, comparison: { status: 'prediction_only' } }
    const mapped: LMDetectorResult = { engine: 'lm-detector', ...result('mismatch'), expected_model_id: 'expected', prediction: 'other', response_model: 'self-reported' }
    const wrapper = render(status([model([prediction, mapped])]))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('aliasother')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('不匹配: 1仅预测: 1')
    expect(panel().querySelector('[data-field="prediction"]')).toBeNull()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    const buttons = wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')
    expect(buttons[1].text()).toBe('≈')
    await buttons[0].trigger('mouseenter')
    expect(panel().querySelector('[data-field="expectedModel"], [data-field="responseModel"]')).toBeNull()
    expect(Array.from(panel().querySelector('[data-field="models"]')!.children, child => child.textContent)).toEqual(['alias', '', 'other'])
    expect(panel().querySelector('[data-field="models"] [role="img"]')!.getAttribute('aria-label')).toBe('预测为')
    expect(panel().querySelector('[data-field="prediction"]')!.textContent).toContain('other')
    const summary = panel().textContent
    await wrapper.setProps({ status: status([{ ...model([prediction, mapped]), expected_model_id: 'changed' }]) })
    expect(panel().textContent).toBe(summary)
  })

  it('keeps server verdict, history counts and manual actions while automatic detection changes', async () => {
    const failure = { ...result(''), round_id: 'failure', checked_at: '2026-01-01T00:10:00Z', execution: { ...result('').execution, reason: ["match", "mismatch", "prediction_only"].includes('timeout' || "") ? undefined : 'timeout' }, analysis: { ...result('').analysis } }
    const value = status([{ ...model([failure, result()]),  blocked: false }])
    const wrapper = render(value)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    const summary = panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent
    expect(summary).toContain('匹配: 1执行失败: 1')
    expect(panel().querySelector('[data-field="currentVerdict"]')).toBeNull()
    expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).toBeNull()
    for (const enabled of [false, true]) {
      await wrapper.setProps({ status: { ...value, enabled, global_enabled: enabled, models: [{ ...value.models[0]!,  }] } })
      expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(2)
      expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toBe(summary)
      expect(panel().querySelector('[data-field="currentState"]')!.textContent).toBe('正常')
      expect(panel().querySelector('[data-testid="intelligence-current-verdict"]')).toBeNull()
      expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    }
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['alias', undefined, 'upstream']])
  })

  it.each(['unsupported_model', 'unsupported_account', 'compact_unsupported'])('hides %s rows with history and task ownership', paused_reason => {
    const wrapper = render(status([{ ...model([result()]), paused_reason, task_id: 'accepted-task', running: true }]))
    expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-model-tag"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-result-lm-detector"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it('groups only supported upstreams for badges, reasons and tip actions', async () => {
    const supported = { ...model([result()]), model: 'supported-upstream' }
    const unavailable = { ...model([{ ...result('mismatch'), round_id: 'unsupported-round' }]), paused_reason: 'unsupported_model', task_id: 'accepted-task', running: true }
    const value = status([unavailable, supported])
    const original = structuredClone(value)
    const wrapper = render(value)
    expect(wrapper.findAll('[data-testid="intelligence-model-tag"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(button => button.text())).toEqual(['✓'])
    expect(wrapper.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelectorAll('[data-testid="intelligence-current-state"]')).toHaveLength(1)
    expect(panel().querySelector('[data-field="currentState"]')!.textContent).toContain('未知')
    expect(panel().textContent).not.toContain('不支持')
    expect(panel().querySelector('[data-testid="intelligence-model-reason"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-action-target"]')).toBeNull()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['alias', undefined, 'supported-upstream']])
    expect(value).toEqual(original)
  })

  it.each(['disabled', 'account_disabled', 'model_disabled'])('keeps %s rows and their history visible', paused_reason => {
    const wrapper = render(status([{ ...model([result()]), paused_reason }]))
    expect(wrapper.findAll('[data-testid="intelligence-model-tag"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').text()).toBe('✓')
    expect(wrapper.get('[data-testid="intelligence-waiting"]').text()).toBe('已暂停')
  })

  it.each([
    ['no_history', '未检测'], ['bank_unavailable', '已暂停'],
  ])('opens waiting state %s with hover, keyboard focus and touch click', async (reason, label) => {
    const wrapper = render(status([{ ...model(), paused_reason: reason }]))
    const waiting = wrapper.get('[data-testid="intelligence-waiting"]')
    expect(waiting.element.tagName).toBe('BUTTON')
    expect(waiting.attributes('aria-label')).toBe(`alias: ${label}`)
    for (const event of ['mouseenter', 'focus', 'click']) {
      await waiting.trigger(event)
      expect(panel().style.display).not.toBe('none')
      expect(waiting.attributes('aria-controls')).toBe(panel().id)
      const header = panel().querySelector('[data-field="models"]')!
      expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', waiting.text()])
      expect(header.classList).toContain('bg-gray-200')
      expect(header.classList).toContain('dark:bg-gray-700')
      expect(header.classList).toContain('text-gray-600')
      expect(header.classList).toContain('dark:text-gray-400')
      expect(waiting.attributes('aria-expanded')).toBe('true')
      expect(wrapper.get('[data-testid="intelligence-model-name"]').attributes('aria-expanded')).toBe('false')
      expect(panel().querySelector('[data-field="currentVerdict"]')).toBeNull()
      expect(panel().querySelector('[data-field="schedulingState"]')).toBeNull()
      expect(panel().querySelector('[data-testid="intelligence-current-state"]')).toBeNull()
      expect(panel().querySelector('[data-testid="intelligence-model-reason"]') !== null).toBe(reason !== 'no_history')
      expect(panel().querySelectorAll('button')).toHaveLength(2)
      document.body.click(); await nextTick()
    }
    await waiting.trigger('touchstart')
    await waiting.trigger('click')
    expect(waiting.attributes('aria-expanded')).toBe('true')
  })

  it('separates waiting details from model summaries while retaining model and icon colors', async () => {
    const wrapper = render(status([{ ...model([result()]), paused_reason: 'bank_unavailable', blocked: true, scheduling_state: 'blocked' }]))
    const name = wrapper.get('[data-testid="intelligence-model-name"]')
    const waiting = wrapper.get('[data-testid="intelligence-waiting"]')
    expect(name.classes()).toEqual(expect.arrayContaining(['bg-purple-100', 'text-purple-700', 'dark:bg-purple-900/30', 'dark:text-purple-400']))
    expect(name.classes()).not.toContain('text-gray-600')
    expect(name.get('svg').attributes('stroke')).toBe('currentColor')
    expect(waiting.classes()).toEqual(expect.arrayContaining(['bg-gray-100', 'text-gray-600', 'dark:bg-gray-800', 'dark:text-gray-400']))
    await name.trigger('mouseenter')
    expect(name.attributes('aria-expanded')).toBe('true')
    expect(waiting.attributes('aria-expanded')).toBe('false')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).not.toBeNull()
    expect(panel().querySelector('[data-field="currentVerdict"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    const node = panel()
    await waiting.trigger('mouseenter')
    expect(panel()).toBe(node)
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().querySelector('[data-field="currentVerdict"]')).toBeNull()
    expect(panel().querySelector('[data-field="schedulingState"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-model-reason"]')).not.toBeNull()
    expect(name.attributes('aria-expanded')).toBe('false')
    expect(waiting.attributes('aria-expanded')).toBe('true')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['alias', undefined, 'upstream']])
  })

  it('prioritizes actual pause reasons over empty history across upstreams in both entry points', async () => {
    const wrapper = render(status([
      { ...model(), paused_reason: 'no_history' },
      { ...model([result()]), model: 'other-upstream', paused_reason: 'bank_unavailable' },
    ]))
    const name = wrapper.get('[data-testid="intelligence-model-name"]')
    const waiting = wrapper.get('[data-testid="intelligence-waiting"]')
    await name.trigger('mouseenter')
    const states = panel().querySelectorAll('[data-testid="intelligence-current-state"]')
    const pausedState = states[1].querySelector('[data-field="currentState"]')!.textContent
    const pausedReason = states[1].querySelector('[data-testid="intelligence-model-reason"]')!.textContent
    expect(pausedState).toBe('未知')
    expect(pausedReason).toContain('候选库')
    await waiting.trigger('mouseenter')
    expect(Array.from(panel().querySelector('[data-field="models"]')!.children, child => child.textContent)).toEqual(['alias', waiting.text()])
    expect(panel().querySelector('[data-testid="intelligence-model-reason"]')!.textContent).toBe(pausedReason)
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().querySelector('[data-field="currentVerdict"]')).toBeNull()
  })

  it('keeps the pending entry and manual action available while automatic detection is disabled', async () => {
    const wrapper = render({ ...status([{ ...model(), scheduling_state: 'normal' }, { ...model([result()]), request_model: 'archived', model: 'archived-upstream', scheduling_state: 'unknown' }]), enabled: false })
    const name = wrapper.get('[data-testid="intelligence-model-name"]')
    const waiting = wrapper.get('[data-testid="intelligence-waiting"]')
    await name.trigger('mouseenter')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('alias')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('未知')
    expect(name.classes()).toContain('text-purple-700')
    await waiting.trigger('mouseenter')
    const header = panel().querySelector('[data-field="models"]')!
    expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', waiting.text()])
    expect(header.classList).toContain('bg-gray-200')
    expect(panel().querySelector('[data-testid="intelligence-current-state"]')).toBeNull()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
  })

  it('keeps legacy empty scheduling unknown and distinguishes unavailable history while retaining cached counts', async () => {
    const wrapper = render(status())
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('alias')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('未知')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().textContent).toContain('暂无检测历史')
    await wrapper.setProps({ status: { ...status(), history_available: false } })
    expect(panel().textContent).toContain('检测记录暂时读取不可用')
    expect(panel().textContent).not.toContain('暂无检测历史')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    await wrapper.setProps({ status: { ...status([model([result()])]), history_available: false } })
    expect(panel().querySelector('[data-testid="intelligence-history-unavailable"]')).not.toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('最近 1 轮汇总')
  })

  it('groups visible upstream history with deduplication and limits, and separates differing current states', async () => {
    const history = Array.from({ length: 7 }, (_, i) => ({ ...result(i % 2 ? 'mismatch' : 'match'), round_id: String(i), checked_at: new Date(1000 * i).toISOString() }))
    const value = status([
      { ...model(history.slice(0, 5)),  blocked: false },
      { ...model(history.slice(3)), model: 'other-upstream',  blocked: true, scheduling_state: 'blocked', paused_reason: 'bank_unavailable' },
      { ...model([{ ...result(''), round_id: 'compact', checked_at: '2027-01-01T00:00:00Z' }]), require_compact: true },
    ])
    const wrapper = render(value)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(5)
    const summary = panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent
    expect(summary).toContain('最近 5 轮汇总')
    expect(summary).toContain('匹配: 3不匹配: 2')
    const states = panel().querySelectorAll('[data-testid="intelligence-current-state"]')
    expect(states).toHaveLength(2)
    expect(states[0].querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('正常')
    expect(states[0].querySelector('[data-field="models"]')!.classList).toContain('bg-emerald-100')
    expect(states[1].textContent).toContain('other-upstream')
    expect(states[1].querySelector('[data-field="currentVerdict"]')).toBeNull()
    expect(states[1].querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    expect(states[1].querySelector('[data-testid="intelligence-policy-state"]')!.classList).toContain('bg-red-100')
    await wrapper.setProps({ status: { ...value, mode_valid: false } })
    expect(panel().querySelector('[data-field="currentState"]')!.textContent).toBe('正常')
    expect(panel().textContent).toContain('配置异常')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toBe(summary)
  })

  it('keeps upstream summaries unknown when their own comparable history is absent', async () => {
    const wrapper = render(status([{ ...model(), scheduling_state: 'normal' }, { ...model([result()]), model: 'other-upstream', scheduling_state: 'unknown', latest_available: false }]))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    const states = panel().querySelectorAll('[data-testid="intelligence-current-state"]')
    expect(states).toHaveLength(2)
    expect(states[0].querySelector('[data-field="currentState"]')!.textContent).toBe('未知')
    expect(states[1].querySelector('[data-field="currentState"]')!.textContent).toContain('未知')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('最近 1 轮汇总')
  })

  it('identifies the primary action target while a secondary upstream runs and cancels only the primary task', async () => {
    const id = 414
    const secondary = { ...model([{ ...result(), upstream_model: 'other-upstream' }]), model: 'other-upstream', running: true, task_id: 'secondary-task' }
    const value = { ...status([model([result()]), secondary]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: { ...value, models: [{ ...value.models[0]!, running: true, task_id: `task-${id}` }, secondary] } } as Account)
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      callback({ event: 'snapshot', data: task(id) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => new Promise(resolve => {
      signal.addEventListener('abort', () => resolve(), { once: true })
      callback({ event: 'snapshot', data: task(id) })
    }))
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    const states = panel().querySelectorAll('[data-testid="intelligence-current-state"]')
    expect([...states].map(item => item.querySelector('[data-field="currentState"]')!.textContent)).toEqual(['正常', '正常'])
    expect(states).toHaveLength(2)
    expect(states[0].textContent).toContain('实际路由模型: upstream')
    expect(states[1].textContent).toContain('实际路由模型: other-upstream')
    expect(panel().querySelector('[data-testid="intelligence-running-progress"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-action-target"]')!.textContent).toBe('进度 / 操作目标上游: upstream')
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(observeIntelligence).not.toHaveBeenCalled()
    await click('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(panel().querySelector('[data-testid="intelligence-action-target"]')!.textContent).toBe('进度 / 操作目标上游: upstream')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).toHaveBeenCalledWith(id, `task-${id}`)
    expect(cancelIntelligence).not.toHaveBeenCalledWith(id, 'secondary-task')
  })

  it.each(['mouseenter', 'click'] as const)('keeps the waiting-button tip through delayed admission and explicit rejection (%s)', async event => {
    vi.useFakeTimers()
    const id = event === 'click' ? 441 : 442
    const value = { ...status(), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      admit = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-waiting"]').trigger(event)
    const node = panel()
    await click('intelligence-start')
    await vi.advanceTimersByTimeAsync(1500)
    expect(panel()).toBe(node)
    expect(panel().style.display).not.toBe('none')
    const runningTag = wrapper.get('[data-testid="intelligence-running"]')
    const name = wrapper.get('[data-testid="intelligence-model-name"]')
    expect(name.attributes('aria-expanded')).toBe('false')
    expect(runningTag.attributes('aria-expanded')).toBe('true')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'running', trigger: name.element })
    const header = panel().querySelector('[data-field="models"]')!
    expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', runningTag.text()])
    expect(header.classList).toContain('bg-yellow-100')
    expect(header.classList).toContain('dark:bg-yellow-900/30')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().querySelector('[data-field="currentVerdict"]')).toBeNull()
    admit({ event: 'done', data: { saved: false, reason: 'concurrency_full' } })
    await flushPromises()
    expect(panel()).toBe(node)
    expect(panel().style.display).not.toBe('none')
    expect(panel().textContent).toContain('并发')
    const waiting = wrapper.get('[data-testid="intelligence-waiting"]')
    expect(Array.from(header.children, child => child.textContent)).toEqual(['alias', waiting.text()])
    expect(header.classList).toContain('bg-gray-200')
    expect(header.classList).toContain('dark:bg-gray-700')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'waiting', trigger: name.element })
    expect(waiting.attributes('aria-expanded')).toBe('false')
    expect(panel().querySelector('[data-testid="intelligence-start"]')).not.toBeNull()
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    if (event === 'click') {
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseleave')
      await vi.advanceTimersByTimeAsync(200)
      expect(panel().style.display).not.toBe('none')
    }
  })

  it.each([
    ['mouseenter', false, 'completed'], ['click', true, 'completed'],
    ['mouseenter', true, 'failed'], ['click', false, 'failed'],
    ['mouseenter', false, 'cancelled'], ['click', true, 'cancelled'],
  ] as const)('switches selected history to the current run for %s, delayed=%s, ending=%s', async (event, delayed, ending) => {
    vi.useFakeTimers()
    const id = 9600 + ['completed', 'failed', 'cancelled'].indexOf(ending) * 2 + Number(delayed)
    const historical = { ...result('mismatch'), upstream_model: 'historical-route', prediction: 'historical-fingerprint' }
    const value = { ...status([model([historical])]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let admit!: (event: IntelligenceTestEvent) => void
    let receive!: (event: IntelligenceTestEvent) => void
    const accepted = task(id, { upstream_model: 'server-route' })
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      admit = callback
      return new Promise(resolve => {
        signal.addEventListener('abort', () => resolve())
        if (!delayed) callback({ event: 'snapshot', data: accepted })
      })
    })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger(event)
    expect(panel().textContent).toContain(historical.prediction)
    const node = panel()
    await click('intelligence-start')
    const selected = wrapper.getComponent(IntelligenceTip).props('tip').target.value
    expect(selected).toMatchObject({ source: 'running', request: 'alias' })
    expect(selected?.round).toBeUndefined()
    expect(selected?.trigger).toBe(wrapper.get('[data-testid="intelligence-model-name"]').element)
    expect(panel()).toBe(node)
    expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).toBeNull()
    expect(panel().textContent).not.toContain(historical.prediction)
    expect(panel().querySelector('[data-testid="intelligence-policy-state"], [data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).not.toBeNull()
    if (delayed) {
      expect(selected?.run?.pending).toBe(true)
      await wrapper.setProps({ status: structuredClone(value) })
      expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.run).toBe(selected?.run)
      expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.disabled).toBe(true)
      admit({ event: 'snapshot', data: accepted })
      await flushPromises()
    }
    const progress = panel().querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')!
    expect(progress.style.display).not.toBe('none')
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'running', taskId: accepted.task_id })
    if (event === 'mouseenter') wrapper.getComponent(IntelligenceTip).props('tip').open(wrapper.getComponent(IntelligenceTip).props('tip').target.value!, true)
    if (ending === 'cancelled') {
      await click('intelligence-cancel')
      expect(cancelIntelligence).toHaveBeenCalledWith(id, accepted.task_id)
      expect(panel().querySelector('[data-testid="intelligence-start"]')).toBeNull()
    }
    receive({ event: 'snapshot', data: { ...accepted, version: 2, status: ending, reason: ending === 'completed' ? undefined : ending === 'failed' ? 'response_error' : 'cancelled', saved: ending === 'completed', ...(ending === 'completed' ? { result: { saved: true, result: { ...result(), upstream_model: 'server-route' } } } : {}) } })
    await flushPromises()
    expect(!!panel().querySelector('[data-testid="intelligence-terminal-progress"]')).toBe(ending !== 'completed')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"], [data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-start"]')).not.toBeNull()
    expect(wrapper.emitted('terminal-pending')).toHaveLength(1)
    if (event === 'click') {
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseleave')
      await vi.advanceTimersByTimeAsync(200)
      expect(panel().style.display).not.toBe('none')
    }
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['alias', undefined, 'server-route', expect.objectContaining({ task_id: accepted.task_id, status: ending, saved: ending === 'completed' })])
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')).not.toBeNull()
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click')
    expect(panel().textContent).toContain(historical.prediction)
    expect(wrapper.get('[data-testid="intelligence-result-lm-detector"]').attributes('aria-expanded')).toBe('true')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })

  it.each(['mouseenter', 'click'] as const)('selects the pending task while starting and restores selected history after rejection (%s)', async event => {
    vi.useFakeTimers()
    const id = event === 'click' ? 9610 : 9611
    const historical = { ...result('mismatch'), upstream_model: 'historical-route', prediction: 'historical-fingerprint' }
    const value = { ...status([model([historical])]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let reject!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      reject = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger(event)
    await click('intelligence-start')
    expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    reject({ event: 'done', data: { reason: 'concurrency_full', saved: false } })
    await flushPromises()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'history', round: historical })
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(panel().textContent).toContain('检测并发已满')
    expect(panel().textContent).toContain(historical.prediction)
    expect(intelligenceRun(id, value.models[0])).toBeUndefined()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['alias', historical, 'historical-route'])
  })

  it('keeps the historical context and anchor when local run ownership is refused', async () => {
    const historical = { ...result('mismatch'), upstream_model: 'historical-route' }
    const wrapper = render(status([model([historical])]), 9612)
    const badge = wrapper.get('[data-testid="intelligence-result-lm-detector"]')
    await badge.trigger('click')
    const begin = vi.spyOn(intelligenceRuntime, 'beginIntelligenceRun').mockReturnValueOnce(undefined)
    try {
      await click('intelligence-start')
      expect(begin).toHaveBeenCalledTimes(1)
      expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'history', round: historical, trigger: badge.element })
      expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
      expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).not.toBeNull()
      expect(testIntelligence).not.toHaveBeenCalled()
      await click('intelligence-view-details')
      expect(wrapper.emitted('open-test')![0]).toEqual(['alias', historical, 'historical-route'])
    } finally { begin.mockRestore() }
  })

  it('restores a shared virtual row after admission without cancelling or repeating its POST', async () => {
    vi.useFakeTimers()
    const id = 443
    const shown = ref(true)
    const value = { ...status(), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let admit!: (event: IntelligenceTestEvent) => void
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      admit = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const List = defineComponent({
      components: { AccountIntelligenceStatus, IntelligenceTip },
      setup() { const tip = createIntelligenceTip(); provide(intelligenceTipKey, tip); return { tip, shown, value, id } },
      template: '<AccountIntelligenceStatus v-if="shown" :account-id="id" :status="value"/><IntelligenceTip :tip="tip"/>',
    })
    const wrapper = mount(List, { attachTo: document.body, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-waiting"]').trigger('mouseenter')
    await click('intelligence-start')
    shown.value = false
    await flushPromises()
    admit({ event: 'snapshot', data: task(id) })
    await flushPromises()
    shown.value = true
    await flushPromises()
    await wrapper.get('[data-testid="intelligence-running"]').trigger('mouseenter')
    await flushPromises()
    receive({ event: 'snapshot', data: task(id) })
    await flushPromises()
    await vi.advanceTimersByTimeAsync(31_000)
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(true)
    expect(panel().style.display).not.toBe('none')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    receive({ event: 'snapshot', data: task(id, { status: 'completed', version: 2 }) })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
  })

  it('starts once in the tip, attaches the first frame, cancels the real current task and waits for terminal', async () => {
    const id = 411
    const value = status([model([result()])])
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: { ...value, runtime_available: true, models: [{ ...model(), running: true, task_id: `task-${id}` }] } } as Account)
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => { admit = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    expect(panel().querySelector('[data-field="models"]')!.className).toContain('bg-emerald-100')
    await click('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.disabled).toBe(true)
    admit({ event: 'snapshot', data: task(id) }); await flushPromises()
    expect(panel().querySelector('[data-field="models"]')!.className).toContain('bg-yellow-100')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, `task-${id}`)
    expect(panel().textContent).toContain('检测中')
    receive({ event: 'snapshot', data: task(id, { version: 2, status: 'cancelled' }) }); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-start"]')).not.toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-terminal-progress"]')!.textContent).toContain('已取消')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(wrapper.emitted('open-test')).toBeUndefined()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![3]).toMatchObject({ task_id: `task-${id}`, status: 'cancelled' })
  })

  it('adopts the actual server route from manual admission and keeps the accepted task isolated', async () => {
    const id = 9450
    const value = { ...status([model([result()])]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let admit!: (event: IntelligenceTestEvent) => void
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => { admit = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    await click('intelligence-start')
    admit({ event: 'snapshot', data: task(id, { account_id: id + 1, upstream_model: 'server-route' }) })
    admit({ event: 'snapshot', data: task(id, { request_model: 'wrong-alias', upstream_model: 'server-route' }) })
    await flushPromises()
    expect(observeIntelligence).not.toHaveBeenCalled()
    admit({ event: 'snapshot', data: task(id, { upstream_model: 'server-route', expected_model_id: 'server-fingerprint' }) })
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledWith(id, `task-${id}`, expect.any(AbortSignal), expect.any(Function))
    expect(intelligenceRun(id, value.models[0])).toBeUndefined()
    const actual = { ...value.models[0]!, model: 'server-route' }
    expect(intelligenceRun(id, actual)?.taskId).toBe(`task-${id}`)
    admit({ event: 'snapshot', data: task(id, { task_id: 'another-task', upstream_model: 'other-route', version: 99 }) })
    receive({ event: 'snapshot', data: task(id, { version: 99, status: 'failed', reason: 'lease_lost' }) })
    await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-terminal-progress"]')).toBeNull()
    const conclusion = { ...result(), upstream_model: 'server-route', expected_model_id: 'server-fingerprint' }
    receive({ event: 'snapshot', data: task(id, { upstream_model: 'server-route', expected_model_id: 'server-fingerprint', version: 2, status: 'completed', saved: true, result: { saved: true, result: conclusion } }) })
    await flushPromises()
    expect(panel().querySelector('[data-field="upstreamModel"], [data-field="expectedModel"]')).toBeNull()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['alias', undefined, 'server-route', expect.objectContaining({ upstream_model: 'server-route', expected_model_id: 'server-fingerprint', result: { saved: true, result: conclusion } })])
    expect(intelligenceRun(id, actual)).toBeUndefined()
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it('keeps the admitted task reachable across history before the server route refresh', async () => {
    const id = 18100
    const historical = { ...result('mismatch'), prediction: 'historical-prediction' }
    const value = { ...status([model([historical])]), runtime_available: true }
    const accepted = task(id, { upstream_model: 'accepted-route', expected_model_id: 'accepted-fingerprint' })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: accepted }) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, emit) => {
      emit({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    await click('intelligence-start')
    expect(wrapper.getComponent(IntelligenceProgressSummary).props()).toMatchObject({ taskId: accepted.task_id, upstreamModel: 'accepted-route' })
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.disabled).toBe(false)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('不匹配')
    expect(panel().textContent).toContain(historical.prediction)
    await wrapper.get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    expect(wrapper.getComponent(IntelligenceProgressSummary).props()).toMatchObject({ taskId: accepted.task_id, upstreamModel: 'accepted-route' })
    expect(panel().textContent).not.toContain(historical.prediction)
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, accepted.task_id)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['alias', undefined, 'accepted-route', expect.objectContaining({ task_id: accepted.task_id, upstream_model: 'accepted-route', expected_model_id: 'accepted-fingerprint' })])
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalled()
    for (const call of vi.mocked(observeIntelligence).mock.calls) expect(call.slice(0, 2)).toEqual([id, accepted.task_id])
    expect(value.models[0]!.model).toBe('upstream')
  })

  it.each([
    { reason: 'cancelled', verdict: 'match', used: 1, source: 'manual', saved: true, id: 9300, status: 'cancelled' },
    { reason: 'timeout', verdict: 'mismatch', used: 2, source: 'background', saved: false, id: 9301, status: 'failed' },
    { reason: 'http_429_retry_exhausted', verdict: 'prediction_only', used: 3, source: 'manual', saved: false, id: 9302, status: 'completed' },
    { reason: 'match', verdict: 'match', used: 1, source: 'background', saved: true, id: 9303, status: 'completed' },
  ] as const)('retains a $source $verdict tooltip after $reason with saved=$saved', async ({ reason, verdict, used, saved, id, source, status: taskStatus }) => {
    const value = { ...status([{ ...model([result('mismatch')]),  blocked: true, scheduling_state: 'blocked', ...(source === 'background' ? { running: true, task_id: `task-${id}` } : {}) }]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let receive!: (event: IntelligenceTestEvent) => void
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => { admit = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    await flushPromises()
    if (source === 'manual') {
      await click('intelligence-start')
      admit({ event: 'snapshot', data: task(id) }); await flushPromises()
    }
    const conclusion = { ...result(verdict), execution: { ...result(verdict).execution, reason: reason === 'match' ? undefined : reason }, analysis: { ...result(verdict).analysis, valid_samples: used } }
    receive({ event: 'snapshot', data: task(id, { source, version: 2, status: taskStatus, reason: saved ? reason : 'storage_error', saved, result: { result: conclusion, saved } }) })
    await flushPromises()
    if (source === 'manual') {
      expect(panel().querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
      expect(panel().querySelector('[data-field="tooltipSamples"]')!.textContent).toContain(String(used))
      if (verdict === 'match') {
        expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
        expect(panel().querySelector('[data-testid="intelligence-terminal-progress"]')).toBeNull()
      } else {
        expect(panel().querySelector('[data-testid="intelligence-terminal-progress"]')!.textContent).toContain('已完成')
        expect(panel().querySelector('[data-testid="intelligence-terminal-save-status"]')).not.toBeNull()
      }
    } else {
      expect(panel().querySelector('[data-testid="intelligence-terminal-progress"]')).toBeNull()
      expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
      expect(panel().querySelector('[data-field="tooltipSamples"], [data-testid="intelligence-terminal-save-status"]')).toBeNull()
    }
    expect(testIntelligence).toHaveBeenCalledTimes(source === 'manual' ? 1 : 0)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['alias', undefined, 'upstream', expect.objectContaining({ task_id: `task-${id}`, source, status: taskStatus, reason: saved ? reason : 'storage_error', saved, result: { result: conclusion, saved } })]])
    const snapshot = wrapper.emitted('open-test')![0]![3] as IntelligenceTaskSnapshot
    expect(snapshot.result!.result!.analysis.valid_samples).toBe(used)
    expect(snapshot.result!.result!.comparison.status).toBe(verdict)
    expect(snapshot.result!.result!.execution.reason).toBe(reason === 'match' ? undefined : reason)
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it.each([
    { reason: 'cancelled', source: 'manual', id: 9360 },
    { reason: 'lease_lost', source: 'background', id: 9361 },
  ] as const)('shows the actual $source failure after $reason without inferring a conclusion', async ({ reason, source, id }) => {
    const value = { ...status([{ ...model([result()]), running: true, task_id: `task-${id}` }]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    await flushPromises()
    const incomplete = { ...result(), execution: { ...result().execution, status: 'failed', reason }, analysis: { ...result().analysis, status: 'failed', valid_samples: 0, probability: null }, comparison: { status: 'unknown' } }
    receive({ event: 'snapshot', data: task(id, { source, status: reason === 'cancelled' ? 'cancelled' : 'failed', reason, result: { saved: false, result: incomplete } }) })
    await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-terminal-progress"], [data-testid="intelligence-round-verdict"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('正常')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![3]).toMatchObject({ source, status: reason === 'cancelled' ? 'cancelled' : 'failed', reason, saved: false, result: { saved: false, result: incomplete } })
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('hides an accepted automatic run when support expires while retaining task ownership', async () => {
    const id = 9400
    const value = { ...status([{ ...model([result()]), running: true, task_id: `task-${id}` }]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    await flushPromises()
    receive({ event: 'snapshot', data: task(id, { source: 'background', expected_model_id: 'original-fingerprint', version: 4 }) })
    await flushPromises()
    const ownership = intelligenceRun(id, value.models[0]!)
    expect(ownership?.taskId).toBe(`task-${id}`)
    const changed = { ...value, models: [{ ...value.models[0]!, paused_reason: 'unsupported_model' }] }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: changed } as Account)
    await wrapper.setProps({ status: changed })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(false)
    expect(panel().style.display).toBe('none')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toBeUndefined()
    expect(intelligenceRun(id, changed.models[0]!)).toBe(ownership)
    expect(changed.models[0]!.history).toEqual(value.models[0]!.history)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it('keeps a historical classification reason out of supplemental tooltip diagnostics', async () => {
    const wrapper = render(status([model([{ ...result(), execution: { ...result().execution, reason: ["match", "mismatch", "prediction_only"].includes('match' || "") ? undefined : 'match' }, analysis: { ...result().analysis } }])]))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    expect(panel().querySelector('[data-field="endingReason"]')).toBeNull()
  })

  it('keeps a historical conclusion with a safe ending reason and hides untrusted body text', async () => {
    const wrapper = render(status([model([{ ...result(), execution: { ...result().execution, reason: ["match", "mismatch", "prediction_only"].includes('http_429_retry_exhausted' || "") ? undefined : 'http_429_retry_exhausted' }, analysis: { ...result().analysis } }])]))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('alias')
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
    expect(panel().querySelector('[data-field="endingReason"]')).toBeNull()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]![1]).toMatchObject({ execution: { reason: 'http_429_retry_exhausted' } })
    await wrapper.setProps({ status: status([model([{ ...result(), execution: { ...result().execution, reason: ["match", "mismatch", "prediction_only"].includes('http_429_retry_exhausted Bearer secret body' || "") ? undefined : 'http_429_retry_exhausted Bearer secret body' }, analysis: { ...result().analysis } }])]) })
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click')
    expect(panel().textContent).not.toContain('Bearer secret')
    expect(panel().querySelector('[data-field="endingReason"]')).toBeNull()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![1]![1]).toMatchObject({ execution: { reason: 'http_429_retry_exhausted Bearer secret body' } })
  })

  it.each(['mouseenter', 'focus', 'click', 'touch'] as const)('separates running, model and historical content through %s while preserving task actions', async event => {
    const id = 420 + ['mouseenter', 'focus', 'click', 'touch'].indexOf(event)
    const historical = { ...result('mismatch'), prediction: 'historical-fingerprint' }
    const value = { ...status([{ ...model([historical]),  blocked: true, scheduling_state: 'blocked' as const, running: true, task_id: `task-${id}` }]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      callback({ event: 'snapshot', data: task(id) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(value, id)
    await wrapper.setProps({ snapshotScope: 17 })
    const open = async (testId: string) => {
      const trigger = wrapper.get(`[data-testid="${testId}"]`)
      if (event === 'touch') await trigger.trigger('touchstart')
      await trigger.trigger(event === 'touch' ? 'click' : event)
      await flushPromises()
    }
    const expectModelSummary = (visible: boolean) => {
      for (const selector of ['[data-testid="intelligence-history-summary"]', '[data-testid="intelligence-current-state"]', '[data-testid="intelligence-policy-state"]']) {
        expect(panel().querySelector(selector) !== null).toBe(visible)
      }
    }
    const expectRunningTitle = () => {
      const title = panel().querySelector('[data-field="models"]')!
      expect(panel().querySelector('[data-testid="intelligence-tooltip-summary"]')!.firstElementChild).toBe(title)
      expect(Array.from(title.children, child => child.textContent)).toEqual(['alias', '检测中'])
      expect(Array.from(title.classList)).toEqual(expect.arrayContaining(['flex', 'items-center', 'justify-center', 'gap-2', 'rounded', 'bg-yellow-100', 'text-yellow-700', 'dark:bg-yellow-900/30', 'dark:text-yellow-400']))
      expect(title.textContent).not.toContain('upstream')
      expect(title.textContent).not.toContain(historical.prediction)
    }
    await open('intelligence-running')
    expectModelSummary(false)
    expectRunningTitle()
    expect(wrapper.get('[data-testid="intelligence-running"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="intelligence-model-name"]').attributes('aria-expanded')).toBe('false')
    const progress = wrapper.getComponent(IntelligenceProgressSummary)
    expect(progress.props()).toMatchObject({ accountId: id, requestModel: 'alias', upstreamModel: 'upstream', snapshotScope: 17 })
    const live = panel().querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')!
    expect(live.style.display).not.toBe('none')
    const initial = live.textContent
    receive({ event: 'snapshot', data: task(id, { version: 2, source: 'background' }) })
    await flushPromises()
    expect(live.textContent).not.toBe(initial)
    expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).toBeNull()
    await open('intelligence-model-name')
    expectModelSummary(true)
    const modelTitle = panel().querySelector('[data-field="models"]')!
    expect(Array.from(modelTitle.children, child => child.textContent)).toEqual(['alias', '', historical.prediction])
    expect(modelTitle.children[0]!.classList).toContain('bg-emerald-100')
    expect(modelTitle.children[2]!.classList).toContain('bg-red-100')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    expect(wrapper.get('[data-testid="intelligence-running"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="intelligence-model-name"]').attributes('aria-expanded')).toBe('true')
    expect(panel().querySelector('[data-testid="intelligence-running-progress"]')).toBe(live)
    expect(live.style.display).not.toBe('none')
    await open('intelligence-running')
    expectModelSummary(false)
    expectRunningTitle()
    expect(panel().querySelector('[data-testid="intelligence-running-progress"]')).toBe(live)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, `task-${id}`)
    const latestSnapshot = task(id, { version: 3, source: 'background' })
    receive({ event: 'snapshot', data: latestSnapshot }); await flushPromises()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['alias', undefined, 'upstream', latestSnapshot]])
    expect(panel().style.display).toBe('none')
    await open('intelligence-result-lm-detector')
    expectModelSummary(false)
    const historicalTitle = panel().querySelector('[data-field="models"]')!
    expect(historicalTitle.textContent).toContain(historical.prediction)
    expect(historicalTitle.textContent).not.toContain('检测中')
    expect(historicalTitle.classList.contains('bg-yellow-100')).toBe(false)
    expect(panel().querySelector('[data-field="tooltipCheckedAt"]')).not.toBeNull()
    expect(panel().querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')!.style.display).toBe('none')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![1]).toEqual(['alias', historical, 'upstream'])
    expect(testIntelligence).not.toHaveBeenCalled()
  })

  it('keeps admission alive after unmount and closes it at its deadline without cancelling the task', async () => {
    vi.useFakeTimers()
    let signal!: AbortSignal
    vi.mocked(testIntelligence).mockImplementation((_id, _request, abort) => {
      signal = abort
      return new Promise(resolve => abort.addEventListener('abort', () => resolve()))
    })
    const wrapper = render(status(), 413)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    await click('intelligence-start')
    wrapper.unmount()
    wrappers.splice(wrappers.indexOf(wrapper), 1)
    await flushPromises()
    expect(signal.aborted).toBe(false)
    await vi.advanceTimersByTimeAsync(30_000)
    expect(signal.aborted).toBe(true)
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })

  it('keeps selected history while observing and cancelling a newer task; closing only releases observation', async () => {
    const id = 412
    const value = { ...status([{ ...model([result()]), running: true, task_id: `task-${id}` }]), runtime_available: true }
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    let signal!: AbortSignal
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, abort, callback) => { signal = abort; callback({ event: 'snapshot', data: task(id) }); return new Promise(resolve => abort.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter'); await flushPromises()
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('alias')
    expect(panel().querySelector('[data-testid="intelligence-round-verdict"]')!.textContent).toBe('匹配')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, `task-${id}`)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['alias', result(), 'upstream'])
    expect(signal.aborted).toBe(true)
    expect(cancelIntelligence).toHaveBeenCalledTimes(1)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
})

describe('linked sampling history', () => {
  const fixture = () => {
    const history = rounds('match', 'match', 'mismatch', 'match', 'mismatch').map(item => ({ ...item, request_model: 'A', upstream_model: 'upstream-A', prediction: item.comparison.status === 'match' ? 'A' : 'detected' }))
    const source: IntelligenceLinkedSource = { group_id: 'group-A', request_model: 'A', upstream_model: 'upstream-A', is_member: true, blocked: true, scheduling_state: 'blocked', latest_available: true, latest_attempt_available: true, latest: history.at(-1), latest_attempt: history.at(-1) }
    const targets = ['A', 'B', 'C', 'D'].map(request => ({ ...model(request === 'A' ? history : []), request_model: request, model: `upstream-${request}`, blocked: true, scheduling_state: 'blocked' as const, linked_sources: [{ ...source }], ...(request === 'A' ? { latest: history.at(-1), latest_attempt: history.at(-1) } : {}) }))
    return status(targets)
  }
  const row = (wrapper: ReturnType<typeof render>, request: string) => wrapper.findAll('[data-testid="intelligence-model-tag"]').find(item => item.get('[data-testid="intelligence-model-name"]').text() === request)!
  const history = (wrapper: ReturnType<typeof render>, request: string) => row(wrapper, request).findAll('[data-testid="intelligence-result-lm-detector"]')
  const emptyFixture = () => {
    const source: IntelligenceLinkedSource = { group_id: 'group-astra', request_model: 'gpt-6-astra', upstream_model: 'gpt-6-astra', is_member: true, blocked: false, latest_available: true, latest_attempt_available: true }
    return { ...status(['gpt-6-astra', 'gpt-6.1-sol', 'gpt-6-luna'].map((request, index) => ({ ...model(), request_model: request, model: request, paused_reason: 'no_history', linked_sources: index < 2 ? [{ ...source }] : [] }))), runtime_available: true }
  }

  it('shares the live source task across four members and leaves an independent model waiting', async () => {
    const id = 16310
    const value = fixture()
    value.models.push({ ...model(), request_model: 'outside', model: 'outside-route' })
    Object.assign(value.models[0]!, { running: true, task_id: 'shared-four', running_until: new Date(Date.now() + 60_000).toISOString() })
    const accepted = task(id, { task_id: 'shared-four', request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'group-A' })
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      callback({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    for (const request of ['A', 'B', 'C', 'D']) expect(row(wrapper, request).findAll('[data-testid="intelligence-running"]')).toHaveLength(1)
    expect(row(wrapper, 'outside').get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
    const shared = row(wrapper, 'C').get('[data-testid="intelligence-running"]')
    await shared.trigger('click'); await flushPromises()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'A', upstreamModel: 'upstream-A', source: 'running' })
    expect(shared.attributes('aria-expanded')).toBe('true')
    expect(row(wrapper, 'A').get('[data-testid="intelligence-running"]').attributes('aria-expanded')).toBe('false')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, 'shared-four')
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(testIntelligence).not.toHaveBeenCalled()
    receive({ event: 'snapshot', data: { ...accepted, version: 2, status: 'cancelled' } })
    await flushPromises()
    expect(wrapper.findAll('[data-testid="intelligence-running"]')).toHaveLength(0)
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.trigger).toBe(row(wrapper, 'A').get('[data-testid="intelligence-model-name"]').element)
  })

  it.each(['A', 'B'])('shares only verified %s admission while waiting and migrates every badge to the accepted source task', async initiator => {
    const id = initiator === 'B' ? 16311 : 16327
    const value = fixture()
    value.models.push({ ...model(), request_model: 'outside', model: 'outside-route' })
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      admit = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const accepted = task(id, { task_id: 'member-admission', request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'group-A', linked_request_model: initiator })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      callback({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    await row(wrapper, initiator).get('[data-testid="intelligence-model-name"]').trigger('click')
    await click('intelligence-start')
    for (const request of ['A', 'B', 'C', 'D']) expect(row(wrapper, request).findAll('[data-testid="intelligence-running"]')).toHaveLength(1)
    expect(row(wrapper, 'outside').find('[data-testid="intelligence-running"]').exists()).toBe(false)
    await row(wrapper, 'C').get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    expect(observeIntelligence).not.toHaveBeenCalled()
    admit({ event: 'snapshot', data: accepted }); await flushPromises()
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, accepted.task_id)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    for (const request of ['A', 'B', 'C', 'D']) expect(row(wrapper, request).findAll('[data-testid="intelligence-running"]')).toHaveLength(1)
  })

  it('keeps shared pending cancellation disabled beside an old completed period until admission identifies the new task', async () => {
    const id = 16312
    const value = fixture()
    for (const item of value.models) item.linked_sources![0]!.period = { group_id: 'group-A', task_id: 'old-completed', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'B', source: 'manual', status: 'completed', started_at: '', next_allowed_at: '', config_valid: true }
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => { admit = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const accepted = task(id, { task_id: 'new-admission', request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'group-A', linked_request_model: 'B' })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { callback({ event: 'snapshot', data: accepted }); return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    await row(wrapper, 'B').get('[data-testid="intelligence-model-name"]').trigger('click'); await click('intelligence-start')
    await row(wrapper, 'C').get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.disabled).toBe(true)
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.disabled).toBe(true)
    expect(observeIntelligence).not.toHaveBeenCalled()
    admit({ event: 'snapshot', data: accepted }); await flushPromises()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.disabled).toBe(false)
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).toHaveBeenCalledWith(id, 'new-admission')
  })

  it.each([false, true])('keeps projected member and local shared actions distinct when their upstream is shared=%s', async sameUpstream => {
    const id = sameUpstream ? 16328 : 16313
    const value = fixture()
    Object.assign(value.models[1]!, { running: true, task_id: 'independent-B', ...(sameUpstream ? { model: 'upstream-A' } : {}) })
    const shared = beginIntelligenceRun(id, value.models[0]!, undefined, value.models[0]!.linked_sources![0])!
    shared.bind('shared-A', 'A', 'upstream-A', 'group-A')
    const connected: string[] = []
    vi.mocked(observeIntelligence).mockImplementation((_id, taskId, signal, callback) => {
      connected.push(taskId)
      callback({ event: 'snapshot', data: task(id, { task_id: taskId, request_model: taskId === 'shared-A' ? 'A' : 'B', upstream_model: taskId === 'shared-A' || sameUpstream ? 'upstream-A' : 'upstream-B' }) })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    const badges = row(wrapper, 'B').findAll('[data-testid="intelligence-running"]')
    expect(badges).toHaveLength(2)
    for (const [request, taskId] of [['B', 'independent-B'], ['A', 'shared-A']]) {
      await badges.find(button => button.attributes('aria-label') === `检测中 · ${request}`)!.trigger('click'); await flushPromises()
      await click('intelligence-cancel')
      expect(cancelIntelligence).toHaveBeenLastCalledWith(id, taskId)
      expect(connected.at(-1)).toBe(taskId)
    }
    expect(testIntelligence).not.toHaveBeenCalled()
    shared.finish()
  })

  it('validates the admitted group even after switching away from the launching tip', async () => {
    const id = 16314
    const value = fixture()
    value.models.push({ ...model(), request_model: 'outside', model: 'outside-route' })
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => { admit = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = render(value, id)
    await row(wrapper, 'B').get('[data-testid="intelligence-model-name"]').trigger('click'); await click('intelligence-start')
    await row(wrapper, 'outside').get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    admit({ event: 'snapshot', data: task(id, { task_id: 'foreign-group', request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'other-group', linked_request_model: 'B' }) }); await flushPromises()
    expect(intelligenceRun(id, value.models[0])?.linkedSource).toBeUndefined()
    for (const request of ['B', 'C', 'D']) expect(row(wrapper, request).find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })

  it.each(['completed', 'failed', 'cancelled', 'discarded', 'expired'] as const)('clears all linked badges after %s while a stale running period remains', async ending => {
    vi.useFakeTimers()
    const id = 16320 + ['completed', 'failed', 'cancelled', 'discarded', 'expired'].indexOf(ending)
    const value = fixture()
    const source = value.models[0]!
    Object.assign(source, { running: true, task_id: 'settled-source', running_until: new Date(Date.now() + 600_000).toISOString() })
    for (const item of value.models) item.linked_sources![0]!.period = { group_id: 'group-A', task_id: 'settled-source', request_model: 'A', upstream_model: 'upstream-A', trigger_request_model: 'A', source: 'manual', status: 'running', started_at: '', next_allowed_at: new Date(Date.now() + 3_600_000).toISOString(), config_valid: true }
    const slot = beginIntelligenceRun(id, source, undefined, source.linked_sources![0])!
    slot.bind('settled-source', 'A', 'upstream-A', 'group-A')
    const wrapper = render(value, id)
    expect(wrapper.findAll('[data-testid="intelligence-running"]')).toHaveLength(4)
    if (ending === 'expired') await vi.advanceTimersByTimeAsync(600_001)
    else intelligenceRuntime.recordIntelligenceTerminal(task(id, { task_id: 'settled-source', version: 2, request_model: 'A', upstream_model: 'upstream-A', status: ending === 'discarded' ? 'completed' : ending, discarded: ending === 'discarded' }))
    await nextTick()
    expect(wrapper.findAll('[data-testid="intelligence-running"]')).toHaveLength(0)
    await row(wrapper, 'C').get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-running-progress"]')).toBeNull()
    expect(observeIntelligence).not.toHaveBeenCalled()
  })

  it('keeps local member tasks on their request even when they share the source upstream', async () => {
    const id = 16326
    const value = fixture()
    value.models[1]!.model = 'upstream-A'
    const independent = beginIntelligenceRun(id, value.models[1]!)!
    independent.bind('independent-B', 'B', 'upstream-A', null)
    const wrapper = render(value, id)
    expect(row(wrapper, 'B').findAll('[data-testid="intelligence-running"]')).toHaveLength(1)
    for (const request of ['A', 'C', 'D']) expect(row(wrapper, request).find('[data-testid="intelligence-running"]').exists()).toBe(false)
    independent.finish()
    await nextTick()
  })

  it('shows the original waiting button after both empty linked models and the independent model', () => {
    const value = emptyFixture()
    const before = structuredClone(value)
    const wrapper = render(value, 16240)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(2)
    for (const request of ['gpt-6-astra', 'gpt-6.1-sol', 'gpt-6-luna']) {
      const waiting = row(wrapper, request).get('[data-testid="intelligence-waiting"]')
      expect(waiting.text()).toBe('未检测')
      expect(waiting.attributes('aria-label')).toBe(`${request}: 未检测`)
      expect(waiting.classes()).toEqual(expect.arrayContaining(['h-5', 'shrink-0', 'px-1.5', 'text-[10px]', 'bg-gray-100', 'text-gray-600', 'dark:bg-gray-800', 'dark:text-gray-400']))
      expect(row(wrapper, request).find('[data-testid="intelligence-current-result"]').exists()).toBe(false)
      expect(history(wrapper, request)).toHaveLength(0)
    }
    expect(value).toEqual(before)
  })

  it.each(['disabled', 'account_disabled', 'model_disabled'])('labels empty linked models as untested when only automatic detection is %s', paused_reason => {
    const value = emptyFixture()
    value.models.forEach(item => { item.paused_reason = paused_reason })
    value.enabled = false
    const wrapper = render(value, 16241 + ['disabled', 'account_disabled', 'model_disabled'].indexOf(paused_reason))
    for (const request of ['gpt-6-astra', 'gpt-6.1-sol']) expect(row(wrapper, request).get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
  })

  it.each(['bank_unavailable', 'unsupported_model'])('retains the actual %s state for linked models without history', reason => {
    const value = emptyFixture()
    value.models[1]!.paused_reason = reason
    const wrapper = render(value, reason === 'bank_unavailable' ? 16244 : 16245)
    expect(row(wrapper, 'gpt-6-astra').get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
    expect(row(wrapper, 'gpt-6.1-sol').get('[data-testid="intelligence-waiting"]').text()).toBe(reason === 'unsupported_model' ? '不支持' : '已暂停')
  })

  it('preserves a real pause on another current route when the first route only disables automatic detection', () => {
    const value = emptyFixture()
    value.models[1]!.paused_reason = 'model_disabled'
    value.models.push({ ...model(), request_model: 'gpt-6.1-sol', model: 'other-sol-route', paused_reason: 'bank_unavailable', linked_sources: [{ ...value.models[1]!.linked_sources![0]! }] })
    const wrapper = render(value, 16255)
    expect(row(wrapper, 'gpt-6.1-sol').get('[data-testid="intelligence-waiting"]').text()).toBe('已暂停')
  })

  it.each(['match', ''] as const)('does not mistake the running source single-slot history budget for an untested group (%s)', verdict => {
    const value = fixture()
    const origin = value.models[0]!
    const saved = { ...result(verdict), request_model: 'A', upstream_model: 'upstream-A' }
    Object.assign(origin, { history: [saved], latest: saved, latest_attempt: saved, running: true, task_id: `single-slot-${verdict || 'failed'}` })
    value.models.forEach(item => item.linked_sources!.forEach(source => { source.latest = saved; source.latest_attempt = saved }))
    value.history_count = 1
    const wrapper = render(value, verdict ? 16246 : 16247)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(0)
    expect(wrapper.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(row(wrapper, 'A').get('[data-testid="intelligence-running"]').text()).toBe('检测中')
  })

  it.each((['history', 'latest', 'attempt', 'source-latest', 'source-attempt'] as const).flatMap(unavailable => [false, true].map(legacyOrigin => ({ unavailable, legacyOrigin }))))('does not label unknown linked history as untested when $unavailable reads fail (legacy source=$legacyOrigin)', ({ unavailable, legacyOrigin }) => {
    const value = emptyFixture()
    const origin = value.models[0]!
    if (unavailable === 'history') value.history_available = false
    if (unavailable === 'latest') origin.latest_available = false
    if (unavailable === 'attempt') origin.latest_attempt_available = false
    if (unavailable === 'source-latest' || unavailable === 'source-attempt') value.models.forEach(item => item.linked_sources!.forEach(source => { source[unavailable === 'source-latest' ? 'latest_available' : 'latest_attempt_available'] = false }))
    if (legacyOrigin) origin.linked_sources = []
    const wrapper = render(value, 16260 + ['history', 'latest', 'attempt', 'source-latest', 'source-attempt'].indexOf(unavailable) * 2 + Number(legacyOrigin))
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(2)
    for (const request of ['gpt-6-astra', 'gpt-6.1-sol']) expect(row(wrapper, request).find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(row(wrapper, 'gpt-6-luna').get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
  })

  it('keeps a member own result and another blocked source beside an empty shared history', async () => {
    const value = emptyFixture()
    const own = { ...result(), request_model: 'gpt-6.1-sol', upstream_model: 'gpt-6.1-sol', prediction: 'gpt-6.1-sol' }
    Object.assign(value.models[1]!, { history: [own], latest: own })
    value.models[1]!.linked_sources!.push({ group_id: 'extra-group', request_model: 'extra-source', upstream_model: 'extra-route', is_member: false, blocked: true })
    const wrapper = render(value, 16248)
    expect(row(wrapper, 'gpt-6-astra').get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
    const member = row(wrapper, 'gpt-6.1-sol')
    expect(member.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(member.get('[data-testid="intelligence-current-result"]').text()).toBe('✓')
    expect(member.get('[data-testid="intelligence-linked-source"]').text()).toBe('联动阻断 · 来源 extra-source')
    await member.get('[data-testid="intelligence-current-result"]').trigger('click')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['gpt-6.1-sol', own, 'gpt-6.1-sol'])
  })

  it.each(['no_history', 'bank_unavailable'])('keeps a source running without inventing an untested member state and preserves member reason %s', reason => {
    const value = emptyFixture()
    Object.assign(value.models[0]!, { running: true, task_id: `empty-source-${reason}` })
    value.models[1]!.paused_reason = reason
    const wrapper = render(value, reason === 'no_history' ? 16256 : 16257)
    expect(row(wrapper, 'gpt-6-astra').get('[data-testid="intelligence-running"]').text()).toBe('检测中')
    const member = row(wrapper, 'gpt-6.1-sol')
    expect(member.get('[data-testid="intelligence-running"]').text()).toBe('检测中')
    expect(member.find('[data-testid="intelligence-waiting"]').exists()).toBe(reason === 'bank_unavailable')
    if (reason === 'bank_unavailable') expect(member.get('[data-testid="intelligence-waiting"]').text()).toBe('已暂停')
    expect(row(wrapper, 'gpt-6-luna').get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
  })

  it('keeps a member running state beside empty shared history without adding its waiting button', () => {
    const value = emptyFixture()
    Object.assign(value.models[1]!, { running: true, task_id: 'empty-member-running' })
    const wrapper = render(value, 16249)
    expect(row(wrapper, 'gpt-6-astra').get('[data-testid="intelligence-waiting"]').text()).toBe('未检测')
    expect(row(wrapper, 'gpt-6.1-sol').find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(row(wrapper, 'gpt-6.1-sol').get('[data-testid="intelligence-running"]').text()).toBe('检测中')
  })

  it.each(['mouseenter', 'focus', 'click', 'touch'] as const)('opens the empty linked waiting button with the member target through %s', async interaction => {
    const wrapper = render(emptyFixture(), 16250 + ['mouseenter', 'focus', 'click', 'touch'].indexOf(interaction))
    const waiting = row(wrapper, 'gpt-6.1-sol').get<HTMLButtonElement>('[data-testid="intelligence-waiting"]')
    if (interaction === 'focus') waiting.element.focus()
    else {
      if (interaction === 'touch') await waiting.trigger('touchstart')
      await waiting.trigger(interaction === 'touch' ? 'click' : interaction)
    }
    await flushPromises()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'gpt-6.1-sol', upstreamModel: 'gpt-6.1-sol', source: 'waiting' })
    expect(waiting.attributes('aria-expanded')).toBe('true')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['gpt-6.1-sol', undefined, 'gpt-6.1-sol'])
  })

  it('starts and cancels the member from its empty linked waiting button', async () => {
    const id = 16254
    const value = emptyFixture()
    const accepted = task(id, { request_model: 'gpt-6-astra', upstream_model: 'gpt-6-astra', linked_group_id: 'group-astra', linked_request_model: 'gpt-6.1-sol', trigger_request_model: 'gpt-6.1-sol' })
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      callback({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      callback({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    await row(wrapper, 'gpt-6.1-sol').get('[data-testid="intelligence-waiting"]').trigger('click')
    await click('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, 'gpt-6.1-sol', expect.any(AbortSignal), expect.any(Function), 'gpt-6.1-sol')
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, accepted.task_id)
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.request).toBe('gpt-6.1-sol')
  })

  it.each([true, false])('shares the exact source rounds and labels without mutating member records when runtime is available=%s', runtime => {
    const value = { ...fixture(), runtime_available: runtime }
    const before = structuredClone(value)
    const wrapper = render(value, runtime ? 16100 : 16101)
    expect(wrapper.findAll('[data-testid="intelligence-linked-group"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(4)
    expect(wrapper.find('[data-testid="intelligence-linked-source"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    for (const request of ['A', 'B', 'C', 'D']) {
      const marks = history(wrapper, request)
      expect(marks.map(item => item.text())).toEqual(['✓', '✓', '×', '✓', '×'])
      expect(marks.map(item => item.attributes('aria-label'))).toEqual(history(wrapper, 'A').map(item => item.attributes('aria-label')))
      expect(marks.map(item => item.classes())).toEqual(history(wrapper, 'A').map(item => item.classes()))
      expect(marks.every(item => item.attributes('aria-label')!.startsWith('查看来源 A:'))).toBe(true)
    }
    expect(value).toEqual(before)
    expect(value.models.slice(1).every(item => item.history.length === 0 && !item.latest)).toBe(true)
  })

  it.each([[1, 5], [2, 5], [5, 5], [10, 2], [10, 10]] as const)('retains the complete source history in single-row model layouts (limit=%s, available=%s)', (limit, available) => {
    const value = fixture()
    const origin = value.models[0]!
    origin.history = Array.from({ length: available }, (_, index) => ({ ...origin.history[index % origin.history.length]!, round_id: `budget-${index}`, checked_at: new Date(10000 + index * 1000).toISOString() }))
    origin.latest = origin.latest_attempt = origin.history.at(-1)
    value.models.forEach(item => item.linked_sources!.forEach(source => { source.latest = origin.latest; source.latest_attempt = origin.latest_attempt }))
    value.history_count = limit
    const wrapper = render(value, 16200 + limit + available)
    for (const request of ['A', 'B', 'C', 'D']) {
      expect(row(wrapper, request).classes()).toContain('flex-nowrap')
      expect(history(wrapper, request)).toHaveLength(Math.min(limit, available))
    }
    expect(wrapper.findAll('[data-testid="intelligence-current-result"]')).toHaveLength(0)
  })

  it('keeps all ten independent history records in the natural single-row model layout', () => {
    const value = status([model(rounds('match', 'mismatch', 'match', 'match', 'mismatch', 'match', 'match', 'mismatch', 'match', 'match'))])
    value.history_count = 10
    const wrapper = render(value, 16231)
    expect(row(wrapper, 'alias').classes()).toContain('flex-nowrap')
    expect(history(wrapper, 'alias')).toHaveLength(10)
    expect(wrapper.find('[data-testid="intelligence-linked-chain"]').exists()).toBe(false)
  })

  it('defaults overflowing results to the latest entry on mount, start and append while preserving manual history browsing', async () => {
    const originalObserver = globalThis.ResizeObserver
    const originalStyle = window.getComputedStyle.bind(window)
    const observers: Array<{ callback: ResizeObserverCallback; observed: Set<Element>; disconnect: ReturnType<typeof vi.fn> }> = []
    vi.stubGlobal('ResizeObserver', class {
      observed = new Set<Element>()
      disconnect = vi.fn(() => this.observed.clear())
      constructor(public callback: ResizeObserverCallback) { observers.push(this) }
      observe(element: Element) { this.observed.add(element) }
      unobserve(element: Element) { this.observed.delete(element) }
    })
    let available = 80
    let total = 200
    const clientWidth = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return this.classList.contains('intelligence-model-content') ? available : 0 })
    const scrollWidth = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return this.classList.contains('intelligence-model-content') ? total : 0 })
    const styles = vi.spyOn(window, 'getComputedStyle').mockImplementation(element => element.classList.contains('intelligence-model-content') ? { overflowX: 'auto' } as CSSStyleDeclaration : originalStyle(element))
    try {
      const value = status([model(rounds('match', 'match', 'match', 'match', 'match', 'match', 'match', 'match', 'match', 'match'))])
      value.history_count = 10
      const wrapper = render(value, 16341)
      await flushPromises()
      const content = wrapper.get<HTMLElement>('.intelligence-model-content')
      const observer = observers.find(item => item.observed.has(content.element))!
      const resize = () => observer.callback([{ target: content.element } as ResizeObserverEntry], observer as unknown as ResizeObserver)
      expect(content.element.scrollLeft).toBe(120)
      content.element.scrollLeft = 0
      await content.trigger('scroll')
      await wrapper.setProps({ status: structuredClone(value) })
      expect(content.element.scrollLeft).toBe(0)
      const polled = structuredClone(value)
      polled.models[0]!.linked_sources = [{ group_id: 'unavailable-source', request_model: 'source', upstream_model: 'source-route', is_member: true, blocked: false }]
      await wrapper.setProps({ status: structuredClone(polled) })
      expect(content.element.scrollLeft).toBe(0)
      polled.models[0]!.linked_sources![0]!.blocked = true
      await wrapper.setProps({ status: structuredClone(polled) })
      expect(content.element.scrollLeft).toBe(0)
      polled.models[0]!.paused_reason = 'bank_unavailable'
      await wrapper.setProps({ status: structuredClone(polled) })
      expect(content.element.scrollLeft).toBe(0)
      await wrapper.setProps({ status: structuredClone(value) })
      expect(content.element.scrollLeft).toBe(0)
      available = 100
      resize()
      expect(content.element.scrollLeft).toBe(0)
      content.element.scrollLeft = total - available
      await content.trigger('scroll')
      available = 60
      resize()
      expect(content.element.scrollLeft).toBe(140)

      content.element.scrollLeft = 0
      await content.trigger('scroll')
      const run = beginIntelligenceRun(16341, value.models[0]!)!
      total = 222
      await flushPromises()
      expect(content.element.scrollLeft).toBe(162)
      content.element.scrollLeft = 0
      await content.trigger('scroll')
      run.bind('default-end-run', 'alias', 'upstream')
      await flushPromises()
      expect(content.element.scrollLeft).toBe(0)
      run.finish()
      await flushPromises()
      expect(content.element.scrollLeft).toBe(0)
      const completed = structuredClone(value)
      completed.models[0]!.history.push({ ...result(), round_id: 'appended-result', checked_at: '2026-01-02T00:00:00Z' })
      total = 200
      await wrapper.setProps({ status: completed })
      expect(content.element.scrollLeft).toBe(140)
      wrapper.unmount()
      wrappers.splice(wrappers.indexOf(wrapper), 1)
      expect(observer.disconnect).toHaveBeenCalledTimes(1)
    } finally {
      clientWidth.mockRestore(); scrollWidth.mockRestore(); styles.mockRestore()
      vi.stubGlobal('ResizeObserver', originalObserver)
    }
  })

  it('resolves a source row without its own legacy linked reference and leaves independent rows unchanged', () => {
    const value = fixture()
    value.models[0]!.linked_sources = []
    value.models.push({ ...model([result()]), request_model: 'independent', model: 'upstream' })
    const wrapper = render(value, 16102)
    expect(history(wrapper, 'B')).toHaveLength(5)
    expect(row(wrapper, 'A').find('[data-testid="intelligence-linked-chain"]').exists()).toBe(true)
    expect(row(wrapper, 'independent').find('[data-testid="intelligence-linked-chain"]').exists()).toBe(false)
    expect(row(wrapper, 'independent').classes()).toEqual(expect.arrayContaining(['grid', 'flex-nowrap']))
    expect(history(wrapper, 'independent')[0]!.attributes('aria-label')).toMatch(/^independent:/)
  })

  it('uses the exact source upstream and excludes foreign rounds while retaining archived routes outside the shared list', () => {
    const value = fixture()
    const valid = value.models[0]!.history[0]!
    const foreign = { ...valid, round_id: 'foreign-round', upstream_model: 'old-route', prediction: 'foreign-target' }
    value.models[0]!.history = [valid, foreign]
    value.models[0]!.latest = valid
    value.models[0]!.latest_attempt = valid
    value.models.push({ ...model([foreign]), request_model: 'A', model: 'old-route', paused_reason: 'configuration_changed' })
    const wrapper = render(value, 16103)
    for (const request of ['A', 'B', 'C', 'D']) {
      expect(history(wrapper, request)).toHaveLength(1)
      expect(history(wrapper, request)[0]!.attributes('aria-label')).toContain(valid.checked_at)
    }
    expect(value.models.at(-1)!.history).toEqual([foreign])
  })

  it('keeps another current upstream policy on the source row outside the shared source history', async () => {
    const value = fixture()
    const other = { ...result(), round_id: 'other-source-policy', request_model: 'A', upstream_model: 'other-A', prediction: 'A' }
    value.models.unshift({ ...model([other]), request_model: 'A', model: 'other-A', latest: other, linked_sources: [{ ...value.models[0]!.linked_sources![0]! }] })
    const wrapper = render(value, 16105)
    expect(history(wrapper, 'A')).toHaveLength(5)
    expect(row(wrapper, 'A').get('[data-testid="intelligence-current-result"]').text()).toBe('✓')
    await row(wrapper, 'A').get('[data-testid="intelligence-current-result"]').trigger('click')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['A', other, 'other-A'])
    await row(wrapper, 'B').get('[data-testid="intelligence-linked-chain"]').trigger('click')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'A', upstreamModel: 'upstream-A' })
  })

  it('keeps separate valid sampling groups and routes each borrowed round to its own source', async () => {
    const value = fixture()
    const second = fixture()
    second.models.forEach((item, index) => {
      item.request_model = ['X', 'Y', 'Z', 'W'][index]!
      item.model = `upstream-${item.request_model}`
      item.history.forEach(round => { round.request_model = 'X'; round.upstream_model = 'upstream-X' })
      item.linked_sources!.forEach(source => { source.group_id = 'group-X'; source.request_model = 'X'; source.upstream_model = 'upstream-X' })
    })
    value.models.push(...second.models)
    const wrapper = render(value, 16106)
    expect(wrapper.findAll('[data-testid="intelligence-linked-group"]')).toHaveLength(2)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(8)
    expect(history(wrapper, 'B')[0]!.attributes('aria-label')).toMatch(/^查看来源 A:/)
    expect(history(wrapper, 'Y')[0]!.attributes('aria-label')).toMatch(/^查看来源 X:/)
    await history(wrapper, 'Y')[0]!.trigger('click')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['X', second.models[0]!.history[0], 'upstream-X'])
    const running = structuredClone(value)
    Object.assign(running.models[0]!, { running: true, task_id: 'group-A-running' })
    await wrapper.setProps({ status: running })
    for (const request of ['A', 'B', 'C', 'D']) expect(row(wrapper, request).findAll('[data-testid="intelligence-running"]')).toHaveLength(1)
    for (const request of ['X', 'Y', 'Z', 'W']) expect(row(wrapper, request).find('[data-testid="intelligence-running"]').exists()).toBe(false)
    Object.assign(running.models[4]!, { running: true, task_id: 'group-X-running' })
    await wrapper.setProps({ status: structuredClone(running) })
    expect(wrapper.findAll('[data-testid="intelligence-running"]')).toHaveLength(8)
  })

  it('replaces shared history and closes the old source owner when the exact source upstream changes', async () => {
    const value = fixture()
    const wrapper = render(value, 16107)
    await row(wrapper, 'B').get('[data-testid="intelligence-linked-chain"]').trigger('click')
    const next = fixture()
    const origin = next.models[0]!
    origin.model = 'new-upstream-A'
    origin.history = origin.history.map((round, index) => ({ ...round, round_id: `new-${index}`, checked_at: new Date(100000 + index * 1000).toISOString(), upstream_model: origin.model }))
    origin.latest = origin.history.at(-1)
    origin.latest_attempt = origin.latest
    next.models.forEach(item => item.linked_sources!.forEach(source => { source.upstream_model = origin.model; source.latest = origin.latest; source.latest_attempt = origin.latest }))
    await wrapper.setProps({ status: next })
    await flushPromises()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toBeUndefined()
    expect(history(wrapper, 'B').map(item => item.attributes('aria-label'))).toEqual(history(wrapper, 'A').map(item => item.attributes('aria-label')))
    expect(history(wrapper, 'B')[0]!.attributes('aria-label')).toContain(origin.history[0]!.checked_at)
    await row(wrapper, 'B').get('[data-testid="intelligence-linked-chain"]').trigger('click')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'A', upstreamModel: 'new-upstream-A' })
    await wrapper.setProps({ status: { ...next, models: next.models.filter(item => item.request_model !== 'A') } })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-linked-chain"]').exists()).toBe(false)
    expect(history(wrapper, 'B')).toHaveLength(0)
    expect(row(wrapper, 'B').find('[data-testid="intelligence-linked-source"]').exists()).toBe(true)
  })

  it('keeps the blocked-source reference while showing one aggregate member state with shared evidence', async () => {
    const value = fixture()
    const own = { ...result(), request_model: 'B', upstream_model: 'upstream-B', prediction: 'B' }
    const blocked = { ...result('mismatch'), request_model: 'X', upstream_model: 'upstream-X', prediction: 'other-X' }
    value.models[1]!.history = [own]
    value.models[1]!.latest = own
    value.models[1]!.blocked = true
    value.models[1]!.linked_sources!.push({ group_id: 'group-X', request_model: 'X', upstream_model: 'upstream-X', is_member: false, blocked: true, latest_available: true, latest_attempt_available: true, latest: blocked })
    const wrapper = render(value, 16104)
    expect(history(wrapper, 'B').map(item => item.text())).toEqual(history(wrapper, 'A').map(item => item.text()))
    expect(row(wrapper, 'B').get('[data-testid="intelligence-linked-chain"]').attributes('aria-label')).toBe('查看来源 A')
    const reference = row(wrapper, 'B').get('[data-testid="intelligence-linked-source"]')
    expect(reference.text()).toBe('联动阻断 · 来源 X')
    expect(reference.classes()).toEqual(expect.arrayContaining(['bg-red-100', 'text-red-700', 'dark:bg-red-900/30', 'dark:text-red-400']))
    expect(reference.classes()).not.toContain('intelligence-linked-chain')
    expect(reference.attributes('aria-label')).toBe('查看 B 的关联信息 · 联动阻断 · 来源 X')
    expect(reference.attributes('title')).toBe(reference.attributes('aria-label'))
    expect(row(wrapper, 'B').get('[data-testid="intelligence-current-result"]').text()).toBe('✓')
    await row(wrapper, 'B').get('[data-testid="intelligence-current-result"]').trigger('click')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.round).toEqual(own)
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['B', own, 'upstream-B'])
    await reference.trigger('click')
    expect(reference.attributes('aria-expanded')).toBe('true')
    expect(panel().querySelectorAll('[data-testid="intelligence-current-state"]')).toHaveLength(1)
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('Bdetected')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'B', upstreamModel: 'upstream-B' })
  })

  it.each(['account', 'global'] as const)('keeps the source chain after restoring %s detection before a new round', async disabledBy => {
    const disabled = fixture()
    const accountDisabled = disabledBy === 'account'
    Object.assign(disabled, { enabled: false, global_enabled: accountDisabled, mode: accountDisabled ? 'disabled' : 'inherit', history_available: true, runtime_available: true })
    const origin = disabled.models[0]!
    const archived = { ...origin.history.at(-1)!, evidence_key: 'old-evidence', policy: { applied: true, reason: 'applied' } }
    const period: NonNullable<IntelligenceLinkedSource['period']> = { group_id: 'group-A', task_id: 'archived-period', source: 'manual', trigger_request_model: 'B', request_model: 'A', upstream_model: 'upstream-A', status: 'running', started_at: '', next_allowed_at: '', config_valid: true }
    const paused = accountDisabled ? 'account_disabled' : 'disabled'
    for (const target of disabled.models) {
      Object.assign(target, { blocked: false, scheduling_state: 'normal', paused_reason: paused })
      Object.assign(target.linked_sources![0]!, { blocked: false, scheduling_state: 'normal', paused_reason: paused, latest: undefined, latest_attempt: archived, period: { ...period } })
    }
    Object.assign(origin, { history: [archived], evidence_key: archived.evidence_key, latest: undefined, latest_attempt: archived })
    const wrapper = render(disabled, accountDisabled ? 16108 : 16109)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(4)

    const inherited = structuredClone(disabled)
    Object.assign(inherited, { enabled: true, global_enabled: true, mode: 'inherit' })
    Object.assign(inherited.models[0]!, { evidence_key: 'current-evidence', latest_attempt: undefined })
    for (const target of inherited.models) {
      target.paused_reason = 'no_history'
      const source = target.linked_sources![0]!
      source.paused_reason = 'no_history'
      source.latest_attempt = undefined
      source.period!.config_valid = false
    }
    await wrapper.setProps({ status: inherited })

    expect(wrapper.findAll('[data-testid="intelligence-linked-group"]')).toHaveLength(1)
    for (const request of ['A', 'B', 'C', 'D']) {
      expect(row(wrapper, request).get('[data-testid="intelligence-linked-chain"]').attributes('aria-label')).toBe('查看来源 A')
      expect(history(wrapper, request)).toHaveLength(1)
    }
    expect(wrapper.find('[data-testid="intelligence-current-result"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-running"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-linked-source"]').exists()).toBe(false)
    await history(wrapper, 'B')[0]!.trigger('click')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['A', archived, 'upstream-A'])
    expect(observeIntelligence).not.toHaveBeenCalled()
  })

  it.each(['multiple-members', 'same-group-conflict', 'missing-source', 'wrong-upstream', 'source-multiple-groups'] as const)('retains own history and existing references for %s', async invalid => {
    const value = fixture()
    const member = value.models[1]!
    const own = { ...result(), round_id: 'own-B', request_model: 'B', upstream_model: 'upstream-B' }
    member.history = [own]
    if (invalid === 'multiple-members') member.linked_sources!.push({ ...member.linked_sources![0]!, group_id: 'group-X', request_model: 'X', upstream_model: 'upstream-X' })
    if (invalid === 'same-group-conflict') member.linked_sources!.push({ ...member.linked_sources![0]!, request_model: 'X', upstream_model: 'upstream-X' })
    if (invalid === 'missing-source') value.models.shift()
    if (invalid === 'wrong-upstream') member.linked_sources![0]!.upstream_model = 'missing-route'
    if (invalid === 'source-multiple-groups') member.linked_sources![0]!.group_id = 'another-group'
    member.blocked = false
    member.scheduling_state = 'unknown'
    member.linked_sources!.forEach(source => { source.blocked = false; source.scheduling_state = 'unknown' })
    const wrapper = render(value, 16110 + ['multiple-members', 'same-group-conflict', 'missing-source', 'wrong-upstream', 'source-multiple-groups'].indexOf(invalid))
    expect(row(wrapper, 'B').find('[data-testid="intelligence-linked-chain"]').exists()).toBe(false)
    expect(history(wrapper, 'B').map(item => item.text())).toEqual(['✓'])
    expect(history(wrapper, 'B')[0]!.attributes('aria-label')).toMatch(/^B:/)
    const references = row(wrapper, 'B').findAll('[data-testid="intelligence-linked-source"]')
    expect(references.length).toBeGreaterThan(0)
    for (const reference of references) {
      expect(reference.text()).toBe('')
      expect(reference.find('svg[aria-hidden="true"]').exists()).toBe(true)
      expect(reference.classes()).toEqual(expect.arrayContaining(['h-5', 'w-5', 'shrink-0', 'justify-center', '!p-0', 'bg-gray-100', 'text-gray-600', 'dark:bg-gray-800', 'dark:text-gray-400']))
      expect(reference.classes()).not.toContain('intelligence-linked-chain')
      expect(reference.classes()).not.toContain('text-purple-700')
      expect(reference.attributes('aria-label')).toMatch(/^查看 B 的关联信息 · 关联结果：[AX]$/)
      expect(reference.attributes('title')).toBe(reference.attributes('aria-label'))
      expect(reference.attributes('aria-expanded')).toBe('false')
    }
    await references[0]!.trigger('click')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'B', upstreamModel: 'upstream-B', source: 'model' })
    expect(references[0]!.attributes('aria-expanded')).toBe('true')
    expect([...panel().querySelectorAll('[data-testid="intelligence-policy-state"]')].map(item => item.textContent)).toEqual(['未知'])
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')).toBeNull()
    expect(member.history).toEqual([own])
  })

  it.each([true, false])('shows a trusted source point when source history is empty and history is available=%s', available => {
    const value = { ...fixture(), history_available: available }
    value.models[0]!.history = []
    value.models[0]!.latest = undefined
    value.models[0]!.latest_attempt = undefined
    const before = structuredClone(value)
    const wrapper = render(value, available ? 16120 : 16121)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(4)
    for (const request of ['A', 'B', 'C', 'D']) expect(history(wrapper, request)).toHaveLength(1)
    expect(wrapper.find('[data-testid="intelligence-waiting"]').exists()).toBe(false)
    expect(value).toEqual(before)
  })

  it('keeps source metadata without a native attempt outside shared history', () => {
    const value = fixture()
    value.models[0]!.history = []
    value.models[0]!.latest = undefined
    value.models[0]!.latest_attempt = undefined
    value.models.forEach(item => item.linked_sources!.forEach(source => {
      source.latest = undefined
      source.latest_attempt = undefined
    }))
    const wrapper = render(value, 16124)
    expect(wrapper.findAll('[data-testid="intelligence-linked-chain"]')).toHaveLength(4)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(0)
  })

  it.each([false, true])('uses the source running state for shared history while preserving the member run (source running=%s)', sourceRunning => {
    const value = fixture()
    Object.assign(value.models[1]!, { running: true, task_id: `member-${sourceRunning}` })
    if (sourceRunning) Object.assign(value.models[0]!, { running: true, task_id: 'source-running' })
    const wrapper = render(value, sourceRunning ? 16123 : 16122)
    for (const request of ['A', 'B', 'C', 'D']) expect(history(wrapper, request)).toHaveLength(sourceRunning ? 4 : 5)
    expect(row(wrapper, 'B').find('[data-testid="intelligence-running"]').exists()).toBe(true)
    expect(row(wrapper, 'A').find('[data-testid="intelligence-running"]').exists()).toBe(sourceRunning)
  })

  it.each(['mouseenter', 'click', 'focus', 'touch'] as const)('opens a borrowed round from %s with member actions and source details', async interaction => {
    const value = fixture()
    const wrapper = render(value, 16130 + ['mouseenter', 'click', 'focus', 'touch'].indexOf(interaction))
    const trigger = history(wrapper, 'B')[0]!
    if (interaction === 'focus') trigger.element.focus()
    else {
      if (interaction === 'touch') await trigger.trigger('touchstart')
      await trigger.trigger(interaction === 'touch' ? 'click' : interaction)
    }
    await flushPromises()
    const selected = wrapper.getComponent(IntelligenceTip).props('tip').target.value
    expect(selected).toMatchObject({ request: 'B', upstreamModel: 'upstream-B', source: 'history', round: value.models[0]!.history[0] })
    expect(panel().querySelector('[data-field="models"]')!.children[0]!.textContent).toBe('B')
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['A', value.models[0]!.history[0], 'upstream-A'])
  })

  it.each(['mouseenter', 'click', 'focus', 'touch'] as const)('opens the precise source from the chain with %s and preserves keyboard escape', async interaction => {
    const value = fixture()
    const wrapper = render(value, 16140 + ['mouseenter', 'click', 'focus', 'touch'].indexOf(interaction))
    const trigger = row(wrapper, 'B').get<HTMLButtonElement>('[data-testid="intelligence-linked-chain"]')
    if (interaction === 'focus') trigger.element.focus()
    else {
      if (interaction === 'touch') await trigger.trigger('touchstart')
      await trigger.trigger(interaction === 'touch' ? 'click' : interaction)
    }
    await flushPromises()
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'A', upstreamModel: 'upstream-A', source: 'model' })
    if (interaction === 'focus') {
      const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
      trigger.element.dispatchEvent(tab)
      await flushPromises()
      expect(tab.defaultPrevented).toBe(true)
      document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await flushPromises()
      expect(panel().style.display).toBe('none')
      expect(document.activeElement).toBe(trigger.element)
    } else {
      await click('intelligence-view-details')
      expect(wrapper.emitted('open-test')![0]).toEqual(['A', undefined, 'upstream-A'])
    }
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it('gives an explicit selected request priority over the borrowed round request', async () => {
    const value = fixture()
    const wrapper = render(value, 16150)
    await history(wrapper, 'B')[0]!.trigger('click')
    wrapper.getComponent(IntelligenceTip).props('tip').target.value!.details(value.models[0]!.history[0], 'explicit-route', 'explicit-request')
    expect(wrapper.emitted('open-test')![0]).toEqual(['explicit-request', value.models[0]!.history[0], 'explicit-route'])
  })

  it('starts and cancels through the member after viewing borrowed history and retains the linked terminal snapshot', async () => {
    const id = 16151
    const value = { ...fixture(), runtime_available: true }
    const accepted = task(id, { request_model: 'A', upstream_model: 'upstream-A', linked_group_id: 'group-A', linked_request_model: 'B', trigger_request_model: 'B' })
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      callback({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      callback({ event: 'snapshot', data: accepted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const wrapper = render(value, id)
    await history(wrapper, 'B')[0]!.trigger('click')
    await click('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, 'B', expect.any(AbortSignal), expect.any(Function), 'upstream-B')
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ request: 'B', source: 'running', taskId: accepted.task_id, trigger: row(wrapper, 'B').get('[data-testid="intelligence-model-name"]').element })
    await click('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, accepted.task_id)
    expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value?.request).toBe('B')
    const terminal = { ...accepted, version: 2, status: 'cancelled' as const, reason: 'cancelled' }
    receive({ event: 'snapshot', data: terminal })
    await flushPromises()
    await click('intelligence-view-details')
    expect(wrapper.emitted('open-test')!.at(-1)).toEqual(['B', undefined, 'upstream-A', expect.objectContaining({ task_id: accepted.task_id, status: 'cancelled', linked_request_model: 'B' })])
  })
})
