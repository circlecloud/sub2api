import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, reactive } from 'vue'
import { createI18n } from 'vue-i18n'
import SettingsIntelligenceDetection from '../SettingsIntelligenceDetection.vue'
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select from '@/components/common/Select.vue'
import enSettings from '@/i18n/locales/en/admin/settings'
import zhSettings from '@/i18n/locales/zh/admin/settings'
import { defaultIntelligenceDetection, intelligenceDetectionPayload, normalizeIntelligenceDetection } from '@/utils/openaiIntelligenceDetection'
import { updateOpenAISettings, getIntelligenceBank, updateIntelligenceBank, importIntelligenceBank, type OpenAIIntelligenceDetectionConfig } from '@/api/admin/settings'
// Match vite.config.ts: runtime-only vue-i18n registers its AST compiler at import time.
vi.hoisted(() => {
  vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true)
})
vi.mock('@/api/admin/settings', () => ({ updateOpenAISettings: vi.fn(), getIntelligenceBank: vi.fn(), updateIntelligenceBank: vi.fn(), importIntelligenceBank: vi.fn() }))
const bank = { engine: 'lm-detector' as const, configured: true, available: true, models: ['gpt-test', 'candidate'], hash: 'hash', activation_revision: 'rev', source: 'upload', auto_update_enabled: false, last_updated_at: '2026-10-02T09:25:00Z', last_checked_at: '2026-10-02T09:26:00Z' }
function render(config = reactive(defaultIntelligenceDetection())) {
  return mount(SettingsIntelligenceDetection, { props: { config, suggestedModels: ['gpt-test'] }, global: { plugins: [createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: {} })] } })
}
beforeEach(() => { vi.resetAllMocks(); vi.mocked(getIntelligenceBank).mockResolvedValue(bank); vi.mocked(updateIntelligenceBank).mockResolvedValue(bank); vi.mocked(importIntelligenceBank).mockResolvedValue(bank) })
describe('fingerprint configuration', () => {
  it('places global configuration and sampling switches before detection mode and condition rules', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, trigger_mode: 'condition' as const })
    const wrapper = render(config)
    await flushPromises()
    const order = ['intelligence-enabled', 'intelligence-config-help', 'intelligence-loose-mode', 'intelligence-parallel-requests', 'intelligence-match-pass-rate', 'intelligence-mismatch-pass-rate', 'intelligence-request-error-retry-count', 'intelligence-global-default', 'intelligence-auto-max-accounts', 'intelligence-auto-max-tasks-per-account', 'intelligence-trigger-mode', 'intelligence-conditions', 'intelligence-history-count', 'intelligence-model-tags', 'intelligence-degraded-model-rules']
    for (let index = 1; index < order.length; index++) {
      const previous = wrapper.get(`[data-testid="${order[index - 1]}"]`).element
      const current = wrapper.get(`[data-testid="${order[index]}"]`).element
      expect(previous.compareDocumentPosition(current) & Node.DOCUMENT_POSITION_FOLLOWING, `${order[index - 1]} before ${order[index]}`).toBeTruthy()
    }
    wrapper.unmount()
  })
  it('groups detection parameters, execution policy and model rules into independent cards', async () => {
    const wrapper = render(reactive({ ...defaultIntelligenceDetection(), enabled: true }))
    await flushPromises()
    expect(wrapper.classes()).not.toContain('card')
    const cards = ['intelligence-detection-parameters', 'intelligence-execution-policy', 'intelligence-degraded-model-rules', 'intelligence-linked-model-rules', 'intelligence-model-mappings']
    for (const id of cards) {
      const card = wrapper.get(`[data-testid="${id}"]`)
      expect(card.classes()).toContain('card')
      expect(card.findAll('.card')).toHaveLength(0)
      expect(card.get('h3').text()).not.toBe('')
    }
    for (const id of ['intelligence-match-pass-rate', 'intelligence-mismatch-pass-rate', 'intelligence-request-error-retry-count', 'intelligence-loose-mode', 'intelligence-parallel-requests']) expect(wrapper.get('[data-testid="intelligence-detection-parameters"]').find(`[data-testid="${id}"]`).exists()).toBe(true)
    for (const id of ['intelligence-trigger-mode', 'intelligence-model-tags', 'intelligence-global-default', 'intelligence-auto-max-accounts']) expect(wrapper.get('[data-testid="intelligence-execution-policy"]').find(`[data-testid="${id}"]`).exists()).toBe(true)
    expect(wrapper.get('[data-testid="intelligence-sampling-config"]').classes()).toContain('sm:grid-cols-3')
    expect(wrapper.find('form').exists()).toBe(false)
    wrapper.unmount()
  })
  it.each(['zh', 'en'] as const)('keeps the OAuth-only switch in the linked rule header and roundtrips false in %s', async locale => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    const header = wrapper.get('[data-testid="intelligence-linked-rules-header"]')
    expect(header.get('h3').text()).toBe(messages.linkedRules)
    expect(header.get('label').text()).toBe(messages.linkedOAuthOnly)
    const toggle = header.get('[data-testid="intelligence-linked-oauth-only"]')
    expect(header.get('label').attributes('for')).toBe(toggle.attributes('id'))
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    expect(config.linked_model_rules_oauth_only).toBe(false)
    expect(toggle.attributes('aria-checked')).toBe('false')
    const saved = intelligenceDetectionPayload(config)
    expect(saved.linked_model_rules_oauth_only).toBe(false)
    expect(normalizeIntelligenceDetection(JSON.parse(JSON.stringify(saved))).linked_model_rules_oauth_only).toBe(false)
    expect(() => (wrapper.vm as unknown as { validate(): void }).validate()).not.toThrow()
    wrapper.unmount()
  })
  it('uses matching neutral SVG connectors and green rule models while preserving detection mode colors', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValueOnce({ ...bank, models: ['gpt-test', 'candidate', 'other'] })
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true,
      rules: [{ model: 'gpt-test', mode: 'observe' as const }, { model: 'candidate', mode: 'enable' as const }, { model: 'other', mode: 'disabled' as const }],
      degraded_model_rules: [{ request_models: ['gpt-test'], target_models: ['candidate'] }],
      linked_model_rules: [{ id: 'group', request_models: ['gpt-test', 'candidate'], blocked_request_models: ['other'] }],
      model_mappings: [{ model: 'gpt-test', expected_model_id: 'candidate' }, { model: '', expected_model_id: '' }],
    })
    const wrapper = render(config)
    await flushPromises()
    const arrows = wrapper.findAll('[data-testid="intelligence-rule-arrow"]')
    expect(arrows).toHaveLength(3)
    for (const arrow of arrows) {
      expect(arrow.attributes('aria-hidden')).toBe('true')
      expect(arrow.classes()).toEqual(arrows[0]!.classes())
      expect(arrow.classes()).toEqual(expect.arrayContaining(['h-8', 'w-8', 'rounded-md', 'bg-gray-100', 'dark:bg-dark-700', 'justify-self-center']))
      expect(arrow.get('svg').attributes()).toMatchObject({ fill: 'none', stroke: 'currentColor', 'stroke-width': '1.7' })
      expect(arrow.get('path').attributes('d')).toBe('M7 12h10m-4-4 4 4-4 4')
      expect(arrow.text()).toBe('')
      expect(arrow.element.parentElement?.classList).toContain('items-center')
      expect(arrow.element.parentElement?.classList).toContain('grid-cols-1')
    }
    const green = ['bg-green-100', 'text-green-700', 'dark:bg-green-900/30', 'dark:text-green-300']
    for (const id of ['intelligence-degraded-request', 'intelligence-degraded-target', 'intelligence-linked-request']) {
      const tags = wrapper.get(`[data-testid="${id}"]`).getComponent(ModelTagInput)
      expect(tags.get('span.inline-flex').classes()).toEqual(expect.arrayContaining(green))
    }
    const linked = wrapper.get('[data-testid="intelligence-linked-rule-row"]')
    expect(linked.findAllComponents(ModelTagInput)).toHaveLength(1)
    expect(linked.find('[data-testid="intelligence-linked-blocked"]').exists()).toBe(false)
    expect(linked.find('[data-testid="intelligence-rule-arrow"]').exists()).toBe(false)
    expect(linked.classes()).toContain('sm:grid-cols-[minmax(0,1fr)_auto]')
    expect(intelligenceDetectionPayload(config).degraded_model_rules).toEqual([{ request_models: ['gpt-test'], target_models: ['candidate'] }])
    const selected = wrapper.findAll('[data-testid="intelligence-mapping-selected"]')
    expect(selected).toHaveLength(2)
    for (const model of selected) expect(model.classes()).toEqual(expect.arrayContaining(green))
    const emptyMapping = wrapper.findAll('[data-testid="intelligence-mapping-row"]')[1]!
    expect(emptyMapping.find('[data-testid="intelligence-mapping-selected"]').exists()).toBe(false)
    expect(emptyMapping.get('.select-value > span').classes()).toContain('text-gray-400')
    const states = wrapper.get('[data-testid="intelligence-model-tags"]').getComponent(ModelTagInput).props('tagClass')!
    expect(states('gpt-test')).toContain('bg-blue-100')
    expect(states('candidate')).toContain('bg-green-100')
    expect(states('other')).toContain('bg-gray-100')
    wrapper.unmount()
  })
  it.each(['zh', 'en'] as const)('edits sampling thresholds and retries with localized labels and units in %s', async locale => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    const fields = [
      ['match-pass-rate', 'match_pass_rate', messages.matchPassRate, '60', 'any', '%', 62.125],
      ['mismatch-pass-rate', 'mismatch_pass_rate', messages.mismatchPassRate, '95', 'any', '%', 98.75],
      ['request-error-retry-count', 'request_error_retry_count', messages.requestErrorRetryCount, '1', '1', messages.retryCountUnit, 2],
    ] as const
    const validate = () => (wrapper.vm as unknown as { validate(): void }).validate()
    for (const [id, key, label, defaultValue, step, unit, custom] of fields) {
      const input = wrapper.get<HTMLInputElement>(`[data-testid="intelligence-${id}"]`)
      const fieldLabel = wrapper.get(`label[for="${input.attributes('id')}"]`)
      expect(fieldLabel.text()).toBe(label + unit)
      expect(fieldLabel.get('span[aria-hidden="true"]').text()).toBe(unit)
      expect(input.attributes()).toMatchObject({ type: 'number', min: '0', step })
      if (key !== 'request_error_retry_count') expect(input.attributes('max')).toBe('100')
      expect(input.element.value).toBe(defaultValue)
      await input.setValue(0)
      expect(config[key]).toBe(0)
      expect(validate).not.toThrow()
      expect(intelligenceDetectionPayload(config)[key]).toBe(0)
      await input.setValue(custom)
      expect(config[key]).toBe(custom)
      expect(validate).not.toThrow()
    }
    const saved = intelligenceDetectionPayload(config)
    expect(saved).toMatchObject({ match_pass_rate: 62.125, mismatch_pass_rate: 98.75, request_error_retry_count: 2 })
    expect(normalizeIntelligenceDetection(JSON.parse(JSON.stringify(saved)))).toMatchObject(saved)
    expect(wrapper.get('[data-testid="intelligence-sampling-config"]').find('p').exists()).toBe(false)
    wrapper.unmount()
  })
  it.each([
    ['match-pass-rate', 'match_pass_rate', 'invalidMatchPassRate', ['', -1, 100.01]],
    ['mismatch-pass-rate', 'mismatch_pass_rate', 'invalidMismatchPassRate', ['', -1, 100.01]],
    ['request-error-retry-count', 'request_error_retry_count', 'invalidRequestErrorRetryCount', ['', -1, 0.5]],
  ] as const)('keeps invalid %s edits visible and prevents saving', async (id, key, message, invalid) => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config)
    await flushPromises()
    const input = wrapper.get<HTMLInputElement>(`[data-testid="intelligence-${id}"]`)
    for (const value of invalid) {
      await input.setValue(value)
      expect(() => (wrapper.vm as unknown as { validate(): void }).validate()).toThrow(message)
      expect(input.element.value).toBe(String(value))
      expect(intelligenceDetectionPayload(config)[key]).toBe(value)
    }
    wrapper.unmount()
  })
  it.each(['zh', 'en'] as const)('edits both automatic limits independently with accessible localized labels in %s', async locale => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    const accounts = wrapper.get<HTMLInputElement>('[data-testid="intelligence-auto-max-accounts"]')
    const tasks = wrapper.get<HTMLInputElement>('[data-testid="intelligence-auto-max-tasks-per-account"]')
    for (const [input, label, max] of [[accounts, messages.autoMaxAccounts, '64'], [tasks, messages.autoMaxTasksPerAccount, '20']] as const) {
      expect(wrapper.get(`label[for="${input.attributes('id')}"]`).text()).toBe(label)
      expect(input.attributes()).toMatchObject({ type: 'number', min: '1', max, step: '1' })
    }
    expect(accounts.element.value).toBe('4')
    expect(tasks.element.value).toBe('2')
    await accounts.setValue(7)
    expect(config).toMatchObject({ auto_max_accounts: 7, auto_max_tasks_per_account: 2 })
    await tasks.setValue(3)
    expect(config).toMatchObject({ auto_max_accounts: 7, auto_max_tasks_per_account: 3 })
    await wrapper.get('[data-testid="intelligence-config-help"]').trigger('click')
    const helpId = wrapper.get('[data-testid="intelligence-config-help"]').attributes('aria-controls')
    expect(document.getElementById(helpId)?.textContent).toContain(messages.autoLimitsHint)
    expect(wrapper.text()).not.toContain(messages.autoLimitsHint)
    expect(() => (wrapper.vm as unknown as { validate(): void }).validate()).not.toThrow()
    expect(intelligenceDetectionPayload(config)).toMatchObject({ auto_max_accounts: 7, auto_max_tasks_per_account: 3 })
    wrapper.unmount()
  })
  it.each([
    ['auto-max-accounts', 'auto_max_accounts', 64, 'invalidAutoMaxAccounts'],
    ['auto-max-tasks-per-account', 'auto_max_tasks_per_account', 20, 'invalidAutoMaxTasksPerAccount'],
  ] as const)('retains invalid %s drafts and rejects them before serialization', async (id, key, max, message) => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config)
    await flushPromises()
    const input = wrapper.get<HTMLInputElement>(`[data-testid="intelligence-${id}"]`)
    const validate = () => (wrapper.vm as unknown as { validate(): void }).validate()
    for (const value of ['', 0, -1, 1.5, max + 1]) {
      await input.setValue(value)
      expect(validate).toThrow(message)
      expect(input.element.value).toBe(String(value))
      expect(intelligenceDetectionPayload(config)[key]).toBe(value)
    }
    for (const value of [1, max]) {
      await input.setValue(value)
      expect(validate).not.toThrow()
    }
    wrapper.unmount()
  })
  it('saves linked tags with a stable group ID and sampling order through the existing settings payload', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, trigger_mode: 'condition' as const, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config)
    await flushPromises()
    await wrapper.get('[data-testid="intelligence-linked-rule-add"]').trigger('click')
    const id = config.linked_model_rules![0]!.id
    expect(id).toBeTruthy()
    expect(wrapper.find('[data-testid="intelligence-interval"]').exists()).toBe(true)
    const requests = wrapper.get('[data-testid="intelligence-linked-rule-row"]').getComponent(ModelTagInput)
    requests.vm.$emit('update:models', ['gpt-test', ' custom/B-high ', 'gpt-test'])
    await nextTick()
    const payload = intelligenceDetectionPayload(config)
    expect(payload.linked_model_rules).toEqual([{ id, request_models: ['gpt-test', 'custom/B-high'], blocked_request_models: ['gpt-test', 'custom/B-high'] }])
    expect(config.linked_model_rules![0]!.blocked_request_models).not.toBe(config.linked_model_rules![0]!.request_models)
    expect(wrapper.get('[data-testid="intelligence-linked-source"]').element.parentElement?.textContent).toContain('gpt-test')
    const reloaded = normalizeIntelligenceDetection(payload)
    expect(reloaded.linked_model_rules).toEqual(payload.linked_model_rules)
    expect(config.linked_model_rules![0]!.id).toBe(id)
    wrapper.unmount()
  })
  it('commits pending linked members, updates the sampled first member and removes row refs with their controls', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }, { model: 'candidate', mode: 'observe' as const }] })
    const wrapper = render(config)
    await flushPromises()
    const linked = wrapper.get('[data-testid="intelligence-linked-model-rules"]')
    const validate = () => (wrapper.vm as unknown as { validate(): void }).validate()
    await linked.get('[data-testid="intelligence-linked-rule-add"]').trigger('click')
    const row = linked.get('[data-testid="intelligence-linked-rule-row"]')
    const models = row.getComponent(ModelTagInput)
    expect(row.findAll('input')).toHaveLength(1)
    expect(row.find('[data-testid="intelligence-rule-arrow"]').exists()).toBe(false)
    expect(models.props('maxModels')).toBe(20)
    expect(row.get('label').attributes('for')).toBe(models.get('input').attributes('id'))
    await models.get('input').setValue('gpt-test')
    expect(validate).not.toThrow()
    await models.get('input').setValue('candidate')
    await models.get('input').trigger('keydown', { key: 'Enter' })
    await models.get('input').setValue('custom/B-high')
    expect(validate).not.toThrow()
    expect(config.linked_model_rules![0]!.request_models).toEqual(['gpt-test', 'candidate', 'custom/B-high'])
    expect(config.linked_model_rules![0]!.blocked_request_models).toEqual(['gpt-test', 'candidate', 'custom/B-high'])
    expect(row.get('[data-testid="intelligence-linked-source"]').element.parentElement?.textContent).toContain('gpt-test')
    await models.get('span > button').trigger('click')
    expect(row.get('[data-testid="intelligence-linked-source"]').element.parentElement?.textContent).toContain('candidate')
    expect(validate).not.toThrow()
    await row.get('[data-testid="intelligence-linked-rule-add"]').trigger('click')
    expect(linked.findAll('[data-testid="intelligence-linked-rule-row"]')).toHaveLength(2)
    const second = linked.findAll('[data-testid="intelligence-linked-rule-row"]')[1]!
    const secondModels = second.getComponent(ModelTagInput)
    secondModels.vm.$emit('update:models', ['gpt-test', ...Array.from({ length: 19 }, (_, index) => `member-${index}`)])
    await nextTick()
    await secondModels.get('input').setValue('extra-member')
    await secondModels.get('input').trigger('compositionstart')
    expect(validate).toThrow('degradedInputPending')
    expect(secondModels.get<HTMLInputElement>('input').element.value).toBe('extra-member')
    expect(config.linked_model_rules![1]!.request_models).toHaveLength(20)
    await second.get('[data-testid="intelligence-linked-rule-remove"]').trigger('click')
    expect(validate).not.toThrow()
    const saved = intelligenceDetectionPayload(config)
    expect(normalizeIntelligenceDetection(JSON.parse(JSON.stringify(saved))).linked_model_rules).toEqual(saved.linked_model_rules)
    await row.get('[data-testid="intelligence-linked-rule-remove"]').trigger('click')
    expect(linked.findAll('[data-testid="intelligence-linked-rule-row"]')).toHaveLength(0)
    expect(linked.findAll('[data-testid="intelligence-linked-rule-add"]')).toHaveLength(1)
    expect(validate).not.toThrow()
    wrapper.unmount()
  })
  it('switches triggers without losing interval or condition edits and validates before saving', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config)
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-interval"]').exists()).toBe(true)
    await wrapper.get('[data-testid="intelligence-trigger-condition"]').setValue(true)
    expect(config.condition_rules).toEqual([])
    expect(wrapper.find('[data-testid="intelligence-interval"]').exists()).toBe(false)
    await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
    await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue('429,503')
    wrapper.get('[data-testid="temp-unsched-on-trigger-0"]').getComponent(Select).vm.$emit('update:modelValue', 'pause')
    await nextTick()
    await wrapper.get('[data-testid="temp-unsched-window-0"]').setValue(6)
    expect(config.condition_rules).toHaveLength(2)
    expect(config.condition_rules![0]).toMatchObject({ window_minutes: 6, threshold: 10, on_trigger: 'pause', scope: 'model' })
    await wrapper.get('[data-testid="intelligence-trigger-interval"]').setValue(true)
    await wrapper.get('[data-testid="intelligence-interval"]').setValue(42)
    await wrapper.get('[data-testid="intelligence-trigger-condition"]').setValue(true)
    expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-error-code-0"]').element.value).toBe('429,503')
    expect(intelligenceDetectionPayload(config)).toMatchObject({ trigger_mode: 'condition', interval_minutes: 42, condition_rules: [expect.objectContaining({ error_code: 429 }), expect.objectContaining({ error_code: 503 })] })
    const validate = () => (wrapper.vm as unknown as { validate(): void }).validate()
    expect(validate).not.toThrow()
    await wrapper.get('[data-testid="temp-unsched-threshold-0"]').setValue(0)
    expect(validate).toThrow('invalidConditions')
    wrapper.unmount()
  })

  it.each(['zh', 'en'] as const)('edits grouped request and exact target tags with localized labels and suggestions in %s', async locale => {
    vi.mocked(getIntelligenceBank).mockResolvedValueOnce({ ...bank, models: ['gpt-test', 'GPT-5.6-Luna-high', 'custom/Exact-ID'] })
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, missingWarn: false, fallbackWarn: false, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    const field = wrapper.get('[data-testid="intelligence-degraded-model-rules"]')
    expect(field.findAllComponents(ModelTagInput)).toHaveLength(0)
    await field.get('[data-testid="intelligence-degraded-rule-add"]').trigger('click')
    const [requests, targets] = field.findAllComponents(ModelTagInput)
    const labels = field.findAll('label')
    expect(labels.map(label => label.text())).toEqual([messages.model, messages.degradedModels])
    expect(labels.every(label => label.classes().includes('sr-only'))).toBe(true)
    expect([requests, targets].every(tags => tags!.props('hideHint') === true)).toBe(true)
    expect(labels[0]!.attributes('for')).toBe(requests!.get('input').attributes('id'))
    expect(labels[1]!.attributes('for')).toBe(targets!.get('input').attributes('id'))
    expect(requests!.props('models')).toEqual([])
    expect(targets!.props('models')).toEqual(['gpt-5.6-luna'])
    await requests!.get('input').trigger('focus')
    await requests!.get('[data-testid="model-suggestion-gpt-test"]').trigger('mousedown')
    await requests!.get('input').setValue(' GPT-6.1-Sol-high ')
    await requests!.get('input').trigger('keydown', { key: 'Enter' })
    await requests!.get('input').setValue('gpt-6.1-sol')
    await requests!.get('input').trigger('keydown', { key: 'Enter' })
    const input = targets!.get('input')
    await input.trigger('focus')
    await targets!.get('[data-testid="model-suggestion-GPT-5.6-Luna-high"]').trigger('mousedown')
    await input.setValue(' custom/Exact-ID ')
    await input.trigger('keydown', { key: 'Enter' })
    await input.setValue('GPT-5.6-Luna-high')
    await input.trigger('keydown', { key: 'Enter' })
    expect(config.degraded_model_rules).toEqual([{ request_models: ['gpt-test', 'gpt-6.1-sol'], target_models: ['gpt-5.6-luna', 'GPT-5.6-Luna-high', 'custom/Exact-ID'] }])
    expect(field.get('p.input-hint').text()).toBe(messages.degradedRulesHint)
    expect(field.get('p.input-hint').isVisible()).toBe(true)
    while (targets!.find('span > button').exists()) await targets!.get('span > button').trigger('click')
    expect(intelligenceDetectionPayload(config).degraded_model_rules).toEqual([{ request_models: ['gpt-test', 'gpt-6.1-sol'], target_models: [] }])
    expect(() => (wrapper.vm as unknown as { validate(): void }).validate()).not.toThrow()
    wrapper.unmount()
  })
  it('provides adjacent per-row add and remove buttons and restores a single add entry after clearing', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config)
    await flushPromises()
    const field = wrapper.get('[data-testid="intelligence-degraded-model-rules"]')
    expect(field.findAll('[data-testid="intelligence-degraded-rule-add"]')).toHaveLength(1)
    expect(field.get('[data-testid="intelligence-degraded-rule-add"]').text()).toBe('+')
    await field.get('[data-testid="intelligence-degraded-rule-add"]').trigger('click')
    config.degraded_model_rules![0]!.request_models = ['first']
    await field.get('[data-testid="intelligence-degraded-rule-add"]').trigger('click')
    config.degraded_model_rules![1]!.request_models = ['second']
    await field.findAll('[data-testid="intelligence-degraded-rule-row"]')[0]!.get('[data-testid="intelligence-degraded-rule-add"]').trigger('click')
    expect(config.degraded_model_rules).toEqual([
      { request_models: ['first'], target_models: ['gpt-5.6-luna'] },
      { request_models: ['second'], target_models: ['gpt-5.6-luna'] },
      { request_models: [], target_models: ['gpt-5.6-luna'] },
    ])
    expect(field.findAll('[data-testid="intelligence-degraded-rule-add"]')).toHaveLength(3)
    for (const row of field.findAll('[data-testid="intelligence-degraded-rule-row"]')) {
      const remove = row.get('[data-testid="intelligence-degraded-rule-remove"]')
      const add = row.get('[data-testid="intelligence-degraded-rule-add"]')
      expect(remove.text()).toBe('-')
      expect(add.text()).toBe('+')
      expect(remove.element.parentElement).toBe(add.element.parentElement)
      expect(remove.attributes('aria-label')).toBe('admin.settings.openaiIntelligenceDetection.removeRule')
      expect(add.attributes('aria-label')).toBe('admin.settings.openaiIntelligenceDetection.addDegradedRule')
    }
    while (field.find('[data-testid="intelligence-degraded-rule-remove"]').exists()) await field.get('[data-testid="intelligence-degraded-rule-remove"]').trigger('click')
    expect(config.degraded_model_rules).toEqual([])
    expect(field.findAll('[data-testid="intelligence-degraded-rule-add"]')).toHaveLength(1)
    expect(field.get('[data-testid="intelligence-degraded-rule-add"]').text()).toBe('+')
    await field.get('[data-testid="intelligence-degraded-rule-add"]').trigger('click')
    expect(config.degraded_model_rules).toEqual([{ request_models: [], target_models: ['gpt-5.6-luna'] }])
    wrapper.unmount()
  })
  it('hides repeated field labels and input hints while retaining accessible control names', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }], degraded_model_rules: [{ request_models: ['gpt-test'], target_models: [] }], model_mappings: [{ model: 'gpt-test', expected_model_id: 'gpt-test' }] })
    const wrapper = render(config)
    await flushPromises()
    const models = wrapper.get('[data-testid="intelligence-model-tags"]')
    const modelLabel = models.get('label')
    expect(modelLabel.classes()).not.toContain('sr-only')
    expect(modelLabel.attributes('for')).toBe(models.get('input').attributes('id'))
    for (const tags of wrapper.findAllComponents(ModelTagInput)) {
      expect(tags.props('hideHint')).toBe(true)
      expect(tags.find('p').exists()).toBe(false)
    }
    for (const field of ['intelligence-degraded-rule-row', 'intelligence-mapping-row']) {
      const row = wrapper.get(`[data-testid="${field}"]`)
      const labels = row.findAll('label')
      expect(labels).toHaveLength(2)
      for (const label of labels) {
        expect(label.classes()).toContain('sr-only')
        expect(label.text()).not.toBe('')
        expect(row.find(`[id="${label.attributes('for')}"]`).exists()).toBe(true)
      }
    }
    for (const [field, label] of [['intelligence-mapping-request', 'mappingRequest'], ['intelligence-mapping-expected', 'mappingExpected']]) expect(wrapper.get(`[data-testid="${field}"]`).getComponent(Select).get('button').attributes('aria-label')).toBe(`admin.settings.openaiIntelligenceDetection.${label}`)
    expect(wrapper.get('[data-testid="intelligence-model-mappings"]').text()).not.toContain('admin.settings.openaiModelRouterBlock.actions')
    expect(wrapper.get('[data-testid="intelligence-mapping-expected"]').getComponent(Select).props('placeholder')).toBe('admin.settings.openaiIntelligenceDetection.mappingSelect')
    wrapper.unmount()
  })
  it('keeps surviving row IDs and drafts when removing a middle row, then saves and reloads both sides', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }], degraded_model_rules: [
      { request_models: ['first'], target_models: [] },
      { request_models: ['middle'], target_models: ['remove-target'] },
      { request_models: ['last'], target_models: ['Exact-Target-high'] },
    ] })
    const wrapper = render(config)
    await flushPromises()
    let rows = wrapper.findAll('[data-testid="intelligence-degraded-rule-row"]')
    const lastRequest = rows[2]!.get('[data-testid="intelligence-degraded-request"] input')
    const lastTarget = rows[2]!.get('[data-testid="intelligence-degraded-target"] input')
    const lastId = lastRequest.attributes('id')
    await rows[0]!.get('[data-testid="intelligence-degraded-request"] input').setValue(' first-extra ')
    await rows[0]!.get('[data-testid="intelligence-degraded-target"] input').setValue(' custom/First-target ')
    await rows[1]!.get('[data-testid="intelligence-degraded-request"] input').setValue('removed-draft')
    await lastRequest.setValue(' GPT-6.1-Sol-high ')
    await lastTarget.setValue(' Custom/Exact-ID ')
    await rows[1]!.get('[data-testid="intelligence-degraded-rule-remove"]').trigger('click')
    rows = wrapper.findAll('[data-testid="intelligence-degraded-rule-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[1]!.get('[data-testid="intelligence-degraded-request"] input').attributes('id')).toBe(lastId)
    expect(rows[1]!.get<HTMLInputElement>('[data-testid="intelligence-degraded-request"] input').element.value).toBe(' GPT-6.1-Sol-high ')
    expect(rows[1]!.get<HTMLInputElement>('[data-testid="intelligence-degraded-target"] input').element.value).toBe(' Custom/Exact-ID ')
    expect(() => (wrapper.vm as unknown as { validate(): void }).validate()).not.toThrow()
    const payload = intelligenceDetectionPayload(config)
    expect(payload.degraded_model_rules).toEqual([
      { request_models: ['first', 'first-extra'], target_models: ['custom/First-target'] },
      { request_models: ['last', 'gpt-6.1-sol'], target_models: ['Exact-Target-high', 'Custom/Exact-ID'] },
    ])
    expect(payload.degraded_model_rules!.every(rule => Object.keys(rule).sort().join(',') === 'request_models,target_models')).toBe(true)
    const reloaded = reactive(normalizeIntelligenceDetection(payload))
    await wrapper.setProps({ config: reloaded })
    expect(wrapper.findAll('[data-testid="intelligence-degraded-request"]').map(field => field.getComponent(ModelTagInput).props('models'))).toEqual([['first', 'first-extra'], ['last', 'gpt-6.1-sol']])
    await wrapper.findAll('[data-testid="intelligence-degraded-rule-remove"]')[0]!.trigger('click')
    await wrapper.get('[data-testid="intelligence-degraded-rule-remove"]').trigger('click')
    expect(intelligenceDetectionPayload(reloaded).degraded_model_rules).toEqual([])
    expect(() => (wrapper.vm as unknown as { validate(): void }).validate()).not.toThrow()
    wrapper.unmount()
  })
  it('retains unfinished composition while committing other pending fields before validation', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }], degraded_model_rules: [{ request_models: [], target_models: [] }] })
    const wrapper = render(config)
    await flushPromises()
    const request = wrapper.get<HTMLInputElement>('[data-testid="intelligence-degraded-request"] input')
    const target = wrapper.get('[data-testid="intelligence-degraded-target"] input')
    const validate = () => (wrapper.vm as unknown as { validate(): void }).validate()
    expect(validate).toThrow('invalidDegradedRequest')
    await request.setValue('pending-request')
    await request.trigger('compositionstart')
    await target.setValue('Exact-Target-high')
    expect(validate).toThrow('degradedInputPending')
    expect(request.element.value).toBe('pending-request')
    expect(config.degraded_model_rules).toEqual([{ request_models: [], target_models: ['Exact-Target-high'] }])
    await request.trigger('compositionend')
    expect(validate).not.toThrow()
    expect(config.degraded_model_rules![0]!.request_models).toEqual(['pending-request'])
    wrapper.unmount()
  })
  it('limits rows and retains every pasted, pending and suggested tag when per-side validation fails', async () => {
    const models = Array.from({ length: 19 }, (_, index) => `model-${index}`)
    const extras = ['extra-1', 'extra-2', 'extra-3']
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }], degraded_model_rules: [{ request_models: [...models], target_models: [...models] }] })
    const wrapper = render(config)
    await flushPromises()
    const validate = () => (wrapper.vm as unknown as { validate(): void }).validate()
    for (const side of ['request', 'target']) await wrapper.get(`[data-testid="intelligence-degraded-${side}"] input`).trigger('paste', { clipboardData: { getData: () => extras.join(',') } })
    expect(validate).toThrow('invalidDegradedRules')
    for (const side of ['request_models', 'target_models'] as const) expect(config.degraded_model_rules![0]![side]).toEqual([...models, ...extras])
    for (const side of ['request', 'target']) expect(wrapper.get(`[data-testid="intelligence-degraded-${side}"]`).getComponent(ModelTagInput).props('models')).toEqual([...models, ...extras])
    for (const side of ['request_models', 'target_models'] as const) config.degraded_model_rules![0]![side] = [...models, 'twentieth']
    await nextTick()
    await wrapper.get('[data-testid="intelligence-degraded-request"] input').setValue('pending-request')
    const target = wrapper.get('[data-testid="intelligence-degraded-target"]')
    await target.get('input').setValue('candidate')
    await target.get('input').trigger('focus')
    await target.get('[data-testid="model-suggestion-candidate"]').trigger('mousedown')
    expect(validate).toThrow('invalidDegradedRules')
    expect(config.degraded_model_rules![0]!.request_models).toEqual([...models, 'twentieth', 'pending-request'])
    expect(config.degraded_model_rules![0]!.target_models).toEqual([...models, 'twentieth', 'candidate'])
    for (let index = 1; index < 20; index++) await wrapper.get('[data-testid="intelligence-degraded-rule-add"]').trigger('click')
    expect(wrapper.findAll('[data-testid="intelligence-degraded-rule-row"]')).toHaveLength(20)
    expect(wrapper.findAll('[data-testid="intelligence-degraded-rule-add"]')).toHaveLength(20)
    expect(wrapper.findAll('[data-testid="intelligence-degraded-rule-add"]').every(button => button.attributes('disabled') !== undefined)).toBe(true)
    wrapper.unmount()
  })
  it('offers the shared multi-platform catalog, additional models and custom input', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true })
    const wrapper = render(config)
    await flushPromises()
    await wrapper.setProps({ suggestedModels: ['team-private', 'gpt-5.2', 'team-private'] })
    const input = wrapper.get('[data-testid="intelligence-model-tags"] input')
    await input.trigger('focus')
    for (const model of ['claude-opus-5', 'gemini-4-carbon', 'deepseek-v4-pro', 'grok-4.6', 'team-private', 'candidate']) {
      expect(wrapper.find(`[data-testid="model-suggestion-${model}"]`).exists(), model).toBe(true)
    }
    expect(wrapper.findAll('[data-testid="model-suggestion-gpt-5.2"]')).toHaveLength(1)
    await input.setValue('custom-provider/model')
    await input.trigger('keydown', { key: 'Enter' })
    expect(config.rules).toEqual([{ model: 'custom-provider/model', mode: 'observe' }])
    wrapper.unmount()
  })
  it.each(['zh', 'en'] as const)('renders repository names under the localized engine selector in %s', async locale => {
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config: reactive(defaultIntelligenceDetection()) }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    expect(wrapper.get('h2').text()).toContain('lm-detector')
    expect(wrapper.find('[data-testid="intelligence-engine"]').exists()).toBe(false)
    expect(wrapper.find('input[type="radio"]').exists()).toBe(false)
    wrapper.unmount()
  })
  it.each(['zh', 'en'] as const)('describes at most three lm-detector challenges without changing existing configuration in %s', async locale => {
    const config = reactive({ ...defaultIntelligenceDetection(), engine: 'lm-detector' as const, enabled: true, revision: 'existing-revision', loose_mode: true, parallel_requests: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const before = intelligenceDetectionPayload(config)
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    expect(wrapper.text()).not.toContain(messages.samplingCostLMDetector)
    const samplingHelp = wrapper.get('[data-testid="intelligence-config-help"]')
    await samplingHelp.trigger('click')
    expect(document.getElementById(samplingHelp.attributes('aria-controls'))?.textContent).toContain(messages.samplingCostLMDetector)
    expect(messages.samplingCostLMDetector).toContain(locale === 'zh' ? '每轮最多采样 3 题' : 'samples up to 3 challenges')
    expect(messages.samplingCostLMDetector).toContain(locale === 'zh' ? '取得有效模型比对结果后即可参与调度策略' : 'Available model comparison results participate in scheduling policy')
    expect(intelligenceDetectionPayload(config)).toEqual(before)
    expect(updateOpenAISettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('loads the lm-detector bank without changing saved sampling settings', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, revision: 'experiment', loose_mode: true, parallel_requests: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const before = intelligenceDetectionPayload(config)
    const wrapper = render(config)
    await flushPromises()
    expect(intelligenceDetectionPayload(config)).toEqual(before)
    expect(updateOpenAISettings).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="intelligence-bank-import"]').attributes('accept')).toContain('.zip')
    expect(getIntelligenceBank).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
  it.each(['en', 'zh'])('renders localized management and model feedback in %s', async locale => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'missing-model', mode: 'observe' as const }] })
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.settings.openaiIntelligenceDetection.')
    expect(wrapper.get('[data-testid="intelligence-bank-summary"]').text()).toContain(locale === 'zh' ? '2 个模型' : '2 models')
    expect(wrapper.get('[data-testid="intelligence-mode-missing-model"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it.each(['en', 'zh'] as const)('distinguishes %s initial loading and read failures from an unconfigured bank', async locale => {
    let resolve!: (value: typeof bank) => void
    vi.mocked(getIntelligenceBank).mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const options = () => ({ props: { config: reactive(defaultIntelligenceDetection()) }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    const loading = mount(SettingsIntelligenceDetection, options())
    await nextTick()
    expect(loading.get('[data-testid="intelligence-bank-summary"] [role="status"]').text()).toBe(messages.bankLoading)
    expect(loading.text()).not.toContain(messages.bankUnconfigured)
    expect(loading.text()).not.toContain('JSON')
    resolve(bank); await flushPromises()
    expect(loading.get('[data-testid="intelligence-bank-summary"] [role="status"]').text()).toBe(messages.bankAvailable)
    loading.unmount()

    vi.mocked(getIntelligenceBank).mockRejectedValueOnce({ reason: 'bank_busy', message: 'private diagnostic' })
    const failed = mount(SettingsIntelligenceDetection, options())
    await flushPromises()
    expect(failed.get('[data-testid="intelligence-bank-summary"] [role="status"]').text()).toBe(messages.bankStatusUnavailable)
    expect(failed.get('[role="alert"]').text()).toBe(messages.bankErrors.bank_busy)
    expect(failed.text()).not.toContain(messages.bankUnconfigured)
    expect(failed.text()).not.toContain('JSON')
    expect(failed.text()).not.toContain('private diagnostic')
    failed.unmount()
  })
  it('offers setup guidance only after a successful confirmed empty-bank read', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValueOnce({ ...bank, configured: false, available: false, models: [], hash: '', activation_revision: '' })
    const empty = render(); await flushPromises()
    expect(empty.get('[data-testid="intelligence-bank-summary"]').text()).toContain('bankNotReadyLMDetector')
    expect(empty.text()).not.toContain('bankSetupHint')
    empty.unmount()

    vi.mocked(getIntelligenceBank).mockResolvedValueOnce({ ...bank, configured: false, available: false, models: [], error_code: 'bank_storage_unavailable' })
    const unavailable = render(); await flushPromises()
    expect(unavailable.get('[data-testid="intelligence-bank-summary"]').text()).toContain('bankNotReadyLMDetector')
    expect(unavailable.get('[role="alert"]').text()).toContain('bankErrors.bank_storage_unavailable')
    expect(unavailable.text()).not.toContain('bankSetupHint')
    unavailable.unmount()
  })
  it('shows a compact summary and collapsed localized details while detection is off', async () => {
    const wrapper = render(); await flushPromises()
    const details = wrapper.get('details')
    expect(details.attributes('open')).toBeUndefined()
    expect(details.text()).toContain('candidate')
    expect(details.text()).toContain('hash')
    expect(details.text()).not.toContain('bankRevision')
    expect(details.text()).not.toContain(bank.last_checked_at)
    const summary = wrapper.get('[data-testid="intelligence-bank-summary"]')
    expect(summary.text()).not.toContain(bank.last_updated_at)
    expect(summary.text()).not.toContain('candidate')
    expect(wrapper.get('[data-testid="intelligence-bank-auto"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
  it.each(['en', 'zh'])('keeps %s bank labels and wrapping values in the same inline flow', async locale => {
    const longHash = 'e514c76928ea38d23bc0f14d3935f23c97b1efb6d96b18a19bdc88ad2d830536'
    const longSource = `https://${'candidate-bank-'.repeat(4)}example.test`
    const longModel = `candidate-${'model'.repeat(30)}`
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, hash: longHash, source: longSource, models: ['gpt-test', longModel] })
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config: reactive(defaultIntelligenceDetection()) }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    const details = wrapper.get('details')
    const list = details.get('dl')
    expect(list.classes()).toEqual(expect.arrayContaining(['min-w-0', '[overflow-wrap:anywhere]', 'text-gray-900', 'dark:text-gray-100']))
    const rows = list.findAll(':scope > div')
    const labels = locale === 'zh'
      ? ['候选模型:', '内容哈希:', '来源:', '最近检查:']
      : ['Candidate models:', 'Content hash:', 'Source:', 'Last checked:']
    expect(rows).toHaveLength(labels.length)
    rows.forEach((row, index) => {
      expect(Array.from(row.element.children, child => child.tagName)).toEqual(['DT', 'DD'])
      expect(row.get('dt').text()).toBe(labels[index])
      expect(row.get('dt').classes()).toEqual(expect.arrayContaining(['inline', 'mr-1', 'text-gray-500', 'dark:text-gray-400']))
      expect(row.get('dd').classes()).toEqual(['inline'])
      expect(row.find('br').exists()).toBe(false)
    })
    expect(rows[1].get('dd').text()).toBe(longHash)
    expect(rows[2].get('dd').text()).toBe(longSource)
    expect(rows[3].get('dd').text()).not.toBe('—')
    const tags = rows[0].findAll('dd > span')
    expect(tags.map(tag => tag.text())).toEqual(['gpt-test', longModel])
    for (const tag of tags) {
      expect(tag.classes()).toEqual(expect.arrayContaining(['inline-block', 'max-w-full', 'mr-1', 'mb-1', 'bg-gray-100', 'dark:bg-dark-700']))
    }
    expect(details.attributes('open')).toBeUndefined()
    wrapper.unmount()
  })
  it('keeps empty bank values in the same inline detail structure', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, models: [], hash: '', activation_revision: '', source: '', last_checked_at: '' })
    const wrapper = render(); await flushPromises()
    const values = wrapper.findAll('details dd')
    expect(values).toHaveLength(4)
    for (const value of values) {
      expect(value.text()).toBe('—')
      expect(value.classes()).toEqual(['inline'])
    }
    wrapper.unmount()
  })
  it('preserves native summary semantics and does not intercept detail activation keys', async () => {
    const wrapper = render(); await flushPromises()
    const details = wrapper.get<HTMLDetailsElement>('details')
    const summary = details.get('summary')
    expect(details.element.firstElementChild).toBe(summary.element)
    expect(summary.attributes('role')).toBeUndefined()
    expect(summary.attributes('tabindex')).toBeUndefined()
    expect(summary.find('button, a, input').exists()).toBe(false)
    // jsdom does not implement native keyboard activation; browser coverage verifies toggling.
    for (const key of ['Enter', ' ']) {
      const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
      summary.element.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(false)
    }
    expect(details.element.open).toBe(false)
    expect(updateIntelligenceBank).not.toHaveBeenCalled()
    expect(importIntelligenceBank).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('uses power icons, focus tooltips, dark colors and three semantic legends', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config); await flushPromises()
    const button = wrapper.get('[data-testid="intelligence-mode-gpt-test"]')
    expect(button.classes()).toContain('h-5'); expect(button.classes()).toContain('w-5')
    expect(button.find('svg path').attributes('d')).toBe('M12 2v10M5.6 5.6a9 9 0 1 0 12.8 0')
    expect(button.get('[role="tooltip"]').classes()).toContain('group-focus-visible:block')
    expect(button.get('[role="tooltip"]').classes()).toContain('group-hover:block')
    expect(wrapper.html()).toContain('dark:bg-blue-900/30')
    for (const mode of ['observe', 'enable', 'disabled']) expect(wrapper.find(`[data-testid="intelligence-mode-legend-${mode}"]`).exists()).toBe(true)
    wrapper.unmount()
  })
  it('allows existing detection and automatic updates to be switched off without a bank', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, configured: false, available: false, models: [] })
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, bank_auto_update_enabled: true })
    const wrapper = render(config); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-enabled"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="intelligence-bank-auto"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="intelligence-enabled"]').trigger('click')
    await wrapper.get('[data-testid="intelligence-bank-auto"]').trigger('click')
    expect(config.enabled).toBe(false); expect(config.bank_auto_update_enabled).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-bank-auto"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('keeps bank setup visible while disabled and requires readiness before enabling', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, configured: false, available: false, models: [] })
    const config = reactive(defaultIntelligenceDetection()); const wrapper = render(config)
    await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-bank"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="intelligence-enabled"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="intelligence-model-tags"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-bank-auto"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="intelligence-bank-update"]').trigger('click'); await flushPromises()
    expect(config.enabled).toBe(false)
    expect(wrapper.get('[data-testid="intelligence-enabled"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
  it('uses exact bank labels, defaults new rules to observe and saves only fingerprint fields', async () => {
    const config = reactive<OpenAIIntelligenceDetectionConfig>({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', question: 'old', expected_answer: 'old', attachments: [] }, { model: 'alias', mode: 'observe' }] })
    const wrapper = render(config); await flushPromises()
    expect(config.rules[0].expected_model_id).toBeUndefined()
    expect(config.rules[1].expected_model_id).toBeUndefined()
    expect(wrapper.find('[data-testid="intelligence-prediction-only"]').exists()).toBe(false)
    expect(intelligenceDetectionPayload(config).rules[1]).toEqual({ model: 'alias', mode: 'observe' })
    expect(intelligenceDetectionPayload(config).rules[0]).not.toHaveProperty('question')
    const input = wrapper.get('[data-testid="intelligence-model-tags"] input'); await input.setValue('new-alias'); await input.trigger('keydown', { key: 'Enter' })
    expect(config.rules[2]).toMatchObject({ model: 'new-alias', mode: 'observe' })
    expect(wrapper.get('[data-testid="intelligence-mode-new-alias"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('updates same-name support after bank activation and ignores legacy custom mappings', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'alias', expected_model_id: 'candidate', mode: 'observe' as const }] })
    const wrapper = render(config); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-mode-alias"]').attributes('disabled')).toBeDefined()
    vi.mocked(updateIntelligenceBank).mockResolvedValue({ ...bank, models: ['alias'] })
    await wrapper.get('[data-testid="intelligence-bank-update"]').trigger('click'); await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-prediction-only"]').exists()).toBe(false)
    expect(intelligenceDetectionPayload(config).rules).toEqual([{ model: 'alias', mode: 'observe' }])
    wrapper.unmount()
  })
  it('edits global mappings for new request models, validates targets and clears the payload', async () => {
    const config = reactive(defaultIntelligenceDetection())
    const wrapper = render(config); await flushPromises()
    await wrapper.get('[data-testid="intelligence-mapping-add"]').trigger('click')
    expect(() => wrapper.vm.validate()).toThrow('invalidMappingModel')
    await wrapper.get('[data-testid="intelligence-mapping-request"] button').trigger('click')
    const search = document.body.querySelector<HTMLInputElement>('.select-search-input')!
    search.value = 'new-outside-bank'
    search.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    const option = document.body.querySelector<HTMLElement>('[role="option"]')!
    expect(option.textContent).toContain('new-outside-bank')
    option.click()
    await nextTick()
    expect(() => wrapper.vm.validate()).toThrow('invalidMappingTarget')
    await wrapper.get('[data-testid="intelligence-mapping-expected"] button').trigger('click')
    const fingerprintSearch = new DOMWrapper(document.body.querySelector<HTMLInputElement>('.select-dropdown-portal:not(.select-dropdown-leave-active) .select-search-input')!)
    await fingerprintSearch.setValue('invalid-fingerprint')
    expect(document.body.querySelectorAll('.select-dropdown-portal:not(.select-dropdown-leave-active) [role="option"]')).toHaveLength(0)
    await fingerprintSearch.setValue('candidate')
    const fingerprintOption = new DOMWrapper(document.body.querySelector<HTMLElement>('.select-dropdown-portal:not(.select-dropdown-leave-active) [role="option"]')!)
    expect(fingerprintOption.text()).toBe('candidate')
    await fingerprintOption.trigger('click')
    expect(() => wrapper.vm.validate()).not.toThrow()
    expect(intelligenceDetectionPayload(config).model_mappings).toEqual([{ model: 'new-outside-bank', expected_model_id: 'candidate' }])
    config.model_mappings!.push({ model: 'new-outside-bank', expected_model_id: 'gpt-test' })
    expect(() => wrapper.vm.validate()).toThrow('invalidMappingModel')
    config.model_mappings!.pop()
    config.model_mappings![0].expected_model_id = 'missing'
    expect(() => wrapper.vm.validate()).toThrow('invalidMappingTarget')
    await wrapper.get('[data-testid="intelligence-mapping-remove"]').trigger('click')
    expect(intelligenceDetectionPayload(config).model_mappings).toEqual([])
    expect(config.enabled).toBe(false)
    wrapper.unmount()
  })
  it('shares loaded request suggestions with detection while keeping fingerprint choices bank-only', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = render(config); await flushPromises()
    await wrapper.get('[data-testid="intelligence-mapping-add"]').trigger('click')
    await wrapper.setProps({ suggestedModels: ['paid-alias', 'paid-other'] })
    await wrapper.get('[data-testid="intelligence-model-tags"] input').trigger('focus')
    expect(wrapper.find('[data-testid="model-suggestion-paid-alias"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-suggestion-candidate"]').exists()).toBe(true)
    await wrapper.get('[data-testid="intelligence-mapping-request"] button').trigger('click')
    const options = Array.from(document.body.querySelectorAll<HTMLElement>('.select-dropdown-portal:not(.select-dropdown-leave-active) [role="option"]'))
    expect(options.map(option => option.textContent?.trim())).toEqual(expect.arrayContaining(['paid-alias', 'paid-other', 'claude-opus-5', 'candidate']))
    options.find(option => option.textContent?.trim() === 'paid-alias')!.click(); await nextTick()
    const target = wrapper.get('[data-testid="intelligence-mapping-expected"]')
    await target.get('button').trigger('click')
    const fingerprints = Array.from(document.body.querySelectorAll<HTMLElement>('.select-dropdown-portal:not(.select-dropdown-leave-active) [role="option"]'))
    expect(fingerprints.map(option => option.textContent?.trim())).toEqual(['gpt-test', 'candidate'])
    fingerprints[1].click(); await nextTick()
    expect(() => wrapper.vm.validate()).not.toThrow()
    expect(intelligenceDetectionPayload(config).model_mappings).toEqual([{ model: 'paid-alias', expected_model_id: 'candidate' }])
    await target.get('[aria-label="Clear selection"]').trigger('click')
    expect(config.model_mappings![0].expected_model_id).toBe('')
    expect(() => wrapper.vm.validate()).toThrow('invalidMappingTarget')
    config.model_mappings![0].expected_model_id = 'paid-other'
    await nextTick()
    expect(target.text()).toContain('invalidMappingTarget')
    await target.get('button').trigger('click')
    const invalid = Array.from(document.body.querySelectorAll<HTMLElement>('.select-dropdown-portal:not(.select-dropdown-leave-active) [role="option"]')).find(option => option.textContent?.includes('paid-other'))!
    expect(invalid.getAttribute('aria-disabled')).toBe('true')
    await target.get('button').trigger('click')
    expect(() => wrapper.vm.validate()).toThrow('invalidMappingTarget')
    await wrapper.get('[data-testid="intelligence-mapping-add"]').trigger('click')
    expect(wrapper.findAll('[data-testid="intelligence-mapping-row"]')).toHaveLength(2)
    expect(wrapper.findAll('[data-testid="intelligence-mapping-add"]')).toHaveLength(2)
    await wrapper.findAll('[data-testid="intelligence-mapping-remove"]')[1].trigger('click')
    expect(config.model_mappings).toHaveLength(1)
    expect(getIntelligenceBank).toHaveBeenCalledTimes(1)
    expect(updateIntelligenceBank).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('retains settings when the master switch is disabled', async () => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'alias', expected_model_id: 'candidate', mode: 'observe' as const }] })
    const wrapper = render(config); await flushPromises(); config.enabled = false; await nextTick()
    expect(wrapper.find('[data-testid="intelligence-model-tags"]').exists()).toBe(false)
    expect(config.rules[0].expected_model_id).toBe('candidate')
    expect(intelligenceDetectionPayload(config).rules).toEqual([{ model: 'alias', mode: 'observe' }])
    expect(() => wrapper.vm.validate()).not.toThrow(); wrapper.unmount()
  })
  it('locks concurrent updates and preserves the active bank on failure', async () => {
    let reject!: (error: Error) => void
    vi.mocked(updateIntelligenceBank).mockImplementation(() => new Promise((_, fail) => { reject = fail }))
    const wrapper = render(); await flushPromises()
    await wrapper.get('[data-testid="intelligence-bank-update"]').trigger('click')
    expect(wrapper.get('[data-testid="intelligence-bank-update"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="intelligence-bank-update"]').trigger('click'); expect(updateIntelligenceBank).toHaveBeenCalledTimes(1)
    reject(new Error('private diagnostic')); await flushPromises()
    expect(wrapper.text()).toContain('bankError'); expect(wrapper.text()).not.toContain('private diagnostic'); expect(wrapper.text()).toContain('hash'); wrapper.unmount()
  })
  it.each(['bank_invalid_format', 'bank_too_large', 'bank_download_failed', 'bank_storage_unavailable', 'bank_unavailable', 'bank_busy', 'bank_changed', 'bank_update_failed'])('shows safe %s feedback outside collapsed details', async code => {
    vi.mocked(updateIntelligenceBank).mockRejectedValue({ reason: code, message: 'secret diagnostic' })
    const wrapper = render(); await flushPromises()
    await wrapper.get('[data-testid="intelligence-bank-update"]').trigger('click'); await flushPromises()
    const alert = wrapper.get('[role="alert"]')
    expect(alert.text()).toContain(['bank_invalid_format', 'bank_too_large'].includes(code) ? 'bankInvalidZIP' : `bankErrors.${code}`)
    expect(alert.element.closest('details')).toBeNull()
    expect(wrapper.text()).not.toContain('secret diagnostic')
    expect(wrapper.get('[data-testid="intelligence-enabled"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
  it('localizes uploaded sources and status errors without revealing raw diagnostics', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, source: 'upload', available: false, error_code: 'bank_storage_unavailable', error: 'private storage path' })
    const wrapper = render(); await flushPromises()
    expect(wrapper.get('details').text()).toContain('bankImportLMDetector')
    expect(wrapper.get('[role="alert"]').text()).toContain('bankErrors.bank_storage_unavailable')
    expect(wrapper.text()).not.toContain('private storage path')
    expect(wrapper.get('[data-testid="intelligence-bank-summary"]').text()).toContain('bankNotReadyLMDetector')
    wrapper.unmount()
  })
  it.each(['en', 'zh'] as const)('keeps a valid bank ready while independently reporting its %s update error', async locale => {
    const updatedBank = { ...bank, update_error_code: 'bank_download_failed', update_error: 'private download diagnostic' }
    vi.mocked(getIntelligenceBank).mockResolvedValueOnce(updatedBank)
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true })
    const messages = (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection
    const wrapper = mount(SettingsIntelligenceDetection, { props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-bank-summary"] [role="status"]').text()).toBe(messages.bankAvailable)
    expect(wrapper.get('[role="alert"]').text()).toBe(messages.bankErrors.bank_download_failed)
    expect(wrapper.text()).not.toContain(messages.bankUnavailable)
    expect(wrapper.text()).not.toContain(messages.bankUnconfigured)
    expect(wrapper.text()).not.toContain('JSON')
    expect(wrapper.text()).not.toContain(updatedBank.update_error)
    expect(wrapper.get('details').text()).toContain(bank.hash)
    expect(wrapper.get('[data-testid="intelligence-enabled"]').attributes('disabled')).toBeUndefined()
    expect(config.enabled).toBe(true)
    wrapper.unmount()
  })
  it('prioritizes current-bank availability errors and safely handles unknown update errors', async () => {
    const corruptedBank = { ...bank, available: false, error_code: 'bank_storage_unavailable', error: 'private storage path', update_error_code: 'bank_download_failed', update_error: 'private update path' }
    vi.mocked(getIntelligenceBank).mockResolvedValueOnce(corruptedBank)
    const corrupted = render(); await flushPromises()
    expect(corrupted.get('[role="alert"]').text()).toContain('bankErrors.bank_storage_unavailable')
    expect(corrupted.text()).not.toContain('bankErrors.bank_download_failed')
    expect(corrupted.get('[data-testid="intelligence-bank-summary"]').text()).toContain('bankNotReadyLMDetector')
    expect(corrupted.text()).not.toContain('private')
    corrupted.unmount()

    const unknownUpdate = { ...bank, update_error_code: 'unrecognized Bearer secret', update_error: 'private update path' }
    vi.mocked(getIntelligenceBank).mockResolvedValueOnce(unknownUpdate)
    const unknown = render(); await flushPromises()
    expect(unknown.get('[role="alert"]').text()).toBe('admin.settings.openaiIntelligenceDetection.bankError')
    expect(unknown.text()).not.toContain('private')
    expect(unknown.text()).not.toContain('Bearer secret')
    unknown.unmount()
  })
  it('shows only the safe download origin in bank details', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, source: 'https://user:secret@example.test/private/path?token=secret#private' })
    const wrapper = render(); await flushPromises()
    expect(wrapper.get('details').text()).toContain('https://example.test')
    expect(wrapper.text()).not.toContain('secret'); expect(wrapper.text()).not.toContain('/private/path')
    wrapper.unmount()
  })
  it('keeps progress outside collapsed details', async () => {
    let resolve!: (value: typeof bank) => void
    vi.mocked(updateIntelligenceBank).mockImplementation(() => new Promise(done => { resolve = done }))
    const wrapper = render(); await flushPromises()
    await wrapper.get('[data-testid="intelligence-bank-update"]').trigger('click')
    expect(wrapper.get('[data-testid="intelligence-bank-progress"]').element.closest('details')).toBeNull()
    resolve(bank); await flushPromises(); wrapper.unmount()
  })
  it('rejects invalid and oversized uploads without calling the endpoint', async () => {
    const wrapper = render(); await flushPromises()
    const input = wrapper.get('[data-testid="intelligence-bank-import"]')
    Object.defineProperty(input.element, 'files', { configurable: true, value: [new File(['invalid'], 'reference.json')] })
    await input.trigger('change'); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('bankInvalidZIP')
    Object.defineProperty(input.element, 'files', { configurable: true, value: [{ name: 'reference.zip', size: 128 * 1024 * 1024 + 1 }] })
    await input.trigger('change'); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('bankInvalidZIP')
    expect(importIntelligenceBank).not.toHaveBeenCalled(); wrapper.unmount()
  })
  it('uploads ZIP through the admin endpoint without enabling detection', async () => {
    const config = reactive(defaultIntelligenceDetection()); const wrapper = render(config); await flushPromises()
    const input = wrapper.get('[data-testid="intelligence-bank-import"]')
    const file = new File(['complete bundle'], 'reference.zip', { type: 'application/zip' })
    Object.defineProperty(input.element, 'files', { value: [file] })
    await input.trigger('change'); await flushPromises()
    expect(importIntelligenceBank).toHaveBeenCalledWith(file); expect(config.enabled).toBe(false); wrapper.unmount()
  })
})


describe('configuration help controls', () => {
  const mountHelp = (locale: 'zh' | 'en' = 'zh') => {
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'gpt-test', mode: 'observe' as const }] })
    const wrapper = mount(SettingsIntelligenceDetection, { attachTo: document.body, props: { config }, global: { plugins: [createI18n({ legacy: false, locale, messages: { en: { admin: enSettings }, zh: { admin: zhSettings } } })] } })
    return { config, wrapper, messages: (locale === 'zh' ? zhSettings : enSettings).settings.openaiIntelligenceDetection }
  }
  it.each(['zh', 'en'] as const)('keeps sampling details in accessible help while the cards stay compact in %s', async locale => {
    const { config, wrapper, messages } = mountHelp(locale)
    try {
      await flushPromises()
      expect(wrapper.findAll('details')).toHaveLength(1)
      expect(wrapper.get('summary').text()).toBe(messages.bankDetails)
      expect(wrapper.findAll('summary').some(summary => summary.text().includes('ⓘ'))).toBe(false)
      expect(wrapper.findAllComponents(HelpTooltip)).toHaveLength(1)
      for (const help of wrapper.findAllComponents(HelpTooltip)) expect(help.props()).toMatchObject({ trigger: 'click', interactive: true, constrainToViewport: true })
      const initial = intelligenceDetectionPayload(config)
      for (const [id, label] of [['intelligence-config-help', messages.detectionConfigTitle]]) {
        const button = wrapper.get(`[data-testid="${id}"]`)
        expect(button.element.tagName).toBe('BUTTON')
        expect(button.attributes('type')).toBe('button')
        expect(button.attributes('aria-label')).toBe(label)
        expect(button.attributes('aria-expanded')).toBe('false')
        expect(button.attributes('aria-haspopup')).toBe('dialog')
        expect(button.element.closest('label')).toBeNull()
        expect(button.get('svg').attributes('aria-hidden')).toBe('true')
        expect(document.getElementById(button.attributes('aria-controls'))?.style.display).toBe('none')
      }
      for (const [id, hint] of [['intelligence-loose-mode', messages.looseModeHint], ['intelligence-parallel-requests', messages.parallelRequestsHint]]) {
        const toggle = wrapper.get(`[data-testid="${id}"]`)
        const description = wrapper.get(`#${id}-hint`)
        expect(toggle.attributes('id')).toBe(id)
        expect(toggle.element.parentElement?.classList).toContain('justify-between')
        expect(toggle.attributes('aria-describedby')).toBe(description.attributes('id'))
        expect(toggle.element.parentElement?.nextElementSibling).toBe(description.element)
        expect(description.classes()).toContain('sr-only')
        expect(description.text()).toBe(hint)
        expect(wrapper.find(`[data-testid="${id}-help"]`).exists()).toBe(false)
      }
      const models = wrapper.get('[data-testid="intelligence-model-tags"]')
      expect(models.get('label').attributes('title')).toBe(messages.modeHint)
      expect(models.find('[data-testid="intelligence-mode-hint"]').exists()).toBe(false)
      expect(models.get('[data-testid="intelligence-mode-legend-observe"]').text()).toBe(messages.modeLegend.observe)
      expect(wrapper.text()).not.toContain(messages.samplingCostLMDetector)
      expect(intelligenceDetectionPayload(config)).toEqual(initial)
    } finally { wrapper.unmount() }
  })
  it.each([
    ['zh', false], ['en', false], ['zh', true], ['en', true],
  ] as const)('shows rule explanations below every control in %s with populated rules: %s', async (locale, populated) => {
    const { config, wrapper, messages } = mountHelp(locale)
    if (populated) {
      config.degraded_model_rules = [{ request_models: ['gpt-test'], target_models: ['candidate'] }]
      config.linked_model_rules = [{ id: 'group', request_models: ['gpt-test'], blocked_request_models: ['candidate'] }]
      config.model_mappings = [{ model: 'gpt-test', expected_model_id: 'candidate' }]
    }
    const initial = intelligenceDetectionPayload(config)
    try {
      await flushPromises()
      const sections = [
        ['intelligence-degraded-model-rules', 'intelligence-degraded-models-help', 'intelligence-degraded-rule-row', [messages.degradedRulesHint]],
        ['intelligence-linked-model-rules', 'intelligence-linked-models-help', 'intelligence-linked-rule-row', [messages.linkedRulesHint]],
        ['intelligence-model-mappings', 'intelligence-mappings-help', 'intelligence-mapping-row', [messages.mappingsHint, messages.sameNameHint]],
      ] as const
      for (const [id, helpId, rowId, paragraphs] of sections) {
        const section = wrapper.get(`[data-testid="${id}"]`)
        const hint = section.get(':scope > .input-hint')
        expect(section.findAll(`[data-testid="${rowId}"]`)).toHaveLength(populated ? 1 : 0)
        expect(section.element.lastElementChild).toBe(hint.element)
        expect(hint.isVisible()).toBe(true)
        expect(hint.element.tagName === 'P' ? [hint.text()] : hint.findAll('p').map(paragraph => paragraph.text())).toEqual(paragraphs)
        for (const control of section.findAll('input, button, [role="switch"]')) {
          expect(control.element.compareDocumentPosition(hint.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
        }
        expect(section.findComponent(HelpTooltip).exists()).toBe(false)
        expect(wrapper.find(`[data-testid="${helpId}"]`).exists()).toBe(false)
      }
      expect(intelligenceDetectionPayload(config)).toEqual(initial)
      expect(updateOpenAISettings).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })
  it.each(['zh', 'en'] as const)('opens the condition hint when its existing info icon is clicked in %s', async locale => {
    const { config, wrapper, messages } = mountHelp(locale)
    try {
      await flushPromises()
      await wrapper.get('[data-testid="intelligence-trigger-condition"]').setValue(true)
      const initial = intelligenceDetectionPayload(config)
      const help = wrapper.get('[data-testid="intelligence-conditions"]').getComponent(HelpTooltip)
      const trigger = new DOMWrapper(help.get('svg').element.parentElement!)
      const panel = [...document.querySelectorAll<HTMLElement>('[role="dialog"]')].find(item => item.textContent?.includes(messages.conditions.hint))!
      expect(panel.style.display).toBe('none')
      await trigger.trigger('click')
      await nextTick()
      expect(new DOMWrapper(panel).isVisible()).toBe(true)
      expect(panel.textContent).toBe(messages.conditions.hint)
      expect(help.props()).toMatchObject({ content: messages.conditions.hint, trigger: 'click', interactive: true, constrainToViewport: true })
      const button = wrapper.get('[data-testid="intelligence-conditions-help"]')
      expect(button.element).toBe(trigger.element)
      expect(button.element.tagName).toBe('BUTTON')
      expect(button.attributes()).toMatchObject({ type: 'button', id: `${panel.id}-trigger`, 'aria-label': messages.conditions.title, 'aria-haspopup': 'dialog', 'aria-controls': panel.id, 'aria-expanded': 'true' })
      expect(button.get('svg').attributes('aria-hidden')).toBe('true')
      expect(panel.getAttribute('aria-labelledby')).toBe(button.attributes('id'))
      expect(intelligenceDetectionPayload(config)).toEqual(initial)
      expect(updateOpenAISettings).not.toHaveBeenCalled()
      expect(updateIntelligenceBank).not.toHaveBeenCalled()
      expect(importIntelligenceBank).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })
  it.each(['touchstart', 'pointerdown'] as const)('toggles condition help after %s and supports every dismissal without saving', async event => {
    const { config, wrapper, messages } = mountHelp()
    try {
      await flushPromises()
      await wrapper.get('[data-testid="intelligence-trigger-condition"]').setValue(true)
      const initial = intelligenceDetectionPayload(config)
      const button = wrapper.get<HTMLButtonElement>('[data-testid="intelligence-conditions-help"]')
      const panel = document.getElementById(button.attributes('aria-controls'))!
      const tap = async () => {
        await button.trigger(event, { pointerType: 'touch' })
        await button.trigger('focusin')
        await button.trigger('click')
        await nextTick()
      }
      await tap()
      expect(new DOMWrapper(panel).isVisible()).toBe(true)
      expect(panel.textContent).toBe(messages.conditions.hint)
      expect([...document.querySelectorAll<HTMLElement>('[role="dialog"]')].filter(item => item.style.display !== 'none')).toEqual([panel])
      await tap()
      expect(panel.style.display).toBe('none')
      expect(button.attributes('aria-expanded')).toBe('false')
      await tap()
      document.body.click(); await nextTick()
      expect(panel.style.display).toBe('none')
      await tap()
      button.element.focus()
      await button.trigger('keydown', { key: 'Escape' }); await nextTick()
      expect(panel.style.display).toBe('none')
      expect(document.activeElement).toBe(button.element)
      await tap()
      panel.querySelector<HTMLButtonElement>('button[aria-label="Close"]')!.click(); await nextTick()
      expect(panel.style.display).toBe('none')
      await tap()
      expect(new DOMWrapper(panel).isVisible()).toBe(true)
      expect(intelligenceDetectionPayload(config)).toEqual(initial)
      expect(updateOpenAISettings).not.toHaveBeenCalled()
      expect(updateIntelligenceBank).not.toHaveBeenCalled()
      expect(importIntelligenceBank).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })
  it('removes the condition dialog and its listeners on mode changes and unmount', async () => {
    const addDocument = vi.spyOn(document, 'addEventListener')
    const removeDocument = vi.spyOn(document, 'removeEventListener')
    const addWindow = vi.spyOn(window, 'addEventListener')
    const removeWindow = vi.spyOn(window, 'removeEventListener')
    const { wrapper } = mountHelp()
    try {
      await flushPromises()
      for (const unmount of [false, true]) {
        const documentStart = addDocument.mock.calls.length
        const windowStart = addWindow.mock.calls.length
        await wrapper.get('[data-testid="intelligence-trigger-condition"]').setValue(true)
        const documentListeners = addDocument.mock.calls.slice(documentStart).filter(([event]) => event === 'click' || event === 'keydown')
        const windowListeners = addWindow.mock.calls.slice(windowStart).filter(([event]) => event === 'resize' || event === 'scroll')
        expect(documentListeners).toHaveLength(2)
        expect(windowListeners).toHaveLength(2)
        const button = wrapper.get('[data-testid="intelligence-conditions-help"]')
        const panelId = button.attributes('aria-controls')
        await button.trigger('click'); await nextTick()
        expect(new DOMWrapper(document.getElementById(panelId)!).isVisible()).toBe(true)
        if (unmount) wrapper.unmount()
        else await wrapper.get('[data-testid="intelligence-trigger-interval"]').setValue(true)
        await nextTick()
        expect(document.getElementById(panelId)).toBeNull()
        for (const call of documentListeners) expect(removeDocument).toHaveBeenCalledWith(...call)
        for (const call of windowListeners) expect(removeWindow).toHaveBeenCalledWith(...call)
        expect([...document.querySelectorAll<HTMLElement>('[role="dialog"]')].filter(item => item.style.display !== 'none')).toEqual([])
      }
    } finally {
      if (wrapper.exists()) wrapper.unmount()
      addDocument.mockRestore(); removeDocument.mockRestore(); addWindow.mockRestore(); removeWindow.mockRestore()
    }
  })
  it('opens only the selected help on touch and closes on a second tap, outside click, Escape and its close button', async () => {
    const { config, wrapper, messages } = mountHelp()
    try {
      await flushPromises()
      const initial = intelligenceDetectionPayload(config)
      const helpers = [
        ['intelligence-config-help', [messages.attributionHint, messages.autoLimitsHint, messages.samplingCostLMDetector, messages.looseModeHint, messages.parallelRequestsHint]],
      ] as const
      for (const [id, paragraphs] of helpers) {
        const button = wrapper.get(`[data-testid="${id}"]`)
        const panel = document.getElementById(button.attributes('aria-controls'))!
        await button.trigger('touchstart')
        await button.trigger('click'); await nextTick()
        expect(panel.style.display).not.toBe('none')
        expect(button.attributes('aria-expanded')).toBe('true')
        expect(panel.getAttribute('aria-labelledby')).toBe(button.attributes('id'))
        expect([...panel.querySelectorAll('p')].map(paragraph => paragraph.textContent)).toEqual(paragraphs)
        expect([...document.querySelectorAll<HTMLElement>('[role="dialog"]')].filter(item => item.style.display !== 'none')).toEqual([panel])
        expect(intelligenceDetectionPayload(config)).toEqual(initial)
        await button.trigger('click')
        expect(panel.style.display).toBe('none')
        await button.trigger('click'); document.body.click(); await nextTick()
        expect(panel.style.display).toBe('none')
        await button.trigger('click'); button.element.focus(); await nextTick()
        await button.trigger('keydown', { key: 'Escape' }); await nextTick()
        expect(panel.style.display).toBe('none')
        expect(document.activeElement).toBe(button.element)
        await button.trigger('click')
        panel.querySelector<HTMLButtonElement>('button[aria-label="Close"]')!.click(); await nextTick()
        expect(panel.style.display).toBe('none')
      }
      for (const [id, field] of [['intelligence-loose-mode', 'loose_mode'], ['intelligence-parallel-requests', 'parallel_requests']] as const) {
        const toggle = wrapper.get(`[data-testid="${id}"]`)
        expect(toggle.attributes('aria-checked')).toBe('false')
        await toggle.trigger('click')
        expect(toggle.attributes('aria-checked')).toBe('true')
        expect(intelligenceDetectionPayload(config)[field]).toBe(true)
        await toggle.trigger('click')
        expect(intelligenceDetectionPayload(config)[field]).toBe(false)
      }
      expect(intelligenceDetectionPayload(config)).toEqual(initial)
      expect(updateOpenAISettings).not.toHaveBeenCalled()
      expect(updateIntelligenceBank).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })
})

describe('fingerprint availability controls', () => {
  const configuration = () => reactive({ ...defaultIntelligenceDetection(), enabled: true, rules: [{ model: 'alias', mode: 'enable' as 'observe' | 'enable' | 'disabled' }] })
  it('marks a model without a usable fingerprint red and locks only its state switch', async () => {
    const wrapper = render(configuration()); await flushPromises()
    const tags = wrapper.get('[data-testid="intelligence-model-tags"]').getComponent(ModelTagInput)
    expect(tags.props('tagClass')!('alias')).toContain('bg-red-100')
    expect(wrapper.get('[data-testid="intelligence-mode-alias"]').attributes('disabled')).toBeDefined()
    expect(tags.find('button:not([disabled])').exists()).toBe(true)
    expect(wrapper.get('[data-testid="intelligence-mapping-add"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
  it('unlocks a mapped model in observe mode and preserves subsequent mode choices', async () => {
    const config = configuration(); const wrapper = render(config); await flushPromises()
    config.model_mappings!.push({ model: 'alias', expected_model_id: 'candidate' }); await nextTick()
    expect(config.rules[0]!.mode).toBe('observe')
    expect(wrapper.get('[data-testid="intelligence-model-tags"]').getComponent(ModelTagInput).props('tagClass')!('alias')).toContain('bg-blue-100')
    const toggle = wrapper.get('[data-testid="intelligence-mode-alias"]')
    expect(toggle.attributes('disabled')).toBeUndefined()
    await toggle.trigger('click'); expect(config.rules[0]!.mode).toBe('enable')
    config.interval_minutes = 21; await nextTick(); expect(config.rules[0]!.mode).toBe('enable')
    wrapper.unmount()
  })
  it('locks the red tag again when the usable mapping is removed', async () => {
    const config = configuration(); config.model_mappings!.push({ model: 'alias', expected_model_id: 'candidate' })
    const wrapper = render(config); await flushPromises()
    expect(config.rules[0]!.mode).toBe('enable')
    config.model_mappings!.splice(0); await nextTick()
    expect(wrapper.get('[data-testid="intelligence-model-tags"]').getComponent(ModelTagInput).props('tagClass')!('alias')).toContain('bg-red-100')
    expect(wrapper.get('[data-testid="intelligence-mode-alias"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('offers one base Gemini model and normalizes typed thinking variants', async () => {
    vi.mocked(getIntelligenceBank).mockResolvedValue({ ...bank, models: ['gemini-4-hydrogen'] })
    const config = reactive({ ...defaultIntelligenceDetection(), enabled: true }); const wrapper = render(config)
    await wrapper.setProps({ suggestedModels: ['gemini-4-hydrogen-low', 'gemini-4-hydrogen-high'] }); await flushPromises()
    const options = wrapper.get('[data-testid="intelligence-model-tags"]').getComponent(ModelTagInput).props('suggestedModels')!
    expect(options.filter(value => value.startsWith('gemini-4-hydrogen'))).toEqual(['gemini-4-hydrogen'])
    const input = wrapper.get('[data-testid="intelligence-model-tags"] input'); await input.setValue('gemini-4-hydrogen-low'); await input.trigger('keydown', { key: 'Enter' })
    expect(config.rules).toEqual([{ model: 'gemini-4-hydrogen', mode: 'observe' }])
    expect(wrapper.get('[data-testid="intelligence-mode-gemini-4-hydrogen"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
  it('edits both sampling switches in each engine and sends their explicit values', async () => {
    for (const engine of ['lm-detector'] as const) {
      const config = reactive({ ...defaultIntelligenceDetection(), engine, enabled: true }); const wrapper = render(config); await flushPromises()
      await wrapper.get('[data-testid="intelligence-loose-mode"]').trigger('click')
      await wrapper.get('[data-testid="intelligence-parallel-requests"]').trigger('click')
      expect(intelligenceDetectionPayload(config)).toMatchObject({ engine, loose_mode: true, parallel_requests: true })
      wrapper.unmount()
    }
  })
})
