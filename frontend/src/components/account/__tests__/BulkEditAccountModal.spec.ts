import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'

beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(getGoogleSettings).mockReset().mockResolvedValue({ antigravity_model_ids: ['configured-ag'], antigravity_hidden_quota_windows: [] })
  vi.mocked(updateGoogleSettings).mockReset()
})
import BulkEditAccountModal from '../BulkEditAccountModal.vue'
import ModelWhitelistSelector from '../ModelWhitelistSelector.vue'
import ExcelFastBillingFields from '../ExcelFastBillingFields.vue'
import TempUnschedRulesFields from '../TempUnschedRulesFields.vue'
import { getAccountEditCapabilities } from '@/utils/accountEditCapabilities'
import { adminAPI } from '@/api/admin'
import { getGoogleSettings, updateGoogleSettings, getOpenAISettings } from '@/api/admin/settings'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import { defaultOpenAIEndpointCapabilities, visibleOpenAIEndpointCapabilities, serializeOpenAIEndpointCapabilities, isOpenAITextAsImageEligible } from '../credentialsBuilder'

vi.mock('@/api/admin/settings', () => ({ getGoogleSettings: vi.fn().mockResolvedValue({ antigravity_model_ids: ['configured-ag'], antigravity_hidden_quota_windows: [] }), updateGoogleSettings: vi.fn(), getOpenAISettings: vi.fn().mockResolvedValue({    }) }))

const { showError, showSuccess, translate } = vi.hoisted(() => ({
  showError: vi.fn(),
  showSuccess: vi.fn(),
  translate: vi.fn((key: string) => key)
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
    showInfo: vi.fn()
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    settings: { getOpenAISettings: vi.fn().mockResolvedValue({ openai_free_model_ids: [], openai_paid_model_ids: [] }) },
    accounts: {
      bulkUpdate: vi.fn(),
      getBatchAvailableModels: vi.fn().mockResolvedValue({ models: [{ id: 'replacement' }] }),
      resolveBulkUpdateTargets: vi.fn().mockResolvedValue({ items: [{ id: 7 }, { id: 8 }], total: 2 }),
      checkMixedChannelRisk: vi.fn()
    }
  }
}))

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn(),
  getKiroDefaultModelMapping: vi.fn()
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: translate
    })
  }
})

function mountModal(extraProps: Record<string, unknown> = {}, attachTo?: HTMLElement) {
  return mount(BulkEditAccountModal, {
    ...(attachTo ? { attachTo } : {}),
    props: {
      show: true,
      accountIds: [1, 2],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey', credentials: {}, extra: {} })),
      selectedPlatforms: ['antigravity'],
      selectedTypes: ['apikey'],
      proxies: [],
      groups: [],
      ...extraProps
    } as any,
    global: {
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ConfirmDialog: true,
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `
            <select
              v-bind="$attrs"
              :value="modelValue"
              @change="$emit('update:modelValue', $event.target.value)"
            >
              <option v-for="option in options" :key="option.value" :value="option.value">
                {{ option.label }}
              </option>
            </select>
          `
        },
        ProxySelector: {
          props: ['modelValue', 'proxies'],
          emits: ['update:modelValue'],
          template: `
            <select
              data-testid="bulk-proxy-selector"
              :value="modelValue ?? ''"
              @change="$emit('update:modelValue', $event.target.value ? Number($event.target.value) : null)"
            >
              <option value="">none</option>
              <option v-for="proxy in proxies" :key="proxy.id" :value="proxy.id">{{ proxy.name }}</option>
            </select>
          `
        },
        GroupSelector: true,
        Icon: true
      }
    }
  })
}

function getLastBulkUpdatePayload() {
  const calls = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls
  const call = calls[calls.length - 1]
  expect(call).toBeTruthy()
  return call[1] as Record<string, any>
}

function expectElementsInDomOrder(wrapper: ReturnType<typeof mountModal>, selectors: string[]) {
  const elements = selectors.map((selector) => {
    const element = wrapper.get(selector).element
    expect(element, `${selector} should exist`).toBeTruthy()
    return { selector, element }
  })

  for (let index = 0; index < elements.length - 1; index += 1) {
    const current = elements[index]
    const next = elements[index + 1]
    const relation = current.element.compareDocumentPosition(next.element)
    expect(
      Boolean(relation & Node.DOCUMENT_POSITION_FOLLOWING),
      `${current.selector} should appear before ${next.selector}`
    ).toBe(true)
  }
}

describe('BulkEditAccountModal', () => {
  it('updates Antigravity bulk candidates while retaining native shared IDs and selected models', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['antigravity', 'gemini'], selectedTypes: ['apikey'],
      selectedAccounts: [{ id: 1, platform: 'antigravity', type: 'apikey' }, { id: 2, platform: 'gemini', type: 'apikey' }]
    })
    await flushPromises()
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['saved-hidden'])
    await nextTick()
    await selector.get('div.cursor-pointer').trigger('click')
    const candidateIDs = () => selector.findAll('[data-testid="model-option"]').map(row => row.get('span.truncate').text())
    expect(candidateIDs()).toContain('configured-ag')
    expect(candidateIDs()).toContain('gemini-3-flash')
    expect(candidateIDs()).not.toContain('gemini-4-argon-high')
    vi.mocked(updateGoogleSettings).mockResolvedValueOnce({ antigravity_model_ids: ['saved-custom'], antigravity_hidden_quota_windows: [] })
    await useGoogleSettingsStore().save({ antigravity_model_ids: ['saved-custom'] })
    await flushPromises()
    expect(candidateIDs()).toContain('saved-custom')
    expect(candidateIDs()).toContain('saved-hidden')
    expect(candidateIDs()).not.toContain('configured-ag')
    expect(selector.props('modelValue')).toEqual(['saved-hidden'])
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    expect(wrapper.findAll('button').some(button => button.text() === '+ saved-custom')).toBe(true)
    wrapper.unmount()
  })

  it.each(['selected', 'filtered'])('merges each provider catalog for mixed OAuth %s targets', async mode => {
    const accounts = [
      { id: 1, platform: 'openai', type: 'oauth', credentials: {}, extra: {} },
      { id: 2, platform: 'antigravity', type: 'oauth', credentials: {}, extra: {} },
      { id: 3, platform: 'gemini', type: 'oauth', credentials: {}, extra: {} }
    ]
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockResolvedValueOnce({
      models: [{ id: 'openai-public-alias' }, { id: 'gemini-3-flash' }]
    } as any)
    if (mode === 'filtered') vi.mocked(adminAPI.accounts.resolveBulkUpdateTargets).mockResolvedValueOnce({ items: accounts, total: accounts.length })
    const wrapper = mountModal({
      accountIds: mode === 'filtered' ? [] : [1, 2, 3], selectedAccounts: accounts,
      selectedPlatforms: ['openai', 'antigravity', 'gemini'], selectedTypes: ['oauth'],
      ...(mode === 'filtered' ? { target: { mode: 'filtered', filters: { group: '3' },
        selectedPlatforms: ['openai', 'antigravity', 'gemini'], selectedTypes: ['oauth'],
        previewCount: 3, capabilities: getAccountEditCapabilities(accounts) } } : {})
    })
    await flushPromises()
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1])
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['saved-outside'])
    await nextTick()
    await selector.get('div.cursor-pointer').trigger('click')
    const candidateIDs = () => selector.findAll('[data-testid="model-option"]').map(row => row.get('span.truncate').text())
    expect(candidateIDs()).toEqual(expect.arrayContaining(['openai-public-alias', 'gemini-3-flash', 'configured-ag', 'saved-outside']))
    expect(candidateIDs().filter(id => id === 'gemini-3-flash')).toHaveLength(1)
    expect(candidateIDs()).not.toContain('gpt-5.4')
    expect(candidateIDs()).not.toContain('gemini-4-argon-high')
    vi.mocked(updateGoogleSettings).mockResolvedValueOnce({ antigravity_model_ids: ['saved-ag'], antigravity_hidden_quota_windows: [] })
    await useGoogleSettingsStore().save({ antigravity_model_ids: ['saved-ag'] })
    await flushPromises()
    expect(candidateIDs()).toEqual(expect.arrayContaining(['openai-public-alias', 'gemini-3-flash', 'saved-ag', 'saved-outside']))
    expect(candidateIDs()).not.toContain('configured-ag')
    expect(selector.props('modelValue')).toEqual(['saved-outside'])
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledTimes(mode === 'selected' ? 2 : 1)
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    const presetLabels = wrapper.findAll('button').map(button => button.text())
    expect(presetLabels).toContain('+ openai-public-alias')
    expect(presetLabels).toContain('+ gemini-3-flash')
    expect(presetLabels).toContain('+ saved-ag')
    wrapper.unmount()
  })

  it.each(['empty', 'failure'])('retains Antigravity candidates and selections when the mixed OpenAI catalog is %s', async mode => {
    if (mode === 'empty') vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockResolvedValueOnce({ models: [] } as any)
    else vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = mountModal({
      selectedPlatforms: ['openai', 'antigravity'], selectedTypes: ['oauth'],
      selectedAccounts: [{ id: 1, platform: 'openai', type: 'oauth' }, { id: 2, platform: 'antigravity', type: 'oauth' }]
    })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['saved-outside'])
    await flushPromises()
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await selector.get('div.cursor-pointer').trigger('click')
    expect(selector.findAll('[data-testid="model-option"]').map(row => row.get('span.truncate').text())).toEqual(['configured-ag', 'saved-outside'])
    expect(selector.props('modelValue')).toEqual(['saved-outside'])
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1])
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    expect(wrapper.findAll('button').some(button => button.text() === '+ configured-ag')).toBe(true)
    wrapper.unmount()
  })

  it('preserves wildcard mapping drafts when saving the display directory after a failed refresh', async () => {
    const settings = useGoogleSettingsStore()
    settings.settings = { antigravity_model_ids: ['last-known'], antigravity_hidden_quota_windows: [] }
    vi.mocked(getGoogleSettings).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = mountModal({ selectedAccounts: [1, 2].map(id => ({ id, platform: 'antigravity', type: 'apikey' })) })
    await flushPromises()
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.addMapping')!.trigger('click')
    await wrapper.get('input[placeholder="admin.accounts.requestModel"]').setValue('custom-*')
    await wrapper.get('input[placeholder="admin.accounts.actualModel"]').setValue('hidden-target')
    vi.mocked(updateGoogleSettings).mockResolvedValueOnce({ antigravity_model_ids: ['new-custom'], antigravity_hidden_quota_windows: [] })
    await settings.save({ antigravity_model_ids: ['new-custom'] })
    await flushPromises()
    expect(wrapper.findAll('button').some(button => button.text() === '+ new-custom')).toBe(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().credentials.model_mapping).toEqual({ 'custom-*': 'hidden-target' })
    wrapper.unmount()
  })

  it('force reloads the Antigravity display catalog when bulk editing is reopened', async () => {
    const load = vi.spyOn(useGoogleSettingsStore(), 'load')
    const wrapper = mountModal()
    await flushPromises()
    await wrapper.setProps({ show: false })
    vi.mocked(getGoogleSettings).mockResolvedValueOnce({ antigravity_model_ids: ['reopened-custom'], antigravity_hidden_quota_windows: [] })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(load.mock.calls).toEqual([[{ force: true }], [{ force: true }]])
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.getComponent(ModelWhitelistSelector).get('div.cursor-pointer').trigger('click')
    expect(wrapper.findAll('[data-testid="model-option"]').some(row => row.get('span.truncate').text() === 'reopened-custom')).toBe(true)
    wrapper.unmount()
  })

  beforeEach(() => {
    vi.mocked(adminAPI.settings.getOpenAISettings).mockReset().mockResolvedValue({ openai_free_model_ids: [], openai_paid_model_ids: [] } as any)
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockReset().mockResolvedValue({ models: [{ id: 'replacement' }] } as any)
    vi.mocked(adminAPI.accounts.bulkUpdate).mockReset()
    vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    translate.mockClear()
    vi.mocked(getOpenAISettings).mockResolvedValue({    openai_intelligence_detection: { engine: 'lm-detector', rules: [{ model: 'global-model', mode: 'enable' }] } } as Awaited<ReturnType<typeof getOpenAISettings>>)
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockClear()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValue({
      success: 2,
      failed: 0,
      results: []
    } as any)
    vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockResolvedValue({
      has_risk: false
    } as any)
  })

  it('places every bulk modification checkbox after its associated label on the right and preserves label activation', async () => {
    const seenIds = new Set<string>()
    const scenarios = [
      { platform: 'openai', type: 'oauth' },
      { platform: 'openai', type: 'apikey' },
      { platform: 'openai', type: 'firefly' },
      { platform: 'anthropic', type: 'oauth' },
      { platform: 'openai', type: 'oauth', shadow: 'excel' },
      { platform: 'openai', type: 'oauth', shadow: 'spark' },
      { platform: 'openai', type: 'oauth', shadow: 'mixed' }
    ]
    for (const scenario of scenarios) {
      const selectedAccounts = [1, 2].map(id => ({
        id, platform: scenario.platform, type: scenario.type,
        ...(scenario.shadow && (scenario.shadow !== 'mixed' || id === 2)
          ? { parent_account_id: 10, upstream_protocol: scenario.shadow === 'spark' ? 'default' : 'excel', quota_dimension: scenario.shadow === 'spark' ? 'spark' : 'global' }
          : {})
      }))
      const wrapper = mountModal({ selectedPlatforms: [scenario.platform], selectedTypes: [scenario.type], selectedAccounts }, document.body)
      try {
        await flushPromises()
        const checkboxes = wrapper.findAll<HTMLInputElement>('input[type="checkbox"][id^="bulk-edit-"][id$="-enabled"]')
        expect(checkboxes.length).toBeGreaterThan(0)
        for (const checkbox of checkboxes) {
          const id = checkbox.element.id
          seenIds.add(id)
          const label = wrapper.get<HTMLLabelElement>(`label[for="${id}"]`)
          const row = checkbox.element.parentElement!
          expect(label.element.control, id).toBe(checkbox.element)
          expect(checkbox.element.closest('label'), id).toBeNull()
          expect(row.classList.contains('flex'), id).toBe(true)
          expect(row.classList.contains('items-center'), id).toBe(true)
          expect(row.classList.contains('justify-between'), id).toBe(true)
          expect(row.contains(label.element), id).toBe(true)
          expect(row.lastElementChild, id).toBe(checkbox.element)
          expect(Boolean(label.element.compareDocumentPosition(checkbox.element) & Node.DOCUMENT_POSITION_FOLLOWING), id).toBe(true)
          const disabled = checkbox.element.matches(':disabled')
          expect(checkbox.element.checked, id).toBe(false)
          label.element.click()
          await nextTick()
          expect(checkbox.element.checked, id).toBe(!disabled)
          label.element.click()
          await nextTick()
          expect(checkbox.element.checked, id).toBe(false)
        }
        if (scenario.shadow === 'spark' || scenario.shadow === 'mixed') {
          expect(wrapper.get('#bulk-edit-base-url-enabled').element.matches(':disabled')).toBe(true)
          expect(wrapper.get('#bulk-edit-custom-error-codes-enabled').element.matches(':disabled')).toBe(true)
          expect(wrapper.get('#bulk-edit-header-override-enabled').element.matches(':disabled')).toBe(false)
          expect(wrapper.get('#bulk-edit-groups-enabled').element.matches(':disabled')).toBe(false)
        }
        await wrapper.get('form').trigger('submit')
        await flushPromises()
        expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
      } finally {
        wrapper.unmount()
      }
    }
    expect([...seenIds].sort()).toEqual([
      'openai-long-context-billing', 'openai-image-size-tiers', 'base-url', 'model-restriction', 'custom-error-codes',
      'intercept-warmup', 'header-override', 'excel-fast', 'temp-unsched', 'proxy',
      'concurrency', 'load-factor', 'priority', 'rate-multiplier', 'expires-at',
      'openai-passthrough', 'openai-passthrough-model-filter', 'openai-flatten-namespaces', 'openai-ws-mode', 'openai-apikey-ws-mode',
      'firefly-anonymous-credential-count', 'openai-images-backend', 'openai-codex-cli-only',
      'openai-codex-app-server', 'openai-codex-fingerprint-mode', 'upstream-billing-auto-probe',
      'openai-endpoint-capabilities', 'openai-responses-mode', 'openai-compact-mode',
      'openai-compact-model-mapping', 'auto-pause-on-expired', 'rpm-limit',
      'intelligence', 'status', 'groups'
    ].map(field => `bulk-edit-${field}-enabled`).sort())
  })

  it.each(['spark', 'excel', 'mixed', 'filtered'])('saves local scheduling fields and explicit zero multiplier for %s targets', async mode => {
    const spark = { id: 1, platform: 'openai', type: 'oauth', parent_account_id: 10, quota_dimension: 'spark' }
    const excel = { id: 2, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' }
    const selectedAccounts = mode === 'spark' ? [spark, { ...spark, id: 2 }] : mode === 'excel' ? [{ ...excel, id: 1 }, excel] : [spark, excel]
    const filters = { platform: 'openai', type: 'oauth' }
    const wrapper = mountModal({ selectedAccounts, selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
      ...(mode === 'filtered' ? { target: { mode: 'filtered', filters, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] } } : {}) })
    await flushPromises()
    for (const [field, value] of [['concurrency', 6], ['load-factor', 3], ['priority', 8], ['rate-multiplier', 0]] as const) {
      const toggle = wrapper.get(`#bulk-edit-${field}-enabled`)
      expect(toggle.element.matches(':disabled')).toBe(false)
      await toggle.setValue(true)
      await wrapper.get(`#bulk-edit-${field}`).setValue(value)
    }
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const updates = { concurrency: 6, load_factor: 3, priority: 8, rate_multiplier: 0 }
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    if (mode === 'filtered') expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters, ...updates })
    else expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], updates)
    wrapper.unmount()
  })

  it('keeps Excel bulk models empty until explicitly selected and sends an empty mapping to restore inheritance', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' })) })
    await flushPromises()
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual([])
    expect(wrapper.text()).not.toContain('admin.accounts.excelModelInheritanceHint')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.testMode')
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    selector.vm.$emit('update:modelValue', ['manual-excel-model'])
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { credentials: { model_mapping: { 'manual-excel-model': 'manual-excel-model' } } })
    selector.vm.$emit('update:modelValue', [])
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { credentials: { model_mapping: {} } })
    wrapper.unmount()
  })

  describe('Excel bulk capabilities', () => {
    const excel = (id: number) => ({ id, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' })
    const mountExcel = (count = 2) => mountModal({ accountIds: Array.from({ length: count }, (_, i) => i + 1),
      selectedAccounts: Array.from({ length: count }, (_, i) => excel(i + 1)), selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })

    it.each([1, 2])('starts every modification unchecked for %s Excel targets', async count => {
      const wrapper = mountExcel(count)
      await flushPromises()
      expect(wrapper.getComponent(ExcelFastBillingFields).props('modelValue')).toBeNull()
      expect(wrapper.get('[data-testid="excel-fast-billing"]').classes()).toEqual(expect.arrayContaining(['border-t', 'pt-4']))
      expect(wrapper.findAll('input[type=checkbox][id^="bulk-edit-"][id$="-enabled"]').every(input => !(input.element as HTMLInputElement).checked)).toBe(true)
      await wrapper.get('#bulk-edit-status-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ status: 'active' })
      wrapper.unmount()
    })

    it.each([null, { enabled: false, models: [] }, { enabled: true, models: [] }, { enabled: true, models: [' x ', 'x', 'y'] }])('serializes explicit Fast override %j', async config => {
      const wrapper = mountExcel()
      await wrapper.get('#bulk-edit-excel-fast-enabled').setValue(true)
      wrapper.getComponent(ExcelFastBillingFields).vm.$emit('update:modelValue', config)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ credentials: { excel_fast_billing: config === null ? null : { ...config, models: config.models.length ? ['x', 'y'] : [] } } })
      wrapper.unmount()
    })

    it('sets temporary rules and explicitly disables and clears them', async () => {
      const wrapper = mountExcel()
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      await wrapper.get('[data-testid="temp-unsched-preset-transport"]').trigger('click')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload().credentials).toEqual({ temp_unschedulable_enabled: true, temp_unschedulable_rules: [{ error_code: 0, duration_minutes: 10, keywords: ['timeout', 'connection', 'tls', 'dns', 'proxy'], description: 'admin.accounts.tempUnschedulable.presets.transportDesc', scope: 'model' }] })
      await wrapper.get('[data-testid="temp-unsched-keywords-0"]').setValue('')
      await wrapper.get('[data-testid="temp-unsched-scope-account-0"]').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload().credentials.temp_unschedulable_rules[0]).toMatchObject({ error_code: 0, keywords: [], scope: 'account' })
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ credentials: { temp_unschedulable_enabled: false, temp_unschedulable_rules: [] } })
      wrapper.unmount()
    })

    it('restores global rules with an explicit false and empty list when Excel local rules are cleared', async () => {
      const wrapper = mountExcel()
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      expect(wrapper.getComponent(TempUnschedRulesFields).props('enabled')).toBe(true)
      expect(wrapper.text()).toContain('admin.accounts.tempUnschedulable.excelClearHint')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ credentials: { temp_unschedulable_enabled: false, temp_unschedulable_rules: [] } })
      wrapper.unmount()
    })

    it('rejects enabled empty temporary rules for mixed Excel and ordinary targets', async () => {
      const wrapper = mountModal({ accountIds: [1, 2], selectedAccounts: [excel(1), { id: 2, platform: 'openai', type: 'oauth' }], selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
      await flushPromises()
      expect(wrapper.get('[data-testid="excel-temp-unsched-inheritance"]').exists()).toBe(true)
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      expect(wrapper.getComponent(TempUnschedRulesFields).props('enabled')).toBe(true)
      expect(wrapper.getComponent(TempUnschedRulesFields).props('modelValue')).toEqual([])
      expect(wrapper.text()).not.toContain('admin.accounts.tempUnschedulable.excelClearHint')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
      expect(showError).toHaveBeenCalledWith('admin.accounts.tempUnschedulable.rulesInvalid')
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ credentials: { temp_unschedulable_enabled: false, temp_unschedulable_rules: [] } })
      wrapper.unmount()
    })

    it.each(['ordinary', 'spark', 'parentless-excel'])('does not label %s bulk targets as Excel inheritors', async kind => {
      const selectedAccounts = [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth',
        ...(kind === 'spark' ? { parent_account_id: 10, upstream_protocol: 'default', quota_dimension: 'spark' } : kind === 'parentless-excel' ? { upstream_protocol: 'excel', quota_dimension: 'global' } : {}) }))
      const wrapper = mountModal({ accountIds: [1, 2], selectedAccounts, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
      await flushPromises()
      expect(wrapper.find('[data-testid="excel-temp-unsched-inheritance"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('admin.accounts.tempUnschedulable.excelClearHint')
      wrapper.unmount()
    })

    it('retains the rule draft behind the bulk modification mask and only submits it when checked', async () => {
      const wrapper = mountExcel()
      const fields = wrapper.getComponent(TempUnschedRulesFields)
      expect(wrapper.get('[data-testid="excel-temp-unsched-inheritance"]').text()).toBe('admin.accounts.tempUnschedulable.excelInheritanceHint')
      const toggle = wrapper.get<HTMLButtonElement>('[data-testid="temp-unsched-toggle"]')
      expect(toggle.element.matches(':disabled')).toBe(true)
      toggle.element.click()
      await nextTick()
      expect(fields.props('enabled')).toBe(false)
      expect(fields.emitted('update:enabled')).toBeUndefined()

      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      expect(toggle.element.matches(':disabled')).toBe(false)
      await toggle.trigger('click')
      await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
      expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-duration-0"]').element.value).toBe('30')
      await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue('429,503')
      await wrapper.get('[data-testid="temp-unsched-duration-0"]').setValue(45)
      await wrapper.get('[data-testid="temp-unsched-scope-account-0"]').setValue(true)
      await wrapper.get('[data-testid="temp-unsched-keywords-0"]').setValue('quota; exceeded')
      await wrapper.get('[data-testid="temp-unsched-description-0"]').setValue('bulk rule')
      const draft = fields.props('modelValue')

      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(false)
      expect(fields.props('enabled')).toBe(true)
      expect(fields.props('modelValue')).toEqual(draft)
      expect(fields.findAll('button, input').every(control => control.element.matches(':disabled'))).toBe(true)
      wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-scope-model-0"]').element.closest('label')!.click()
      await nextTick()
      expect(wrapper.get<HTMLInputElement>('[data-testid="temp-unsched-scope-account-0"]').element.checked).toBe(true)
      expect(fields.props('modelValue')).toEqual(draft)
      await wrapper.get('#bulk-edit-status-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ status: 'active' })

      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      expect(fields.props('modelValue')).toEqual(draft)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({
        status: 'active',
        credentials: {
          temp_unschedulable_enabled: true,
          temp_unschedulable_rules: [429, 503].map(error_code => ({
            error_code,
            duration_minutes: 45,
            keywords: ['quota', 'exceeded'],
            description: 'bulk rule',
            scope: 'account'
          }))
        }
      })
      wrapper.unmount()
    })

    it.each(['429,503', '429,', '429,nope'])('validates multi-code bulk input %s per row', async codes => {
      const wrapper = mountExcel()
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      await wrapper.get('[data-testid="temp-unsched-preset-transport"]').trigger('click')
      await wrapper.get('[data-testid="temp-unsched-preset-rateLimit"]').trigger('click')
      await wrapper.get('[data-testid="temp-unsched-error-code-1"]').setValue(codes)
      await wrapper.get('[data-testid="temp-unsched-keywords-1"]').setValue('')
      await wrapper.get('[data-testid="temp-unsched-scope-account-1"]').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      if (codes === '429,503') {
        const rules = getLastBulkUpdatePayload().credentials.temp_unschedulable_rules
        expect(rules.map((rule: any) => rule.error_code)).toEqual([0, 429, 503])
        expect(rules.slice(1)).toEqual([429, 503].map(error_code => expect.objectContaining({ error_code, keywords: [], scope: 'account', duration_minutes: 10 })))
      } else {
        expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
        expect(showError).toHaveBeenCalledWith('admin.accounts.tempUnschedulable.rulesInvalid')
      }
      wrapper.unmount()
    })

    it('rejects invalid rules and preserves explicit zero scheduling values', async () => {
      const wrapper = mountExcel()
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
      await wrapper.get('[data-testid="temp-unsched-add"]').trigger('click')
      await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue('99')
      await wrapper.get('[data-testid="temp-unsched-duration-0"]').setValue(0)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
      expect(showError).toHaveBeenCalledWith('admin.accounts.tempUnschedulable.rulesInvalid')
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(false)
      expect(wrapper.get('#bulk-edit-concurrency').attributes('min')).toBe('0')
      for (const field of ['concurrency', 'rate-multiplier', 'load-factor']) {
        await wrapper.get(`#bulk-edit-${field}-enabled`).setValue(true)
        await wrapper.get(`#bulk-edit-${field}`).setValue(0)
      }
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ concurrency: 0, rate_multiplier: 0, load_factor: 0 })
      wrapper.unmount()
    })

    it.each(['oauth', 'web', 'spark'])('uses the capability intersection with %s and discards the old draft', async kind => {
      const wrapper = mountExcel()
      await wrapper.get('#bulk-edit-excel-fast-enabled').setValue(true)
      await wrapper.get('#bulk-edit-temp-unsched-enabled').setValue(true)
      await wrapper.setProps({ selectedAccounts: [excel(1), { id: 2, platform: 'openai', type: kind === 'web' ? 'web' : 'oauth', ...(kind === 'spark' ? { parent_account_id: 10, upstream_protocol: 'default', quota_dimension: 'spark' } : {}) }] } as any)
      expect(wrapper.find('#bulk-edit-excel-fast-enabled').exists()).toBe(false)
      expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
      expect(wrapper.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(false)
      expect(wrapper.find('#bulk-edit-temp-unsched-enabled').exists()).toBe(kind !== 'spark')
      expect(wrapper.get('#bulk-edit-concurrency').attributes('min')).toBe('1')
      await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ group_ids: [] })
      wrapper.unmount()
    })

    it.each(['ACCOUNT_BULK_CAPABILITY_MISMATCH', 'ACCOUNT_NOT_FOUND', 'SPARK_SHADOW_EXTRA_INHERITED', 'SPARK_SHADOW_NO_CREDENTIALS', 'SPARK_SHADOW_PROXY_INHERITED', 'OPENAI_BULK_TARGET_INVALID'])('uses filtered preview capabilities and refreshes after %s', async reason => {
      const filters = { platform: 'openai' }
      const target = { mode: 'filtered', filters, previewCount: 100, selectedPlatforms: ['openai'], selectedTypes: ['oauth'], capabilities: getAccountEditCapabilities([excel(1)]) }
      const wrapper = mountModal({ accountIds: [], selectedAccounts: [], target })
      await wrapper.get('#bulk-edit-excel-fast-enabled').setValue(true)
      vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({ reason })
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters, credentials: { excel_fast_billing: null } })
      expect(wrapper.emitted('refreshCapabilities')).toHaveLength(1)
      expect(wrapper.find('#bulk-edit-excel-fast-enabled').exists()).toBe(false)
      await wrapper.setProps({ target: { ...target, capabilities: getAccountEditCapabilities([excel(1), { id: 2, platform: 'openai', type: 'oauth' }]) } } as any)
      await wrapper.get('#bulk-edit-status-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith({ filters, status: 'active' })
      wrapper.unmount()
    })

    it('cancels a submission when targets change during asynchronous preflight', async () => {
      let resolveRisk!: (value: any) => void
      vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockImplementationOnce(() => new Promise(resolve => { resolveRisk = resolve }))
      const wrapper = mountModal({ selectedPlatforms: ['anthropic'], selectedAccounts: [1, 2].map(id => ({ id, platform: 'anthropic', type: 'oauth' })) })
      await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
      wrapper.getComponent({ name: 'GroupSelector' }).vm.$emit('update:modelValue', [9])
      await wrapper.get('form').trigger('submit')
      await wrapper.setProps({ accountIds: [3, 4] })
      resolveRisk({ has_risk: false })
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
      wrapper.unmount()
    })
  })

  describe('Excel independent proxy', () => {
    const excel = (id: number) => ({ id, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' })
    const proxies = [{ id: 9, name: 'pool', protocol: 'pool' }, { id: 11, name: 'fixed', protocol: 'http' }]

    it.each(['excel', 'mixed'])('updates every %s target in one request and leaves unchecked proxies unchanged', async mode => {
      const wrapper = mountModal({ selectedAccounts: [mode === 'mixed' ? { id: 1, platform: 'openai', type: 'oauth' } : excel(1), excel(2)],
        selectedPlatforms: ['openai'], selectedTypes: ['oauth'], proxies })
      await flushPromises()
      expect(wrapper.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(false)
      await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { priority: 1 })
      vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
      await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { priority: 1, proxy_id: 9, proxy_pool_config: { count: 1, concurrency: 0 } })
      await wrapper.get('[data-testid="bulk-edit-proxy-pool-count"]').setValue(0)
      await wrapper.get('[data-testid="bulk-edit-proxy-pool-concurrency"]').setValue(256)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ priority: 1, proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 256 } })
      for (const target of ['11', '']) {
        await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue(target)
        await wrapper.get('form').trigger('submit')
        await flushPromises()
        expect(getLastBulkUpdatePayload()).toEqual({ priority: 1, proxy_id: Number(target), proxy_pool_config: { count: 0, concurrency: 0 } })
      }
      await wrapper.get('#bulk-edit-proxy-enabled').setValue(false)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(getLastBulkUpdatePayload()).toEqual({ priority: 1 })
      wrapper.unmount()
    })

    it.each(['spark', 'unknown', 'missing', 'filtered', 'invalid'])('strips a stale proxy draft for %s targets without dropping targets', async mode => {
      const wrapper = mountModal({ selectedAccounts: [excel(1), excel(2)], selectedPlatforms: ['openai'], selectedTypes: ['oauth'], proxies })
      await flushPromises()
      await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
      await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
      const filters = { platform: 'openai', type: 'oauth' }
      await wrapper.setProps(mode === 'filtered' ? { target: { mode: 'filtered', filters, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] } } as any
        : { selectedAccounts: mode === 'missing' ? [excel(1)] : [excel(1), { ...excel(2),
          ...(mode === 'invalid' ? { type: 'apikey' } : mode === 'spark' ? { quota_dimension: 'spark' } : { upstream_protocol: undefined }) }] } as any)
      expect(wrapper.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(true)
      expect(wrapper.get<HTMLInputElement>('#bulk-edit-priority-enabled').element.checked).toBe(false)
      await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      if (mode === 'filtered') expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters, priority: 1 })
      else expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { priority: 1 })
      wrapper.unmount()
    })

    it('retains the selected ID without clearing config if the proxy list disappears', async () => {
      const wrapper = mountModal({ selectedAccounts: [excel(1), excel(2)], selectedPlatforms: ['openai'], selectedTypes: ['oauth'], proxies })
      await flushPromises()
      await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
      await wrapper.setProps({ proxies: [] })
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { proxy_id: 9 })
      wrapper.unmount()
    })
  })

  it('excludes Excel inherited fields from mixed selection while keeping routing groups editable', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
      selectedAccounts: [
        { id: 1, platform: 'openai', type: 'oauth' },
        { id: 2, platform: 'openai', type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel' }
      ]
    })
    await flushPromises()
    expect(wrapper.get('#bulk-edit-proxy-enabled').attributes('disabled')).toBeUndefined()
    for (const field of ['concurrency', 'load-factor', 'rate-multiplier']) {
      expect(wrapper.get(`#bulk-edit-${field}-enabled`).attributes('disabled')).toBeUndefined()
    }
    expect(wrapper.get('#bulk-edit-base-url-enabled').attributes('disabled')).toBeDefined()
    expect(wrapper.get('#bulk-edit-priority-enabled').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(false)
    expect(wrapper.get('#bulk-edit-model-restriction-enabled').element.matches(':disabled')).toBe(false)
    expect(wrapper.get('#bulk-edit-header-override-enabled').element.matches(':disabled')).toBe(false)
    await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
    await wrapper.get('#bulk-edit-priority').setValue(7)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { priority: 7 })
    wrapper.unmount()
  })

  it.each(['spark', 'excel'])('filters stale inherited fields while preserving writable credentials for %s shadows', async (kind) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth' })) })
    await flushPromises()
    for (const field of ['proxy', 'custom-error-codes', 'openai-passthrough', 'openai-compact-mode', 'model-restriction', 'openai-compact-model-mapping', 'header-override']) {
      await wrapper.get(`#bulk-edit-${field}-enabled`).setValue(true)
    }
    if (kind === 'excel') {
      for (const field of ['concurrency', 'load-factor', 'priority', 'rate-multiplier', 'openai-long-context-billing', 'base-url']) {
        await wrapper.get(`#bulk-edit-${field}-enabled`).setValue(true)
      }
      await wrapper.get('#bulk-edit-base-url').setValue('invalid-url')
      await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    }
    await wrapper.get('#bulk-edit-header-override-body > button').trigger('click')
    wrapper.getComponent({ name: 'HeaderOverrideEditor' }).vm.$emit('update:rows', [{ name: 'X-Shadow', value: 'own' }])
    await wrapper.setProps({ selectedAccounts: [1, 2].map(id => ({
      id, platform: 'openai', type: 'oauth', parent_account_id: 10,
      upstream_protocol: kind === 'excel' ? 'excel' as const : undefined
    })) })
    await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ group_ids: [] })
    if (kind === 'excel') {
      for (const selector of ['#bulk-edit-openai-compact-section', '#bulk-edit-openai-long-context-billing-enabled', '[data-testid="bulk-shadow-extra-settings"]']) {
        expect(wrapper.find(selector).exists()).toBe(false)
      }
    }
    wrapper.unmount()
  })

  describe.each(['spark', 'excel'])('%s shadow header overrides', (kind) => {
    const shadow = (id: number) => ({
      id, platform: 'openai', type: 'oauth', parent_account_id: 10,
      upstream_protocol: kind === 'excel' ? 'excel' : undefined,
      quota_dimension: kind === 'excel' ? 'global' : 'spark',
      credentials: { access_token: 'parent-token', header_override_enabled: true, header_overrides: { 'x-old': 'old' } },
      extra: { quota_limit: 100 }
    })

    it.each(['single', 'multiple', 'mixed', 'filtered'])('saves and disables independent headers for %s targets', async (mode) => {
      const selectedAccounts = mode === 'single' ? [shadow(1)] : mode === 'mixed'
        ? [{ id: 10, platform: 'openai', type: 'oauth' }, shadow(1)]
        : [shadow(1), shadow(2)]
      const ids = selectedAccounts.map(account => account.id)
      const filters = { platform: 'openai', type: 'oauth', quota_dimension: shadow(1).quota_dimension }
      const wrapper = mountModal({
        accountIds: ids, selectedAccounts, selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
        ...(mode === 'filtered' ? { target: { mode, filters, selectedPlatforms: ['openai'], selectedTypes: ['oauth'], previewCount: 20 } } : {})
      })
      await flushPromises()
      expect(wrapper.find('[data-testid="bulk-shadow-inheritance-hint"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('admin.accounts.shadowBulkInheritedHint')
      expect(wrapper.get('#bulk-edit-header-override-enabled').element.matches(':disabled')).toBe(false)
      expect(wrapper.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(kind !== 'excel' || mode === 'filtered')
      for (const selector of ['#bulk-edit-base-url-enabled', '#bulk-edit-custom-error-codes-enabled', '#bulk-edit-openai-passthrough-enabled', '#bulk-edit-openai-compact-mode-enabled']) {
        if (selector === '#bulk-edit-openai-compact-mode-enabled' || (kind === 'excel' && (mode === 'single' || mode === 'multiple'))) expect(wrapper.find(selector).exists()).toBe(false)
        else expect(wrapper.get(selector).element.matches(':disabled')).toBe(true)
      }
      const submit = async (updates: Record<string, unknown>) => {
        vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
        await wrapper.get('form').trigger('submit')
        await flushPromises()
        expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
        if (mode === 'filtered') {
          expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters, ...updates })
        } else {
          expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith(ids, updates)
        }
      }

      // An untouched override must not clear any selected account's settings.
      await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
      await submit({ group_ids: [] })
      await wrapper.get('#bulk-edit-groups-enabled').setValue(false)
      await wrapper.get('#bulk-edit-header-override-enabled').setValue(true)
      await wrapper.get('#bulk-edit-header-override-body > button').trigger('click')
      const editor = wrapper.getComponent({ name: 'HeaderOverrideEditor' })
      expect(editor.props('rows')).toEqual([])
      editor.vm.$emit('update:rows', [
        { name: ' X-Shadow ', value: ' own-value ' },
        { name: 'X-Custom-Header: Model-A ', value: ' state ' },
        { name: 'X-Remove', value: '' }
      ])
      await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
      wrapper.getComponent(ModelWhitelistSelector).vm.$emit('update:modelValue', ['shadow-model'])
      const mappings = { model_mapping: { 'shadow-model': 'shadow-model' } }
      await submit({ credentials: {
        ...mappings, header_override_enabled: true,
        header_overrides: { 'x-shadow': 'own-value', 'x-custom-header:Model-A': 'state', 'x-remove': '' }
      } })
      await wrapper.get('#bulk-edit-header-override-body > button').trigger('click')
      await submit({ credentials: { ...mappings, header_override_enabled: false, header_overrides: {} } })
      wrapper.unmount()
    })

    it.each([
      { rows: [], error: 'bulkEmptyRows' },
      { rows: [{ name: 'Invalid Header Name', value: 'value' }], error: 'invalidName' },
      { rows: [{ name: 'Authorization', value: 'secret' }], error: 'blockedName' },
      { rows: [{ name: 'X-Shadow', value: 'bad\r\nvalue' }], error: 'invalidValue' }
    ])('rejects invalid bulk overrides: $error', async ({ rows, error }) => {
      const wrapper = mountModal({
        selectedAccounts: [shadow(1), shadow(2)], selectedPlatforms: ['openai'], selectedTypes: ['oauth']
      })
      await flushPromises()
      await wrapper.get('#bulk-edit-header-override-enabled').setValue(true)
      await wrapper.get('#bulk-edit-header-override-body > button').trigger('click')
      wrapper.getComponent({ name: 'HeaderOverrideEditor' }).vm.$emit('update:rows', rows)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
      expect(showError).toHaveBeenCalledWith(`admin.accounts.headerOverride.${error}`)
      wrapper.unmount()
    })
  })

  it.each([
    { platforms: ['openai'], types: ['setup-token'] },
    { platforms: ['openai', 'anthropic'], types: ['oauth'] },
    { platforms: ['openai'], types: ['oauth', 'setup-token'] }
  ])('drops header overrides after targets lose eligibility: $platforms / $types', async ({ platforms, types }) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    await flushPromises()
    await wrapper.get('#bulk-edit-header-override-enabled').setValue(true)
    await wrapper.get('#bulk-edit-header-override-body > button').trigger('click')
    wrapper.getComponent({ name: 'HeaderOverrideEditor' }).vm.$emit('update:rows', [{ name: 'X-Shadow', value: 'own' }])
    await wrapper.setProps({ target: { mode: 'filtered', filters: {}, selectedPlatforms: platforms, selectedTypes: types } } as any)
    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(false)
    await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters: {}, group_ids: [] })
    wrapper.unmount()
  })

  it('preserves Spark and ordinary account resource edits with an omitted protocol', async () => {
    const wrapper = mountModal({ selectedAccounts: [
      { id: 1, platform: 'openai', type: 'oauth' },
      { id: 2, platform: 'openai', type: 'oauth', parent_account_id: 1 }
    ] })
    await flushPromises()
    expect(wrapper.get('#bulk-edit-proxy-enabled').attributes('disabled')).toBeDefined()
    expect(wrapper.get('#bulk-edit-concurrency-enabled').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('#bulk-edit-rate-multiplier-enabled').attributes('disabled')).toBeUndefined()
    await wrapper.get('#bulk-edit-concurrency-enabled').setValue(true)
    await wrapper.get('#bulk-edit-concurrency').setValue(5)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ concurrency: 5 })
    wrapper.unmount()
  })

  it.each(['mixed', 'filtered'])('ignores stale inherited settings after switching to %s targets', async (mode) => {
    const parents = [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth' }))
    const wrapper = mountModal({ selectedAccounts: parents, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    await flushPromises()
    for (const field of ['priority', 'openai-long-context-billing']) await wrapper.get(`#bulk-edit-${field}-enabled`).setValue(true)
    await wrapper.setProps({ selectedAccounts: parents.map(account => account.id === 2 || mode === 'filtered'
      ? { ...account, parent_account_id: 10, upstream_protocol: 'excel' as const } : account),
      ...(mode === 'filtered' ? { target: { mode: 'filtered' as const, filters: { platform: 'openai' as const }, selectedPlatforms: ['openai'], selectedTypes: ['oauth'], previewCount: 10 } } : {}) })
    expect(wrapper.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(mode === 'filtered')
    expect(wrapper.get('#bulk-edit-concurrency-enabled').attributes('disabled')).toBeUndefined()
    await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const updates = { priority: 1 }
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    if (mode === 'filtered') expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters: { platform: 'openai' }, ...updates })
    else expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], updates)
    expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('bulk updates only the selected lm-detector policy field', async () => {
    const wrapper = mountModal({ selectedAccounts: [{ id: 1, platform: 'anthropic', type: 'setup-token' }, { id: 2, platform: 'gemini', type: 'service_account' }], selectedPlatforms: ['anthropic', 'gemini'], selectedTypes: ['setup-token', 'service_account'] })
    try {
      await flushPromises()
      await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'disabled')
      await flushPromises()
      await wrapper.get('form').trigger('submit'); await flushPromises()
      const key = 'intelligence_detection_lm_detector_config'
      expect(getLastBulkUpdatePayload()).toEqual({ extra: { [key]: { mode: 'disabled' } } })
    } finally { wrapper.unmount() }
  })

  it.each(['inherit', 'enabled', 'disabled'])('sends fingerprint mode %s only when selected', async mode => {
    const wrapper = mountModal({ selectedAccounts: [{ id: 1, platform: 'anthropic', type: 'setup-token' }, { id: 2, platform: 'gemini', type: 'service_account' }], selectedPlatforms: ['anthropic', 'gemini'], selectedTypes: ['setup-token', 'service_account'] })
    await flushPromises()
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', mode)
    await flushPromises()
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { intelligence_detection_lm_detector_config: { mode, ...(mode === 'inherit' ? { rules: null } : mode === 'enabled' ? { rules: [{ model: 'global-model', mode: 'enable' }] } : {}) } } })
    wrapper.unmount()
  })

  it.each(['ordinary', 'excel-mixed'])('clears overrides by selecting update with default inheritance for %s targets', async kind => {
    const selectedAccounts = [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth', ...(kind === 'excel-mixed' && id === 1 ? { parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' } : {}), extra: { intelligence_detection_lm_detector_config: { mode: 'enabled', rules: [{ model: `old-${id}`, mode: 'enable' }] } } }))
    const wrapper = mountModal({ selectedAccounts, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    await flushPromises()
    const header = wrapper.get('[data-testid="intelligence-batch-header"]')
    expect(header.classes()).toEqual(expect.arrayContaining(['items-center', 'justify-between']))
    expect(header.get('label').attributes('for')).toBe(header.get('input').attributes('id'))
    expect(wrapper.find('[data-testid="intelligence-model-source"]').exists()).toBe(false)
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { intelligence_detection_lm_detector_config: { mode: 'inherit', rules: null } } })
    await wrapper.get('[data-testid="update-intelligence"]').setValue(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ status: 'active' })
    await wrapper.setProps({ show: false }); await wrapper.setProps({ show: true }); await flushPromises()
    expect(wrapper.get('[data-testid="update-intelligence"]').element.matches(':checked')).toBe(false)
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { intelligence_detection_lm_detector_config: { mode: 'inherit', rules: null } } })
    wrapper.unmount()
  })

  it('copies global rules and adds only selected-account model candidates', async () => {
    const wrapper = mountModal({ selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth' })) })
    await flushPromises()
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'enabled')
    await flushPromises()
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1, 2])
    const input = wrapper.get('[data-testid="intelligence-model-tags"] input')
    await input.setValue(' replacement ')
    await input.trigger('keydown', { key: 'Enter' })
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { intelligence_detection_lm_detector_config: { mode: 'enabled', rules: [{ model: 'global-model', mode: 'enable' }, { model: 'replacement', mode: 'observe' }] } } })
    wrapper.unmount()
  })

  it.each(['failed', 'pending'])('blocks selected intelligence updates while settings are %s and allows recovery', async state => {
    let resolveSettings!: (value: Awaited<ReturnType<typeof getOpenAISettings>>) => void
    if (state === 'failed') vi.mocked(getOpenAISettings).mockRejectedValue(new Error('offline'))
    else vi.mocked(getOpenAISettings).mockReturnValue(new Promise(resolve => { resolveSettings = resolve }))
    const wrapper = mountModal({ selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth', extra: { intelligence_detection_lm_detector_config: { mode: 'enabled', rules: [{ model: `saved-${id}`, mode: 'enable' }] } } })) })
    await flushPromises()
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.accounts.intelligence.unavailable')
    await wrapper.get('[data-testid="update-intelligence"]').setValue(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ status: 'active' })
    await wrapper.get('#bulk-edit-status-enabled').setValue(false)
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    const settings = { openai_intelligence_detection: { engine: 'lm-detector', rules: [{ model: 'global', mode: 'enable' }] } } as Awaited<ReturnType<typeof getOpenAISettings>>
    if (state === 'failed') {
      vi.mocked(getOpenAISettings).mockResolvedValue(settings)
      await wrapper.get('[data-testid="intelligence-account-settings"] button').trigger('click')
    } else resolveSettings(settings)
    await flushPromises()
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(2)
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { intelligence_detection_lm_detector_config: { mode: 'inherit', rules: null } } })
    wrapper.unmount()
  })

  it('rejects enabling an empty global rule list', async () => {
    vi.mocked(getOpenAISettings).mockResolvedValue({ openai_intelligence_detection: { engine: 'lm-detector', rules: [] } } as Awaited<ReturnType<typeof getOpenAISettings>>)
    const wrapper = mountModal({ selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth' })) })
    await flushPromises()
    await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
    wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'enabled')
    await flushPromises()
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.settings.openaiIntelligenceDetection.invalidRules')
    wrapper.unmount()
  })

  describe('Excel fingerprint policy', () => {
    const excel = (id: number) => ({ id, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' })

    it.each(['excel', 'oauth', 'web'].flatMap(kind => ['inherit', 'enabled', 'disabled'].map(mode => ({ kind, mode }))))('saves mode $mode for Excel mixed with $kind targets', async ({ kind, mode }) => {
      const selectedAccounts = [excel(1), kind === 'excel' ? { ...excel(2), quota_dimension: undefined } : { id: 2, platform: 'openai', type: kind }]
      const wrapper = mountModal({ selectedAccounts, selectedPlatforms: ['openai'], selectedTypes: [...new Set(selectedAccounts.map(account => account.type))] })
      await flushPromises()
      expect(wrapper.get('[data-testid="update-intelligence"]').element.matches(':checked')).toBe(false)
      await wrapper.get('#bulk-edit-status-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { status: 'active' })
      await wrapper.get('#bulk-edit-status-enabled').setValue(false)
      await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', mode)
      await flushPromises()
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { extra: { intelligence_detection_lm_detector_config: { mode, ...(mode === 'inherit' ? { rules: null } : mode === 'enabled' ? { rules: [{ model: 'global-model', mode: 'enable' }] } : {}) } } })
      wrapper.unmount()
    })

    it('keeps fingerprint editing available and resets its draft when switching to API key targets', async () => {
      const wrapper = mountModal({ selectedAccounts: [excel(1), excel(2)], selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
      await flushPromises()
      await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'enabled')
      await flushPromises()
      await wrapper.setProps({ selectedAccounts: [excel(1), { id: 2, platform: 'openai', type: 'apikey' }], selectedTypes: ['oauth', 'apikey'] })
      await flushPromises()
      expect(wrapper.get('[data-testid="update-intelligence"]').element.matches(':checked')).toBe(false)
      expect(wrapper.getComponent('[data-testid="intelligence-account-mode"]').props('modelValue')).toBe('inherit')
      await wrapper.get('#bulk-edit-status-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { status: 'active' })
      await wrapper.get('#bulk-edit-status-enabled').setValue(false)
      await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'enabled')
      await flushPromises()
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { extra: { intelligence_detection_lm_detector_config: { mode: 'enabled', rules: [{ model: 'global-model', mode: 'enable' }] } } })
      wrapper.unmount()
    })

    it.each(['spark', 'filtered'])('applies detection policy to resolved %s targets', async kind => {
      const selectedAccounts = [excel(1), excel(2)]
      const wrapper = mountModal({ selectedAccounts, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
      await flushPromises()
      await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'enabled')
      await flushPromises()
      const filters = { platform: 'openai', type: 'oauth' }
      await wrapper.setProps(kind === 'filtered'
        ? { target: { mode: 'filtered', filters, selectedPlatforms: ['openai'], selectedTypes: ['oauth'], capabilities: getAccountEditCapabilities(selectedAccounts) } } as any
        : { selectedAccounts: [excel(1), { ...excel(2), upstream_protocol: 'default', quota_dimension: 'spark' }] } as any)
      expect(wrapper.find('[data-testid="update-intelligence"]').exists()).toBe(kind === 'spark')
      expect(wrapper.find('[data-testid="intelligence-account-mode"]').exists()).toBe(kind === 'spark')
      await wrapper.get('#bulk-edit-status-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      if (kind === 'filtered') expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters, status: 'active' })
      else expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { status: 'active' })
      wrapper.unmount()
    })
  })

  it('omits extra when State is never selected for update', async () => {
    const wrapper = mountModal({ selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth' })) })
    await flushPromises()
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ status: 'active' })
    wrapper.unmount()
  })

  it('批量选择代理池时提交每 IP 并发配置', async () => {
    const wrapper = mountModal({
      proxies: [{ id: 9, name: 'pool', protocol: 'pool' }]
    })

    await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
    await nextTick()
    await wrapper.get('[data-testid="bulk-edit-proxy-pool-count"]').setValue(3)
    await wrapper.get('[data-testid="bulk-edit-proxy-pool-concurrency"]').setValue(0)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      proxy_id: 9,
      proxy_pool_config: { count: 3, concurrency: 0 }
    })
  })

  it('批量切换到非代理池时显式清理代理池配置', async () => {
    const wrapper = mountModal({
      proxies: [
        { id: 9, name: 'pool', protocol: 'pool' },
        { id: 10, name: 'http', protocol: 'http' }
      ]
    })

    await wrapper.get('#bulk-edit-proxy-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('9')
    await nextTick()
    await wrapper.get('[data-testid="bulk-proxy-selector"]').setValue('10')
    await nextTick()
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      proxy_id: 10,
      proxy_pool_config: { count: 0, concurrency: 0 }
    })
  })

  it('批量修改倍率时提示自动同步账号需要先关闭同步', async () => {
    const wrapper = mountModal()

    expect(wrapper.find('[data-testid="bulk-rate-sync-warning"]').exists()).toBe(false)
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)

    expect(wrapper.get('[data-testid="bulk-rate-sync-warning"]').text()).toContain(
      'admin.accounts.bulkEdit.rateSyncWarning'
    )
  })

  it('后端拒绝修改同步账号倍率时展示专用错误', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({
      status: 409,
      reason: 'UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT',
      metadata: { count: '2' },
      message: 'conflict'
    })
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.rateSyncConflict')
  })

  it.each(['oauth', 'web', 'setup-token'])('OpenAI %s 批量候选使用实际账号目录并保留手动选择', async (type) => {
    let resolveCatalog!: (value: any) => void
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockImplementationOnce(() => new Promise(resolve => { resolveCatalog = resolve }))
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: [type],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type, credentials: {}, extra: {} }))
    })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    expect(selector.props('availableModels')).toEqual([])
    selector.vm.$emit('update:modelValue', ['manual-model'])
    await nextTick()
    resolveCatalog({ models: [{ id: ' image-alias ' }, { id: 'gpt-image-2' }, { id: 'image-alias' }] })
    await flushPromises()
    expect(adminAPI.settings.getOpenAISettings).not.toHaveBeenCalled()
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1, 2])
    expect(selector.props('availableModels')).toEqual(['image-alias', 'gpt-image-2'])
    expect(selector.props('modelValue')).toEqual(['manual-model'])
    wrapper.unmount()
  })

  it.each(['setup-token', 'web'])('OpenAI %s 实际目录失败时保留空候选和已有值', async (type) => {
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: [type] })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['saved-model'])
    await flushPromises()
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual(['saved-model'])
    expect(adminAPI.settings.getOpenAISettings).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('筛选模式先解析实际账号再加载账号目录', async () => {
    const filters = { platform: 'openai', type: 'web' }
    const wrapper = mountModal({ accountIds: [], target: {
      mode: 'filtered', filters, selectedPlatforms: ['openai'], selectedTypes: ['web'],
      capabilities: getAccountEditCapabilities([{ id: 7, platform: 'openai', type: 'web', credentials: {}, extra: {} }])
    } })
    await flushPromises()
    expect(adminAPI.accounts.resolveBulkUpdateTargets).toHaveBeenCalledWith(filters)
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([7, 8])
    expect(wrapper.getComponent(ModelWhitelistSelector).props('availableModels')).toEqual(['replacement'])
    wrapper.unmount()
  })

  it('混合 Web/OAuth 目标仅使用批量 API 的共同目录生成预设', async () => {
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockResolvedValue({ models: [{ id: 'common-image-alias' }] } as any)
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['oauth', 'web'],
      selectedAccounts: [{ id: 1, platform: 'openai', type: 'oauth' }, { id: 2, platform: 'openai', type: 'web' }]
    })
    await flushPromises()
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    expect(selector.props('accountType')).toBeNull()
    expect(selector.props('availableModels')).toEqual(['common-image-alias'])
    expect(adminAPI.settings.getOpenAISettings).not.toHaveBeenCalled()
    expect(adminAPI.accounts.getBatchAvailableModels).toHaveBeenCalledWith([1, 2])
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    expect(wrapper.findAll('button').some(button => button.text().includes('GPT-5'))).toBe(false)
    await wrapper.findAll('button').find(button => button.text() === '+ common-image-alias')!.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().credentials.model_mapping).toEqual({ 'common-image-alias': 'common-image-alias' })
    wrapper.unmount()
  })

  it.each(['empty', 'failure'])('批量目录 %s 时保持空候选和已有选择', async (result) => {
    if (result === 'failure') vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockRejectedValueOnce(new Error('unavailable'))
    else vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockResolvedValueOnce({ models: [] } as any)
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    const selector = wrapper.getComponent(ModelWhitelistSelector)
    selector.vm.$emit('update:modelValue', ['manual-model'])
    await flushPromises()
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual(['manual-model'])
    wrapper.unmount()
  })

  it('批量关闭后忽略晚到的目录响应', async () => {
    let resolveCatalog!: (value: any) => void
    vi.mocked(adminAPI.accounts.getBatchAvailableModels).mockImplementationOnce(() => new Promise(resolve => { resolveCatalog = resolve }))
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['web'] })
    await wrapper.setProps({ show: false })
    resolveCatalog({ models: [{ id: 'stale' }] })
    await flushPromises()
    expect(wrapper.getComponent(ModelWhitelistSelector).props('availableModels')).toEqual([])
    wrapper.unmount()
  })

  it('OpenAI OAuth 批量编辑关键选项顺序应跟最终模板一致', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expectElementsInDomOrder(wrapper, [
      '#bulk-edit-openai-passthrough-enabled',
      '#bulk-edit-openai-flatten-namespaces-enabled',
      '#bulk-edit-openai-ws-mode-enabled',
      '#bulk-edit-openai-images-backend-enabled',
      '#bulk-edit-openai-codex-cli-only-enabled',
      '#bulk-edit-openai-compact-mode-enabled'
    ])
  })

  it('OpenAI API Key 批量编辑关键选项顺序应跟最终模板一致', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expectElementsInDomOrder(wrapper, [
      '#bulk-edit-base-url-enabled',
      '#bulk-edit-openai-passthrough-enabled',
      '#bulk-edit-openai-apikey-ws-mode-enabled',
      '#bulk-edit-upstream-billing-auto-probe-enabled',
      '#bulk-edit-openai-compact-mode-enabled'
    ])
  })

  it('antigravity 白名单使用配置的 Gemini 图片目录', async () => {
    vi.mocked(getGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['gemini-3.1-flash-image', 'gemini-2.5-flash-image'], antigravity_hidden_quota_windows: []
    })
    const wrapper = mountModal()
    await flushPromises()
    const selector = wrapper.findComponent(ModelWhitelistSelector)
    expect(selector.exists()).toBe(true)

    await selector.find('div.cursor-pointer').trigger('click')

    expect(wrapper.text()).toContain('gemini-3.1-flash-image')
    expect(wrapper.text()).toContain('gemini-2.5-flash-image')
    expect(wrapper.text()).not.toContain('gpt-5.3-codex')
  })

  it('antigravity 映射预设使用配置图片模型的 identity mapping', async () => {
    vi.mocked(getGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['gemini-3.1-flash-image', 'gemini-3-pro-image'], antigravity_hidden_quota_windows: []
    })
    const wrapper = mountModal()
    await flushPromises()

    const mappingTab = wrapper.findAll('button').find((btn) => btn.text().includes('admin.accounts.modelMapping'))
    expect(mappingTab).toBeTruthy()
    await mappingTab!.trigger('click')

    expect(wrapper.text()).toContain('+ gemini-3.1-flash-image')
    expect(wrapper.text()).toContain('+ gemini-3-pro-image')
    expect(wrapper.text()).not.toContain('GPT-5.3 Codex Spark')
  })

  it('仅勾选模型限制且白名单留空时，应提交空 model_mapping 以支持所有模型', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        model_mapping: {}
      }
    })
  })

  it('全部目标为 Grok OAuth 时，官方主机 base_url 作为手动端点切换正常提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-base-url-enabled').setValue(true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://api.x.ai/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://api.x.ai/v1'
      }
    })
  })

  it('所选全为 grok 时展示快捷端点，点击后填入并自动勾选 base_url', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    const presets = wrapper.findAll('[data-testid="grok-base-url-preset"]')
    expect(presets.length).toBe(5)

    // 第三个预设为区域 API (us-east-1.api.x.ai/v1)
    await presets[2].trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://us-east-1.api.x.ai/v1'
      }
    })
  })

  it('所选含非 grok 平台时不展示快捷端点', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok', 'anthropic'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.findAll('[data-testid="grok-base-url-preset"]').length).toBe(0)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'])('全部目标为 %s API Key 时展示请求头覆写', (platform) => {
    const wrapper = mountModal({
      selectedPlatforms: [platform],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(true)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'])('目标为 %s OAuth 时不展示请求头覆写', (platform) => {
    const wrapper = mountModal({
      selectedPlatforms: [platform],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(false)
  })

  it('全部目标为 Grok OAuth 时，第三方 base_url 正常提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-base-url-enabled').setValue(true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://relay.example.com/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://relay.example.com/v1'
      }
    })
  })

  it('混合类型选择（含 apikey）时官方主机 base_url 不拦截', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['apikey', 'oauth']
    })

    await wrapper.get('#bulk-edit-base-url-enabled').setValue(true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://api.x.ai/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://api.x.ai/v1'
      }
    })
  })

  it.each(['oauth', 'apikey'])('OpenAI %s 仅开启自动透传时保留原有模型筛选设置', async (type) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: [type]
    })

    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑可开启 namespace 摊平兼容开关', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-flatten-namespaces-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-flatten-namespaces-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_responses_flatten_namespaces: true
      }
    })
  })

  it('namespace 摊平开关不对 setup-token 等非严格 OAuth 选择展示', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'setup-token']
    })

    expect(wrapper.find('#bulk-edit-openai-flatten-namespaces-enabled').exists()).toBe(false)
  })

  it('OpenAI OAuth 批量编辑应显示 ctx_pool 选项并提交 OAuth 专属 WS mode 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-ws-mode-enabled').setValue(true)
    const wsModeSelect = wrapper.get('[data-testid="bulk-edit-openai-ws-mode-select"]')
    expect(wsModeSelect.html()).toContain('value="ctx_pool"')
    await wsModeSelect.setValue('ctx_pool')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_responses_websockets_v2_mode: 'ctx_pool',
        openai_oauth_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑应提交 OAuth 专属 WS mode 字段（含 http_bridge）', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-ws-mode-enabled').setValue(true)
    const wsModeSelect = wrapper.get('[data-testid="bulk-edit-openai-ws-mode-select"]')
    expect(wsModeSelect.html()).toContain('value="http_bridge"')
    await wsModeSelect.setValue('http_bridge')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_responses_websockets_v2_mode: 'http_bridge',
        openai_oauth_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑可开启 Web Backend 调度', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(true)
    await wrapper.get('#bulk-edit-openai-images-backend-enabled').setValue(true)
    await wrapper.get('[aria-label="admin.accounts.openai.imagesBackend"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_web_backend_enabled: true
      }
    })
    expect(adminAPI.accounts.bulkUpdate.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })

  it('OpenAI OAuth 批量编辑可显式关闭 Web Backend 调度', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-images-backend-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_web_backend_enabled: false
      }
    })
    expect(adminAPI.accounts.bulkUpdate.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })

  it('OpenAI API Key 批量编辑仅显示 API Key WS 与上游探测，不显示 OAuth Web/Codex 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-codex-cli-only-enabled').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.imagesBackend')
  })

  it('OpenAI Setup Token 复用 OAuth WS，但不显示仅 OAuth 可用的 Web Backend/Codex 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['setup-token']
    })

    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-codex-cli-only-enabled').exists()).toBe(false)
  })

  it('OpenAI FireFly 批量编辑可提交匿名凭证数量', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    expect(wrapper.text()).toContain('admin.accounts.firefly.anonymousCredentialCount')
    await wrapper.get('#bulk-edit-firefly-anonymous-credential-count-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-firefly-anonymous-credential-count"]').setValue(24)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        anonymous_credential_count: 24
      }
    })
  })

  it('OpenAI FireFly 批量编辑拒绝非法匿名凭证数量', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    await wrapper.get('#bulk-edit-firefly-anonymous-credential-count-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-firefly-anonymous-credential-count"]').setValue(129)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('OpenAI FireFly 批量目标仅显示匿名凭证数量，不显示 OAuth/API Key/Web/Compact 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    expect(wrapper.find('#bulk-edit-firefly-anonymous-credential-count-enabled').exists()).toBe(true)
    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-images-backend-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-codex-cli-only-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
  })

  it('OpenAI OAuth 批量编辑应提交 codex_cli_only 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-cli-only-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true
      }
    })
  })

  it('OpenAI OAuth 批量关闭指纹时应显式提交 off 覆盖旧配置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-codex-fingerprint-mode-select"]').setValue('session')
    await wrapper.get('[data-testid="bulk-codex-fingerprint-mode-select"]').setValue('off')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'off'
      }
    })
  })

  it('OpenAI OAuth 批量编辑应提交 codex_cli_only_allow_app_server 字段（需同时开启父开关）', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 子开关从属于 codex_cli_only：必须同时批量开启父开关才写入
    await wrapper.get('#bulk-edit-openai-codex-cli-only-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-openai-codex-app-server-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-app-server-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true,
        codex_cli_only_allow_app_server: true
      }
    })
  })

  it('未同时开启父开关时不应写入 codex_cli_only_allow_app_server', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 仅开启子开关、不批量设置父开关 codex_cli_only：不应写入孤立字段，也不应调用接口
    await wrapper.get('#bulk-edit-openai-codex-app-server-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-app-server-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('OpenAI API Key 批量编辑应提交 API Key 专属 WS mode 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-apikey-ws-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-apikey-ws-mode-select"]').setValue('ctx_pool')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_apikey_responses_websockets_v2_mode: 'ctx_pool',
        openai_apikey_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI 支持类型展示长上下文设置，混合平台隐藏全部新增设置', () => {
    for (const selectedTypes of [['oauth'], ['setup-token'], ['apikey'], ['oauth', 'setup-token', 'apikey']]) {
      const wrapper = mountModal({
        selectedPlatforms: ['openai'],
        selectedTypes
      })
      expect(wrapper.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(true)
      wrapper.unmount()
    }

    const mixed = mountModal({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['apikey']
    })
    expect(mixed.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(false)
    expect(mixed.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(false)
    expect(mixed.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(false)
  })

  it('端点能力与 Responses 路由仅对全部 OpenAI API Key 目标展示', () => {
    const apiKey = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    expect(apiKey.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(true)
    expect(apiKey.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(true)
    apiKey.unmount()

    const oauth = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    expect(oauth.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(false)
    expect(oauth.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(false)
  })

  it.each(['on', 'off'])('文本转图片批量开关：%s 显式提交布尔值', async (value) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const apply = wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(apply.attributes('role')).toBe('switch')
    expect(toggle.attributes('role')).toBe('switch')
    expect(toggle.element.parentElement?.lastElementChild).toBe(toggle.element)
    expect(apply.attributes('aria-checked')).toBe('false')
    expect(toggle.attributes('disabled')).toBeDefined()
    await apply.trigger('click')
    if (value === 'on') await toggle.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_images_edits_text_as_image: value === 'on' }
    })
  })

  it.each([
    { caps: ['seedream'], mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: { ' SEEDREAM ': true, images_edits: false }, mode: 'auto', supported: false, eligible: true },
    { caps: { seedream: false }, mode: 'auto', supported: true, eligible: false },
    { caps: ['seedance'], mode: 'auto', supported: true, eligible: false },
    { caps: ['images_edits'], mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: ['chat_completions'], mode: 'auto', supported: undefined, eligible: true },
    { caps: ['chat_completions', 'images_edits'], mode: 'auto', supported: false, eligible: true },
    { caps: ['embeddings'], mode: 'auto', supported: true, eligible: false },
    { caps: ['chat_completions'], mode: 'auto', supported: false, eligible: false },
    { caps: ['chat_completions'], mode: 'force_responses', supported: false, eligible: true },
    { caps: ['chat_completions'], mode: 'force_chat_completions', supported: true, eligible: false },
    { caps: null, mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: { images_edits: false }, mode: 'auto', supported: true, eligible: false },
  ])('批量 keep 能力使用已选账号实际配置：%j', async ({ caps, mode, supported, eligible }) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey',
        credentials: { openai_capabilities: caps },
        extra: { openai_responses_mode: mode, openai_responses_supported: supported } }))
    })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    expect(wrapper.find('[data-testid="text-as-image-unavailable"]').exists()).toBe(!eligible)
    await toggle.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: { openai_images_edits_text_as_image: eligible } })
    wrapper.unmount()
  })

  it('所有已选目标都必须支持最终转换配置，资格变化保留开关值', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [
        { id: 1, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['chat_completions', 'images_edits'] }, extra: {} },
        { id: 2, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['chat_completions'] }, extra: { openai_responses_supported: false } },
      ]
    })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('disabled')).toBeUndefined()
    await toggle.trigger('click')
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_chat_completions')
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ extra: {
      openai_responses_mode: 'force_responses', openai_images_edits_text_as_image: true
    } })
  })

  it.each([false, true])('本次能力替换优先于现有 Edits，文本开关应用=%s', async (apply) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey',
        credentials: { openai_capabilities: ['images_edits'] }, extra: { openai_images_edits_text_as_image: true } }))
    })
    if (apply) {
      await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
      await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    }
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({
      credentials: { openai_capabilities: ['embeddings'] },
      extra: { openai_responses_mode: null }
    })
  })

  it('恢复默认能力的最终 patch 可以为原本不适用的目标开启转换', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [1, 2].map(id => ({ id, platform: 'openai', type: 'apikey',
        credentials: { openai_capabilities: ['embeddings'] }, extra: { openai_responses_supported: false } }))
    })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload()).toEqual({ credentials: { openai_capabilities: ['chat_completions', 'embeddings', 'images_generations', 'images_edits'] }, extra: { openai_images_edits_text_as_image: true } })
  })

  it('取消应用保留 keep，不把开关值写入其他修改', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const apply = wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]')
    await apply.trigger('click')
    await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    await apply.trigger('click')
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it('已选目标配置不完整时仅允许能保证资格的能力修改开启转换', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'], selectedAccounts: [] })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    expect(toggle.attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').setValue(false)
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('disabled')).toBeUndefined()
  })

  it('筛选目标未知时显示服务端校验提示并拒绝已知不适用的最终能力', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      target: { mode: 'filtered', filters: { platform: 'openai', type: 'apikey' }, previewCount: 10 } })
    expect(wrapper.text()).toContain('admin.accounts.openai.textAsImageServerValidation')
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get('[data-testid="bulk-edit-text-as-image"]').trigger('click')
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('aria-checked')).toBe('true')
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('disabled')).toBeDefined()
  })

  it('文本转图片保持不变与重开默认不触发保存', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const selector = '[data-testid="bulk-edit-text-as-image"]'
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').attributes('aria-checked')).toBe('false')
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('false')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it.each([
    { selectedPlatforms: ['openai'], selectedTypes: ['oauth'] },
    { selectedPlatforms: ['openai'], selectedTypes: ['apikey', 'oauth'] },
    { selectedPlatforms: ['openai', 'anthropic'], selectedTypes: ['apikey'] },
  ])('切换不适用目标后隐藏文本转图片且不提交残留设置：%j', async (targets) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    const selector = '[data-testid="bulk-edit-text-as-image"]'
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps(targets)
    expect(wrapper.find(selector).exists()).toBe(false)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()

    // Other edits may still be saved, but must not carry the hidden opt-in.
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls[0]?.[1]
    expect(payload?.extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it('长上下文设置独立启用并提交布尔值', async () => {
    const enabledWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await enabledWrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await enabledWrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await enabledWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_long_context_billing_enabled: true }
    })
    enabledWrapper.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const disabledWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['setup-token']
    })
    await disabledWrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await disabledWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_long_context_billing_enabled: false }
    })
  })

  it('生图尺寸档位独立启用，全选时提交空列表表示不限', async () => {
    const restricted = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'apikey']
    })
    await restricted.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
    await restricted.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]').setValue(false)
    await restricted.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_image_size_tiers: ['1K', '2K'] }
    })
    restricted.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const unrestricted = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await unrestricted.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
    await unrestricted.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_image_size_tiers: [] }
    })
    unrestricted.unmount()

    const mixed = mountModal({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['apikey']
    })
    expect(mixed.get('#bulk-edit-openai-image-size-tiers-enabled').element.matches(':disabled')).toBe(true)
    expect(mixed.get('[data-testid="bulk-edit-openai-image-size-tiers-unavailable"]').text())
      .toBe('admin.accounts.openai.imageSizeTiersBulkUnavailable')
    mixed.unmount()
  })

  describe('independent image size tiers', () => {
    const excel = (id: number) => ({ id, platform: 'openai', type: 'oauth', parent_account_id: 10,
      upstream_protocol: 'excel', quota_dimension: 'global', extra: { openai_image_size_tiers: ['4K'] } })

    it.each(['excel', 'mixed'])('updates every %s target only when selected and explicitly clears restrictions', async mode => {
      const selectedAccounts = [mode === 'mixed'
        ? { id: 1, platform: 'openai', type: 'apikey', extra: { openai_image_size_tiers: ['1K'] } }
        : excel(1), excel(2)]
      const original = structuredClone(selectedAccounts)
      const wrapper = mountModal({ selectedAccounts, selectedPlatforms: ['openai'],
        selectedTypes: mode === 'mixed' ? ['apikey', 'oauth'] : ['oauth'] })
      await flushPromises()
      const toggle = wrapper.get<HTMLInputElement>('#bulk-edit-openai-image-size-tiers-enabled')
      expect(toggle.element.matches(':disabled')).toBe(false)
      expect(toggle.element.checked).toBe(false)
      expect(toggle.element.closest('[data-testid="bulk-shadow-credential-settings"]')).toBeNull()
      for (const tier of ['1K', '2K', '4K']) {
        expect(wrapper.get<HTMLInputElement>(`[data-testid="bulk-edit-openai-image-size-tier-${tier}"]`).element.checked).toBe(true)
      }
      await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { priority: 1 })
      await wrapper.get('#bulk-edit-priority-enabled').setValue(false)
      await toggle.setValue(true)
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-1K"]').setValue(false)
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]').setValue(false)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { extra: { openai_image_size_tiers: ['2K'] } })
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-1K"]').setValue(true)
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { extra: { openai_image_size_tiers: [] } })
      expect(selectedAccounts).toEqual(original)
      wrapper.unmount()
    })

    it('keeps only size and intelligence extra when saving Excel targets', async () => {
      const wrapper = mountModal({ selectedAccounts: [excel(1), excel(2)], selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
      await flushPromises()
      await wrapper.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-2K"]').setValue(false)
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]').setValue(false)
      await wrapper.get('[data-testid="update-intelligence"]').setValue(true)
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'disabled')
      const setup = (wrapper.vm as any).$.setupState
      setup.enableOpenAIPassthrough = true
      setup.openaiPassthroughEnabled = true
      setup.enableOpenAIFlattenNamespaces = true
      setup.openaiFlattenNamespacesEnabled = true
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { extra: {
        openai_image_size_tiers: ['1K'], intelligence_detection_lm_detector_config: { mode: 'disabled' }
      } })
      wrapper.unmount()
    })

    it.each(['spark', 'missing', 'unknown', 'unsupported', 'filtered'])('disables sizes and rejects stale drafts for %s targets', async mode => {
      const wrapper = mountModal({ selectedAccounts: [excel(1), excel(2)], selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
      await flushPromises()
      await wrapper.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]').setValue(false)
      const filters = { platform: 'openai', type: 'oauth' }
      await wrapper.setProps(mode === 'filtered'
        ? { target: { mode: 'filtered', filters, previewCount: 2, selectedPlatforms: ['openai'], selectedTypes: ['oauth'] } } as any
        : { selectedAccounts: mode === 'missing' ? [excel(1)] : [excel(1), { ...excel(2),
          ...(mode === 'spark' ? { upstream_protocol: 'default', quota_dimension: 'spark' }
            : mode === 'unsupported' ? { parent_account_id: null, upstream_protocol: 'default', type: 'web' }
              : { upstream_protocol: undefined }) }] } as any)
      const toggle = wrapper.get<HTMLInputElement>('#bulk-edit-openai-image-size-tiers-enabled')
      expect(toggle.element.matches(':disabled')).toBe(true)
      expect(toggle.element.checked).toBe(false)
      expect(wrapper.get('[data-testid="bulk-edit-openai-image-size-tiers-unavailable"]').text())
        .toBe('admin.accounts.openai.imageSizeTiersBulkUnavailable')
      await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
      const setup = (wrapper.vm as any).$.setupState
      setup.enableOpenAIImageSizeTiers = true
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
      expect(showError).toHaveBeenCalledWith('admin.accounts.openai.imageSizeTiersBulkUnavailable')
      setup.enableOpenAIImageSizeTiers = false
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      if (mode === 'filtered') expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith({ filters, priority: 1 })
      else expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], { priority: 1 })
      wrapper.unmount()
    })

    it('applies an explicit unrestricted size policy to all complete filtered Excel targets', async () => {
      const filters = { platform: 'openai', type: 'oauth', upstream_protocol: 'excel' }
      const wrapper = mountModal({ target: { mode: 'filtered', filters, previewCount: 20,
        selectedPlatforms: ['openai'], selectedTypes: ['oauth'], capabilities: getAccountEditCapabilities([excel(1)]) } })
      await flushPromises()
      expect(wrapper.get('#bulk-edit-openai-image-size-tiers-enabled').element.matches(':disabled')).toBe(false)
      await wrapper.get('#bulk-edit-openai-image-size-tiers-enabled').setValue(true)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith({ filters, extra: { openai_image_size_tiers: [] } })
      wrapper.unmount()
    })
  })

  it.each([
    ['images_generations'],
    ['images_edits'],
    ['images_generations', 'images_edits'],
    ['chat_completions', 'embeddings'],
    ['chat_completions', 'seedance'],
    ['images_generations', 'seedance'],
    ['seedance'],
    [...defaultOpenAIEndpointCapabilities, 'seedance'],
    ['seedream'],
    ['chat_completions', 'seedance', 'seedream']
  ].map(selected => ({ selected })))('通过图片复选框精确替换能力并使用最终资格：%j', async ({ selected }) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    for (const capability of selected) {
      await wrapper.get(`[data-testid="bulk-edit-openai-endpoint-capability-${capability}"]`).setValue(true)
    }
    for (const capability of visibleOpenAIEndpointCapabilities) {
      if (!selected.includes(capability)) await wrapper.get(`[data-testid="bulk-edit-openai-endpoint-capability-${capability}"]`).setValue(false)
    }
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    if (selected.includes('chat_completions')) {
      await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_chat_completions')
    }
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    const eligible = selected.includes('images_edits') || selected.includes('seedream')
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    if (eligible) await toggle.trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const payload = getLastBulkUpdatePayload()
    expect(payload.credentials).toEqual({ openai_capabilities: serializeOpenAIEndpointCapabilities(selected) })
    expect(isOpenAITextAsImageEligible('openai', 'apikey', payload.credentials?.openai_capabilities, payload.extra)).toBe(eligible)
    expect(payload.extra?.openai_images_edits_text_as_image).toBe(eligible)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get<HTMLInputElement>('#bulk-edit-openai-endpoint-capabilities-enabled').element.checked).toBe(false)
    for (const capability of visibleOpenAIEndpointCapabilities) {
      expect(wrapper.get<HTMLInputElement>(`[data-testid="bulk-edit-openai-endpoint-capability-${capability}"]`).element.checked).toBe(defaultOpenAIEndpointCapabilities.includes(capability))
    }
    wrapper.unmount()
  })

  it.each(['seedream', 'images_edits', 'images_generations'] as const)('批量开启转换依据最终能力 %s 而非原始配置', async finalRoute => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'], selectedTypes: ['apikey'],
      selectedAccounts: [
        { id: 1, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['seedream'] }, extra: {} },
        { id: 2, platform: 'openai', type: 'apikey', credentials: { openai_capabilities: ['seedance'] }, extra: { openai_responses_supported: false } }
      ]
    })
    await wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').trigger('click')
    const toggle = wrapper.get('[data-testid="bulk-edit-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    const checkbox = (value: string) => wrapper.get(`[data-testid="bulk-edit-openai-endpoint-capability-${value}"]`)
    await checkbox('seedream').setValue(true)
    await checkbox('chat_completions').setValue(false)
    await checkbox('embeddings').setValue(false)
    expect(toggle.attributes('disabled')).toBeUndefined()
    expect(toggle.attributes('aria-checked')).toBe('false')
    await toggle.trigger('click')
    await checkbox('images_generations').setValue(true)
    expect(toggle.attributes('disabled')).toBeDefined()
    expect(toggle.attributes('aria-checked')).toBe('true')
    if (finalRoute !== 'images_generations') await checkbox(finalRoute).setValue(true)
    if (finalRoute === 'images_edits') await checkbox('images_generations').setValue(false)
    const eligible = finalRoute !== 'images_generations'
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const payload = getLastBulkUpdatePayload()
    expect(payload.credentials).toEqual({ openai_capabilities: serializeOpenAIEndpointCapabilities([finalRoute]) })
    expect(payload.extra?.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image-apply"]').attributes('aria-checked')).toBe('false')
    expect(wrapper.get('[data-testid="bulk-edit-text-as-image"]').attributes('aria-checked')).toBe('false')
    wrapper.unmount()
  })

  it.each(['images_generations', 'images_edits'] as const)('批量切换 Seedream 与 %s 并保存最终能力', async image => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    const checkbox = (value: string) => wrapper.get<HTMLInputElement>(`[data-testid="bulk-edit-openai-endpoint-capability-${value}"]`)
    await checkbox('seedream').setValue(true)
    expect(checkbox('images_generations').element.checked).toBe(false)
    expect(checkbox('images_edits').element.checked).toBe(false)
    await checkbox(image).setValue(true)
    expect(checkbox('seedream').element.checked).toBe(false)
    await checkbox('seedream').setValue(true)
    await checkbox('chat_completions').setValue(false)
    await checkbox('embeddings').setValue(false)
    await checkbox('seedream').setValue(false)
    expect(checkbox('seedream').element.checked).toBe(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().credentials).toEqual({ openai_capabilities: {
      seedream: true, chat_completions: false, embeddings: false, images_generations: false, images_edits: false
    } })
    expect(getLastBulkUpdatePayload().extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
    wrapper.unmount()
  })

  it('批量编辑其他字段时保留 Seedream 配置和地址', async () => {
    const selectedAccounts = [1, 2].map(id => ({ id, platform: 'openai' as const, type: 'apikey' as const,
      credentials: { openai_capabilities: { seedream: true, future_endpoint: true }, base_url: 'https://custom.example/ark/v3' } }))
    const original = structuredClone(selectedAccounts)
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'], selectedAccounts })
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().credentials ?? {}).not.toHaveProperty('openai_capabilities')
    expect(getLastBulkUpdatePayload().credentials ?? {}).not.toHaveProperty('base_url')
    expect(selectedAccounts).toEqual(original)
    wrapper.unmount()
  })

  it('未应用能力修改时保留账号原有能力字段', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(false)
    await wrapper.get('#bulk-edit-rate-multiplier-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(getLastBulkUpdatePayload().credentials ?? {}).not.toHaveProperty('openai_capabilities')
    wrapper.unmount()
  })

  it('应用端点能力时明确提交四项默认端点', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['chat_completions', 'embeddings', 'images_generations', 'images_edits'] }
    })
  })

  it('Responses 路由独立启用，auto 提交 null，强制模式提交明确值', async () => {
    const autoWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await autoWrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await autoWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_responses_mode: null }
    })
    autoWrapper.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const forcedWrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await forcedWrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await forcedWrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    await forcedWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_responses_mode: 'force_responses' }
    })
  })

  it('仅启用 Embeddings 时恢复 Responses 自动模式并精确提交联动字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_chat_completions')
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)

    expect((wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').element as HTMLSelectElement).value)
      .toBe('auto')
    expect(wrapper.find('[data-testid="bulk-edit-openai-responses-mode-not-applicable"]').exists()).toBe(true)

    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['embeddings'] },
      extra: { openai_responses_mode: null }
    })
  })

  it('persists Seedance in a two-capability bulk update', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-seedance"]').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['chat_completions', 'seedance'] }
    })
  })

  it('关闭端点能力修改后 Responses 路由恢复独立可编辑', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(false)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)

    const select = wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]')
    expect(select.attributes('disabled')).toBeUndefined()
    await select.setValue('force_responses')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_responses_mode: 'force_responses' }
    })
  })

  it('目标变化后不提交已经隐藏的 OpenAI 设置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)
    await wrapper.setProps({ selectedPlatforms: ['anthropic'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      status: 'active'
    })
  })

  it('至少保留一个端点能力', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').setValue(false)

    expect((wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]').element as HTMLInputElement).checked)
      .toBe(true)
  })

  it('关闭弹窗后重置新增设置的启用状态和值', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('#bulk-edit-openai-responses-mode-enabled').setValue(true)

    await wrapper.setProps({ show: false })
    await nextTick()

    expect((wrapper.get('#bulk-edit-openai-long-context-billing-enabled').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').attributes('aria-checked')).toBe('false')
    expect((wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').element as HTMLSelectElement).value).toBe('auto')
  })

  it('筛选全量模式固定展示影子继承说明并按 filters 提交', async () => {
    const wrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'oauth', status: 'active' },
        previewCount: 20,
        capabilities: getAccountEditCapabilities([{ id: 1, platform: 'openai', type: 'oauth' }]),
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    expect(wrapper.get('[data-testid="bulk-edit-openai-long-context-shadow-hint"]').text())
      .toContain('admin.accounts.bulkEdit.longContextShadowHint')
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'oauth', status: 'active' },
      extra: { openai_long_context_billing_enabled: true }
    })
  })

  it.each(['selected', 'filtered'].flatMap(mode => ['global', 'spark', undefined].map(quota_dimension => ({ mode, quota_dimension }))))('updates parent long-context billing and reports inherited shadows for $mode targets with $quota_dimension quota', async ({ mode, quota_dimension }) => {
    const accounts = [{ id: 1, platform: 'openai', type: 'oauth' },
      { id: 2, platform: 'openai', type: 'oauth', parent_account_id: 1, upstream_protocol: 'default', quota_dimension }]
    const filters = { platform: 'openai', type: 'oauth' }
    const wrapper = mountModal({ selectedAccounts: accounts, selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
      ...(mode === 'filtered' ? { target: { mode, filters, previewCount: 2, selectedPlatforms: ['openai'], selectedTypes: ['oauth'], capabilities: getAccountEditCapabilities(accounts) } } : {}) })
    expect(wrapper.get<HTMLInputElement>('#bulk-edit-openai-long-context-billing-enabled').element.checked).toBe(false)
    expect(wrapper.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(true)
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({ success: 1, failed: 0, long_context_inherited_count: 1, results: [] } as any)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const updates = { extra: { openai_long_context_billing_enabled: true } }
    if (mode === 'filtered') expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters, ...updates })
    else expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], updates)
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited', { count: 1, inherited: 1 })
    wrapper.unmount()
  })

  it('成功响应包含影子继承数量时展示专用提示', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({
      success: 2,
      failed: 0,
      long_context_inherited_count: 1,
      results: []
    } as any)
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited', {
      count: 2,
      inherited: 1
    })
  })

  it('部分成功且包含影子继承数量时展示组合提示', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({
      success: 1,
      failed: 1,
      long_context_inherited_count: 1,
      results: []
    } as any)
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.partialSuccessWithInherited')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.partialSuccessWithInherited', {
      success: 1,
      failed: 1,
      inherited: 1
    })
  })

  it('全影子长上下文错误使用专用提示并保持弹窗打开', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({
      status: 400,
      reason: 'OPENAI_LONG_CONTEXT_PARENT_REQUIRED',
      message: 'select parent'
    })
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.longContextParentRequired')
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('OpenAI API Key 批量编辑可统一开启上游倍率自动探测', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: true
    })
  })

  it('非 OpenAI 平台的 API Key 批量编辑同样可开启上游倍率自动探测', async () => {
    // 探测已放宽到全部 API-key 平台，混合平台选择只要求类型全为 apikey。
    const wrapper = mountModal({
      selectedPlatforms: ['grok', 'anthropic'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: true
    })
  })

  it('OpenAI API Key 批量编辑可统一关闭上游倍率自动探测', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-upstream-billing-auto-probe-select"]').setValue('disabled')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: false
    })
  })

  it('非 OpenAI API Key 目标不显示上游倍率自动探测批量开关', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
  })

  it('筛选结果批量编辑可统一开启上游倍率自动探测', async () => {
    const wrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'apikey', status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai'],
        selectedTypes: ['apikey']
      }
    })

    await wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'apikey', status: 'active' },
      upstream_billing_probe_enabled: true
    })
  })

  it('OpenAI FireFly 批量编辑应拒绝低于下限的匿名凭证数量', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['firefly']
    })

    await wrapper.get('#bulk-edit-firefly-anonymous-credential-count-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-firefly-anonymous-credential-count"]').setValue(0)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('筛选 OpenAI OAuth 账号时排除继承配置与凭证并保留分组更新', async () => {
    const wrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'oauth' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'oauth' },
      group_ids: []
    })
  })

  it.each(['oauth', 'apikey'])('OpenAI %s 仅关闭自动透传时保留原有模型筛选设置', async (type) => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: [type]
    })

    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: false,
        openai_oauth_passthrough: false
      }
    })
  })

  it('明确关闭模型筛选并开启 OpenAI 自动透传时不再同时提交模型限制', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: true,
        openai_passthrough_model_filter: false
      }
    })
    expect(wrapper.text()).toContain('admin.accounts.openai.modelRestrictionDisabledByPassthrough')
  })

  it('can bulk-enable passthrough model filtering and submit an explicit whitelist', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    wrapper.findComponent({ name: 'ModelWhitelistSelector' }).vm.$emit('update:modelValue', ['qwen3.8-max'])
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_passthrough: true, openai_passthrough_model_filter: true },
      credentials: { model_mapping: { 'qwen3.8-max': 'qwen3.8-max' } }
    })
  })

  it.each([
    ['oauth', true],
    ['oauth', false],
    ['apikey', true],
    ['apikey', false]
  ])('can set model filtering to %s/%s without changing passthrough', async (type, enabled) => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: [type] })
    const filter = wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]')
    expect(filter.attributes('disabled')).toBeDefined()
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await filter.setValue(enabled)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_passthrough_model_filter: enabled }
    })
  })

  it('can update a whitelist while preserving existing passthrough model filtering', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    await wrapper.get('#bulk-edit-openai-passthrough-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    wrapper.findComponent(ModelWhitelistSelector).vm.$emit('update:modelValue', ['qwen3.8-max'])
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_passthrough: true },
      credentials: { model_mapping: { 'qwen3.8-max': 'qwen3.8-max' } }
    })
    expect(wrapper.text()).not.toContain('admin.accounts.openai.modelRestrictionDisabledByPassthrough')
  })

  it('can independently disable model filtering for filtered results', async () => {
    const accounts = [
      { id: 1, platform: 'openai', type: 'oauth' },
      { id: 2, platform: 'openai', type: 'apikey' }
    ]
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', status: 'active' },
        previewCount: 12,
        capabilities: getAccountEditCapabilities(accounts),
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth', 'apikey']
      }
    })
    try {
      await flushPromises()
      const modification = wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled')
      expect(modification.element.matches(':disabled')).toBe(false)
      expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
      await modification.setValue(true)
      await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
        filters: { platform: 'openai', status: 'active' },
        extra: { openai_passthrough_model_filter: false }
      })
      expect(showError).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it.each(['unknown', 'excel', 'spark'] as const)('omits a stale independent model-filter draft after filtered capabilities change to %s', async kind => {
    const accounts = [1, 2].map(id => ({ id, platform: 'openai', type: 'oauth' }))
    const target = {
      mode: 'filtered', filters: { platform: 'openai' }, previewCount: 12,
      selectedPlatforms: ['openai'], selectedTypes: ['oauth'],
      capabilities: getAccountEditCapabilities(accounts)
    }
    const wrapper = mountModal({ accountIds: [], target })
    try {
      await flushPromises()
      const modification = wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled')
      expect(modification.element.matches(':disabled')).toBe(false)
      await modification.setValue(true)
      await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
      const capabilities = kind === 'unknown' ? undefined : getAccountEditCapabilities(accounts.map(account => ({
        ...account, parent_account_id: 10, upstream_protocol: kind === 'excel' ? 'excel' : 'default',
        quota_dimension: kind === 'excel' ? 'global' : 'spark'
      })))
      await wrapper.setProps({ target: { ...target, capabilities } } as any)
      const staleModification = wrapper.find('#bulk-edit-openai-passthrough-model-filter-enabled')
      if (kind === 'excel') expect(staleModification.exists()).toBe(false)
      else expect(staleModification.element.matches(':disabled')).toBe(true)
      expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(kind === 'spark')
      if (kind === 'spark') {
        expect(wrapper.get('#bulk-edit-openai-compact-mode-enabled').element.matches(':disabled')).toBe(true)
        expect(wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').element.matches(':disabled')).toBe(false)
      }
      await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
      await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({ filters: target.filters, priority: 1 })
      expect(showError).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it('omits model filtering after its modification checkbox is cleared', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { status: 'active' })
  })

  it('resets model filtering and its modification checkbox when reopened', async () => {
    const wrapper = mountModal({ selectedPlatforms: ['openai'], selectedTypes: ['apikey'] })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect((wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').element as HTMLInputElement).checked).toBe(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], { status: 'active' })
  })

  it('omits model filtering when the target changes to mixed platforms', async () => {
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['apikey']
      }
    })
    await wrapper.get('#bulk-edit-openai-passthrough-model-filter-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.setProps({
      target: {
        mode: 'filtered',
        filters: { status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai', 'anthropic'],
        selectedTypes: ['apikey']
      }
    })
    expect(wrapper.find('#bulk-edit-openai-passthrough-model-filter-enabled').exists()).toBe(false)
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { status: 'active' },
      status: 'active'
    })
  })

  it('OpenAI-only 批量目标应显示 Compact 配置区', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(true)
    expect(wrapper.text()).toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).toContain('admin.accounts.openai.compactModelMapping')
  })

  it('未勾选 Compact 字段时提交 payload 不包含 Compact 配置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload.extra ?? {}).not.toHaveProperty('openai_compact_mode')
    expect(payload.credentials ?? {}).not.toHaveProperty('compact_model_mapping')
  })

  it('勾选 Compact mode 选择 force_on 后提交 openai_compact_mode', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue('force_on')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      extra: {
        openai_compact_mode: 'force_on'
      }
    })
  })

  it.each(['auto', 'force_off'] as const)(
    '勾选 Compact mode 选择 %s 后提交 openai_compact_mode',
    async (compactMode) => {
      const wrapper = mountModal({
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      })

      await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
      await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue(compactMode)
      await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
      expect(getLastBulkUpdatePayload()).toEqual({
        extra: {
          openai_compact_mode: compactMode
        }
      })
    }
  )

  it('关闭再重开时重置 Compact 配置且不提交旧 Compact 字段', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-mode-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue('force_off')
    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-model-mapping-add"]').trigger('click')
    const inputs = wrapper.findAll('[data-testid="bulk-edit-openai-compact-model-mapping-input"]')
    await inputs[0].setValue('gpt-5')
    await inputs[1].setValue('gpt-5-mini')

    await wrapper.setProps({ show: false })
    await flushPromises()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect((wrapper.get('#bulk-edit-openai-compact-mode-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').element as HTMLSelectElement).value).toBe('auto')
    expect((wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.find('[data-testid="bulk-edit-openai-compact-model-mapping-input"]').exists()).toBe(false)

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload).toEqual({ status: 'active' })
    expect(payload.extra ?? {}).not.toHaveProperty('openai_compact_mode')
    expect(payload.credentials ?? {}).not.toHaveProperty('compact_model_mapping')
  })

  it('勾选 Compact mapping 添加映射后提交 compact_model_mapping', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-model-mapping-add"]').trigger('click')
    const inputs = wrapper.findAll('[data-testid="bulk-edit-openai-compact-model-mapping-input"]')
    await inputs[0].setValue('gpt-5')
    await inputs[1].setValue('gpt-5-mini')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      credentials: {
        compact_model_mapping: {
          'gpt-5': 'gpt-5-mini'
        }
      }
    })
  })

  it('勾选 Compact mapping 但无有效行时提交空 mapping 用于覆盖旧配置', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      credentials: {
        compact_model_mapping: {}
      }
    })
  })

  it('混合平台批量目标不显示 Compact 配置区', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['oauth', 'apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactModelMapping')
  })

  it('混合 OpenAI OAuth/API Key 批量目标不显示 OpenAI 专属透传、WS 与 Compact 字段', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
  })

  it('filtered-results 混合 OpenAI OAuth/API Key 目标使用同一套能力判断', () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth'],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth', 'apikey']
      }
    })

    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-apikey-ws-mode-enabled').exists()).toBe(false)
    expect(wrapper.find('#bulk-edit-openai-compact-section').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
  })

  it('勾选更新到期时间并输入日期时间后提交 expires_at 秒级时间戳', async () => {
    const wrapper = mountModal()
    const value = '2030-01-02T03:04'
    const expectedExpiresAt = Math.floor(new Date(value).getTime() / 1000)

    await wrapper.get('#bulk-edit-expires-at-enabled').setValue(true)
    await wrapper.get('#bulk-edit-expires-at').setValue(value)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      expires_at: expectedExpiresAt
    })
  })

  it('勾选清除到期时间后提交 expires_at: null', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-expires-at-enabled').setValue(true)
    await wrapper.get('#bulk-edit-clear-expires-at').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      expires_at: null
    })
  })

  it.each([true, false])('勾选更新自动暂停到期账号为 %s 后提交对应 boolean', async (enabled) => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-auto-pause-on-expired-enabled').setValue(true)
    if (enabled) {
      await wrapper.get('#bulk-edit-auto-pause-on-expired-toggle').trigger('click')
    }
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(getLastBulkUpdatePayload()).toEqual({
      auto_pause_on_expired: enabled
    })
  })

  it('未勾选到期时间与自动暂停字段时不提交 expires_at 或 auto_pause_on_expired', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload).toEqual({ status: 'active' })
    expect(payload).not.toHaveProperty('expires_at')
    expect(payload).not.toHaveProperty('auto_pause_on_expired')
  })

  it('关闭再重开时重置到期时间与自动暂停字段且不提交旧值', async () => {
    const wrapper = mountModal()

    await wrapper.get('#bulk-edit-expires-at-enabled').setValue(true)
    await wrapper.get('#bulk-edit-expires-at').setValue('2030-01-02T03:04')
    await wrapper.get('#bulk-edit-clear-expires-at').setValue(true)
    await wrapper.get('#bulk-edit-auto-pause-on-expired-enabled').setValue(true)
    await wrapper.get('#bulk-edit-auto-pause-on-expired-toggle').trigger('click')

    await wrapper.setProps({ show: false })
    await flushPromises()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect((wrapper.get('#bulk-edit-expires-at-enabled').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('#bulk-edit-expires-at').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('#bulk-edit-clear-expires-at').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('#bulk-edit-auto-pause-on-expired-enabled').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.get('#bulk-edit-auto-pause-on-expired-toggle').classes()).toContain('bg-gray-200')

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    const payload = getLastBulkUpdatePayload()
    expect(payload).toEqual({ status: 'active' })
    expect(payload).not.toHaveProperty('expires_at')
    expect(payload).not.toHaveProperty('auto_pause_on_expired')
  })

  it('filtered-results 模式下应提交 filters 而不是 account_ids', async () => {
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: {
          platform: 'openai',
          type: 'oauth',
          status: 'active',
          group: '12',
          search: 'bulk-target',
          privacy_mode: 'training_set_cf_blocked'
        },
        previewCount: 5,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: {
        platform: 'openai',
        type: 'oauth',
        status: 'active',
        group: '12',
        search: 'bulk-target',
        privacy_mode: 'training_set_cf_blocked'
      },
      status: 'active'
    })
  })
  // issue #6327：批量编辑无法把 Codex 指纹收敛关掉。
  //
  // 批量更新走 JSONB 顶层合并（extra = COALESCE(extra,'{}') || payload），删掉 payload
  // 里的键只表示「本次不更新该键」，清不掉账号已有的 device/session/full；而且只删不写会让
  // payload 退化成 {extra:{}}，被后端 len(req.Extra) > 0 判为空更新直接 400
  // "No updates provided"。Create/Edit 那两个表单能删键，是因为它们提交完整 extra 对象、
  // 后端整体 SetExtra 覆盖——两种持久化语义不能共用同一套写法。
  it('OpenAI OAuth 批量编辑选择「关闭」时应显式提交 codex_fingerprint_mode=off（issue #6327）', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 下拉框默认就是 off，用户只勾选「编辑该项」即提交——正是 issue 描述的操作路径。
    await wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'off'
      }
    })

    // 缺陷时期的形状：extra 为空对象，后端必然回 400。显式钉死不得回退。
    const payload = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls[0][1] as {
      extra: Record<string, unknown>
    }
    expect(Object.keys(payload.extra).length).toBeGreaterThan(0)
  })

  // 与兄弟字段 codex_cli_only 的写法对齐：关闭态同样落显式值，不靠省略表达。
  it('OpenAI OAuth 批量编辑显式 opt-in 模式仍原样提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled').setValue(true)
    await wrapper
      .get('[data-testid="bulk-codex-fingerprint-mode-select"]')
      .setValue('session')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'session'
      }
    })
  })

  // 未勾选「编辑该项」时不得写入该键，否则批量编辑别的字段会顺手清掉账号的收敛设置。
  it('未勾选编辑该项时不写入 codex_fingerprint_mode', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await wrapper.get('#bulk-edit-openai-codex-cli-only-enabled').setValue(true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true
      }
    })
  })
})
