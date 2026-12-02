import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, shallowRef } from 'vue'
import IntelligenceTip from '../IntelligenceTip.vue'
import IntelligenceProgressSummary from '../IntelligenceProgressSummary.vue'
import IntelligenceResultView from '../IntelligenceResultView.vue'
import { createIntelligenceTip } from '@/composables/useIntelligenceTip'
import AccountIntelligenceStatus from '../AccountIntelligenceStatus.vue'
import AccountIntelligenceTestModal from '@/components/admin/account/AccountIntelligenceTestModal.vue'
import { cancelIntelligence, getById, observeIntelligence, testIntelligence } from '@/api/admin/accounts'
import { intelligenceManualEligibility } from '@/utils/intelligenceActions'
import { activeIntelligenceEngine } from '@/utils/intelligenceEngine'
import type { Account, IntelligenceLinkedSource, IntelligenceModelStatus, IntelligenceStatus, IntelligenceTaskSnapshot, IntelligenceTestEvent, LMDetectorResult } from '@/types'
import zh from '@/i18n/locales/zh/admin/accounts'

vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
vi.mock('@/api/admin/accounts', () => ({ cancelIntelligence: vi.fn(), getById: vi.fn(), observeIntelligence: vi.fn(), testIntelligence: vi.fn() }))
const model = (patch: Partial<IntelligenceModelStatus> = {}): IntelligenceModelStatus => ({ request_model: 'member', model: 'member-route', mode: 'observe', history: [], blocked: false, scheduling_state: 'normal', latest_available: true, latest_attempt_available: true, ...patch })
const status = (patch: Partial<IntelligenceStatus> = {}): IntelligenceStatus => ({ engine: 'lm-detector', enabled: true, applicable: true, runtime_available: true, history_available: true, history_count: 5, models: [model()], ...patch })
const source = (patch: Partial<IntelligenceLinkedSource> = {}): IntelligenceLinkedSource => ({ group_id: 'group', request_model: 'source', upstream_model: 'source-route', is_member: true, blocked: false, scheduling_state: 'normal', latest_available: true, latest_attempt_available: true, ...patch })
const round = (patch: Partial<LMDetectorResult> = {}): LMDetectorResult => ({ engine: 'lm-detector', round_id: 'source-round', request_model: 'source', upstream_model: 'source-route', expected_model_id: 'source', prediction: 'new-prediction', checked_at: new Date().toISOString(), execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: .99 }, comparison: { status: 'mismatch' }, policy: { applied: false, reason: 'disabled' }, source: {}, ...patch })
function linkedStatus(configValid = true) {
  const native = round({ round_id: 'old-result', prediction: 'old-prediction' })
  const linked = source({ latest_attempt: native, period: { group_id: 'group', task_id: 'old-period', request_model: 'source', upstream_model: 'source-route', trigger_request_model: 'original-trigger', source: 'manual', status: 'completed', started_at: '', next_allowed_at: new Date(Date.now() + 60000).toISOString(), config_valid: configValid } })
  return status({ enabled: false, global_enabled: false, models: [model({ request_model: 'source', model: 'source-route', history: [native], latest_attempt: native, linked_sources: [linked] }), model({ mode: undefined, linked_sources: [linked] })] })
}
function renderSelectedTip(value: IntelligenceStatus, selectedRound?: LMDetectorResult) {
  const id = ++sequence
  const current = shallowRef(value)
  let tip!: ReturnType<typeof createIntelligenceTip>
  const Host = defineComponent({ setup() { tip = createIntelligenceTip(); return () => h('div', [h('button', { 'data-testid': 'owner' }, 'member'), h(IntelligenceTip, { tip })]) } })
  const wrapper = mount(Host, { attachTo: document.body, global: { plugins: plugins() } })
  wrappers.push(wrapper)
  vi.mocked(getById).mockImplementation(async () => ({ id, intelligence_status: current.value } as Account))
  tip.open({ trigger: wrapper.get<HTMLButtonElement>('[data-testid="owner"]').element, accountId: id, request: 'member', upstreamModel: 'member-route', source: selectedRound ? 'history' : 'model', round: selectedRound, status: () => current.value, scope: () => undefined, details: vi.fn(), refresh: vi.fn(), pending: vi.fn(), terminal: vi.fn() }, true)
  return { wrapper, id, current, tip }
}
const plugins = () => [createI18n({ legacy: false, locale: 'zh', missingWarn: false, fallbackWarn: false, messages: { zh: { admin: zh, common: { close: '关闭' } } } })]
const wrappers: Array<ReturnType<typeof mount>> = []
let sequence = 20000
const panel = () => document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
const action = async (testid: string) => { panel().querySelector<HTMLButtonElement>(`[data-testid="${testid}"]`)!.click(); await flushPromises() }
function render(value: IntelligenceStatus) {
  const id = ++sequence
  vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
  const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { accountId: id, status: value }, global: { plugins: plugins() } })
  wrappers.push(wrapper)
  return { wrapper, id }
}
beforeEach(() => { vi.resetAllMocks(); activeIntelligenceEngine.value = undefined })
afterEach(() => { wrappers.forEach(wrapper => wrapper.unmount()); wrappers.length = 0; document.body.innerHTML = ''; activeIntelligenceEngine.value = undefined })

describe('manual intelligence availability', () => {
  it.each([
    ['global', { enabled: false, global_enabled: false }, 'disabled'],
    ['account', { enabled: false, mode: 'disabled' }, 'account_disabled'],
    ['model', {}, 'model_disabled'],
    ['scheduler', {}, 'unschedulable'],
    ['observe', {}, 'no_history'],
  ] as const)('starts and cancels a real admission request with %s automatic policy', async (_name, patch, paused_reason) => {
    const value = status({ ...patch, models: [model({ paused_reason, mode: paused_reason === 'model_disabled' ? 'disabled' : 'observe' })] })
    const { wrapper, id } = render(value)
    const snapshot: IntelligenceTaskSnapshot = { engine: 'lm-detector', account_id: id, task_id: `manual-${id}`, version: 1, request_model: 'member', upstream_model: 'member-route', expected_model_id: '', mode: 'disabled', source: 'manual', status: 'running', total: 3, samples: [], saved: false, started_at: '', updated_at: '' }
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: snapshot }) })
    vi.mocked(observeIntelligence).mockImplementation(async (_id, _task, _signal, emit) => { emit({ event: 'snapshot', data: snapshot }) })
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-field="models"]')?.textContent).toBe('member')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('未知')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().textContent).toContain('暂无检测历史')
    expect(panel().textContent).not.toContain('未启用')
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    await action('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, 'member', expect.any(AbortSignal), expect.any(Function), 'member-route')
    await action('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, snapshot.task_id)
  })

  it.each(['intelligence-model-name', 'intelligence-linked-chain', 'intelligence-waiting'])('keeps %s focused on the selected request and its own status', async trigger => {
    const linked = source({ paused_reason: 'disabled' })
    const origin = model({ request_model: 'source', model: 'source-route', paused_reason: 'account_disabled', linked_sources: [linked] })
    const member = model({ mode: undefined, linked_sources: [linked] })
    const { wrapper, id } = render(status({ enabled: false, global_enabled: false, models: [origin, member] }))
    const row = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await row.get(`[data-testid="${trigger}"]`).trigger('click'); await flushPromises()
    const request = trigger === 'intelligence-linked-chain' ? 'source' : 'member'
    expect(panel().querySelector('[data-field="models"]')?.textContent).toBe(trigger === 'intelligence-waiting' ? `${request}未检测` : request)
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe(trigger === 'intelligence-waiting' ? undefined : '未知')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-view-source"]')).toBeNull()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'done', data: { reason: 'concurrency_full', saved: false } }) })
    await action('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, request, expect.any(AbortSignal), expect.any(Function), request === 'member' ? 'member-route' : 'source-route')
    expect(panel().querySelector('[data-field="models"]')?.textContent).toBe(trigger === 'intelligence-waiting' ? `${request}未检测` : request)
    expect(panel().textContent).toContain('并发')
  })

  it.each(['bank_unavailable', 'credentials_unavailable', 'configuration_invalid', 'configuration_conflict', 'unsupported_model'])('retains the genuine %s guard when automatic detection is disabled', reason => {
    const own = model({ paused_reason: reason })
    expect(intelligenceManualEligibility(status({ enabled: false, global_enabled: false }), own)).toBe(reason)
    expect(intelligenceManualEligibility(status({ enabled: false }), model({ mode: undefined }), source({ paused_reason: reason }), model())).toBe(reason)
  })

  it('rejects invalid account settings and missing sampling source', () => {
    expect(intelligenceManualEligibility(status({ mode_valid: false }), model())).toBe('configurationInvalid')
    expect(intelligenceManualEligibility(status(), model({ mode: undefined }), source())).toBe('configurationInvalid')
    expect(intelligenceManualEligibility(status({ applicable: false }), model())).toBe('unsupported')
  })

  it.each([
    { history_available: false, runtime_available: true, latest_available: true, scheduling_state: 'normal', label: '未知' },
    { history_available: true, runtime_available: false, latest_available: true, scheduling_state: 'normal', label: '未知' },
    { history_available: true, runtime_available: true, latest_available: false, scheduling_state: 'unknown', label: '未知' },
  ] as const)('shows $label scheduling separately from unavailable history/runtime', async ({ history_available, runtime_available, latest_available, scheduling_state, label }) => {
    const { wrapper } = render(status({ history_available, runtime_available, models: [model({ latest_available, scheduling_state })] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-field="models"]')?.textContent).toBe('member')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe(label)
    expect(panel().textContent).not.toContain('未检测')
  })

  it('preserves a genuine paused diagnostic in the compact panel', async () => {
    const { wrapper } = render(status({ models: [model({ paused_reason: 'bank_unavailable' })] }))
    await wrapper.get('[data-testid="intelligence-waiting"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-model-reason"]')?.textContent).toContain('候选库')
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(true)
  })

  it('keeps the details dialog manual action available under automatic disablement', async () => {
    const value = status({ enabled: false, global_enabled: false, mode: 'disabled', models: [model({ mode: 'disabled', paused_reason: 'account_disabled' })] })
    const id = ++sequence
    const account = { id, intelligence_status: value } as Account
    vi.mocked(getById).mockResolvedValue(account)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'done', data: { saved: false, reason: 'concurrency_full' } }) })
    const wrapper = mount(AccountIntelligenceTestModal, { props: { show: true, account, requestModel: 'member' }, global: { plugins: plugins(), stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } } })
    wrappers.push(wrapper)
    await flushPromises()
    expect(wrapper.get<HTMLButtonElement>('[data-testid="intelligence-start"]').element.disabled).toBe(false)
    await wrapper.get('[data-testid="intelligence-start"]').trigger('click'); await flushPromises()
    expect(testIntelligence).toHaveBeenCalledWith(id, 'member', expect.any(AbortSignal), expect.any(Function), 'member-route')
  })
})

describe('recorded history and member details', () => {
  it.each([
    { comparison: 'mismatch', prediction: 'gpt-5.6-luna' },
    { comparison: 'match', prediction: 'gpt-6.1-sol' },
    { comparison: 'match', prediction: undefined },
  ] as const)('shows the hovered member with the actual shared prediction $prediction', async ({ comparison, prediction }) => {
    const astra = 'gpt-6.2-astra'
    const sol = 'gpt-6.1-sol'
    const linkedRound = round({ request_model: sol, upstream_model: 'sol-route', expected_model_id: sol, prediction, comparison: { status: comparison } })
    const link = source({ request_model: sol, upstream_model: 'sol-route', latest: linkedRound })
    const { wrapper } = render(status({ models: [
      model({ request_model: astra, model: 'astra-route', mode: undefined, linked_sources: [link] }),
      model({ request_model: sol, model: 'sol-route', history: [linkedRound], latest: linkedRound, linked_sources: [link] }),
    ] }))
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === astra)!
    const expectBar = (request: string, detected?: string) => {
      const bar = panel().querySelector('[data-field="models"]')!
      expect(bar.textContent).toBe(`${request}${detected ?? ''}`)
      expect(!!bar.querySelector('[role="img"]')).toBe(!!detected)
    }

    await member.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    expectBar(astra, prediction)
    await member.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')
    expectBar(astra, prediction)
    await action('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([[sol, linkedRound, 'sol-route']])

    await member.get('[data-testid="intelligence-linked-chain"]').trigger('mouseenter')
    expectBar(sol, comparison === 'mismatch' ? prediction : undefined)
  })

  it.each(['independent', 'linked'] as const)('shows the latest mismatch from five recorded rounds with old evidence, %s', async target => {
    const request = target === 'linked' ? 'source' : 'member'
    const upstream = `${request}-route`
    const history = Array.from({ length: 5 }, (_, index) => round({ request_model: request, upstream_model: upstream, evidence_key: 'old-evidence', round_id: `published-${index}`, checked_at: new Date(Date.now() - (5 - index) * 1000).toISOString(), comparison: { status: index === 0 ? 'match' : 'mismatch' }, policy: { applied: false, reason: 'observe_only' } }))
    const latest = history.at(-1)!
    const linked = source({ latest, latest_attempt: undefined })
    const origin = model({ request_model: request, model: upstream, evidence_key: 'current-evidence', latest, latest_attempt: undefined, history, paused_reason: 'disabled', ...(target === 'linked' ? { linked_sources: [linked] } : {}) })
    const value = status({ enabled: false, global_enabled: false, models: target === 'linked' ? [origin, model({ mode: undefined, linked_sources: [linked] })] : [origin] })
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('membernew-prediction')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('最近 5 轮汇总')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('不匹配: 4')
    const badge = panel().querySelector('[data-testid="intelligence-policy-state"]')!
    expect(badge.textContent).toBe('降智')
    expect(badge.classList).toContain('bg-yellow-100')
    expect(value.models.every(item => item.scheduling_state === 'normal')).toBe(true)
  })

  it.each((['independent', 'shared'] as const).flatMap(target => (['match', 'mismatch'] as const).map(comparison => ({ target, comparison }))))('shows the sole $target latest $comparison with the same heading and time', async ({ target, comparison }) => {
    const identity = target === 'shared' ? { request_model: 'source', upstream_model: 'source-route' } : { request_model: 'member', upstream_model: 'member-route' }
    const latest = round({ ...identity, checked_at: '2025-01-01T00:00:00Z', evidence_key: 'old-evidence', comparison: { status: comparison }, prediction: 'latest-prediction' })
    const linked = source({ latest })
    const origin = model({ request_model: identity.request_model, model: identity.upstream_model, evidence_key: 'current-evidence', latest, history: [] })
    const value = status({ models: target === 'shared' ? [origin, model({ mode: undefined, linked_sources: [linked] })] : [origin] })
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe(comparison === 'match' ? '正常' : '降智')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe(target === 'shared' || comparison === 'mismatch' ? 'memberlatest-prediction' : 'member')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(latest.checked_at).toLocaleString('zh'))
  })

  it.each((['independent', 'shared'] as const).flatMap(target => (['normal', 'unknown', undefined] as const).map(scheduling_state => ({ target, scheduling_state }))))('keeps the same two-round mapping with $target scheduling state $scheduling_state and no published policy', async ({ target, scheduling_state }) => {
    const identity = target === 'shared' ? { request_model: 'source', upstream_model: 'source-route' } : { request_model: 'member', upstream_model: 'member-route' }
    const match = round({ ...identity, round_id: 'manual-match', checked_at: '2026-01-01T00:00:00Z', comparison: { status: 'match' } })
    const mismatch = round({ ...identity, round_id: 'manual-mismatch', checked_at: '2026-01-02T00:00:00Z', prediction: 'predicted-model' })
    const own = model({ request_model: identity.request_model, model: identity.upstream_model, scheduling_state, latest_available: true, latest_attempt_available: true, history: [match, mismatch] })
    const linked = source({ scheduling_state, latest_attempt: mismatch })
    const value = status({ models: target === 'shared' ? [{ ...own, linked_sources: [linked] }, model({ mode: undefined, scheduling_state, linked_sources: [linked] })] : [own] })
    const before = structuredClone(value)
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    const evidence = rows.find(row => row.querySelector('[data-field="models"]')!.textContent === 'memberpredicted-model')!
    expect(evidence.querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('降智')
    expect(evidence.querySelector('[data-field="models"]')!.textContent).not.toMatch(/匹配|·/)
    expect(evidence.querySelector('[data-field="models"]')!.children[2]!.classList).toContain('bg-red-100')
    const summary = panel().querySelector('[data-testid="intelligence-history-summary"]')!
    expect(summary.textContent).toContain('最近 2 轮汇总')
    expect(summary.textContent).toContain('匹配: 1')
    expect(summary.textContent).toContain('不匹配: 1')
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
    expect(value).toEqual(before)
  })

  it.each([
    { comparison: 'mismatch', policy: 'match', blocked: false, scheduling_state: 'normal', label: '降智', color: 'yellow' },
    { comparison: 'mismatch', policy: undefined, blocked: false, scheduling_state: 'normal', label: '降智', color: 'yellow' },
    { comparison: 'match', policy: 'mismatch', blocked: false, scheduling_state: 'observation', label: '正常', color: 'emerald' },
    { comparison: 'match', policy: 'mismatch', blocked: true, scheduling_state: 'blocked', label: '阻断', color: 'red' },
  ] as const)('uses $label policy beside the exact $comparison model heading', async ({ comparison, policy, blocked, scheduling_state, label, color }) => {
    const identity = { request_model: 'member', upstream_model: 'member-route' }
    const latest = policy ? round({ ...identity, round_id: 'published', checked_at: '2026-01-01T00:00:00Z', comparison: { status: policy }, policy: { applied: blocked, reason: 'observe_only' } }) : undefined
    const attempt = round({ ...identity, round_id: 'recent-manual', checked_at: new Date(Date.now() - 1000).toISOString(), comparison: { status: comparison }, prediction: 'predicted-model' })
    const { wrapper } = render(status({ models: [model({ latest, latest_attempt: attempt, history: [attempt], blocked, scheduling_state })] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const header = panel().querySelector('[data-field="models"]')!
    expect(header.textContent).toBe(comparison === 'match' ? 'member' : 'memberpredicted-model')
    expect(header.textContent).not.toMatch(/匹配|·/)
    expect(comparison === 'match' ? header.classList : header.children[2]!.classList).toContain(comparison === 'match' ? 'bg-emerald-100' : 'bg-red-100')
    const badge = panel().querySelector('[data-testid="intelligence-policy-state"]')!
    expect(badge.textContent).toBe(label)
    expect(badge.classList).toContain(`bg-${color}-100`)
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('最近 1 轮汇总')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(attempt.checked_at).toLocaleString('zh'))
  })

  it.each([
    { enabled: false, global_enabled: false, paused_reason: 'disabled' },
    { enabled: false, mode: 'disabled', paused_reason: 'account_disabled' },
    { enabled: true, modelMode: 'disabled', paused_reason: 'model_disabled' },
  ] as const)('shows recorded mismatch while automatic policy $paused_reason is disabled', async patch => {
    const latest = round({ request_model: 'member', upstream_model: 'member-route', policy: { applied: true, reason: 'applied', cooldown_until: '2099-01-01T00:00:00Z' } })
    const { wrapper } = render(status({ ...patch, models: [model({ mode: 'modelMode' in patch ? patch.modelMode : 'observe', paused_reason: patch.paused_reason, latest, history: [latest], scheduling_state: 'normal' })] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('降智')
    expect(panel().querySelector('[data-field="models"]')!.children[2]!.classList).toContain('bg-red-100')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')!.textContent).toContain('不匹配: 1')
  })

  it.each((['independent', 'shared'] as const).flatMap(target => (['match', 'mismatch'] as const).map(comparison => ({ target, comparison }))))('shows the latest valid partial $target $comparison after execution fails', async ({ target, comparison }) => {
    const identity = target === 'shared' ? { request_model: 'source', upstream_model: 'source-route' } : { request_model: 'member', upstream_model: 'member-route' }
    const partial = round({ ...identity, round_id: 'partial', checked_at: '2026-01-01T00:00:00Z', prediction: 'partial-prediction', execution: { status: 'failed', completed_samples: 1, total_samples: 3, requests: 2, reason: 'sample_timeout' }, analysis: { status: 'partial', calibrated: false, valid_samples: 1, probability: null }, comparison: { status: comparison } })
    const failure = round({ ...identity, round_id: 'failure', checked_at: '2026-01-02T00:00:00Z', execution: { status: 'failed', completed_samples: 0, total_samples: 3, requests: 1 }, analysis: { status: 'failed', calibrated: false, valid_samples: 0, probability: null }, comparison: { status: 'unknown' } })
    const value = target === 'shared' ? linkedStatus() : status()
    Object.assign(value.models[0]!, { history: [partial, failure], latest_attempt: failure })
    if (target === 'shared') value.models.forEach(item => { item.linked_sources![0]!.latest_attempt = failure })
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe(comparison === 'match' ? '正常' : '降智')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe(target === 'shared' || comparison === 'mismatch' ? 'memberpartial-prediction' : 'member')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(partial.checked_at).toLocaleString('zh'))
  })

  it.each(['failed', 'cancelled', 'unknown'] as const)('keeps the latest %s diagnostic while the summary state is unknown', async ending => {
    const diagnostic = round({ request_model: 'member', upstream_model: 'member-route', execution: { status: ending === 'unknown' ? 'completed' : ending, completed_samples: 0, total_samples: 3, requests: 1 }, analysis: { status: 'failed', calibrated: false, valid_samples: 0, probability: null }, comparison: { status: 'unknown' } })
    const { wrapper } = render(status({ models: [model({ history: [diagnostic] })] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('未知')
    expect(panel().querySelector('[data-testid="intelligence-current-verdict"]')!.textContent).toBe(ending === 'failed' ? '执行失败' : ending === 'cancelled' ? '已取消' : '暂无结论')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(diagnostic.checked_at).toLocaleString('zh'))
  })

  it.each([
    { execution: 'failed', reason: 'http_403', label: '上游返回非成功状态。 · HTTP 403' },
    { execution: 'completed', reason: 'missing_final_text', label: '响应没有最终助手答案。' },
  ] as const)('shows the $reason diagnostic outside the round metrics and retains its details', async ({ execution, reason, label }) => {
    const recorded = round({
      request_model: 'member', upstream_model: 'member-route', prediction: undefined,
      execution: { status: execution, reason, completed_samples: 0, total_samples: 3, requests: 1 },
      analysis: { status: 'failed', calibrated: false, valid_samples: 0, probability: null },
      comparison: { status: 'unknown' },
    })
    const { wrapper } = render(status({ models: [model({ history: [recorded] })] }))
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('mouseenter')

    const metrics = panel().querySelector('[data-testid="intelligence-round-data"]')!
    expect(metrics.querySelector('[data-field="tooltipSamples"] strong')?.textContent).toBe('0')
    expect(metrics.nextElementSibling?.getAttribute('data-field')).toBe('endingReason')
    expect(metrics.nextElementSibling?.textContent).toBe(`结束原因: ${label}`)
    expect(panel().querySelector('[data-testid="intelligence-start"]')?.textContent).toBe('重新检测')
    await action('intelligence-view-details')
    expect(wrapper.emitted('open-test')).toEqual([['member', recorded, 'member-route']])
  })

  it('keeps missing server scheduling state unknown without any history', async () => {
    const { wrapper } = render(status({ models: [model({ scheduling_state: undefined })] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('member')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('未知')
    expect(panel().querySelector('[data-testid="intelligence-empty-summary"]')).toBeNull()
  })

  it.each([
    { name: 'without a source link reference', fixture: () => {
      const linked = source({ scheduling_state: 'observation' })
      const shared = round({ round_id: 'shared', comparison: { status: 'mismatch' }, prediction: 'shared-prediction', policy: { applied: false, reason: 'observe_only' } })
      const own = round({ round_id: 'independent', request_model: 'member', upstream_model: 'independent-route', comparison: { status: 'match' } })
      return status({ models: [model({ request_model: 'source', model: 'source-route', history: [shared], latest: shared, scheduling_state: 'observation' }), model({ scheduling_state: 'observation', mode: undefined, linked_sources: [linked] }), model({ model: 'independent-route', scheduling_state: 'normal', history: [own] })] })
    } },
    { name: 'with a source link reference', fixture: () => {
      const checked_at = new Date(Date.now() - 1000).toISOString()
      const shared = round({ round_id: 'shared-current', checked_at, evidence_key: 'source-evidence', prediction: 'shared-prediction', policy: { applied: false, reason: 'observe_only' } })
      const independent = round({ round_id: 'independent-current', checked_at, request_model: 'member', upstream_model: 'independent-route', expected_model_id: 'member', evidence_key: 'independent-evidence', comparison: { status: 'match' }, prediction: 'member', policy: { applied: false, reason: 'observe_only' } })
      const linked = source({ latest: shared, latest_attempt: shared })
      return status({ models: [
        model({ request_model: 'source', model: 'source-route', evidence_key: 'source-evidence', latest: shared, latest_attempt: shared, history: [shared], linked_sources: [linked] }),
        model({ linked_sources: [linked] }),
        model({ model: 'independent-route', evidence_key: 'independent-evidence', latest: independent, latest_attempt: independent, history: [independent] }),
      ] })
    } },
  ])('keeps shared mismatch and independent match attached to their real target $name', async ({ fixture }) => {
    const value = fixture()
    const before = structuredClone(value)
    const { wrapper } = render(value)
    await wrapper.findAll('[data-testid="intelligence-model-name"]')[1]!.trigger('click'); await flushPromises()
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    expect(rows).toHaveLength(2)
    expect(rows.map(row => row.querySelector('[data-field="models"]')!.textContent)).toEqual(['membershared-prediction', 'member'])
    expect(rows.map(row => row.querySelector('[data-testid="intelligence-policy-state"]')!.textContent)).toEqual(['降智', '正常'])
    expect(rows[0]!.textContent).toContain('member-route')
    expect(rows[1]!.textContent).toContain('independent-route')
    expect(rows[1]!.textContent).not.toContain('shared-prediction')
    expect(value).toEqual(before)
  })

  it('shows one recorded target row when the current model is duplicated', async () => {
    const latest = round({ request_model: 'member', upstream_model: 'member-route', prediction: 'recorded-prediction', policy: { applied: false, reason: 'observe_only' } })
    const duplicated = model({ scheduling_state: 'unknown', latest, history: [latest] })
    const { wrapper } = render(status({ models: [duplicated, structuredClone(duplicated)] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelectorAll('[data-testid="intelligence-current-state"]')).toHaveLength(1)
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe('memberrecorded-prediction')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('降智')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(latest.checked_at).toLocaleString('zh'))
  })

  it('shows one target row for a member blocked by a linked source', async () => {
    const linked = source({ blocked: true, scheduling_state: 'blocked' })
    const { wrapper } = render(status({ models: [model({ blocked: true, scheduling_state: 'blocked', linked_sources: [linked] })] }))
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    expect(rows).toHaveLength(1)
    expect(rows[0]!.querySelector('[data-field="models"]')!.textContent).toBe('member')
    expect(rows[0]!.querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
  })

  it.each((['history', 'attempt'] as const).flatMap(storage => (['match', 'mismatch'] as const).map(comparison => ({ storage, comparison }))))('shows the shared $comparison from $storage on source and member names after refresh', async ({ storage, comparison }) => {
    const value = linkedStatus()
    const attempt = round({ comparison: { status: comparison } })
    value.models[0]!.history = storage === 'history' ? [attempt] : []
    value.models[0]!.latest_attempt = undefined
    value.models.forEach(item => { item.linked_sources![0]!.latest_attempt = attempt })
    const before = structuredClone(value)
    const { wrapper } = render(value)
    for (const reopen of [false, true]) {
      if (reopen) await wrapper.setProps({ status: structuredClone(value) })
      for (const request of ['source', 'member']) {
        const row = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === request)!
        expect(row.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(1)
        await row.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
        expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain('最近 1 轮汇总')
        expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain(`${comparison === 'match' ? '匹配' : '不匹配'}: 1`)
        expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe(comparison === 'mismatch' ? '降智' : '正常')
        const header = panel().querySelector('[data-field="models"]')!
        const split = request === 'member' || comparison === 'mismatch'
        expect(header.textContent).toBe(split ? `${request}new-prediction` : request)
        expect(split ? header.children[2]!.classList : header.classList).toContain(comparison === 'match' ? 'bg-emerald-100' : 'bg-red-100')
        expect(panel().textContent).not.toContain('暂无检测历史')
        expect(panel().querySelector('[data-testid="intelligence-start"]')?.textContent).toBe('重新检测')
        await row.get('[data-testid="intelligence-model-name"]').trigger('click')
      }
    }
    expect(value.models[1]!.history).toEqual([])
    expect(value).toEqual(before)
  })

  it.each(['history', 'attempt'] as const)('shows the independent manual match from %s without publishing policy', async storage => {
    const attempt = round({ request_model: 'member', upstream_model: 'member-route', comparison: { status: 'match' } })
    const value = status({ enabled: false, models: [model({ history: storage === 'history' ? [attempt] : [], latest_attempt: storage === 'attempt' ? attempt : undefined, mode: 'disabled' })] })
    const before = structuredClone(value)
    const { wrapper } = render(value)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain('匹配: 1')
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('正常')
    expect(panel().querySelector('[data-field="models"]')!.classList).toContain('bg-emerald-100')
    expect(panel().textContent).not.toContain('暂无检测历史')
    expect(value).toEqual(before)
    expect(value.models[0]!.latest).toBeUndefined()
    expect(value.models[0]!.blocked).toBe(false)
  })

  it.each([false, true])('shows a newer manual match beside the existing policy with blocked=%s', async blocked => {
    const value = { ...linkedStatus(), enabled: true, global_enabled: true }
    const attempt = round({ round_id: 'new-manual', checked_at: new Date(Date.now() + 1000).toISOString(), comparison: { status: 'match' } })
    const policy = round({ round_id: 'old-policy', prediction: 'old-policy-prediction', policy: { applied: blocked, reason: blocked ? 'applied' : 'observe_only' } })
    Object.assign(value.models[0]!, { history: [policy, attempt], latest: policy, latest_attempt: attempt, blocked })
    value.models.forEach(item => { item.blocked = blocked; item.scheduling_state = blocked ? 'blocked' : 'observation'; Object.assign(item.linked_sources![0]!, { blocked, scheduling_state: item.scheduling_state, latest: policy, latest_attempt: attempt }) })
    const before = structuredClone(value)
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain('最近 2 轮汇总')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain('匹配: 1')
    const sourceRow = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')].find(row => row.querySelector('[data-field="models"]')!.textContent === 'membernew-prediction')!
    expect(sourceRow.querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe(blocked ? '阻断' : '正常')
    expect(sourceRow.querySelector('[data-field="models"]')!.children[2]!.classList).toContain('bg-emerald-100')
    expect(panel().querySelector('[data-testid="intelligence-scheduling-state"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-policy-prediction"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(attempt.checked_at).toLocaleString('zh'))
    expect(value).toEqual(before)
  })

  it.each(['independent', 'shared'] as const)('preserves each real upstream while using %s source evidence after manual matches', async target => {
    const request_model = target === 'shared' ? 'source' : 'member'
    const routes = target === 'shared' ? ['source-route'] : ['route-a', 'route-b']
    const origins = routes.map((upstream_model, index) => {
      const policy = round({ request_model, upstream_model, round_id: `policy-${index}`, checked_at: '2026-01-01T00:00:00Z', prediction: `detected-${index}`, policy: { applied: false, reason: 'observe_only' } })
      const attempt = round({ request_model, upstream_model, round_id: `manual-${index}`, checked_at: '2026-01-02T00:00:00Z', prediction: 'same-manual-prediction', comparison: { status: 'match' } })
      return model({ request_model, model: upstream_model, scheduling_state: 'observation', history: [policy, attempt], latest: policy, latest_attempt: attempt })
    })
    const linked = source({ scheduling_state: 'observation', latest: origins[0]!.latest, latest_attempt: origins[0]!.latest_attempt })
    const value = status({ models: target === 'shared' ? [{ ...origins[0]!, linked_sources: [linked] }, model({ model: 'member-a', mode: undefined, scheduling_state: 'observation', linked_sources: [linked] }), model({ model: 'member-b', mode: undefined, scheduling_state: 'observation', linked_sources: [linked] })] : origins })
    const before = structuredClone(value)
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const rows = [...panel().querySelectorAll('[data-testid="intelligence-current-state"]')]
    expect(rows).toHaveLength(2)
    expect(rows.map(row => row.querySelector('[data-testid="intelligence-policy-state"]')?.textContent)).toEqual(['正常', '正常'])
    expect(panel().querySelector('[data-testid="intelligence-policy-prediction"]')).toBeNull()
    for (const row of rows) {
      const header = row.querySelector('[data-field="models"]')!
      expect(target === 'shared' ? header.children[2]!.classList : header.classList).toContain('bg-emerald-100')
    }
    if (target === 'independent') for (const [index, row] of rows.entries()) expect(row.textContent).toContain(routes[index])
    expect(value).toEqual(before)
  })

  it.each((['independent', 'shared'] as const).flatMap(target => (['failed', 'cancelled', 'unknown'] as const).map(ending => ({ target, ending }))))('retains the latest scorable $target match after a newer $ending record', async ({ target, ending }) => {
    const identity = target === 'shared' ? { request_model: 'source', upstream_model: 'source-route' } : { request_model: 'member', upstream_model: 'member-route' }
    const older = round({ ...identity, round_id: 'older-match', checked_at: '2026-01-01T00:00:00Z', comparison: { status: 'match' } })
    const newest = round({ ...identity, round_id: 'newest-round', checked_at: '2026-01-02T00:00:00Z', execution: { status: ending === 'unknown' ? 'completed' : ending, completed_samples: 0, total_samples: 3, requests: 1 }, analysis: { status: 'failed', calibrated: false, valid_samples: 0, probability: null }, comparison: { status: 'unknown' } })
    const value = target === 'shared' ? linkedStatus() : status()
    Object.assign(value.models[0]!, { history: [older, newest], latest_attempt: newest })
    if (target === 'shared') {
      value.models.forEach(item => { item.linked_sources![0]!.latest_attempt = newest })
      value.models[1]!.history = [round({ request_model: 'member', upstream_model: 'member-route', round_id: 'newer-own-match', checked_at: '2026-01-03T00:00:00Z', comparison: { status: 'match' } })]
    }
    const before = structuredClone(value)
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const label = ending === 'failed' ? '执行失败' : ending === 'cancelled' ? '已取消' : '暂无结论'
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('正常')
    expect(panel().querySelector('[data-testid="intelligence-current-verdict"]')).toBeNull()
    const header = panel().querySelector('[data-field="models"]')!
    expect(target === 'shared' ? header.children[2]!.classList : header.classList).toContain('bg-emerald-100')
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain(`${label}: 1`)
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')?.textContent).toContain(new Date(older.checked_at).toLocaleString('zh'))
    expect(value).toEqual(before)
  })

  it.each((['independent', 'shared'] as const).flatMap(target => (['old-upstream', 'foreign-evidence', 'ambiguous-target'] as const).map(invalid => ({ target, invalid }))))('uses $target history with $invalid according to its source boundary', async ({ target, invalid }) => {
    const value = target === 'shared' ? linkedStatus() : status()
    const origin = value.models[0]!
    const recorded = round({ request_model: origin.request_model, upstream_model: invalid === 'old-upstream' ? 'old-route' : origin.model, evidence_key: invalid === 'foreign-evidence' ? 'old-evidence' : 'current-evidence', prediction: 'foreign-prediction', comparison: { status: 'match' } })
    Object.assign(origin, { history: [recorded], latest_attempt: recorded, evidence_key: 'current-evidence' })
    if (invalid === 'ambiguous-target') {
      value.models.push(structuredClone(origin))
      value.models.forEach(item => { item.scheduling_state = 'unknown' })
    }
    if (target === 'shared') {
      value.models.forEach(item => { item.linked_sources![0]!.latest_attempt = recorded })
      value.models[1]!.history = [round({ round_id: 'own-member-match', request_model: 'member', upstream_model: 'member-route', comparison: { status: 'match' } })]
    }
    const before = structuredClone(value)
    const { wrapper } = render(value)
    const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const scored = invalid === 'foreign-evidence' || target === 'independent' && invalid === 'ambiguous-target'
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe(scored ? '正常' : '未知')
    const header = panel().querySelector('[data-field="models"]')!
    expect(scored && target === 'shared' ? header.children[2]!.classList : header.classList).toContain(scored ? 'bg-emerald-100' : 'bg-gray-200')
    const checkedAt = panel().querySelector('[data-testid="intelligence-current-result"]')
    if (scored) expect(checkedAt?.textContent).toContain(new Date(recorded.checked_at).toLocaleString('zh'))
    else expect(checkedAt).toBeNull()
    expect(value).toEqual(before)
  })

  it.each([false, true])('keeps member-name details history and actions consistent after reopening and account refresh, with newer own history=%s', async withOwnHistory => {
    const value = linkedStatus()
    if (withOwnHistory) {
      value.history_count = 1
      value.models[1]!.history = [round({ round_id: 'newer-member', request_model: 'member', upstream_model: 'member-route', prediction: 'member-prediction', checked_at: new Date(Date.now() + 1000).toISOString(), comparison: { status: 'match' } })]
    }
    const count = withOwnHistory ? 2 : 1
    const before = structuredClone(value)
    const current = shallowRef(value)
    const id = ++sequence
    const modal = shallowRef<{ requestModel: string; selectedRound?: LMDetectorResult; upstreamModel?: string; initialSnapshot?: IntelligenceTaskSnapshot }>()
    const account = () => ({ id, name: 'Synthetic account', intelligence_status: current.value } as Account)
    vi.mocked(getById).mockImplementation(async () => account())
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: { engine: 'lm-detector', account_id: id, task_id: 'old-period', version: 2, request_model: 'source', upstream_model: 'source-route', expected_model_id: 'source', mode: 'disabled', source: 'manual', status: 'completed', total: 3, samples: [], saved: false, result: { result: value.models[0]!.history[0], saved: false }, linked_group_id: 'group', linked_request_model: 'member', trigger_request_model: 'original-trigger', reused: true, started_at: '', updated_at: '' } }) })
    const Host = defineComponent({ setup() { return () => h('div', [h(AccountIntelligenceStatus, { accountId: id, status: current.value, onOpenTest: (requestModel: string, selectedRound?: LMDetectorResult, upstreamModel?: string, initialSnapshot?: IntelligenceTaskSnapshot) => { modal.value = { requestModel, selectedRound, upstreamModel, initialSnapshot } } }), modal.value ? h(AccountIntelligenceTestModal, { show: true, account: account(), ...modal.value, onClose: () => { modal.value = undefined } }) : null]) } })
    const wrapper = mount(Host, { attachTo: document.body, global: { plugins: plugins(), stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } } })
    wrappers.push(wrapper)
    for (const reopen of [false, true]) {
      if (reopen) current.value = structuredClone(value)
      const member = wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
      expect(member.findAll('[data-testid="intelligence-result-lm-detector"]')).toHaveLength(1)
      await member.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
      expect(panel().querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain(`最近 ${count} 轮汇总`)
      expect(panel().querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('降智')
      expect(panel().querySelector('[data-field="models"]')!.children[2]!.textContent).toBe('old-prediction')
      expect(panel().querySelector('[data-field="models"]')!.children[2]!.classList).toContain('bg-red-100')
      await action('intelligence-view-details')
      const details = wrapper.getComponent(AccountIntelligenceTestModal)
      expect(details.props('requestModel')).toBe('member')
      expect(details.props('upstreamModel')).toBe('member-route')
      expect(details.get('[data-testid="intelligence-tab-history"]').text()).toContain(`(${count})`)
      expect(details.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'source', upstream_model: 'source-route' })
      await details.get('[data-testid="intelligence-tab-history"]').trigger('click'); await flushPromises()
      expect(details.findAll('[data-testid="intelligence-history-item"]')).toHaveLength(count)
      const historyItems = details.findAll('[data-testid="intelligence-history-item"]')
      if (withOwnHistory) {
        expect(details.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'member', upstream_model: 'member-route' })
        await historyItems.find(item => item.text().includes('old-prediction'))!.trigger('click')
      }
      expect(details.getComponent(IntelligenceResultView).props('result')).toMatchObject({ request_model: 'source', upstream_model: 'source-route' })
      if (!reopen) { details.vm.$emit('close'); await flushPromises() }
      else {
        await details.get('[data-testid="intelligence-tab-overview"]').trigger('click')
        await details.get('[data-testid="intelligence-tab-history"]').trigger('click')
        await details.get('[data-testid="intelligence-start"]').trigger('click'); await flushPromises()
        expect(testIntelligence).toHaveBeenCalledWith(id, 'member', expect.any(AbortSignal), expect.any(Function), 'member-route')
      }
    }
    expect(current.value.models[1]!.history).toEqual(before.models[1]!.history)
    expect(value).toEqual(before)
  })
})

describe('completed linked task actions', () => {
  const accepted = (id: number, patch: Partial<IntelligenceTaskSnapshot> = {}): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', account_id: id, task_id: 'old-period', version: 2, request_model: 'source', upstream_model: 'source-route', expected_model_id: 'source', mode: 'disabled', source: 'manual', status: 'completed', total: 3, samples: [], saved: false, result: { result: round(), saved: false }, started_at: '', updated_at: '', linked_group_id: 'group', linked_request_model: 'member', trigger_request_model: 'original-trigger', reused: true, ...patch })

  it.each((['independent', 'shared'] as const).flatMap(target => [false, true].map(stillBlocked => ({ target, stillBlocked }))))('refreshes $target summary after a manual match with server blocked=$stillBlocked', async ({ target, stillBlocked }) => {
    const id = ++sequence
    const identity = target === 'shared' ? { request_model: 'source', upstream_model: 'source-route' } : { request_model: 'member', upstream_model: 'member-route' }
    const oldMatch = round({ ...identity, round_id: 'old-match', checked_at: '2026-01-01T00:00:00Z', comparison: { status: 'match' } })
    const mismatch = round({ ...identity, round_id: 'blocking-round', checked_at: '2026-01-02T00:00:00Z' })
    const value = target === 'shared' ? linkedStatus() : status()
    Object.assign(value.models[0]!, { history: [oldMatch, mismatch], latest_attempt: mismatch })
    value.models.forEach(item => {
      item.blocked = true; item.scheduling_state = 'blocked'
      item.linked_sources?.forEach(source => { source.latest_attempt = mismatch; source.blocked = true; source.scheduling_state = 'blocked' })
    })
    const current = shallowRef(value)
    const terminal = vi.fn((_id: number, account: Account | undefined) => { if (account?.intelligence_status) current.value = account.intelligence_status })
    const Host = defineComponent({ setup() { return () => h(AccountIntelligenceStatus, { accountId: id, status: current.value, onTerminal: terminal }) } })
    const wrapper = mount(Host, { attachTo: document.body, global: { plugins: plugins() } })
    wrappers.push(wrapper)
    const member = () => wrapper.findAll('[data-testid="intelligence-model-tag"]').find(row => row.get('[data-testid="intelligence-model-name"]').text() === 'member')!
    await member().get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    expect(panel().querySelector('[data-testid="intelligence-start"]')).not.toHaveProperty('disabled', true)
    const running: IntelligenceTaskSnapshot = { engine: 'lm-detector', account_id: id, task_id: `manual-recheck-${id}`, version: 1, ...identity, expected_model_id: identity.request_model, mode: 'observe', source: 'manual', status: 'running', total: 3, samples: [], saved: false, started_at: '', updated_at: '', ...(target === 'shared' ? { linked_group_id: 'group', linked_request_model: 'member' } : {}) }
    let observe!: (event: IntelligenceTestEvent) => void
    let resolveRefresh!: (account: Account) => void
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: running }) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, emit) => { observe = emit; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    vi.mocked(getById).mockImplementation(() => new Promise(resolve => { resolveRefresh = resolve }))
    await action('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, 'member', expect.any(AbortSignal), expect.any(Function), 'member-route')
    const match = round({ ...identity, round_id: 'manual-match', checked_at: '2026-01-03T00:00:00Z', execution: { status: 'failed', completed_samples: 1, total_samples: 3, requests: 2, reason: 'sample_timeout' }, analysis: { status: 'partial', calibrated: false, valid_samples: 1, probability: null }, comparison: { status: 'match' } })
    observe({ event: 'snapshot', data: { ...running, version: 2, status: 'failed', saved: true, result: { result: match, saved: true } } })
    await flushPromises()
    expect(getById).toHaveBeenCalledWith(id)
    expect(terminal).not.toHaveBeenCalled()
    await member().get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe('阻断')
    const refreshed = structuredClone(value)
    Object.assign(refreshed.models[0]!, { history: [oldMatch, mismatch, match], latest: match, latest_attempt: match })
    refreshed.models.forEach(item => {
      item.blocked = stillBlocked; item.scheduling_state = stillBlocked ? 'blocked' : 'normal'
      item.linked_sources?.forEach(source => { source.latest = match; source.latest_attempt = match; source.blocked = stillBlocked; source.scheduling_state = item.scheduling_state })
    })
    resolveRefresh({ id, intelligence_status: refreshed } as Account)
    await flushPromises()
    expect(terminal).toHaveBeenCalledTimes(1)
    expect(current.value).toBe(refreshed)
    expect(panel().querySelector('[data-testid="intelligence-policy-state"]')!.textContent).toBe(stillBlocked ? '阻断' : '正常')
    expect(panel().querySelector('[data-field="models"]')!.textContent).toBe(target === 'shared' ? 'membernew-prediction' : 'member')
    expect(panel().querySelector('[data-testid="intelligence-current-result"]')!.textContent).toContain(new Date(match.checked_at).toLocaleString('zh'))
  })

  it('posts the member from a source history result during the existing future period', async () => {
    const { wrapper, id, tip } = renderSelectedTip(linkedStatus(), round({ prediction: 'historical-prediction' }))
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: accepted(id) }) })
    await flushPromises()
    expect(panel().querySelector('[data-testid="intelligence-round-data"]')).not.toBeNull()
    expect(panel().textContent).toContain('historical-prediction')
    expect(panel().querySelector('[data-testid="intelligence-view-source"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-start"]')?.textContent).toBe('重新检测')
    await action('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledWith(id, 'member', expect.any(AbortSignal), expect.any(Function), 'member-route')
    expect(tip.target.value).toMatchObject({ request: 'member', source: 'running', taskId: 'old-period', round: undefined })
    expect(wrapper.getComponent(IntelligenceProgressSummary).props('initialSnapshot')).toMatchObject({ task_id: 'old-period', request_model: 'source', linked_request_model: 'member', trigger_request_model: 'original-trigger' })
    expect(panel().textContent).toContain('new-prediction')
    expect(panel().textContent).not.toContain('historical-prediction')
  })

  it('observes the new source task instead of a stale invalid period across different upstreams', async () => {
    const value = linkedStatus(false)
    value.models.forEach(item => { item.linked_sources![0]!.period!.next_allowed_at = new Date(Date.now() - 60000).toISOString() })
    const { wrapper, id } = renderSelectedTip(value)
    const fresh = accepted(id, { task_id: `new-${id}`, reused: false, status: 'running', result: undefined })
    let observation!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: fresh }) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, emit) => { observation = emit; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    await flushPromises(); await action('intelligence-start')
    expect(observeIntelligence).toHaveBeenCalledWith(id, fresh.task_id, expect.any(AbortSignal), expect.any(Function))
    expect(observeIntelligence).not.toHaveBeenCalledWith(id, 'old-period', expect.anything(), expect.anything())
    expect(wrapper.getComponent(IntelligenceProgressSummary).props('taskId')).toBe(fresh.task_id)
    await action('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, fresh.task_id)
    observation({ event: 'snapshot', data: { ...fresh, status: 'completed', version: 3, result: { result: round(), saved: false } } })
    await flushPromises()
    expect(panel().textContent).toContain('new-prediction')
    expect(panel().querySelector('[data-testid="intelligence-round-data"]')).not.toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
  })

  it('keeps the admitted group identity when configuration changes during the POST', async () => {
    const { wrapper, id, current } = renderSelectedTip(linkedStatus())
    let admit!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, emit) => { admit = emit; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal) => new Promise(resolve => signal.addEventListener('abort', () => resolve())))
    await flushPromises(); await action('intelligence-start')
    current.value = status({ models: [model({ linked_sources: [source({ group_id: 'replacement-group' })] }), model({ request_model: 'source', model: 'source-route' })] })
    await flushPromises()
    admit({ event: 'snapshot', data: accepted(id, { account_id: id + 1, task_id: 'other-account', status: 'running' }) })
    admit({ event: 'snapshot', data: accepted(id, { linked_request_model: 'other-member', task_id: 'other-member', status: 'running' }) })
    expect(observeIntelligence).not.toHaveBeenCalled()
    const original = accepted(id, { task_id: `pinned-${id}`, status: 'running', result: undefined })
    admit({ event: 'snapshot', data: original }); await flushPromises()
    expect(wrapper.getComponent(IntelligenceProgressSummary).props('initialSnapshot')).toMatchObject({ task_id: original.task_id, linked_group_id: 'group', linked_request_model: 'member' })
    expect(observeIntelligence).toHaveBeenCalledWith(id, original.task_id, expect.any(AbortSignal), expect.any(Function))
    await action('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, original.task_id)
  })

  it.each([['model', 'execution_unavailable'], ['history', 'forbidden']] as const)('restores the selected %s target after explicit admission failure %s', async (entry, reason) => {
    const historical = round({ request_model: 'member', upstream_model: 'member-route' })
    const { tip } = renderSelectedTip(status(), entry === 'history' ? historical : undefined)
    vi.mocked(testIntelligence).mockRejectedValue(new Error(reason))
    await flushPromises(); await action('intelligence-start')
    expect(tip.target.value).toMatchObject({ source: entry, round: entry === 'history' ? historical : undefined, taskId: undefined, run: undefined })
    expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-start"]')).not.toBeNull()
    expect(observeIntelligence).not.toHaveBeenCalled()
  })

  it('discovers the selected local run after an uncertain admission response without starting twice', async () => {
    const { id, tip } = renderSelectedTip(status())
    const admitted = accepted(id, { task_id: 'recovered-task', request_model: 'member', upstream_model: 'member-route', linked_group_id: undefined, linked_request_model: undefined, status: 'running', result: undefined })
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: status({ models: [model({ running: true, task_id: admitted.task_id })] }) } as Account)
    vi.mocked(testIntelligence).mockRejectedValue(new Error('network error'))
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, emit) => {
      emit({ event: 'snapshot', data: admitted })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    await flushPromises(); await action('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(tip.target.value).toMatchObject({ source: 'running', taskId: admitted.task_id })
    await action('intelligence-cancel')
    expect(cancelIntelligence).toHaveBeenCalledWith(id, admitted.task_id)
  })

  it('ends the selected expired task when refreshed runtime confirms it is no longer running', async () => {
    vi.useFakeTimers()
    try {
      const { id, tip, current } = renderSelectedTip(linkedStatus())
      const expired = accepted(id, { status: 'running', snapshot_expired: true, result: undefined })
      vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, emit) => {
        emit({ event: 'snapshot', data: expired })
        return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
      })
      tip.open({ ...tip.target.value!, source: 'running', taskId: expired.task_id }, true)
      await flushPromises()
      expect(panel().querySelector('[data-testid="intelligence-cancel"]')).not.toBeNull()
      current.value = status({ models: [model({ request_model: 'source', model: 'source-route', running: true, task_id: 'replacement' }), model()] })
      await vi.advanceTimersByTimeAsync(5001); await flushPromises()
      expect(tip.target.value).toMatchObject({ source: 'running', taskId: expired.task_id })
      expect(panel().querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
      expect(panel().textContent).toContain('当前任务已结束')
      expect(panel().querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.disabled).toBe(true)
      await action('intelligence-view-details')
      expect(tip.target.value?.details).not.toHaveBeenCalled()
      expect(observeIntelligence).not.toHaveBeenCalledWith(id, 'replacement', expect.anything(), expect.anything())
    } finally { vi.useRealTimers() }
  })

  it('does not substitute an older result for an expired completed round', async () => {
    const { id } = renderSelectedTip(linkedStatus())
    let count = 0
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'snapshot', data: ++count === 1 ? accepted(id, { snapshot_expired: true, result: undefined, samples: [] }) : accepted(id) }) })
    await flushPromises(); await action('intelligence-start')
    expect(panel().querySelector('[data-testid="intelligence-snapshot-expired"]')).not.toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-round-data"]')).toBeNull()
    expect(panel().querySelector('[data-testid="intelligence-history-summary"]')).toBeNull()
    expect(panel().textContent).not.toContain('old-prediction')
    await action('intelligence-start')
    expect(testIntelligence).toHaveBeenCalledTimes(2)
    expect(panel().querySelector('[data-testid="intelligence-round-data"]')).not.toBeNull()
    expect(panel().textContent).toContain('new-prediction')
  })
})
