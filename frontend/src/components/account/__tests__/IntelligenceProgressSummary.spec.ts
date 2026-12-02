import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
import IntelligenceProgressSummary from '../IntelligenceProgressSummary.vue'
import AccountIntelligenceStatus from '../AccountIntelligenceStatus.vue'
import zh from '@/i18n/locales/zh/admin/accounts'
import en from '@/i18n/locales/en/admin/accounts'
import { refreshIntelligenceAccount } from '@/utils/intelligenceObserver'
import { intelligenceRun, reconcileIntelligenceRuns, releaseIntelligenceRun } from '@/utils/intelligenceRuntime'
import type { Account, IntelligenceStatus, IntelligenceTaskSnapshot, IntelligenceTestEvent } from '@/types'

const api = vi.hoisted(() => ({ getById: vi.fn(), observeIntelligence: vi.fn(), testIntelligence: vi.fn(), cancelIntelligence: vi.fn() }))
vi.mock('@/api/admin/accounts', () => api)
vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
let taskSequence = 0
let task = ''
const status = (): IntelligenceStatus => ({ engine: 'lm-detector', enabled: true, applicable: true, runtime_available: true, mode: 'inherit', mode_valid: true, models: [{ model: 'upstream', request_model: 'alias', running: true, task_id: task,  blocked: false, history: [],  }] })
const snapshot = (patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', account_id: 781, task_id: task, request_model: 'alias', upstream_model: 'upstream', expected_model_id: 'alias', mode: 'observe', version: 1, source: 'background', total: 3, status: 'running', samples: [], saved: false, started_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:02Z', ...patch })
const global = (locale: 'zh' | 'en' = 'zh') => ({ stubs: { teleport: true }, plugins: [createI18n({ legacy: false, locale, messages: { zh: { admin: zh }, en: { admin: en } } })] })
const wrappers: Array<{ unmount: () => void }> = []
let receive: (event: IntelligenceTestEvent) => void
let signal: AbortSignal
let disconnect: () => void
const render = (visible = true, locale: 'zh' | 'en' = 'zh') => {
  const wrapper = mount(IntelligenceProgressSummary, { props: { visible, accountId: 781, requestModel: 'alias', upstreamModel: 'upstream' }, global: global(locale) })
  wrappers.push(wrapper)
  return wrapper
}
beforeEach(() => {
  task = `task-${++taskSequence}`
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
  vi.setSystemTime(new Date('2026-01-01T00:00:10Z'))
  vi.clearAllMocks()
  api.getById.mockResolvedValue({ id: 781, intelligence_status: status() } as Account)
  api.observeIntelligence.mockImplementation((_id, _task, value, callback) => {
    receive = callback
    signal = value
    return new Promise(resolve => {
      disconnect = () => resolve(undefined)
      value.addEventListener('abort', disconnect, { once: true })
    })
  })
})
afterEach(async () => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  await flushPromises()
  const run = intelligenceRun(781, status().models[0])
  if (run?.taskId) releaseIntelligenceRun(781, run.taskId, 'upstream')
  reconcileIntelligenceRuns(781, [])
  vi.useRealTimers()
})

describe('read-only intelligence progress', () => {
  it('only opens observation with a visible tooltip, updates samples, and releases without mutation', async () => {
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { accountId: 781, status: status() }, global: { ...global(), stubs: {} } })
    const tip = () => new DOMWrapper(document.querySelector('[data-testid="intelligence-tip"]')!)
    wrappers.push(wrapper)
    expect(api.getById).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="intelligence-running"]').trigger('click')
    expect(tip().text()).toContain('正在获取进度')
    await flushPromises()
    expect(api.observeIntelligence).toHaveBeenCalledTimes(1)
    receive({ event: 'snapshot', data: snapshot() })
    await flushPromises()
    expect(tip().text()).toContain('正在准备样本')
    receive({ event: 'snapshot', data: snapshot({ version: 2, total: 4, samples: [
      { index: 1, status: 'completed', valid: true, prompt: '', answer: '' },
      { index: 2, status: 'failed', valid: false, prompt: '', answer: '' },
      { index: 3, status: 'running', valid: false, prompt: '', answer: '' },
    ] }) })
    await nextTick()
    expect(tip().text()).toContain('第 3 / 4 个样本')
    expect(tip().text()).toContain('已完成 2 个 · 有效 1 个')
    expect(tip().text()).not.toContain('无效样本')
    expect(tip().text()).toContain('后台自动检测')
    expect(tip().text()).toContain('00:10')
    await vi.advanceTimersByTimeAsync(2000)
    expect(tip().text()).toContain('00:12')
    await wrapper.get('[data-testid="intelligence-running"]').trigger('click')
    expect(signal.aborted).toBe(true)
    expect(api.testIntelligence).not.toHaveBeenCalled()
    expect(api.cancelIntelligence).not.toHaveBeenCalled()
  })

  it('removes progress for an explicitly discarded round without a failure or save warning', async () => {
    const wrapper = render()
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot() })
    await nextTick()
    receive({ event: 'snapshot', data: snapshot({ version: 2, status: 'completed', discarded: true, saved: false, reason: 'account_rate_limited', samples: [] }) })
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-running-progress"]').exists()).toBe(false)
    expect(wrapper.text()).toBe('')
    expect(wrapper.emitted('snapshot')?.at(-1)?.[0]).toMatchObject({ discarded: true, status: 'completed' })
    expect(api.cancelIntelligence).not.toHaveBeenCalled()
  })

  it('shares a connection, preserves remaining viewers and refreshes terminal status', async () => {
    const first = render()
    const second = render()
    await flushPromises()
    expect(api.getById).toHaveBeenCalledTimes(1)
    expect(api.observeIntelligence).toHaveBeenCalledTimes(1)
    receive({ event: 'snapshot', data: snapshot({ samples: [{ index: 4, status: 'running', valid: false, prompt: '', answer: '' }], total: 5 }) })
    await nextTick()
    expect(first.text()).toContain('第 4 / 5 个样本')
    expect(second.text()).toContain('第 4 / 5 个样本')
    await first.setProps({ visible: false })
    expect(signal.aborted).toBe(false)
    receive({ event: 'snapshot', data: snapshot({ version: 2, status: 'cancelled', source: 'manual', updated_at: '2026-01-01T00:00:07Z' }) })
    await flushPromises()
    expect(second.text()).toContain('已取消')
    expect(second.text()).toContain('手动检测')
    expect(second.text()).toContain('00:07')
    expect(second.emitted('refresh')).toBeUndefined()
    expect(second.emitted('terminal')).toEqual([[781, expect.objectContaining({ id: 781 }), undefined, undefined]])
    expect(signal.aborted).toBe(true)
    expect(api.testIntelligence).not.toHaveBeenCalled()
    expect(api.cancelIntelligence).not.toHaveBeenCalled()
  })

  it.each([
    { reason: 'cancelled', verdict: 'match', used: 1, source: 'manual', saved: true, locale: 'zh', status: 'cancelled' },
    { reason: 'timeout', verdict: 'mismatch', used: 2, source: 'background', saved: false, locale: 'en', status: 'failed' },
    { reason: 'http_429_retry_exhausted', verdict: 'prediction_only', used: 3, source: 'manual', saved: false, locale: 'zh', status: 'completed' },
    { reason: 'match', verdict: 'match', used: 1, source: 'background', saved: true, locale: 'en', status: 'completed' },
    { reason: 'cooldown_apply_failed', sampleReason: 'timeout', verdict: 'mismatch', used: 3, source: 'background', saved: true, locale: 'zh', status: 'completed' },
    { reason: 'cooldown_apply_failed', sampleReason: 'http_500', verdict: 'mismatch', used: 3, source: 'manual', saved: true, locale: 'en', status: 'completed' },
    { reason: 'cooldown_context_done', sampleReason: 'cancelled', verdict: 'mismatch', used: 3, source: 'background', saved: true, locale: 'zh', status: 'completed' },
    { reason: 'target_changed', sampleReason: 'timeout', verdict: 'mismatch', used: 3, source: 'manual', saved: true, locale: 'en', status: 'completed' },
    { reason: 'superseded', sampleReason: 'http_500', verdict: 'mismatch', used: 3, source: 'manual', saved: true, locale: 'zh', status: 'completed' },
    { reason: 'evidence_expired', sampleReason: 'cancelled', verdict: 'mismatch', used: 3, source: 'background', saved: true, locale: 'en', status: 'completed' },
  ] as const)('prioritizes $source $verdict after $reason with saved=$saved in $locale', async (entry) => {
    const { reason, verdict, used, locale, saved, source, status } = entry
    const wrapper = render(true, locale)
    await flushPromises()
    const messages = (locale === 'zh' ? zh : en).accounts.intelligence
    const resultReason = 'sampleReason' in entry ? entry.sampleReason : reason
    receive({ event: 'snapshot', data: snapshot({ source, status, saved, reason: saved ? reason : 'storage_error', result: { saved, result: { engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', comparison: { status: verdict || "unknown" }, round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: { status: "completed", completed_samples: 3, total_samples: 3, requests: 3, reason: ["match", "mismatch", "prediction_only"].includes(resultReason || "") ? undefined : resultReason }, analysis: { status: "scored", calibrated: true,  probability: null, valid_samples: used },  } }, samples: [{ index: 1, status: 'completed', valid: true, prompt: '', answer: '' }] }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress-status"]').text()).toContain(status === 'cancelled' ? messages.progressCancelled : status === 'failed' ? messages.progressFailed : messages.progressCompleted)
    expect(wrapper.get('[data-testid="intelligence-progress-status"]').text()).toContain(source === 'background' ? messages.progressBackground : messages.progressManual)
    const execution = verdict
    const diagnostic = status === 'failed' && !saved ? 'storage_error' : reason
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toBe(`${messages.lmDetector[execution]} · ${messages.tooltipSamples}: ${used}`)
    if (reason === 'match') expect(wrapper.find('[data-testid="intelligence-progress-reason"]').exists()).toBe(false)
    else expect(wrapper.get('[data-testid="intelligence-progress-reason"]').text()).toBe(`${messages.endingReason}: ${messages.reasons[diagnostic]}`)
    expect(wrapper.get('[data-testid="intelligence-progress-save-status"]').text()).toBe(saved ? messages.saved : messages.notSaved)
    expect(api.testIntelligence).not.toHaveBeenCalled()
    expect(api.cancelIntelligence).not.toHaveBeenCalled()
  })

  it.each([
    { reason: 'cancelled', source: 'manual' },
    { reason: 'unknown', source: 'background' },
  ] as const)('shows no valid $source result with its safe $reason cause when no result was returned', async ({ reason, source }) => {
    const wrapper = render()
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot({ source, status: reason === 'cancelled' ? 'cancelled' : 'failed', reason }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress-status"]').text()).toContain(reason === 'cancelled' ? '已取消' : '检测失败')
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toBe(zh.accounts.intelligence.reasons[reason])
    expect(wrapper.text()).not.toContain('用户')
  })

  it.each([false, true])('does not derive a verdict from completed samples or result metadata (envelope=%s)', async includeResult => {
    const wrapper = render()
    await flushPromises()
    const result = { engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: {  completed_samples: 3, total_samples: 3, requests: 3, status: 'failed' }, analysis: { status: "scored", calibrated: true,  probability: null, valid_samples: 1 }, comparison: { status: 'unknown' } }
    receive({ event: 'snapshot', data: snapshot({ source: 'manual', status: 'completed', reason: 'timeout', result: includeResult ? { saved: false, result } : undefined, samples: [{ index: 1, status: 'completed', valid: true, prompt: '', answer: '' }] }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress-status"]').text()).toContain(includeResult ? '已完成' : '未获得有效结果')
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toBe(includeResult ? '执行失败 · 有效样本: 1' : '检测超时。')
  })

  it('waits for a post-terminal read and forwards fresh account history instead of a pending older read', async () => {
    const wrapper = render()
    const previous = status()
    await wrapper.setProps({ status: previous, snapshotScope: 8 })
    await flushPromises()
    let resolveOld!: (value: Account) => void
    let resolveFresh!: (value: Account) => void
    api.getById.mockImplementationOnce(() => new Promise<Account>(resolve => { resolveOld = resolve }))
    api.getById.mockImplementationOnce(() => new Promise<Account>(resolve => { resolveFresh = resolve }))
    const oldRead = refreshIntelligenceAccount(781)
    const reads = api.getById.mock.calls.length
    receive({ event: 'snapshot', data: snapshot({ status: 'completed', saved: true }) })
    await nextTick()
    expect(wrapper.emitted('terminal-pending')).toEqual([[781, 8, previous]])
    expect(wrapper.emitted('terminal')).toBeUndefined()
    expect(wrapper.emitted('refresh')).toBeUndefined()
    resolveOld({ id: 781, intelligence_status: previous } as Account)
    await oldRead
    await flushPromises()
    expect(api.getById).toHaveBeenCalledTimes(reads + 1)
    expect(wrapper.emitted('terminal')).toBeUndefined()
    const fresh = { id: 781, intelligence_status: { ...status(), models: [{ ...status().models[0], running: false, history: [{ engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: { status: "completed", completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: "match" } }] }] } } as Account
    resolveFresh(fresh)
    await flushPromises()
    expect(wrapper.emitted('terminal')).toEqual([[781, fresh, 8, previous]])
    expect(wrapper.emitted('refresh')).toBeUndefined()
    expect(api.getById).toHaveBeenCalledTimes(reads + 1)
  })

  it('reports an unavailable terminal refresh without reusing stale account history', async () => {
    const wrapper = render()
    await flushPromises()
    api.getById.mockRejectedValueOnce(new Error('offline'))
    receive({ event: 'snapshot', data: snapshot({ status: 'failed' }) })
    await flushPromises()
    expect(wrapper.emitted('terminal')).toEqual([[781, undefined, undefined, undefined]])
    expect(wrapper.emitted('refresh')).toBeUndefined()
    expect(wrapper.text()).toContain('检测失败')
  })

  it('preserves the last sample during reconnect and offers read-only retry after exhaustion', async () => {
    const wrapper = render()
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot({ samples: [{ index: 2, status: 'running', valid: false, prompt: '', answer: '' }] }) })
    disconnect()
    await flushPromises()
    expect(wrapper.text()).toContain('第 2 / 3 个样本')
    expect(wrapper.text()).toContain('连接中断，正在重连')
    await vi.advanceTimersByTimeAsync(1000)
    disconnect()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    disconnect()
    await flushPromises()
    expect(wrapper.text()).toContain('进度暂不可用')
    expect(wrapper.text()).not.toContain('正在准备样本')
    await wrapper.get('[data-testid="intelligence-progress-retry"]').trigger('click')
    await flushPromises()
    expect(api.observeIntelligence).toHaveBeenCalledTimes(4)
    expect(api.testIntelligence).not.toHaveBeenCalled()
  })

  it('keeps discovery binding and route hints from reopening the accepted stream before its first snapshot', async () => {
    const wrapper = render()
    await flushPromises()
    const originalSignal = signal
    await wrapper.setProps({ taskId: task, upstreamModel: 'new-upstream' })
    await flushPromises()
    expect(originalSignal.aborted).toBe(false)
    expect(api.observeIntelligence).toHaveBeenCalledTimes(1)
    receive({ event: 'snapshot', data: snapshot({ samples: [{ index: 1, status: 'running', valid: false, prompt: '', answer: '' }] }) })
    await nextTick()
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toContain('第 1 / 3 个样本')
    expect(api.testIntelligence).not.toHaveBeenCalled()
  })
  it('keeps the accepted background task across visibility and upstream changes', async () => {
    const wrapper = render()
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot({ version: 4, expected_model_id: 'original-fingerprint', samples: [{ index: 2, status: 'running', valid: false, prompt: '', answer: '' }] }) })
    await nextTick()
    const previousReceive = receive
    await wrapper.setProps({ visible: false })
    expect(signal.aborted).toBe(true)
    api.getById.mockResolvedValue({ id: 781, intelligence_status: { ...status(), models: [] } } as Account)
    await wrapper.setProps({ visible: true, upstreamModel: 'new-upstream' })
    await flushPromises()
    expect(api.observeIntelligence).toHaveBeenLastCalledWith(781, task, expect.any(AbortSignal), expect.any(Function))
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toContain('第 2 / 3 个样本')
    receive({ event: 'snapshot', data: snapshot({ version: 3, status: 'failed', reason: 'timeout' }) })
    previousReceive({ event: 'snapshot', data: snapshot({ version: 99, status: 'failed', reason: 'timeout' }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toContain('第 2 / 3 个样本')
    const result = { engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: {  completed_samples: 3, total_samples: 3, requests: 3, status: 'completed', reason: ["match", "mismatch", "prediction_only"].includes('lease_lost' || "") ? undefined : 'lease_lost' }, analysis: { status: "scored", calibrated: true,  probability: null, valid_samples: 1 }, comparison: { status: 'match' } }
    receive({ event: 'snapshot', data: snapshot({ version: 5, expected_model_id: 'original-fingerprint', status: 'failed', reason: 'lease_lost', result: { saved: false, result } }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress-status"]').text()).toContain('检测失败 · 后台自动检测')
    expect(wrapper.get('[data-testid="intelligence-progress-reason"]').text()).toContain(zh.accounts.intelligence.reasons.lease_lost)
    expect(wrapper.get('[data-testid="intelligence-progress-save-status"]').text()).toBe(zh.accounts.intelligence.notSaved)
    expect(api.testIntelligence).not.toHaveBeenCalled()
  })
  it('isolates explicit task selection and restarts its accepted version sequence', async () => {
    const wrapper = render()
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot({ version: 8, samples: [{ index: 1, status: 'running', valid: false, prompt: '', answer: '' }] }) })
    await nextTick()
    const previousReceive = receive
    await wrapper.setProps({ taskId: 'explicit-task' })
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot({ task_id: 'explicit-task', version: 1, samples: [{ index: 3, status: 'running', valid: false, prompt: '', answer: '' }] }) })
    previousReceive({ event: 'snapshot', data: snapshot({ version: 99, status: 'failed', reason: 'timeout' }) })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-progress-phase"]').text()).toContain('第 3 / 3 个样本')
    expect(wrapper.emitted('terminal')).toBeUndefined()
    expect(api.observeIntelligence).toHaveBeenLastCalledWith(781, 'explicit-task', expect.any(AbortSignal), expect.any(Function))
    expect(api.testIntelligence).not.toHaveBeenCalled()
  })
  it('rechecks an expired task and reports that it ended instead of preparing a new task', async () => {
    const wrapper = render()
    await flushPromises()
    const idle = status()
    idle.models[0]!.running = false
    api.getById.mockResolvedValue({ id: 781, intelligence_status: idle } as Account)
    receive({ event: 'observation_error', data: { reason: 'task_expired' } })
    await flushPromises()
    expect(wrapper.text()).toContain('当前任务已结束')
    expect(wrapper.text()).not.toContain('正在准备样本')
    expect(wrapper.emitted('refresh')).toEqual([[781]])
    expect(api.testIntelligence).not.toHaveBeenCalled()
  })

  it('waits for a result after samples finish and shows failed terminal snapshots precisely', async () => {
    const wrapper = render()
    await flushPromises()
    receive({ event: 'snapshot', data: snapshot({ samples: [{ index: 1, status: 'completed', valid: true, prompt: '', answer: '' }] }) })
    await nextTick()
    expect(wrapper.text()).toContain('样本已完成，等待本轮结果')
    receive({ event: 'snapshot', data: snapshot({ version: 2, status: 'failed' }) })
    await flushPromises()
    expect(wrapper.text()).toContain('检测失败')
    expect(wrapper.text()).not.toContain('正在准备样本')
  })
})
