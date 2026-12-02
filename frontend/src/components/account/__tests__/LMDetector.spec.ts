import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import LMDetectorResultView from '../LMDetectorResultView.vue'
import IntelligenceSampleProgress from '../IntelligenceSampleProgress.vue'
import IntelligenceResultView from '../IntelligenceResultView.vue'
import AccountIntelligenceStatus from '../AccountIntelligenceStatus.vue'
import IntelligenceTip from '../IntelligenceTip.vue'
import IntelligenceProgressSummary from '../IntelligenceProgressSummary.vue'
import LMDetectorTestModal from '@/components/admin/account/LMDetectorTestModal.vue'
import { lmDetectorConfidence, lmDetectorConclusion, lmDetectorHistory } from '@/utils/lmDetectorPresentation'
import { activeIntelligenceEngine, intelligenceAccountConfigKey, setActiveIntelligenceEngine } from '@/utils/intelligenceEngine'
import { cancelIntelligence, getById, observeIntelligence, testIntelligence } from '@/api/admin/accounts'
import zh from '@/i18n/locales/zh/admin/accounts'
import en from '@/i18n/locales/en/admin/accounts'
import type { Account, IntelligenceStatus, IntelligenceTaskSnapshot, IntelligenceTestEvent, LMDetectorModel, LMDetectorResult } from '@/types'
vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
vi.mock('@/api/admin/accounts', () => ({ cancelIntelligence: vi.fn(), getById: vi.fn(), observeIntelligence: vi.fn(), testIntelligence: vi.fn() }))
const result = (): LMDetectorResult => ({ engine: 'lm-detector', round_id: 'lm-round', checked_at: '2026-11-19T00:00:00Z', request_model: 'alias', upstream_model: 'route', expected_model_id: 'expected', prediction: 'other', execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored', calibrated: true, valid_samples: 3, probability: 0, candidates: [{ model_id: 'other', rank: 1, score: 1, probability: 0 }] }, comparison: { status: 'mismatch' }, policy: { applied: false, reason: 'observe' }, source: { bank_hash: 'historical-bank', built_at: '2026-11-18', source: 'historical-source' }, total_cost: 0 })
const model = (rounds: LMDetectorResult[] = []): LMDetectorModel => ({ request_model: 'alias', model: 'route', history: rounds, blocked: false, mode: 'observe' })
const status = (models = [model()]): IntelligenceStatus => ({ engine: 'lm-detector', enabled: true, applicable: true, runtime_available: true, history_count: 5, models: models })
const plugins = (locale = 'zh') => [createI18n({ legacy: false, locale, missingWarn: false, fallbackWarn: false, messages: { zh: { admin: zh, common: { close: '关闭' } }, en: { admin: en, common: { close: 'Close' } } } })]
const wrappers: Array<ReturnType<typeof mount>> = []
beforeEach(() => { vi.resetAllMocks(); activeIntelligenceEngine.value = undefined })
afterEach(() => { wrappers.forEach(wrapper => wrapper.unmount()); wrappers.length = 0; activeIntelligenceEngine.value = undefined; document.body.innerHTML = ''; vi.useRealTimers() })

describe('lm-detector fingerprint presentation', () => {
  it.each([undefined, 'unsupported-engine'])('hides a result with an unrecognized engine %s', engine => {
    const invalid = { ...result(), engine } as unknown as LMDetectorResult
    const wrapper = mount(IntelligenceResultView, { props: { result: invalid }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.find('[data-testid="lm-detector-result"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-result-view"]').exists()).toBe(false)
    expect(wrapper.text()).toBe('')
  })
  it('preserves a real zero probability and hides partial, missing and uncalibrated probabilities', () => {
    const value = result()
    expect(lmDetectorConfidence(value)).toBe('0%')
    value.analysis.probability = null
    expect(lmDetectorConfidence(value)).toBe('—')
    value.analysis.probability = 0.99
    value.analysis.status = 'partial'
    expect(lmDetectorConfidence(value)).toBe('—')
    value.analysis.status = 'scored'; value.analysis.calibrated = false
    expect(lmDetectorConfidence(value)).toBe('—')
  })
  it.each(['zh', 'en'])('renders localized analysis, comparison, progress and historical source in %s', locale => {
    const wrapper = mount(LMDetectorResultView, { props: { result: result() }, global: { plugins: plugins(locale) } }); wrappers.push(wrapper)
    expect(wrapper.text()).not.toContain('admin.accounts.')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('0%')
    expect(wrapper.get('[data-testid="intelligence-metric-samples"] dd').text()).toBe('3')
    expect(wrapper.find('[data-testid="lm-detector-counts"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="lm-detector-source"]').text()).toContain('historical-bank')
    expect(wrapper.get('[data-testid="lm-detector-source"]').attributes('open')).toBeUndefined()
    expect(wrapper.get('[data-testid="lm-detector-cost"]').text()).toContain('0')
  })
  it.each(['zh', 'en'] as const)('renders estimated total and ranked candidate probabilities with the existing accessible hint in %s', async locale => {
    const value = result()
    Object.assign(value.analysis, { status: 'partial', calibrated: false, probability_status: 'partial_estimated', valid_samples: 2, probability: 0.972 })
    value.execution.completed_samples = 2
    value.analysis.candidates = [
      { model_id: 'expected', rank: 5, score: 1, probability: 0 },
      { model_id: 'third', rank: 3, score: 3, probability: null },
      { model_id: 'other', rank: 1, score: 5, probability: 0.972 },
      { model_id: 'fourth', rank: 4, score: 2, probability: Infinity },
      { model_id: 'second', rank: 2, score: 4, probability: 0.028 },
    ]
    const before = structuredClone(value)
    const messages = (locale === 'zh' ? zh : en).accounts.intelligence.lmDetector
    const wrapper = mount(LMDetectorResultView, { props: { result: value }, global: { plugins: plugins(locale) } }); wrappers.push(wrapper)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe(messages.mismatch)
    const confidence = wrapper.get('[data-testid="lm-detector-confidence"]')
    expect(confidence.text()).toContain(messages.estimatedConfidence)
    expect(confidence.text()).toContain('97.2%')
    const hint = confidence.get('button')
    expect(hint.attributes('aria-label')).toBe(messages.uncalibratedConfidenceInfo)
    expect(hint.attributes('aria-expanded')).toBe('false')
    expect(confidence.find('details').exists()).toBe(false)
    const popover = document.getElementById(hint.attributes('aria-controls'))!
    expect(popover.textContent).toContain(messages.uncalibratedConfidenceInfo)
    await hint.trigger('click')
    expect(hint.attributes('aria-expanded')).toBe('true')
    expect(popover.style.display).not.toBe('none')
    expect(wrapper.get('[data-testid="intelligence-candidates"]').attributes('open')).toBeUndefined()
    const candidates = wrapper.get('[data-testid="lm-detector-candidates"]')
    expect(candidates.get('thead').text()).toContain(messages.estimatedConfidence)
    expect(candidates.findAll('tbody tr td:first-child').map(cell => cell.text().split(' ')[0])).toEqual(['other', 'second', 'third', 'expected'])
    expect(candidates.findAll('tbody tr td:last-child').map(cell => cell.text())).toEqual(['97.2%', '2.8%', '—', '0%'])
    await wrapper.get('[data-testid="intelligence-expand-candidates"]').trigger('click')
    expect(candidates.findAll('tbody tr td:last-child').map(cell => cell.text())).toEqual(['97.2%', '2.8%', '—', '—', '0%'])
    expect(wrapper.get('[data-testid="intelligence-metric-samples"] dd').text()).toBe('2')
    expect(wrapper.text()).not.toContain('admin.accounts.')
    expect(value).toEqual(before)
  })
  it('uses the output-structure label without a candidate ranking for not_model', () => {
    const value = result(); value.analysis.status = 'not_model'
    const wrapper = mount(LMDetectorResultView, { props: { result: value }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('暂无结论')
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain('输出形态异常')
    expect(wrapper.find('[data-testid="lm-detector-candidates"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('—')
  })
  it('keeps lm-detector history independent and reports analysis separately from comparison', () => {
    const value = result(); value.analysis.status = 'partial'; value.analysis.valid_samples = 2
    expect(lmDetectorConclusion(value)).toBe('mismatch')
    expect(lmDetectorHistory([model([value])])).toEqual([value])
    expect(intelligenceAccountConfigKey('lm-detector')).toBe('intelligence_detection_lm_detector_config')
    expect(intelligenceAccountConfigKey('lm-detector')).toBe('intelligence_detection_lm_detector_config')
  })
  it.each([undefined, 'block', 'warn'] as const)('renders mismatch in red for saved action %s in details, account badges and Tips', async mismatch_action => {
    const round = result()
    round.comparison = { status: 'mismatch', ...(mismatch_action ? { mismatch_action } : {}) }
    const color = 'bg-red-100'
    const details = mount(LMDetectorResultView, { props: { result: round }, global: { plugins: plugins() } }); wrappers.push(details)
    expect(details.get('[data-testid="lm-detector-conclusion"]').text()).toBe('不匹配')
    expect(details.get('[data-testid="lm-detector-conclusion"]').classes()).toContain(color)
    expect(details.get('[data-testid="intelligence-comparison"]').text()).toContain('other')
    const row = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status([model([round])]), accountId: 10500 }, global: { plugins: plugins() } }); wrappers.push(row)
    const badge = row.get('[data-testid="intelligence-result-lm-detector"]')
    expect(badge.text()).toBe('×')
    expect(badge.classes()).toContain(color)
    expect(badge.attributes('aria-label')).toContain('不匹配')
    await badge.trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    const models = panel.querySelector('[data-field="models"]')!
    expect(models.textContent).toContain('alias')
    expect(models.textContent).toContain('other')
    expect(models.querySelector(`.${color}`)?.textContent).toBe('other')
    const verdict = panel.querySelector('[data-testid="intelligence-round-verdict"]')!
    expect(verdict.textContent).toBe('不匹配')
    expect(verdict.classList).toContain(color)
    expect(panel.querySelector('[data-field="prediction"]')?.textContent).toContain('other')
    expect(panel.querySelector('[data-field="expectedModel"], [data-field="responseModel"]')).toBeNull()
    expect(details.get('[data-testid="intelligence-comparison"]').text()).toContain('expected')
    // Current scheduling state must not repaint a recorded round.
    await row.setProps({ status: { ...status([model([round])]), enabled: false } }); await flushPromises()
    expect(row.get('[data-testid="intelligence-result-lm-detector"]').classes()).toContain(color)
    expect(round.comparison.status).toBe('mismatch')
    row.unmount()
  })
  it.each([1, 2, 3])('uses matching labels and success colors across details, badges, Tips and summaries with %s samples', async count => {
    const round = result()
    Object.assign(round, { request_model: 'alias', upstream_model: 'alias', expected_model_id: 'alias', prediction: 'alias' })
    Object.assign(round.analysis, { status: 'partial', calibrated: false, probability_status: 'partial_estimated', valid_samples: count, probability: 1 })
    round.execution.completed_samples = count
    round.comparison.status = 'match'
    const details = mount(LMDetectorResultView, { props: { result: round }, global: { plugins: plugins() } }); wrappers.push(details)
    expect(details.get('[data-testid="lm-detector-conclusion"]').text()).toBe('匹配')
    expect(details.get('[data-testid="lm-detector-conclusion"]').classes()).toContain('bg-emerald-100')
    expect(details.get('[data-testid="lm-detector-confidence"]').text()).toContain('100%')
    expect(details.get('[data-testid="intelligence-metric-samples"] dd').text()).toBe(String(count))
    expect(details.text()).not.toMatch(/部分采样|未校准|已评分|\d\/3/)
    const row = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status([model([round])]), accountId: 10000 + count }, global: { plugins: plugins() } }); wrappers.push(row)
    const badge = row.get('[data-testid="intelligence-result-lm-detector"]')
    expect(badge.text()).toBe('✓')
    expect(badge.classes()).toContain('bg-emerald-100')
    await badge.trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    expect(panel.querySelector('[data-field="models"]')?.textContent).toBe('alias')
    expect(panel.querySelector('[data-testid="intelligence-tooltip-confidence"]')?.textContent).toContain('100%')
    expect(panel.querySelector('[data-field="prediction"]')?.textContent).toBe('预测模型: alias')
    expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')?.textContent).toBe('匹配')
    expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')?.classList).toContain('bg-emerald-100')
    expect(panel.querySelector('[data-testid="intelligence-tooltip-confidence"]')?.textContent).toBe('100%')
    await row.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel.querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain('匹配: 1')
    expect(testIntelligence).not.toHaveBeenCalled()
    row.unmount()
  })
  it.each((['failed', 'cancelled'] as const).flatMap(execution => ([1, 2] as const).flatMap(samples => (['match', 'mismatch'] as const).map(comparison => ({ execution, samples, comparison })))))('uses $comparison from $samples valid samples after $execution and retains the execution reason in details', async ({ execution, samples, comparison }) => {
    const round = result()
    round.execution = { ...round.execution, status: execution, completed_samples: samples, reason: 'sample_timeout' }
    Object.assign(round.analysis, { status: 'partial', calibrated: false, valid_samples: samples, probability_status: 'partial_estimated', probability: 0.4 })
    round.comparison.status = comparison
    const wrapper = mount(LMDetectorResultView, { props: { result: round }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const label = comparison === 'match' ? '匹配' : '不匹配'
    const color = comparison === 'match' ? 'bg-emerald-100' : 'bg-red-100'
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe(label)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').classes()).toContain(color)
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain('单次采样超时')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('40%')
    const row = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status([model([round])]), accountId: 10600 + samples }, global: { plugins: plugins() } }); wrappers.push(row)
    const badge = row.get('[data-testid="intelligence-result-lm-detector"]')
    expect(badge.text()).toBe(comparison === 'match' ? '✓' : '×')
    await badge.trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')?.textContent).toBe(label)
    expect(panel.querySelector('[data-field="endingReason"], [data-testid="intelligence-terminal-progress"]')).toBeNull()
    await row.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(panel.querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain(`${label}: 1`)
    row.unmount()
  })
  it.each((['failed', 'cancelled'] as const).flatMap(execution => (['zero-samples', 'unusable-analysis', 'no-comparison'] as const).map(missing => ({ execution, missing }))))('retains $execution when there is $missing', ({ execution, missing }) => {
    const round = result()
    round.execution = { ...round.execution, status: execution, reason: 'sample_timeout' }
    round.comparison.status = missing === 'no-comparison' ? 'unknown' : 'match'
    if (missing === 'zero-samples') round.analysis.valid_samples = 0
    if (missing === 'unusable-analysis') round.analysis.status = 'unscorable'
    const wrapper = mount(LMDetectorResultView, { props: { result: round }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe(execution === 'failed' ? '执行失败' : '已取消')
    expect(wrapper.get('[data-testid="intelligence-ending-reason"]').text()).toContain('单次采样超时')
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').classes()).not.toContain('bg-emerald-100')
  })
  it('uses only the current engine’s native history', () => {
    const value = status()
    value.models[0]!.history = [{ ...result(), engine: 'ModelTrace', prediction: 'foreign-fingerprint' } as unknown as LMDetectorResult]
    const wrapper = mount(AccountIntelligenceStatus, { props: { status: value, accountId: 1 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.get('[data-testid="intelligence-model-name"]').text()).toBe('alias')
    expect(wrapper.text()).not.toContain('foreign-fingerprint')
    expect(wrapper.find('[data-testid="intelligence-result"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-result-lm-detector"]').exists()).toBe(false)
  })
  it('shows only supported pending models with the established tag appearance', () => {
    const value = status([{ ...model(), request_model: 'gpt-5', paused_reason: 'unsupported_model' }, model()])
    value.supported_models = ['alias']
    const wrapper = mount(AccountIntelligenceStatus, { props: { status: value, accountId: 1 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.findAll('[data-testid="intelligence-model-tag"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="intelligence-model-tag"]').classes()).toEqual(expect.arrayContaining(['intelligence-model-row', 'grid', 'min-w-0', 'flex-nowrap', 'items-stretch']))
    const name = wrapper.get('[data-testid="intelligence-model-name"]')
    expect(name.text()).toBe('alias')
    expect(name.classes()).toEqual(expect.arrayContaining(['h-5', 'font-medium', 'leading-tight', 'gap-1', 'px-1.5', 'py-0', 'dark:text-purple-400']))
    expect(name.get('svg').classes()).toEqual(expect.arrayContaining(['h-3', 'w-3', 'shrink-0']))
    expect(name.get('svg path').attributes('d')).toBe('M12 5a3 3 0 0 0-5.8-1A4 4 0 0 0 3 10a4 4 0 0 0 1 7 4 4 0 0 0 8 2V5Zm0 0a3 3 0 0 1 5.8-1A4 4 0 0 1 21 10a4 4 0 0 1-1 7 4 4 0 0 1-8 2')
    const waiting = wrapper.get('[data-testid="intelligence-model-tag"]').findAll('button')[1]!
    expect(waiting.text()).toBe('未检测')
    expect(waiting.classes()).toEqual(expect.arrayContaining(['h-5', 'px-1.5', 'bg-gray-100', 'text-gray-600', 'dark:bg-gray-800', 'dark:text-gray-400']))
    expect(wrapper.text()).not.toContain('gpt-5')
    expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(true)
  })
  it('omits the entire tag container when no configured models are supported', () => {
    const value = status([{ ...model(), request_model: 'gpt-5', paused_reason: 'unsupported_model' }, { ...model(), paused_reason: 'unsupported_account' }])
    const wrapper = mount(AccountIntelligenceStatus, { props: { status: value, accountId: 1 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.find('[data-testid="intelligence-status-lm-detector"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-model-tag"]').exists()).toBe(false)
  })
  it('retains unsupported model history without displaying an unsupported account tag', () => {
    const value = { ...status([{ ...model([result()]), paused_reason: 'unsupported_model' }]), enabled: false }
    const before = structuredClone(value)
    const wrapper = mount(AccountIntelligenceStatus, { props: { status: value, accountId: 1 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.find('[data-testid="intelligence-model-name"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="intelligence-result-lm-detector"]').exists()).toBe(false)
    expect(value).toEqual(before)
  })
  it('shows one trailing failure and replaces it after a successful round', async () => {
    const completed = { ...result(), checked_at: '2026-11-19T00:00:01Z' }
    const failure = (index: number): LMDetectorResult => ({ ...result(), round_id: `failure-${index}`, checked_at: `2026-11-19T00:00:0${index}Z`, execution: { ...result().execution, status: 'failed', completed_samples: 0 }, analysis: { ...result().analysis, status: 'failed', valid_samples: 0, probability: null }, comparison: { status: 'unknown' } })
    const history = [failure(3), completed, failure(2)]
    const wrapper = mount(AccountIntelligenceStatus, { props: { status: status([model(history)]), accountId: 604 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(badge => badge.text())).toEqual(['×', '!'])
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]')[1]!.attributes('aria-label')).toContain('2026-11-19T00:00:03Z')
    const success = { ...result(), round_id: 'success', checked_at: '2026-11-19T00:00:04Z', comparison: { status: 'match' as const } }
    await wrapper.setProps({ status: status([model([...history, success])]) })
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(badge => badge.text())).toEqual(['×', '✓'])
    await wrapper.setProps({ status: status([{ ...model([...history, success, failure(5)]), running: true, task_id: 'next-task' }]) })
    expect(wrapper.findAll('[data-testid="intelligence-result-lm-detector"]').map(badge => badge.text())).toEqual(['×', '✓'])
    expect(wrapper.get('[data-testid="intelligence-running"]').text()).toBe('检测中')
  })
  it('keeps the current Tip when lm-detector settings are reapplied', async () => {
    setActiveIntelligenceEngine('lm-detector')
    vi.mocked(getById).mockResolvedValue({ id: 10, intelligence_status: status() } as Account)
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status(), accountId: 10 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    expect(document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')?.style.display).not.toBe('none')
    setActiveIntelligenceEngine('lm-detector'); await flushPromises()
    const oldPanel = document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')
    expect(oldPanel?.style.display).not.toBe('none')
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
})

describe('request model rows across route changes', () => {
  const routedModels = (): LMDetectorModel[] => {
    const current = (request: string): LMDetectorModel => ({ request_model: request, model: `${request}-low`, history: [], blocked: false, mode: 'observe', paused_reason: 'no_history' })
    const archived = (request: string, failed: boolean): LMDetectorModel => {
      const round = { ...result(), request_model: request, upstream_model: `${request}-high`, round_id: `${request}-high-round`, comparison: { status: 'match' as const } }
      if (failed) {
        round.execution = { ...round.execution, status: 'failed', completed_samples: 0, reason: 'missing_text' }
        round.analysis = { ...round.analysis, status: 'failed', valid_samples: 0, probability: null }
      }
      return { request_model: request, model: round.upstream_model, paused_reason: 'configuration_changed', mode: 'disabled', history: [round], blocked: true }
    }
    return [current('gemini-4-hydrogen'), current('gemini-4-neon'), archived('gemini-4-neon', true), archived('gemini-4-hydrogen', false)]
  }
  it('renders exactly one current row per request with retained high-route history', async () => {
    const configured = routedModels()
    const wrapper = mount(AccountIntelligenceStatus, { props: { status: status(configured), accountId: 8100 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const rows = wrapper.findAll('[data-testid="intelligence-model-tag"]')
    expect(rows).toHaveLength(2)
    expect(rows.map(row => row.get('[data-testid="intelligence-model-name"]').text())).toEqual(['gemini-4-hydrogen', 'gemini-4-neon'])
    expect(rows.map(row => row.get('[data-testid="intelligence-waiting"]').text())).toEqual(['未检测', '未检测'])
    expect(rows.map(row => row.get('[data-testid="intelligence-result-lm-detector"]').text())).toEqual(['✓', '!'])
    expect(wrapper.text()).not.toContain('已暂停')
    const low = configured[1]!
    const completed = { ...result(), round_id: 'neon-low-success', request_model: low.request_model, upstream_model: low.model, checked_at: '2026-11-19T00:01:00Z', comparison: { status: 'match' as const } }
    await wrapper.setProps({ status: status(configured.map(item => item === low ? { ...low, history: [completed], paused_reason: undefined } : item)) })
    const updated = wrapper.findAll('[data-testid="intelligence-model-tag"]')
    expect(updated).toHaveLength(2)
    expect(updated[1]!.findAll('[data-testid="intelligence-result-lm-detector"]').map(badge => badge.text())).toEqual(['✓'])
    expect(wrapper.text()).not.toContain('已暂停')
  })
  it('uses the current low route for actions and preserves the selected high route for details', async () => {
    const configured = routedModels()
    const current = configured[0]!
    const historical = configured[3]!.history[0]!
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, receive) => receive({ event: 'done', data: { saved: false, reason: 'concurrency_full' } }))
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status(configured), accountId: 8101 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const row = wrapper.findAll('[data-testid="intelligence-model-tag"]')[0]!
    await row.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    expect(panel.querySelector('[data-field="currentState"]')?.textContent).toBe('未知')
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')?.classList).toContain('bg-gray-100')
    expect(panel.textContent).not.toContain('该目标已不在当前配置中')
    expect(panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.click(); await flushPromises()
    expect(wrapper.emitted('open-test')![0]).toEqual([current.request_model, undefined, current.model])
    await row.get('[data-testid="intelligence-result-lm-detector"]').trigger('click'); await flushPromises()
    panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.click(); await flushPromises()
    expect(wrapper.emitted('open-test')![1]).toEqual([current.request_model, historical, historical.upstream_model])
    await row.get('[data-testid="intelligence-waiting"]').trigger('click'); await flushPromises()
    panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.click(); await flushPromises()
    expect(testIntelligence).toHaveBeenCalledWith(8101, current.request_model, expect.any(AbortSignal), expect.any(Function), current.model)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
  it('observes and cancels the actual running route when current and historical routes differ', async () => {
    const configured = routedModels()
    const high = configured[3]!
    const low = configured[1]!
    const value = status(configured.map(item => item === high ? { ...high, running: true, task_id: 'running-high' } : item === low ? { ...low, running: true, task_id: 'running-low' } : item))
    vi.mocked(getById).mockResolvedValue({ id: 8102, intelligence_status: value } as Account)
    vi.mocked(observeIntelligence).mockImplementation((_id, taskId, signal, receive) => {
      const route = taskId === 'running-high' ? high : low
      receive({ event: 'snapshot', data: { engine: 'lm-detector', task_id: taskId, account_id: 8102, request_model: route.request_model, upstream_model: route.model, expected_model_id: 'expected', version: 1, source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [{ index: 1, prompt: '', answer: '', status: 'running', expected_count: 355, received_count: taskId === 'running-high' ? 111 : 222 }], saved: false, started_at: '', updated_at: '' } })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: 8102 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const rows = wrapper.findAll('[data-testid="intelligence-model-tag"]')
    await rows[0]!.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    expect(panel.querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
    expect(observeIntelligence).not.toHaveBeenCalled()
    for (const [index, taskId, count] of [[0, 'running-high', '111/355'], [1, 'running-low', '222/355']] as const) {
      await rows[index]!.get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
      expect(observeIntelligence).toHaveBeenCalledWith(8102, taskId, expect.any(AbortSignal), expect.any(Function))
      expect(panel.querySelector('[data-testid="intelligence-sample-count"]')?.textContent).toBe(count)
      panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.click(); await flushPromises()
      expect(cancelIntelligence).toHaveBeenLastCalledWith(8102, taskId)
    }
    expect(cancelIntelligence).toHaveBeenCalledTimes(2)
    expect(testIntelligence).not.toHaveBeenCalled()
  })
  it.each(['history-only', 'disabled'])('uses the current target for %s manual eligibility', async state => {
    const configured = routedModels()
    const value = state === 'history-only' ? status([configured[3]!]) : { ...status([{ ...configured[0]!, paused_reason: 'account_disabled' }, configured[3]!]), enabled: false, global_enabled: false, mode: 'disabled' }
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: state === 'history-only' ? 8103 : 8104 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.findAll('[data-testid="intelligence-model-tag"]')).toHaveLength(1)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    if (state === 'history-only') {
      expect(panel.querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('正常')
      expect(panel.querySelector('[data-testid="intelligence-policy-state"]')?.classList).toContain('bg-emerald-100')
      expect(wrapper.get('[data-testid="intelligence-waiting"]').text()).toBe('已暂停')
      expect(panel.textContent).toContain('该目标已不在当前配置中')
    } else {
      expect(panel.textContent).not.toContain('检测未启用')
      expect(value.models.find(item => item.paused_reason === 'account_disabled')?.history).toEqual([])
    }
    expect(panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(state === 'history-only')
    expect(wrapper.find('[data-testid="intelligence-result-lm-detector"]').exists()).toBe(true)
    expect(testIntelligence).not.toHaveBeenCalled()
    if (state === 'disabled') {
      vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, emit) => { emit({ event: 'done', data: { saved: false, reason: 'concurrency_full' } }) })
      panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.click(); await flushPromises()
      expect(testIntelligence).toHaveBeenCalledWith(8104, 'gemini-4-hydrogen', expect.any(AbortSignal), expect.any(Function), 'gemini-4-hydrogen-low')
      expect(panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.disabled).toBe(false)
    }
  })
})

describe('compact intelligence Tip', () => {
  it('coalesces size changes into one animation frame and cancels positioning on close and unmount', async () => {
    const originalObserver = globalThis.ResizeObserver
    const observers = new Map<Element, ResizeObserverCallback>()
    const disconnect = vi.fn()
    vi.stubGlobal('ResizeObserver', class {
      constructor(private callback: ResizeObserverCallback) {}
      observe = vi.fn((element: Element) => { observers.set(element, this.callback) })
      unobserve = vi.fn()
      disconnect = disconnect
    })
    const addListener = vi.spyOn(window, 'addEventListener')
    const removeListener = vi.spyOn(window, 'removeEventListener')
    const frames = new Map<number, FrameRequestCallback>()
    let sequence = 0
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => { frames.set(++sequence, callback); return sequence })
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
    const runFrame = () => {
      const [id, callback] = [...frames][0]!
      frames.delete(id)
      callback(0)
    }
    try {
      const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status(), accountId: 10200 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
      const panel = document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
      const resize = observers.get(panel)!
      expect(resize).toBeTypeOf('function')
      const initialStyle = panel.getAttribute('style')
      resize([], {} as ResizeObserver); resize([], {} as ResizeObserver)
      window.dispatchEvent(new Event('resize')); window.dispatchEvent(new Event('scroll'))
      expect(frames.size).toBe(1)
      expect(requestFrame).toHaveBeenCalledTimes(1)
      expect(panel.getAttribute('style')).toBe(initialStyle)
      runFrame(); await flushPromises()
      const positioned = panel.getAttribute('style')
      expect(positioned).toContain('max-height')
      resize([], {} as ResizeObserver)
      expect(panel.getAttribute('style')).toBe(positioned)
      runFrame(); await flushPromises()
      expect(panel.getAttribute('style')).toBe(positioned)
      resize([], {} as ResizeObserver)
      wrapper.getComponent(IntelligenceTip).props('tip').close(); await flushPromises()
      expect(frames.size).toBe(0)
      expect(cancelFrame).toHaveBeenCalled()
      await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
      expect(frames.size).toBe(1)
      wrapper.unmount(); await flushPromises()
      expect(frames.size).toBe(0)
      resize([], {} as ResizeObserver); await flushPromises()
      expect(frames.size).toBe(0)
      expect(disconnect).toHaveBeenCalled()
      const resizeHandler = addListener.mock.calls.find(([event]) => event === 'resize')![1]
      const scrollHandler = addListener.mock.calls.find(([event]) => event === 'scroll')![1]
      expect(removeListener).toHaveBeenCalledWith('resize', resizeHandler)
      expect(removeListener).toHaveBeenCalledWith('scroll', scrollHandler, true)
      expect(testIntelligence).not.toHaveBeenCalled()
    } finally {
      requestFrame.mockRestore(); cancelFrame.mockRestore(); addListener.mockRestore(); removeListener.mockRestore()
      vi.stubGlobal('ResizeObserver', originalObserver)
    }
  })
  it('uses compact rows and model color blocks for lm-detector history', async () => {
    const round = { ...result(), duration_ms: 1200, response_model: 'self-reported', usage: { input_tokens: 4, output_tokens: 5, total_tokens: 9 } }
    const value = status([model([round])])
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: 601 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click'); await flushPromises()
    const panel = document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
    expect([...panel.classList]).toEqual(expect.arrayContaining(['w-max', 'max-w-[calc(100vw-24px)]', 'overflow-auto', 'p-[14px]', 'text-xs', 'leading-5']))
    const summary = panel.querySelector('[data-testid="intelligence-tooltip-summary"]')!
    const header = panel.querySelector('[data-field="models"]')!
    expect(summary.firstElementChild).toBe(header)
    const data = summary.querySelector('[data-testid="intelligence-round-data"]')!
    expect([...data.classList]).toEqual(['relative', 'sm:pr-24'])
    const metrics = data.firstElementChild!
    expect([...metrics.classList]).toEqual(['grid', 'gap-[6px]'])
    expect([...metrics.children].map(row => [row.tagName, row.getAttribute('data-field')])).toEqual([
      ['P', 'prediction'], ['P', 'tooltipDuration'], ['P', 'tooltipSamples'], ['P', 'tooltipUsage'], ['P', 'tooltipCheckedAt'],
    ])
    expect([...header.children].map(child => child.textContent)).toEqual(['alias', '', 'other'])
    expect(header.children[1]!.getAttribute('role')).toBe('img')
    expect(header.children[1]!.getAttribute('aria-label')).toBe('预测为')
    expect(header.children[1]!.querySelector('svg')?.getAttribute('width')).toBe('14')
    const verdict = data.querySelector('[data-testid="intelligence-round-verdict"]')!
    expect(verdict.textContent).toBe('不匹配')
    expect(verdict.parentElement).toBe(data)
    expect([...verdict.classList]).toEqual(expect.arrayContaining(['absolute', 'right-0', 'top-0', 'bg-red-100', 'text-red-700', 'dark:text-red-400']))
    const confidence = data.querySelector('[data-testid="intelligence-tooltip-confidence"]')!
    expect(confidence.textContent).toBe('0%')
    expect(confidence.parentElement).toBe(data)
    expect([...confidence.classList]).toEqual(expect.arrayContaining(['absolute', 'right-0', 'bottom-0', 'bg-cyan-100', 'dark:text-cyan-300']))
    expect(confidence.getAttribute('title')).toContain(zh.accounts.intelligence.lmDetector.confidenceInfo)
    expect(confidence.getAttribute('aria-label')).toBe(confidence.getAttribute('title'))
    expect(header.children[0]!.classList).toContain('bg-emerald-100')
    expect(header.children[0]!.classList).toContain('rounded-l')
    expect(header.children[0]!.classList).not.toContain('rounded-r')
    expect(header.children[1]!.classList).toContain('bg-gray-100')
    expect(header.children[1]!.className).not.toContain('rounded')
    expect(header.children[2]!.classList).toContain('bg-red-100')
    expect(header.children[2]!.classList).toContain('rounded-r')
    expect(header.children[2]!.classList).not.toContain('rounded-l')
    expect([...header.classList]).toEqual(expect.arrayContaining(['grid', 'intelligence-route', 'font-semibold']))
    expect(header.querySelectorAll('[data-model-name].whitespace-nowrap')).toHaveLength(2)
    expect(header.querySelector('.truncate')).toBeNull()
    expect(panel.querySelector('[data-field="tooltipDuration"]')?.textContent).toContain('1.2s')
    expect(panel.querySelector('[data-field="tooltipSamples"]')?.textContent).toContain('3')
    expect(metrics.querySelector('[data-field="tooltipUsage"]')?.textContent).toContain('↑4 ↓5 $0')
    expect(panel.querySelector('[data-field="responseModel"], [data-field="expectedModel"], [data-field="upstreamModel"]')).toBeNull()
    expect(panel.querySelector('[data-field="prediction"]')?.textContent).toContain('other')
    expect(panel.querySelector('[data-testid="intelligence-metrics"], [data-testid="intelligence-comparison"], table, dl')).toBeNull()
    expect(panel.querySelector('[data-testid="intelligence-view-details"]')?.textContent).toBe('查看详情')
    expect(panel.querySelector('[data-testid="intelligence-start"]')?.textContent).toBe('重新检测')
  })
  it.each([
    ['partial', '不匹配'], ['not_model', '暂无结论'], ['uncalibrated', '不匹配'], ['unknown', '暂无结论'], ['failed', '执行失败'],
  ])('projects the explicit comparison and preserves %s diagnostics', async (state, label) => {
    const round = result(); round.analysis.probability = null
    if (state === 'partial' || state === 'not_model') round.analysis.status = state
    if (state === 'uncalibrated') round.analysis.calibrated = false
    if (state === 'unknown') round.comparison.status = 'unknown'
    if (state === 'failed') {
      round.execution.status = 'failed'; round.execution.reason = 'missing_text'
      Object.assign(round.analysis, { status: 'failed', valid_samples: 0 })
      round.comparison.status = 'unknown'
    }
    const original = structuredClone(round)
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: status([model([round])]), accountId: 602 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    const header = panel.querySelector('[data-field="models"]')!
    if (state === 'partial' || state === 'uncalibrated') {
      expect([...header.children].map(child => child.textContent)).toEqual(['alias', '', 'other'])
      expect(header.children[1]!.getAttribute('aria-label')).toBe('预测为')
      expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')?.textContent).toBe(label)
    } else {
      expect([...header.children].map(child => child.textContent)).toEqual(['alias'])
      expect(panel.querySelector('[data-field="endingReason"]')).not.toBeNull()
      expect(header.classList).not.toContain('grid')
      expect(header.classList).not.toContain('bg-red-100')
    }
    expect(panel.textContent).not.toContain('0%')
    expect(panel.querySelector('[data-testid="lm-detector-confidence"]')).toBeNull()
    if (state === 'not_model') expect(panel.querySelector('[data-field="prediction"]')).toBeNull()
    if (state === 'failed') expect(panel.querySelector('[data-field="endingReason"]')?.textContent).toContain('未获得最终助手文本')
    expect(round).toEqual(original)
  })
  it('shows published predictions in model summaries and keeps waiting state separate', async () => {
    const round = { ...result(), prediction: 'historical-fingerprint', policy: { applied: false, reason: 'observe_only' } }
    round.analysis.status = 'partial'; round.analysis.probability = null
    const value = status([{ ...model([round]), latest: round, paused_reason: 'bank_unavailable' }])
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: 603 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    expect(Array.from(panel.querySelector('[data-field="models"]')!.children, child => child.textContent)).toEqual(['alias', '', 'historical-fingerprint'])
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('降智')
    expect(panel.querySelector('[data-field="models"]')!.children[2]!.classList).toContain('bg-red-100')
    expect(panel.querySelector('[data-testid="intelligence-history-summary"]')?.textContent).toContain('不匹配: 1')
    expect(panel.querySelector('[data-testid="intelligence-history-summary"]')?.textContent).not.toContain('执行失败')
    expect(panel.querySelector('[data-field="tooltipCheckedAt"], [data-testid="lm-detector-result"]')).toBeNull()
    expect(panel.querySelector('[data-testid="intelligence-current-result"]')).not.toBeNull()
    await wrapper.get('[data-testid="intelligence-waiting"]').trigger('click'); await flushPromises()
    expect(panel.querySelector('[data-field="models"]')?.textContent).toBe('alias已暂停')
    expect(panel.querySelector('[data-testid="intelligence-history-summary"], [data-field="tooltipSamples"], [data-testid="lm-detector-result"]')).toBeNull()
    expect(panel.textContent).not.toContain('historical-fingerprint')
  })
})

describe('lm-detector history launches', () => {
  it.each([
    ['mouseenter', false, 'completed'], ['click', true, 'completed'],
    ['mouseenter', true, 'failed'], ['click', false, 'failed'],
    ['mouseenter', false, 'cancelled'], ['click', true, 'cancelled'],
    ['mouseenter', true, 'rejected'], ['click', false, 'rejected'],
  ] as const)('shows the current task after %s start, delayed=%s, ending=%s', async (event, delayed, ending) => {
    const id = 9700 + ['completed', 'failed', 'cancelled', 'rejected'].indexOf(ending) * 2 + Number(delayed)
    const historical = { ...result(), upstream_model: 'historical-route', prediction: 'historical-fingerprint' }
    const value = status([model([historical])])
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const accepted: IntelligenceTaskSnapshot = { engine: 'lm-detector', task_id: `lm-${id}`, version: 1, account_id: id, request_model: 'alias', upstream_model: 'accepted-route', expected_model_id: 'expected', source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [], saved: false, started_at: '', updated_at: '' }
    let admit!: (event: IntelligenceTestEvent) => void
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation((_id, _request, signal, callback) => {
      admit = callback
      return new Promise(resolve => {
        signal.addEventListener('abort', () => resolve())
        if (!delayed && ending !== 'rejected') callback({ event: 'snapshot', data: accepted })
      })
    })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: id }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger(event)
    const panel = document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
    const action = async (id: string) => { panel.querySelector<HTMLButtonElement>(`[data-testid="${id}"]`)!.click(); await flushPromises() }
    await action('intelligence-start')
    const target = wrapper.getComponent(IntelligenceTip).props('tip').target.value
    expect(target?.source).toBe('running')
    expect(target?.round).toBeUndefined()
    expect(target?.trigger).toBe(wrapper.get('[data-testid="intelligence-model-name"]').element)
    expect(panel.querySelector('[data-field="tooltipCheckedAt"]')).toBeNull()
    expect(panel.textContent).not.toContain(historical.prediction)
    expect(panel.textContent).toContain('检测中')
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    if (ending === 'rejected') {
      admit({ event: 'done', data: { reason: 'concurrency_full', saved: false } })
      await flushPromises()
      expect(wrapper.getComponent(IntelligenceTip).props('tip').target.value).toMatchObject({ source: 'history', round: historical })
      expect(panel.textContent).toContain(historical.prediction)
      expect(panel.textContent).not.toContain('检测中')
      expect(panel.querySelector('[data-testid="intelligence-cancel"]')).toBeNull()
      expect(panel.textContent).toContain('检测并发已满')
      await action('intelligence-view-details')
      expect(wrapper.emitted('open-test')![0]).toEqual(['alias', historical, 'historical-route'])
      return
    }
    if (delayed) {
      expect(panel.querySelector('[data-field="models"]')?.textContent).toBe('alias检测中')
      expect(panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.disabled).toBe(true)
      admit({ event: 'snapshot', data: accepted })
      await flushPromises()
    }
    const progress = panel.querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')!
    expect(progress.style.display).not.toBe('none')
    expect(wrapper.getComponent(IntelligenceProgressSummary).props()).toMatchObject({ taskId: accepted.task_id, upstreamModel: accepted.upstream_model })
    expect(panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-cancel"]')!.disabled).toBe(false)
    await wrapper.setProps({ status: status([{ ...model([historical]), model: accepted.upstream_model, running: true, task_id: accepted.task_id }]) }); await flushPromises()
    await wrapper.get('[data-testid="intelligence-result-lm-detector"]').trigger('click')
    expect(panel.textContent).toContain(historical.prediction)
    const historyProgress = panel.querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')
    expect(historyProgress?.style.display ?? 'none').toBe('none')
    await wrapper.get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    expect(panel.querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')!.style.display).not.toBe('none')
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    if (ending === 'cancelled') {
      await action('intelligence-cancel')
      expect(cancelIntelligence).toHaveBeenCalledWith(id, accepted.task_id)
      expect(panel.querySelector('[data-testid="intelligence-start"]')).toBeNull()
    }
    const native = { ...result(), upstream_model: accepted.upstream_model }
    receive({ event: 'snapshot', data: { ...accepted, status: ending, version: 2, reason: ending === 'completed' ? undefined : ending === 'failed' ? 'response_error' : 'cancelled', saved: ending === 'completed', ...(ending === 'completed' ? { result: { result: native, saved: true } } : {}) } })
    await flushPromises()
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    if (ending === 'completed') {
      expect(panel.querySelector('[data-testid="intelligence-terminal-progress"]')).toBeNull()
      expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')?.textContent).toBe('不匹配')
    } else {
      expect(panel.querySelector('[data-testid="intelligence-terminal-progress"]')).not.toBeNull()
      expect(panel.querySelector('[data-testid="intelligence-terminal-reason"]')).not.toBeNull()
    }
    expect(panel.querySelector('[data-testid="intelligence-start"]')).not.toBeNull()
    expect(wrapper.emitted('terminal-pending')).toHaveLength(1)
    await action('intelligence-view-details')
    expect(wrapper.emitted('open-test')![0]).toEqual(['alias', undefined, 'accepted-route', expect.objectContaining({ task_id: accepted.task_id, status: ending, saved: ending === 'completed' })])
    expect(testIntelligence).toHaveBeenCalledTimes(1)
  })
})

describe('lm-detector terminal conclusions', () => {
  it('keeps a touched running terminal from reopening the replacement history trigger passively', async () => {
    const historical = result()
    const value = status([{ ...model([historical]), running: true, task_id: 'terminal-replacement' }])
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; callback({ event: 'snapshot', data: { engine: 'lm-detector', task_id: 'terminal-replacement', version: 1, account_id: 12000, request_model: 'alias', upstream_model: 'route', source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [], saved: false, started_at: '', updated_at: '' } }); return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: 12000 }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    const running = wrapper.get('[data-testid="intelligence-running"]')
    await running.trigger('touchstart'); await running.trigger('click'); await flushPromises()
    receive({ event: 'snapshot', data: { engine: 'lm-detector', task_id: 'terminal-replacement', version: 2, account_id: 12000, request_model: 'alias', upstream_model: 'route', source: 'manual', mode: 'observe', total: 3, status: 'completed', truncated: true, samples: [], saved: true } }); await flushPromises()
    await wrapper.setProps({ status: status([model([historical])]) }); await flushPromises()
    const panel = document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
    expect(panel.textContent).toContain('暂无结论')
    const replacement = wrapper.get('[data-testid="intelligence-result-lm-detector"]')
    await replacement.trigger('pointerenter', { pointerType: 'mouse' }); await replacement.trigger('mouseenter'); await replacement.trigger('focus'); await flushPromises()
    expect(panel.textContent).toContain('暂无结论')
    expect(panel.textContent).not.toContain('匹配度')
    await replacement.trigger('click'); await flushPromises()
    expect(panel.textContent).toContain('匹配')
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
  it.each(['model', 'waiting', 'running'] as const)('shows a missing clipped conclusion from the %s entry without using old history', async source => {
    const id = 10300 + ['model', 'waiting', 'running'].indexOf(source)
    const value = status([{ ...model(source === 'model' ? [result()] : []), ...(source === 'running' ? { running: true, task_id: `clip-${id}` } : {}) }])
    const accepted: IntelligenceTaskSnapshot = { engine: 'lm-detector', task_id: `clip-${id}`, version: 1, account_id: id, request_model: 'alias', upstream_model: 'route', source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [], saved: false, started_at: '', updated_at: '' }
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, callback) => { callback({ event: 'snapshot', data: accepted }) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; callback({ event: 'snapshot', data: accepted }); return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: id }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get(`[data-testid="${source === 'model' ? 'intelligence-model-name' : source === 'waiting' ? 'intelligence-waiting' : 'intelligence-running'}"]`).trigger('click'); await flushPromises()
    if (source !== 'running') { document.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.click(); await flushPromises() }
    receive({ event: 'snapshot', data: { ...accepted, version: 2, status: 'completed', truncated: true, saved: true } }); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    const terminal = panel.querySelector('[data-testid="intelligence-terminal-progress"]')
    expect(panel.textContent).toContain('暂无结论')
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    expect(terminal?.querySelector('[data-testid="intelligence-terminal-truncated"]')?.textContent).toContain('大小上限')
    expect(terminal?.querySelector('[data-testid="intelligence-terminal-reason"]')).toBeNull()
    expect(panel.querySelector('[data-field="tooltipSamples"]')).toBeNull()
    panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.click(); await flushPromises()
    expect(wrapper.emitted('open-test')![0]![3]).toMatchObject({ task_id: accepted.task_id, status: 'completed', truncated: true, saved: true })
    expect(testIntelligence).toHaveBeenCalledTimes(source === 'running' ? 0 : 1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
  it.each((['model', 'history'] as const).flatMap(source => (['match', 'mismatch', 'prediction_only', 'not_model', 'unscorable'] as const).map(conclusion => ({ source, conclusion }))))('shows $conclusion and its real diagnostic after a $source launch', async ({ source, conclusion }) => {
    const id = 10100 + (source === 'history' ? 10 : 0) + ['match', 'mismatch', 'prediction_only', 'not_model', 'unscorable'].indexOf(conclusion)
    const value = status([model([result()])])
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    const accepted: IntelligenceTaskSnapshot = { engine: 'lm-detector', task_id: `terminal-${id}`, version: 1, account_id: id, request_model: 'alias', upstream_model: 'route', expected_model_id: 'expected', source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [], saved: false, started_at: '', updated_at: '' }
    let receive!: (event: IntelligenceTestEvent) => void
    vi.mocked(testIntelligence).mockImplementation(async (_id, _request, _signal, callback) => { callback({ event: 'snapshot', data: accepted }) })
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => { receive = callback; return new Promise(resolve => signal.addEventListener('abort', () => resolve())) })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: id }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get(`[data-testid="${source === 'model' ? 'intelligence-model-name' : 'intelligence-result-lm-detector'}"]`).trigger('click'); await flushPromises()
    document.querySelector<HTMLButtonElement>('[data-testid="intelligence-start"]')!.click(); await flushPromises()
    const native = result()
    Object.assign(native.analysis, { status: 'partial', calibrated: false, probability_status: 'partial_estimated', probability: 1, valid_samples: 1 })
    native.comparison.status = 'match'
    if (conclusion === 'not_model' || conclusion === 'unscorable') native.analysis.status = conclusion
    else native.comparison.status = conclusion
    receive({ event: 'snapshot', data: { ...accepted, version: 2, status: 'completed', result: { result: native, saved: true }, saved: true } }); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    const label = conclusion === 'not_model' || conclusion === 'unscorable' ? '暂无结论' : zh.accounts.intelligence.lmDetector[conclusion]
    const comparable = conclusion === 'match' || conclusion === 'mismatch'
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')).toBeNull()
    if (comparable) {
      expect(panel.querySelector('[data-testid="intelligence-terminal-progress"]')).toBeNull()
      expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')?.textContent).toBe(label)
    } else {
      expect(panel.querySelector('[data-testid="intelligence-terminal-progress"]')).not.toBeNull()
      expect(panel.querySelector('[data-testid="intelligence-round-verdict"]')).toBeNull()
      if (conclusion === 'not_model' || conclusion === 'unscorable') expect(panel.querySelector('[data-field="endingReason"]')?.textContent).toContain(zh.accounts.intelligence.lmDetector[conclusion])
      else expect(panel.querySelector('[data-field="endingReason"]')).toBeNull()
    }
    expect(panel.querySelector('[data-testid="intelligence-terminal-save-status"]')).toBeNull()
    panel.querySelector<HTMLButtonElement>('[data-testid="intelligence-view-details"]')!.click(); await flushPromises()
    const emitted = wrapper.emitted('open-test')![0]!
    expect(emitted.slice(0, 3)).toEqual(['alias', undefined, 'route'])
    const initialSnapshot = emitted[3] as IntelligenceTaskSnapshot
    expect(initialSnapshot).toMatchObject({ task_id: accepted.task_id, status: 'completed', saved: true, result: { result: native, saved: true } })
    const details = mount(LMDetectorTestModal, { attachTo: document.body, props: { show: true, account: { id, intelligence_status: value } as Account, requestModel: 'alias', upstreamModel: 'route', initialSnapshot }, global: { plugins: plugins() } }); wrappers.push(details)
    await flushPromises()
    expect(document.querySelector('[data-testid="lm-detector-conclusion"]')?.textContent).toBe(label)
    if (conclusion === 'not_model' || conclusion === 'unscorable') expect(document.querySelector('[data-testid="intelligence-ending-reason"]')?.textContent).toContain(zh.accounts.intelligence.lmDetector[conclusion])
    expect(document.querySelector('[data-testid="intelligence-save-status"]')).toBeNull()
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    expect(testIntelligence).toHaveBeenCalledTimes(1)
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })
})

describe('lm-detector details task integration', () => {
  it('observes a known task and closes without cancelling or sampling again', async () => {
    setActiveIntelligenceEngine('lm-detector')
    const historical = { ...result(), prediction: 'historical-fingerprint' }
    const account = { id: 20, name: 'Account', intelligence_status: status([{ ...model([historical]), latest: historical, running: true, task_id: 'task-lm' }]) } as Account
    vi.mocked(getById).mockResolvedValue(account)
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, receive) => {
      const snapshot: IntelligenceTaskSnapshot = { engine: 'lm-detector', task_id: 'task-lm', account_id: 20, request_model: 'alias', upstream_model: 'route', expected_model_id: 'expected', version: 1, source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [{ index: 1, prompt: 'question', answer: 'answer', status: 'completed', valid: true, expected_count: 355, received_count: 356 }], saved: false, started_at: '', updated_at: '' }
      receive({ event: 'snapshot', data: snapshot })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = mount(LMDetectorTestModal, { attachTo: document.body, props: { show: true, account, requestModel: 'alias', upstreamModel: 'route' }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await flushPromises()
    expect(observeIntelligence).toHaveBeenCalledWith(20, 'task-lm', expect.any(AbortSignal), expect.any(Function))
    expect(document.querySelector('[data-testid="intelligence-sample-progress"]')?.textContent).toContain('356/355')
    expect(wrapper.findComponent(IntelligenceSampleProgress).exists()).toBe(true)
    const tags = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: account.intelligence_status, accountId: 20 }, global: { plugins: plugins() } }); wrappers.push(tags)
    await tags.get('[data-testid="intelligence-model-name"]').trigger('click'); await flushPromises()
    const panel = document.querySelector('[data-testid="intelligence-tip"]')!
    const progress = panel.querySelector<HTMLElement>('[data-testid="intelligence-running-progress"]')!
    expect(panel.querySelector('[data-testid="intelligence-sample-count"]')?.textContent).toBe('356/355')
    expect(panel.querySelector('[data-testid="intelligence-sample-task"]')?.textContent).toBe('任务一')
    expect(panel.textContent).toContain('historical-fingerprint')
    expect(panel.querySelector('[data-testid="intelligence-policy-state"]')?.textContent).toBe('降智')
    await tags.get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    expect(panel.textContent).not.toContain('historical-fingerprint')
    expect(panel.querySelector('[data-testid="intelligence-tooltip-summary"]')!.firstElementChild).toBe(panel.querySelector('[data-field="models"]'))
    expect(panel.querySelector('[data-field="models"]')?.textContent).toBe('alias检测中')
    expect(panel.querySelector('[data-field="tooltipCheckedAt"], [data-testid="lm-detector-result"]')).toBeNull()
    await tags.get('[data-testid="intelligence-result-lm-detector"]').trigger('click'); await flushPromises()
    expect(Array.from(panel.querySelector('[data-field="models"]')!.children, child => child.textContent)).toEqual(['alias', '', 'historical-fingerprint'])
    expect(panel.querySelector('[data-field="models"] [role="img"]')?.getAttribute('aria-label')).toBe('预测为')
    expect(progress.style.display).toBe('none')
    await tags.get('[data-testid="intelligence-running"]').trigger('click'); await flushPromises()
    expect(progress.style.display).not.toBe('none')
    expect(panel.querySelector('[data-testid="intelligence-running-progress"]')).toBe(progress)
    expect(observeIntelligence).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ show: false }); await flushPromises()
    expect(cancelIntelligence).not.toHaveBeenCalled()
    expect(testIntelligence).not.toHaveBeenCalled()
  })
})


describe('nested sample diagnostics in lm-detector task Tips', () => {
  const renderRunning = async (id: number) => {
    const value = status([{ ...model(), running: true, task_id: `nested-${id}` }])
    vi.mocked(getById).mockResolvedValue({ id, intelligence_status: value } as Account)
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, receive) => {
      receive({ event: 'snapshot', data: { engine: 'lm-detector', task_id: `nested-${id}`, version: 1, account_id: id, request_model: 'alias', upstream_model: 'route', expected_model_id: 'expected', source: 'manual', mode: 'observe', total: 3, status: 'running', samples: [{ index: 1, status: 'failed', valid: false, prompt: '', answer: '', reason: 'http_429' }, { index: 2, status: 'running', valid: false, prompt: '', answer: '' }], saved: false, started_at: '', updated_at: '' } })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = mount(AccountIntelligenceStatus, { attachTo: document.body, props: { status: value, accountId: id }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('mouseenter')
    await flushPromises()
    expect(wrapper.findComponent(IntelligenceTip).exists()).toBe(true)
    expect(wrapper.findComponent(IntelligenceProgressSummary).exists()).toBe(true)
    expect(wrapper.findComponent(IntelligenceSampleProgress).exists()).toBe(true)
    const panel = document.querySelector<HTMLElement>('[data-testid="intelligence-tip"]')!
    const marker = panel.querySelector<HTMLButtonElement>('button[data-testid="intelligence-sample-marker"]')!
    const diagnostic = document.getElementById(marker.getAttribute('aria-controls')!)!
    return { wrapper, panel, marker, diagnostic }
  }

  it('keeps the parent on touch and diagnostic clicks, dismisses the inner layer before the parent with Escape, and closes on a real outside click', async () => {
    vi.useFakeTimers()
    const { wrapper, panel, marker, diagnostic } = await renderRunning(9901)
    marker.dispatchEvent(new Event('touchstart', { bubbles: true }))
    marker.focus()
    marker.click()
    await flushPromises()
    expect(diagnostic.style.display).not.toBe('none')
    expect(diagnostic.textContent).toContain('上游限流（HTTP 429）')
    expect(diagnostic.getAttribute('aria-labelledby')).toBe(marker.id)
    panel.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: document.body }))
    diagnostic.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: document.body }))
    await vi.advanceTimersByTimeAsync(200)
    expect(panel.style.display).not.toBe('none')
    expect(diagnostic.style.display).not.toBe('none')
    diagnostic.click()
    await flushPromises()
    expect(panel.style.display).not.toBe('none')
    expect(diagnostic.style.display).not.toBe('none')
    marker.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(diagnostic.style.display).toBe('none')
    expect(panel.style.display).not.toBe('none')
    expect(document.activeElement).toBe(marker)
    marker.parentElement!.dispatchEvent(new MouseEvent('mouseenter'))
    marker.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    await flushPromises()
    expect(diagnostic.style.display).toBe('none')
    marker.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(panel.style.display).toBe('none')
    await wrapper.get('[data-testid="intelligence-model-name"]').trigger('click')
    await flushPromises()
    const nextMarker = panel.querySelector<HTMLButtonElement>('button[data-testid="intelligence-sample-marker"]')!
    nextMarker.dispatchEvent(new Event('touchstart', { bubbles: true }))
    nextMarker.click()
    await flushPromises()
    document.body.click()
    await flushPromises()
    expect(panel.style.display).toBe('none')
    expect(testIntelligence).not.toHaveBeenCalled()
    expect(cancelIntelligence).not.toHaveBeenCalled()
  })

  it('retains the full task Tip through pointerdown, default text focus transfer, a Vue tick and the later text click', async () => {
    const { panel, marker, diagnostic } = await renderRunning(9907)
    marker.focus()
    await flushPromises()
    const content = diagnostic.querySelector<HTMLElement>('.whitespace-pre-line')!
    const focusouts: Array<EventTarget | null> = []
    marker.addEventListener('focusout', event => focusouts.push(event.relatedTarget))
    content.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0 }))
    content.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    if (diagnostic.hasAttribute('tabindex')) diagnostic.focus()
    else marker.blur()
    await flushPromises()
    expect(diagnostic.style.display).not.toBe('none')
    expect(panel.style.display).not.toBe('none')
    expect(document.activeElement).toBe(diagnostic)
    expect(focusouts).toEqual([diagnostic])
    content.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, button: 0 }))
    content.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, button: 0 }))
    content.click()
    await flushPromises()
    expect(diagnostic.style.display).not.toBe('none')
    expect(panel.style.display).not.toBe('none')
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(diagnostic.style.display).not.toBe('none')
    expect(panel.style.display).not.toBe('none')
    diagnostic.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(diagnostic.style.display).toBe('none')
    expect(panel.style.display).not.toBe('none')
    expect(document.activeElement).toBe(marker)
    marker.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(panel.style.display).toBe('none')
  })

  it('keeps an unpinned parent readable while the pointer crosses into its teleported reason, then returns or leaves', async () => {
    vi.useFakeTimers()
    const { panel, marker, diagnostic } = await renderRunning(9903)
    const trigger = marker.parentElement!
    trigger.dispatchEvent(new MouseEvent('mouseenter'))
    await flushPromises()
    expect(diagnostic.style.display).not.toBe('none')
    trigger.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: document.body }))
    panel.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: document.body }))
    await vi.advanceTimersByTimeAsync(100)
    diagnostic.dispatchEvent(new MouseEvent('mouseover', { bubbles: true, relatedTarget: document.body }))
    diagnostic.dispatchEvent(new MouseEvent('mouseenter', { relatedTarget: document.body }))
    await vi.advanceTimersByTimeAsync(200)
    expect(panel.style.display).not.toBe('none')
    expect(diagnostic.style.display).not.toBe('none')
    diagnostic.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: panel }))
    diagnostic.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: panel }))
    panel.dispatchEvent(new MouseEvent('mouseenter', { relatedTarget: diagnostic }))
    await vi.advanceTimersByTimeAsync(200)
    expect(panel.style.display).not.toBe('none')
    expect(diagnostic.style.display).toBe('none')
    trigger.dispatchEvent(new MouseEvent('mouseenter'))
    await flushPromises()
    panel.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: diagnostic }))
    trigger.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: diagnostic }))
    diagnostic.dispatchEvent(new MouseEvent('mouseover', { bubbles: true, relatedTarget: panel }))
    diagnostic.dispatchEvent(new MouseEvent('mouseenter', { relatedTarget: panel }))
    await vi.advanceTimersByTimeAsync(200)
    expect(panel.style.display).not.toBe('none')
    expect(diagnostic.style.display).not.toBe('none')
    diagnostic.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: document.body }))
    diagnostic.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: document.body }))
    await vi.advanceTimersByTimeAsync(200)
    expect(panel.style.display).toBe('none')
    expect(diagnostic.isConnected).toBe(false)
  })

  it('treats another sample tooltip as outside this task Tip', async () => {
    const sibling = mount(IntelligenceSampleProgress, { attachTo: document.body, props: { compact: true, samples: [{ index: 1, status: 'failed', reason: 'upstream_cancelled' }] }, global: { plugins: plugins() } }); wrappers.push(sibling)
    await sibling.get('button[data-testid="intelligence-sample-marker"]').trigger('click')
    const foreignMarker = sibling.get('button[data-testid="intelligence-sample-marker"]')
    const foreignDiagnostic = document.getElementById(foreignMarker.attributes('aria-controls'))!
    expect(foreignDiagnostic.style.display).not.toBe('none')
    const { panel } = await renderRunning(9905)
    foreignDiagnostic.click()
    await flushPromises()
    expect(panel.style.display).toBe('none')
  })
})

describe('shared challenge progress', () => {
  it.each([
    ['zh', false], ['zh', true], ['en', false], ['en', true],
  ] as const)('renders styled task labels for %s with compact=%s', (locale, compact) => {
    const wrapper = mount(IntelligenceSampleProgress, { props: { compact, samples: [1, 2, 3, 4, 11].map(index => ({ index, status: 'running', received_count: 25, expected_count: 100 })) }, global: { plugins: plugins(locale) } }); wrappers.push(wrapper)
    const labels = wrapper.findAll('[data-testid="intelligence-sample-task"]')
    expect(labels.map(label => label.text())).toEqual(locale === 'zh' ? ['任务一', '任务二', '任务三', '任务四', '任务十一'] : ['Task 1', 'Task 2', 'Task 3', 'Task 4', 'Task 11'])
    for (const label of labels) expect(label.classes()).toEqual(expect.arrayContaining(['badge', 'badge-gray', 'shrink-0', 'whitespace-nowrap']))
    expect(labels.some(label => /[\[\]]/.test(label.text()))).toBe(false)
    expect(wrapper.get('[role="progressbar"]').classes()).toEqual(expect.arrayContaining(['h-1.5', 'bg-gray-200']))
    expect(wrapper.get('[data-testid="intelligence-sample-fill"]').classes()).toContain('bg-emerald-500')
    expect(wrapper.get('[data-testid="intelligence-sample-count"]').text()).toBe('25/100')
  })
  it('renders real independent counts, clamps the fill and waits for unknown targets', async () => {
    const samples = [
      { index: 3, status: 'pending', prompt: '', answer: '' },
      { index: 1, status: 'running', expected_count: 355, received_count: 25, prompt: 'prompt', answer: 'a'.repeat(1000) },
      { index: 2, status: 'running', expected_count: 200, received_count: 70 },
    ]
    const wrapper = mount(IntelligenceSampleProgress, { props: { samples }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.findAll('[data-sample-index]').map(row => row.attributes('data-sample-index'))).toEqual(['1', '2', '3'])
    expect(wrapper.findAll('[data-testid="intelligence-sample-count"]').map(row => row.text())).toEqual(['25/355', '70/200', '—/—'])
    expect(wrapper.findAll('[role="progressbar"]')[1]!.attributes('aria-valuenow')).toBe('35')
    expect(wrapper.findAll('[role="progressbar"]')[2]!.attributes('aria-valuenow')).toBeUndefined()
    expect(wrapper.get('details').attributes('open')).toBeUndefined()
    await wrapper.setProps({ samples: [{ ...samples[1]!, index: 1, status: 'completed', expected_count: 355, received_count: 356, valid: true }] })
    expect(wrapper.get('[data-testid="intelligence-sample-count"]').text()).toBe('356/355')
    expect(wrapper.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('100')
    expect(wrapper.get('[data-testid="intelligence-sample-fill"]').attributes('style')).toContain('width: 100%')
    expect(wrapper.find('progress').exists()).toBe(false)
  })
  it.each(['zh', 'en'])('makes failed sample details and decorative markers explain their own safe cause in %s', async locale => {
    const causes = [undefined, 'unrecognized Bearer secret <script>', 'http_429', 'http_529', 'response_error', 'request_cancelled', 'upstream_cancelled', 'service_stopped']
    const wrapper = mount(IntelligenceSampleProgress, { attachTo: document.body, props: { samples: causes.map((reason, index) => ({ index: index + 1, status: index === 6 ? 'cancelled' : 'failed', reason, completion: 'interrupted' })) }, global: { plugins: plugins(locale) } }); wrappers.push(wrapper)
    const messages = locale === 'zh' ? zh.accounts.intelligence : en.accounts.intelligence
    const fallback = locale === 'zh' ? '未记录详细原因。' : 'No detailed reason was recorded.'
    const rows = wrapper.findAll('[data-testid="intelligence-sample"]')
    for (const [index, row] of rows.entries()) {
      const summary = row.get('summary')
      const reason = row.get('[data-testid="intelligence-sample-reason"]').text()
      expect(summary.attributes('aria-label')).toContain(reason.replace(`${messages.reason}: `, ''))
      expect(summary.attributes('aria-label')).toContain(index === 6 ? messages.progressCancelled : messages.executionError)
      expect(summary.get('[data-testid="intelligence-sample-task"]').text()).not.toBe('')
      expect(summary.get('[data-testid="intelligence-sample-marker"]').attributes('aria-hidden')).toBe('true')
      expect(summary.find('button').exists()).toBe(false)
      expect(row.attributes('open')).toBeUndefined()
      ;(summary.element as HTMLElement).click()
      await flushPromises()
      expect(row.attributes('open')).not.toBeUndefined()
      expect(row.text()).toContain(locale === 'zh' ? '样本完成状态: 未有效完成' : 'Sample completion status: Not validly completed')
      expect(row.text()).not.toContain('Bearer secret')
      if (index < 2) expect(reason).toContain(fallback)
      else expect(reason).toContain(messages.reasons[causes[index] as keyof typeof messages.reasons])
    }
    expect(rows[0]!.text()).not.toContain(messages.reasons.service_stopped)
  })

  it.each(['zh', 'en'])('provides touch and keyboard access to compact sample diagnostics in %s', async locale => {
    const wrapper = mount(IntelligenceSampleProgress, { attachTo: document.body, props: { compact: true, samples: [{ index: 1, status: 'failed', reason: 'http_429' }, { index: 2, status: 'cancelled' }, { index: 3, status: 'failed', reason: 'unknown-code Bearer secret' }, { index: 4, status: 'completed', valid: true }] }, global: { plugins: plugins(locale) } }); wrappers.push(wrapper)
    const messages = locale === 'zh' ? zh.accounts.intelligence : en.accounts.intelligence
    const fallback = locale === 'zh' ? '未记录详细原因。' : 'No detailed reason was recorded.'
    const buttons = wrapper.findAll('button[data-testid="intelligence-sample-marker"]')
    expect(buttons).toHaveLength(3)
    const tooltip = (index: number) => document.getElementById(buttons[index]!.attributes('aria-controls'))!
    await buttons[0]!.trigger('touchstart')
    await buttons[0]!.trigger('click')
    expect(tooltip(0).textContent).toContain(messages.reasons.http_429)
    expect(tooltip(0).style.display).not.toBe('none')
    expect(buttons[0]!.attributes('aria-label')).toContain(messages.reasons.http_429)
    expect(buttons[0]!.attributes('aria-expanded')).toBe('true')
    await buttons[0]!.trigger('click')
    expect(tooltip(0).style.display).toBe('none')
    ;(buttons[1]!.element as HTMLButtonElement).focus()
    await flushPromises()
    expect(tooltip(1).style.display).not.toBe('none')
    expect(tooltip(1).textContent).toContain(fallback)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(tooltip(1).style.display).toBe('none')
    await buttons[2]!.trigger('click')
    expect(tooltip(2).textContent).toContain(fallback)
    expect(tooltip(2).textContent).not.toContain('Bearer secret')
    document.body.click()
    await flushPromises()
    expect(tooltip(2).style.display).toBe('none')
    expect(wrapper.findAll('[data-testid="intelligence-sample-reason"]')).toHaveLength(0)
  })

  it.each(['live', 'history'] as const)('retains per-sample diagnostics separately from round interruption in %s details', async source => {
    setActiveIntelligenceEngine('lm-detector')
    const native = result()
    native.execution.reason = 'service_stopped'
    native.samples = [
      { index: 1, status: 'completed', valid: true, prompt: 'kept question', answer: 'kept answer', completion: 'target_reached' },
      { index: 2, status: 'failed', valid: false, prompt: '', answer: '', reason: 'response_error', completion: 'interrupted' },
      { index: 3, status: 'failed', valid: false, prompt: '', answer: '', completion: 'interrupted' },
    ]
    const account = { id: source === 'live' ? 9801 : 9802, name: 'Account', intelligence_status: status([{ ...model([native]), ...(source === 'live' ? { running: true, task_id: 'diagnostics-task' } : {}) }]) } as Account
    vi.mocked(getById).mockResolvedValue(account)
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, receive) => {
      receive({ event: 'snapshot', data: { engine: 'lm-detector', task_id: 'diagnostics-task', account_id: account.id, request_model: 'alias', upstream_model: 'route', expected_model_id: 'expected', version: 1, source: 'manual', mode: 'observe', total: 3, status: 'failed', samples: native.samples!.map(sample => ({ ...sample, status: sample.status === 'completed' ? 'completed' as const : 'failed' as const })), reason: 'service_stopped', result: { result: native, saved: true }, saved: true, started_at: '', updated_at: '' } })
      return new Promise(resolve => signal.addEventListener('abort', () => resolve()))
    })
    const wrapper = mount(LMDetectorTestModal, { attachTo: document.body, props: { show: true, account, requestModel: 'alias', upstreamModel: 'route', ...(source === 'history' ? { selectedRound: native } : {}) }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    await flushPromises()
    const progress = wrapper.getComponent(IntelligenceSampleProgress)
    const rows = progress.findAll('[data-testid="intelligence-sample"]')
    expect(rows).toHaveLength(3)
    expect(rows[0]!.text()).toContain('kept question')
    expect(rows[0]!.find('[data-testid="intelligence-sample-reason"]').exists()).toBe(false)
    expect(rows[1]!.get('[data-testid="intelligence-sample-reason"]').text()).toContain('上游响应失败')
    expect(rows[2]!.get('[data-testid="intelligence-sample-reason"]').text()).toContain('未记录详细原因')
    for (const row of rows) expect(row.text()).not.toContain('检测执行器已停止')
    expect(document.body.textContent).toContain('检测执行器已停止')
    expect(document.body.textContent).not.toContain('重启')
  })

  it('shares result layout while retaining the independent raw lm-detector evidence', () => {
    const value = result(); value.analysis.status = 'partial'; value.analysis.probability = null
    const wrapper = mount(LMDetectorResultView, { props: { result: value }, global: { plugins: plugins() } }); wrappers.push(wrapper)
    expect(wrapper.findComponent(IntelligenceResultView).props('result')).toEqual(value)
    expect(wrapper.get('[data-testid="lm-detector-conclusion"]').text()).toBe('不匹配')
    expect(wrapper.get('[data-testid="lm-detector-confidence"]').text()).toContain('—')
    expect(wrapper.get('[data-testid="lm-detector-source"]').text()).toContain('historical-bank')
    expect(value).not.toHaveProperty('verdict')
  })
})
