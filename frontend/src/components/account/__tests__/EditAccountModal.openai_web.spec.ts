import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent } from 'vue'

beforeEach(() => setActivePinia(createPinia()))
import { flushPromises, mount } from '@vue/test-utils'

const {
  updateAccountMock,
  checkMixedChannelRiskMock,
  authIsSimpleMode,
  getAvailableModelsMock,
  syncUpstreamModelsMock,
  getWebSearchEmulationConfigMock,
  getSettingsMock,
  listTLSFingerprintProfilesMock,
  showErrorMock,
  showSuccessMock,
  showInfoMock
} = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  checkMixedChannelRiskMock: vi.fn(),
  authIsSimpleMode: { value: true },
  getAvailableModelsMock: vi.fn(),
  syncUpstreamModelsMock: vi.fn(),
  getWebSearchEmulationConfigMock: vi.fn(),
  getSettingsMock: vi.fn(),
  listTLSFingerprintProfilesMock: vi.fn(),
  showErrorMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showInfoMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: showSuccessMock,
    showInfo: showInfoMock
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    get isSimpleMode() {
      return authIsSimpleMode.value
    }
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock,
      getAvailableModels: getAvailableModelsMock,
      syncUpstreamModels: syncUpstreamModelsMock
    },
    settings: {
      getWebSearchEmulationConfig: getWebSearchEmulationConfigMock,
      getSettings: getSettingsMock
    },
    tlsFingerprintProfiles: {
      list: listTLSFingerprintProfilesMock
    }
  }
}))

vi.mock('@/api/admin/settings', async importOriginal => ({
  ...(await importOriginal<typeof import('@/api/admin/settings')>()),
  getOpenAISettings: vi.fn().mockResolvedValue({
    openai_intelligence_detection: { rules: [{ model: 'gpt-5.2', mode: 'enable' }] }
  }),
  getIntelligenceBank: vi.fn().mockResolvedValue({ available: false })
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
      t: (key: string) => key
    })
  }
})

import EditAccountModal from '../EditAccountModal.vue'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: {
      type: Boolean,
      default: false
    }
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const ModelWhitelistSelectorStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => []
    },
    showUpstreamModelsButton: {
      type: Boolean,
      default: false
    },
    upstreamModelsLoading: {
      type: Boolean,
      default: false
    },
    availableModels: {
      type: Array,
      default: undefined
    }
  },
  emits: ['update:modelValue', 'fetch-upstream-models'],
  template: `
    <div>
      <button
        type="button"
        data-testid="rewrite-to-snapshot"
        @click="$emit('update:modelValue', ['gpt-5.2-2025-12-11'])"
      >
        rewrite
      </button>
      <button
        v-if="showUpstreamModelsButton"
        type="button"
        data-testid="fetch-upstream-models"
        :disabled="upstreamModelsLoading"
        @click="$emit('fetch-upstream-models')"
      >
        fetch upstream
      </button>
      <span data-testid="model-whitelist-value">
        {{ Array.isArray(modelValue) ? modelValue.join(',') : '' }}
      </span>
      <span data-testid="model-whitelist-available-models">
        {{ Array.isArray(availableModels) ? availableModels.join(',') : '' }}
      </span>
    </div>
  `
})

const KiroAccountFieldsStub = defineComponent({
  name: 'KiroAccountFields',
  props: {
    credentials: { type: Object, default: () => ({}) },
    extra: { type: Object, default: () => ({}) },
    proxyId: { type: [Number, null], default: null },
    accountType: { type: String, default: 'oauth' },
    showUpstreamModelsButton: { type: Boolean, default: false },
    upstreamModelsLoading: { type: Boolean, default: false },
    availableModels: { type: Array, default: undefined }
  },
  emits: ['update:credentials', 'update:extra', 'fetch-upstream-models'],
  template: `
    <div data-testid="kiro-account-fields" :data-account-type="accountType">
      Kiro fields {{ accountType }}
      <span data-testid="kiro-show-upstream-button">{{ String(showUpstreamModelsButton) }}</span>
      <span data-testid="kiro-upstream-loading">{{ String(upstreamModelsLoading) }}</span>
      <span data-testid="kiro-available-models">{{ Array.isArray(availableModels) ? availableModels.join(',') : '' }}</span>
      <button
        v-if="showUpstreamModelsButton"
        type="button"
        data-testid="kiro-fetch-upstream-models"
        @click="$emit('fetch-upstream-models')"
      >fetch upstream</button>
    </div>
  `
})

const KiroOAuthPanelStub = defineComponent({
  name: 'KiroOAuthPanel',
  template: '<div data-testid="kiro-oauth-panel" />'
})

const KiroTokenImportPanelStub = defineComponent({
  name: 'KiroTokenImportPanel',
  template: '<div data-testid="kiro-token-import-panel" />'
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: {
      type: [String, Number, Boolean, null],
      default: ''
    },
    options: {
      type: Array,
      default: () => []
    }
  },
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
})

const GroupSelectorStub = defineComponent({
  name: 'GroupSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue'],
  template: `
    <div data-testid="group-selector">
      <button
        type="button"
        data-testid="set-shadow-group"
        @click="$emit('update:modelValue', [7])"
      >
        group
      </button>
    </div>
  `
})

function buildAccount(overrides: Record<string, unknown> = {}) {
  const base = {
    id: 1,
    name: 'OpenAI Key',
    notes: '',
    platform: 'openai',
    type: 'apikey',
    credentials: {
      api_key: 'sk-test',
      base_url: 'https://api.openai.com',
      model_mapping: {
        'gpt-5.2': 'gpt-5.2'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  }

  const credentials = overrides.credentials as Record<string, unknown> | undefined
  return {
    ...base,
    ...(credentials?.oauth_flow === 'siwc' ? {
      parent_account_id: 70,
      quota_dimension: 'global',
      upstream_protocol: 'siwc',
      openai_siwc_eligibility: { version: 1, eligible: credentials.siwc_authorization_status === 'authorized' }
    } : {}),
    ...overrides,
    credentials: overrides.credentials ?? base.credentials,
    extra: overrides.extra ?? base.extra
  } as any
}

function buildOpenAISparkShadowAccount() {
  const account = buildAccount()
  return {
    ...account,
    id: 4,
    name: 'OpenAI Spark Shadow',
    type: 'oauth',
    parent_account_id: 1,
    credentials: {
      access_token: 'parent-access-token',
      refresh_token: 'parent-refresh-token',
      api_key: 'sk-parent',
      base_url: 'https://api.openai.com',
      model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark'
      },
      compact_model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark-compact'
      }
    },
    group_ids: []
  } as any
}

function buildVertexAccount() {
  return {
    id: 2,
    name: 'Vertex SA',
    notes: '',
    platform: 'gemini',
    type: 'service_account',
    credentials: {
      service_account_json: '{"type":"service_account","client_email":"sa@example.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\\nMIIE\\n-----END PRIVATE KEY-----\\n"}',
      project_id: 'demo-project',
      client_email: 'sa@example.iam.gserviceaccount.com',
      location: 'us-central1',
      tier_id: 'vertex'
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildAntigravityAccount(projectId = 'configured-project') {
  return {
    id: 3,
    name: 'Antigravity OAuth',
    notes: '',
    platform: 'antigravity',
    type: 'oauth',
    credentials: {
      antigravity_project_id: projectId,
      model_mapping: {
        'gemini-2.5-flash': 'gemini-2.5-flash'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildGrokOAuthAccount() {
  return {
    id: 5,
    name: 'Grok OAuth',
    notes: '',
    platform: 'grok',
    type: 'oauth',
    credentials: {
      refresh_token: 'grok-rt',
      base_url: 'https://api.x.ai/v1',
      model_mapping: {
        'grok-latest': 'grok-4.3'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildGrokAPIKeyAccount() {
  return {
    ...buildAccount(),
    id: 6,
    name: 'Grok API Key',
    platform: 'grok',
    credentials: {},
    credentials_status: { has_api_key: true },
    concurrency: 2
  } as any
}

function buildOpenAISetupTokenAccount() {
  return {
    ...buildAccount(),
    type: 'setup-token',
    extra: {
      openai_oauth_responses_websockets_v2_mode: 'ctx_pool',
      openai_oauth_responses_websockets_v2_enabled: true
    }
  } as any
}

function mountModal(account = buildAccount()) {
  return mount(EditAccountModal, {
    props: {
      show: true,
      account,
      proxies: [],
      groups: []
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        Select: SelectStub,
        Icon: true,
        ProxySelector: true,
        GroupSelector: GroupSelectorStub,
        KiroAccountFields: KiroAccountFieldsStub,
        KiroOAuthPanel: KiroOAuthPanelStub,
        KiroTokenImportPanel: KiroTokenImportPanelStub,
        ModelWhitelistSelector: ModelWhitelistSelectorStub
      }
    }
  })
}

describe('EditAccountModal', () => {
  beforeEach(() => {
    authIsSimpleMode.value = true
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    getAvailableModelsMock.mockReset()
    getWebSearchEmulationConfigMock.mockReset()
    getSettingsMock.mockReset()
    listTLSFingerprintProfilesMock.mockReset()
    showErrorMock.mockReset()
    showSuccessMock.mockReset()
    showInfoMock.mockReset()

    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    getAvailableModelsMock.mockResolvedValue([])
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: [], metadata: {} })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    getSettingsMock.mockResolvedValue({})
    listTLSFingerprintProfilesMock.mockResolvedValue([])
  })

  it('renders the same section order for Excel and SIWC account editing', async () => {
    const siwc = buildAccount({ type: 'oauth', credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } })
    const excel = { ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension: 'global' }
    const wrapper = mountModal(excel)
    const sharedSections = [
      '[data-testid="shadow-inheritance-info"]', '#edit-account-name', '#edit-account-notes',
      '[data-testid="openai-model-settings"]', 'proxy-selector-stub',
      '[data-testid="account-billing-input-grid"]', 'input[type="datetime-local"]',
      '[aria-label="admin.accounts.autoPauseOnExpired"]', '[data-testid="intelligence-account-settings"]',
      '[data-testid="account-status"]', '[data-testid="group-selector"]'
    ]
    for (const account of [excel, siwc]) {
      await wrapper.setProps({ account })
      await flushPromises()
      const sections = sharedSections.map(selector => wrapper.get(`#edit-account-form ${selector}`).element)
      for (let index = 1; index < sections.length; index++) {
        expect(sections[index - 1].compareDocumentPosition(sections[index]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
      }
    }
    wrapper.unmount()
  })

  it('round-trips SIWC operations settings and clears the mapping through a credential patch', async () => {
    const configKey = 'intelligence_detection_lm_detector_config'
    const account = buildAccount({
      type: 'oauth', parent_plan_type: 'plus', parent_privacy_mode: 'training_off', parent_email: 'parent@example.invalid',
      parent_subscription_expires_at: '2027-01-01T00:00:00Z', parent_openai_compact_supported: true,
      parent_openai_compact_checked_at: '2026-11-30T00:00:00Z',
      notes: 'Stored notes', concurrency: 16, load_factor: 8, priority: 2, rate_multiplier: 7,
      expires_at: 1796083200, auto_pause_on_expired: true, schedulable: false,
      extra: { [configKey]: { mode: 'disabled' }, unrelated: 'preserve' },
      credentials: {
        oauth_flow: 'siwc', plan_type: 'free', siwc_authorization_status: 'authorized',
        model_mapping: { saved: 'saved' }, header_overrides: { 'x-legacy': 'preserve' }
      }
    })
    updateAccountMock.mockImplementation(async (_id, patch) => ({
      ...account, ...patch, credentials: { ...account.credentials, ...patch.credentials }
    }))
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.get('[data-testid="shadow-inheritance-info"]').text()).toContain('parent@example.invalid')
    const parentAttributes = wrapper.get('[data-testid="siwc-parent-attributes"]')
    expect(parentAttributes.get('[data-testid="plan-badge"]').text()).toBe('Plus')
    expect(parentAttributes.get('[aria-label="Compact"]').attributes('title')).toContain('admin.accounts.openai.compactLastChecked')
    expect(parentAttributes.get('[data-testid="subscription-expires-badge"]').attributes('title')).toBe('2027-01-01T00:00:00Z')
    expect(wrapper.text()).not.toContain('admin.accounts.siwc.status.authorized')
    expect(wrapper.text()).not.toContain('admin.accounts.headerOverride.title')
    for (const setting of ['account-compact-mode', 'raw-account-credentials-preview', 'account-rate-multiplier', 'shadow-runtime-settings', 'shadow-openai-settings']) {
      expect(wrapper.find(`[data-testid="${setting}"]`).exists()).toBe(false)
    }
    expect(getAvailableModelsMock).toHaveBeenCalledWith(account.id, { refresh: true })
    expect(wrapper.get<HTMLTextAreaElement>('#edit-account-notes').element.value).toBe('Stored notes')
    expect(wrapper.get<HTMLInputElement>('[data-testid="account-concurrency"]').element.value).toBe('16')
    expect(wrapper.get<HTMLInputElement>('[data-testid="account-load-factor"]').element.value).toBe('8')
    expect(wrapper.get<HTMLInputElement>('[data-tour="account-form-priority"]').element.value).toBe('2')
    expect(wrapper.get<HTMLInputElement>('input[type="datetime-local"]').element.value).toBeTruthy()
    expect(wrapper.get('[aria-label="admin.accounts.autoPauseOnExpired"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get<HTMLSelectElement>('[data-testid="intelligence-account-mode"]').element.value).toBe('disabled')
    await wrapper.get('#edit-account-name').setValue('Renamed SIWC')
    await wrapper.get('#edit-account-notes').setValue('Edited notes')
    await wrapper.get('[data-testid="account-concurrency"]').setValue('24')
    await wrapper.get('[data-testid="account-load-factor"]').setValue('12')
    await wrapper.get('[data-tour="account-form-priority"]').setValue('5')
    await wrapper.get('input[type="datetime-local"]').setValue('')
    await wrapper.get('[aria-label="admin.accounts.autoPauseOnExpired"]').trigger('click')
    await wrapper.get('[data-testid="intelligence-account-mode"]').setValue('enabled')
    await wrapper.get('[data-testid="account-status"]').setValue('inactive')
    await wrapper.get('[data-testid="set-shadow-group"]').trigger('click')
    wrapper.findComponent(ModelWhitelistSelectorStub).vm.$emit('update:modelValue', [])
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const patch = updateAccountMock.mock.calls[0][1]
    expect(patch).toMatchObject({
      name: 'Renamed SIWC', notes: 'Edited notes', concurrency: 24, load_factor: 12, priority: 5,
      expires_at: 0, auto_pause_on_expired: false, status: 'inactive', group_ids: [7],
      extra: { [configKey]: { mode: 'enabled', rules: [{ model: 'gpt-5.2', mode: 'enable' }] }, unrelated: 'preserve' }
    })
    expect(patch.credentials).toEqual({ model_mapping: {} })
    expect(patch).not.toHaveProperty('schedulable')
    expect(patch).not.toHaveProperty('rate_multiplier')
    const saved = wrapper.emitted('updated')?.[0]?.[0] as typeof account
    expect(saved.schedulable).toBe(false)
    expect(saved.credentials.header_overrides).toEqual({ 'x-legacy': 'preserve' })
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, account: { ...saved, expires_at: null } })
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>('[data-testid="account-load-factor"]').element.value).toBe('12')
    expect(wrapper.get<HTMLInputElement>('input[type="datetime-local"]').element.value).toBe('')
    expect(wrapper.get('[aria-label="admin.accounts.autoPauseOnExpired"]').attributes('aria-pressed')).toBe('false')
    expect(wrapper.get<HTMLSelectElement>('[data-testid="account-status"]').element.value).toBe('inactive')
    expect(wrapper.get<HTMLSelectElement>('[data-testid="intelligence-account-mode"]').element.value).toBe('enabled')
    expect(wrapper.findComponent(ModelWhitelistSelectorStub).props('modelValue')).toEqual([])
    expect(wrapper.findComponent(GroupSelectorStub).props('modelValue')).toEqual([7])
    wrapper.unmount()
  })

  it.each(['pending', 'scope_insufficient', 'revoked', 'unknown', 'reauthorization_required'])('loads only editable model candidates for SIWC authorization state %s', async status => {
    const account = buildAccount({ type: 'oauth', credentials: { oauth_flow: 'siwc', siwc_authorization_status: status } })
    const wrapper = mountModal(account)
    await flushPromises()
    expect(getAvailableModelsMock.mock.calls).toEqual([[account.id, { refresh: true }]])
    expect(wrapper.get('[data-testid="openai-model-settings"] [data-testid="fetch-upstream-models"]').attributes()).not.toHaveProperty('disabled')
    expect(wrapper.find('[data-testid="intelligence-account-settings"]').exists()).toBe(false)
    if (status === 'pending') {
      expect(wrapper.text()).not.toContain('admin.accounts.siwc.status.pending')
    } else {
      expect(wrapper.text()).toContain(`admin.accounts.siwc.status.${status}`)
    }
    wrapper.unmount()
  })

  it.each(['error', 'empty'])('preserves the SIWC mapping draft on %s discovery', async outcome => {
    const credentials = { oauth_flow: 'siwc', client_id: 'own-registration', siwc_authorization_status: 'authorized', model_mapping: { alias: 'slug-a', 'slug-b': 'slug-b' } }
    const account = buildAccount({ type: 'oauth', credentials, extra: { intelligence_detection_lm_detector_config: { mode: 'disabled' } } })
    getAvailableModelsMock.mockResolvedValue([{ id: 'slug-b', display_name: 'Second in alphabet' }, { id: 'slug-a', display_name: 'First in alphabet' }])
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await flushPromises()
    const selector = wrapper.findComponent(ModelWhitelistSelectorStub)
    const savedOptions = [{ value: 'slug-b', label: 'Second in alphabet' }, { value: 'slug-a', label: 'First in alphabet' }]
    expect(selector.props('availableModels')).toEqual(savedOptions)
    if (outcome === 'error') getAvailableModelsMock.mockRejectedValueOnce(new Error('catalog unavailable'))
    else getAvailableModelsMock.mockResolvedValueOnce([])
    await wrapper.get('[data-testid="fetch-upstream-models"]').trigger('click')
    await flushPromises()
    expect(getAvailableModelsMock).toHaveBeenLastCalledWith(account.id, { refresh: true })
    expect(syncUpstreamModelsMock).not.toHaveBeenCalled()
    expect(selector.props('modelValue')).toEqual(['slug-b'])
    expect(selector.props('availableModels')).toEqual(outcome === 'error' ? savedOptions : [])
    if (outcome === 'error') expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.fetchUpstreamModelsFailed')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0][1].credentials).toEqual({ model_mapping: credentials.model_mapping })
    expect(updateAccountMock.mock.calls[0][1]).not.toHaveProperty('schedulable')
    expect(updateAccountMock.mock.calls[0][1]).not.toHaveProperty('extra')
    wrapper.unmount()
  })

  it.each([
    undefined,
    { version: 2, eligible: true },
    { version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' },
    { version: 1, eligible: false, reason: 'OPENAI_SIWC_IDENTITY_UNVERIFIED' },
    { version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' }
  ])('keeps inference prerequisites independent from model editing for SIWC eligibility %j', async eligibility => {
    const account = buildAccount({ type: 'oauth', credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: eligibility })
    const wrapper = mountModal(account)
    await flushPromises()
    expect(getAvailableModelsMock.mock.calls).toEqual([[account.id, { refresh: true }]])
    expect(wrapper.get('[data-testid="fetch-upstream-models"]').attributes()).not.toHaveProperty('disabled')
    expect(wrapper.find('[data-testid="intelligence-account-settings"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([[true, 'success'], [true, 'error'], [false, 'success'], [false, 'error']] as const)('isolates a late SIWC save from a reopened editor (same account %s, %s)', async (sameAccount, outcome) => {
    const account = buildAccount({ type: 'oauth', credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } })
    let finishOld!: (value: unknown) => void
    let failOld!: (error: unknown) => void
    let finishNew!: (value: unknown) => void
    updateAccountMock.mockImplementationOnce(() => new Promise((resolve, reject) => { finishOld = resolve; failOld = reject }))
      .mockImplementationOnce(() => new Promise(resolve => { finishNew = resolve }))
    const wrapper = mountModal(account)
    await flushPromises()
    const state = wrapper.vm as any
    const oldSave = state.handleSubmit()
    await wrapper.setProps({ show: false })
    const nextAccount = { ...account, id: sameAccount ? account.id : 2, name: 'New editor' }
    await wrapper.setProps({ show: true, account: nextAccount })
    await flushPromises()
    await wrapper.get('#edit-account-name').setValue('New draft')
    const newSave = state.handleSubmit()
    if (outcome === 'success') finishOld({ ...account, name: 'Old saved name' })
    else failOld(new Error('old request failure'))
    await oldSave
    await flushPromises()
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect(state.submitting).toBe(true)
    expect((wrapper.get('#edit-account-name').element as HTMLInputElement).value).toBe('New draft')
    expect(wrapper.emitted('updated')?.length ?? 0).toBe(outcome === 'success' ? 1 : 0)
    finishNew({ ...nextAccount, name: 'New draft' })
    await newSave
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('preserves SIWC edit drafts on same-account updates and resets them on an account switch', async () => {
    const account = buildAccount({ type: 'oauth', credentials: { oauth_flow: 'siwc', client_id: 'own-registration', siwc_authorization_status: 'authorized', model_mapping: { original: 'original' } } })
    updateAccountMock.mockImplementation(async (_id, patch) => ({ ...account, ...patch }))
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('#edit-account-name').setValue('Draft name')
    wrapper.findComponent(ModelWhitelistSelectorStub).vm.$emit('update:modelValue', ['draft-slug'])
    const modelSettings = wrapper.get('[data-testid="openai-model-settings"]')
    await modelSettings.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    await modelSettings.findAll('button').find(button => button.text().includes('admin.accounts.addMapping'))!.trigger('click')
    await modelSettings.get('[placeholder="admin.accounts.requestModel"]').setValue('draft-alias')
    await modelSettings.get('[placeholder="admin.accounts.actualModel"]').setValue('draft-upstream')
    await wrapper.setProps({ account: { ...account, name: 'Server name', current_concurrency: 4, credentials: { ...account.credentials, siwc_authorization_status: 'revoked' } } })
    await flushPromises()
    expect((wrapper.get('#edit-account-name').element as HTMLInputElement).value).toBe('Draft name')
    expect(wrapper.findComponent(ModelWhitelistSelectorStub).props('modelValue')).toEqual(['draft-slug'])
    expect((wrapper.vm as any).modelMappings).toEqual([{ from: 'draft-alias', to: 'draft-upstream' }])
    expect(wrapper.get('[data-testid="fetch-upstream-models"]').attributes()).not.toHaveProperty('disabled')
    expect(wrapper.find('[data-testid="intelligence-account-settings"]').exists()).toBe(false)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0][1]).toMatchObject({ name: 'Draft name', credentials: { model_mapping: { 'draft-slug': 'draft-slug', 'draft-alias': 'draft-upstream' } } })
    await wrapper.setProps({ account: { ...account, id: 2, name: 'Other account', credentials: { ...account.credentials, model_mapping: { other: 'other' } } } })
    await flushPromises()
    expect((wrapper.get('#edit-account-name').element as HTMLInputElement).value).toBe('Other account')
    expect(wrapper.findComponent(ModelWhitelistSelectorStub).props('modelValue')).toEqual(['other'])
    expect((wrapper.vm as any).modelMappings).toEqual([])
    wrapper.unmount()
  })

  it('uses SIWC candidates in OpenAI catalog order and ignores a different account’s late refresh', async () => {
    const account = buildAccount({ type: 'oauth', credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } })
    getAvailableModelsMock.mockImplementation(async (id, options) => options?.refresh && id === account.id
      ? [{ id: 'slug-z', display_name: 'Visible Z' }, { id: 'slug-a', display_name: 'Visible A' }]
      : [])
    const wrapper = mountModal(account)
    await flushPromises()
    const selector = wrapper.findComponent(ModelWhitelistSelectorStub)
    expect(selector.props('availableModels')).toEqual([{ value: 'slug-z', label: 'Visible Z' }, { value: 'slug-a', label: 'Visible A' }])
    expect(selector.props('modelValue')).toEqual([])
    await wrapper.get('[data-testid="fetch-upstream-models"]').trigger('click')
    await flushPromises()
    expect(selector.props('modelValue')).toEqual(['slug-z', 'slug-a'])
    let resolve!: (value: unknown) => void
    getAvailableModelsMock.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    await wrapper.get('[data-testid="fetch-upstream-models"]').trigger('click')
    await wrapper.setProps({ account: { ...account, id: 2 } })
    await flushPromises()
    expect(getAvailableModelsMock).toHaveBeenCalledWith(2, { refresh: true })
    resolve([{ id: 'stale' }])
    await flushPromises()
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual([])
    expect(syncUpstreamModelsMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows read-only raw credentials and extra preview at the bottom for every account', () => {
    const wrapper = mountModal(buildAccount({
      credentials: {
        api_key: 'sk-raw-preview',
        base_url: 'https://api.openai.com',
        model_mapping: { 'gpt-5.4': 'gpt-5.4' }
      },
      extra: {
        openai_passthrough: true,
        nested: { enabled: true }
      }
    }))

    expect(wrapper.text()).toContain('admin.accounts.rawAccountPreview.title')

    const credentialsPreview = wrapper.get('[data-testid="raw-account-credentials-preview"]')
    const extraPreview = wrapper.get('[data-testid="raw-account-extra-preview"]')
    expect(credentialsPreview.attributes('readonly')).toBeDefined()
    expect(extraPreview.attributes('readonly')).toBeDefined()
    expect(JSON.parse((credentialsPreview.element as HTMLTextAreaElement).value)).toEqual({
      api_key: 'sk-raw-preview',
      base_url: 'https://api.openai.com',
      model_mapping: { 'gpt-5.4': 'gpt-5.4' }
    })
    expect(JSON.parse((extraPreview.element as HTMLTextAreaElement).value)).toEqual({
      openai_passthrough: true,
      nested: { enabled: true }
    })
  })

  it('loads OpenAI OAuth available models from the account API when the edit modal opens', async () => {
    getAvailableModelsMock.mockResolvedValueOnce([
      { id: 'gpt-local-free', display_name: 'GPT Local Free' },
      { id: 'gpt-local-paid', display_name: 'GPT Local Paid' }
    ])

    const wrapper = mountModal(buildAccount({
      name: 'OpenAI OAuth',
      type: 'oauth',
      credentials: {
        refresh_token: 'rt-test',
        model_mapping: { 'gpt-local-free': 'gpt-local-free' }
      },
      extra: { plan_type: 'free' }
    }))
    await flushPromises()

    expect(getAvailableModelsMock).toHaveBeenCalledWith(1)
    expect(wrapper.get('[data-testid="model-whitelist-available-models"]').text()).toBe('gpt-local-free,gpt-local-paid')
  })

  it('edits OpenAI FireFly accounts with anonymous credential count and optional proxy', async () => {
    const account = buildAccount({
      name: 'FireFly Direct',
      type: 'firefly',
      credentials: {
        anonymous_credential_count: '16'
      },
      proxy_id: null
    })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await flushPromises()

    expect(wrapper.text()).not.toContain('admin.accounts.accountType')
    expect(wrapper.text()).not.toContain('admin.accounts.firefly.title')
    expect(wrapper.get('[data-testid="firefly-auth-fields"]').findAll('button')).toHaveLength(2)
    expect(wrapper.get('[data-testid="firefly-auth-adobe"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="firefly-auth-anonymous"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.accounts.firefly.hint')
    expect(wrapper.text()).toContain('admin.accounts.firefly.anonymousCredentialCount')
    expect(wrapper.text()).not.toContain('admin.accounts.apiKey')
    expect(wrapper.text()).not.toContain('admin.accounts.leaveEmptyToKeep')
    expect(wrapper.find('[data-testid="kiro-account-fields"]').exists()).toBe(false)

    const countInput = wrapper.get('[data-testid="firefly-anonymous-credential-count"]')
    expect((countInput.element as HTMLInputElement).value).toBe('16')
    await countInput.setValue(24)

    const credentialsPreview = wrapper.get('[data-testid="raw-account-credentials-preview"]')
    expect((credentialsPreview.element as HTMLTextAreaElement).value).toContain('anonymous_credential_count')
    expect((credentialsPreview.element as HTMLTextAreaElement).value).toContain('16')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]).toMatchObject({
      type: 'firefly',
      credentials: { anonymous_credential_count: 24 },
      proxy_id: 0
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('api_key')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('refresh_token')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('access_token')
  })

  it.each(['', 'ims_cookie=replacement'])('edits Adobe credentials with an optional replacement: %s', async (cookie) => {
    const account = buildAccount({ type: 'firefly', credentials: { auth_mode: 'adobe', has_cookie_header: true, has_access_token: true, anonymous_credential_count: -1 } })
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.accountType')
    expect(wrapper.text()).not.toContain('admin.accounts.firefly.title')
    expect(wrapper.find('[data-testid="firefly-anonymous-credential-count"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="firefly-auth-adobe"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="firefly-auth-anonymous"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.accounts.firefly.cookiePresent')
    await wrapper.get('[data-testid="firefly-cookie"]').setValue(cookie)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toEqual({ auth_mode: 'adobe', ...(cookie ? { cookie_header: cookie } : {}) })
    wrapper.unmount()
  })

  it('blocks OpenAI FireFly edits when anonymous credential count is empty', async () => {
    const account = buildAccount({
      name: 'FireFly Direct',
      type: 'firefly',
      credentials: {
        anonymous_credential_count: 16
      },
      proxy_id: null
    })

    const wrapper = mountModal(account)
    await flushPromises()

    await wrapper.get('[data-testid="firefly-anonymous-credential-count"]').setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.firefly.anonymousCredentialCountInvalid')
  })

  it('fetches upstream model list into the edit account whitelist', async () => {
    getAvailableModelsMock.mockResolvedValue([
      { id: 'gpt-upstream-a', display_name: 'GPT Upstream A' },
      { id: 'gpt-upstream-b', display_name: 'GPT Upstream B' }
    ])
    const wrapper = mountModal(buildAccount({
      credentials: {
        api_key: 'sk-test',
        base_url: 'https://api.openai.com'
      }
    }))

    await wrapper.get('[data-testid="fetch-upstream-models"]').trigger('click')
    await flushPromises()

    expect(getAvailableModelsMock).toHaveBeenCalledWith(1, { refresh: true })
    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toContain('gpt-upstream-a,gpt-upstream-b')
    expect(showSuccessMock).toHaveBeenCalledWith('admin.accounts.fetchUpstreamModelsSuccess')
  })

  it('passes upstream model fetching controls into Kiro edit whitelist fields', async () => {
    getAvailableModelsMock.mockResolvedValue([
      { id: 'claude-sonnet-4.6', display_name: 'Sonnet 4.6' }
    ])
    const wrapper = mountModal(buildAccount({
      name: 'Kiro OAuth',
      platform: 'kiro',
      type: 'oauth',
      credentials: { access_token: 'at-test', region: 'us-east-1' }
    }))

    expect(wrapper.get('[data-testid="kiro-show-upstream-button"]').text()).toBe('true')

    await wrapper.get('[data-testid="kiro-fetch-upstream-models"]').trigger('click')
    await flushPromises()

    expect(getAvailableModelsMock).toHaveBeenCalledWith(1, { refresh: true })
    expect(wrapper.get('[data-testid="kiro-available-models"]').text()).toBe('claude-sonnet-4.6')
  })

  it('mounts only Kiro base fields in edit modal and keeps authorization panels in reauth flow', () => {
    const wrapper = mountModal(buildAccount({
      name: 'Kiro OAuth',
      platform: 'kiro',
      type: 'oauth',
      credentials: { access_token: 'at-test', region: 'us-east-1' },
      extra: { quota_limit: 100 }
    }))

    expect(wrapper.find('[data-testid="kiro-account-fields"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-token-import-panel"]').exists()).toBe(false)
  })

  it('renders Kiro API Key accounts with Kiro fields only, without generic API Key base URL fields', async () => {
    const wrapper = mountModal(buildAccount({
      name: 'Kiro API Key',
      platform: 'kiro',
      type: 'apikey',
      credentials: {
        api_key: 'kiro-api-key',
        access_token: 'stale-access-token',
        refresh_token: 'stale-refresh-token',
        expires_at: 1700000000,
        client_id: 'stale-client-id',
        client_secret: 'stale-client-secret',
        token_type: 'Bearer',
        scope: 'kiro:read kiro:write',
        expires_in: 3600,
        base_url: 'https://example.invalid',
        region: 'us-east-1',
        profile_arn: 'arn:aws:codewhisperer:us-east-1:123456789012:profile/test',
        model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
      },
      extra: { quota_limit: 100 }
    }))

    const fields = wrapper.get('[data-testid="kiro-account-fields"]')
    expect(fields.attributes('data-account-type')).toBe('apikey')
    expect(wrapper.text()).not.toContain('admin.accounts.baseUrl')
    expect(wrapper.text()).not.toContain('admin.accounts.leaveEmptyToKeep')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const credentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    expect(credentials).toMatchObject({
      api_key: 'kiro-api-key',
      region: 'us-east-1',
      profile_arn: 'arn:aws:codewhisperer:us-east-1:123456789012:profile/test',
      model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
    })
    expect(credentials).not.toHaveProperty('access_token')
    expect(credentials).not.toHaveProperty('refresh_token')
    expect(credentials).not.toHaveProperty('expires_at')
    expect(credentials).not.toHaveProperty('client_id')
    expect(credentials).not.toHaveProperty('client_secret')
    expect(credentials).not.toHaveProperty('token_type')
    expect(credentials).not.toHaveProperty('scope')
    expect(credentials).not.toHaveProperty('expires_in')
    expect(credentials).not.toHaveProperty('base_url')
  })

  it('allows clearing the concurrency input before entering a replacement value', async () => {
    const wrapper = mountModal(buildAccount({ concurrency: 12 }))
    const input = wrapper.get<HTMLInputElement>('[data-testid="account-concurrency"]')

    expect(input.element.value).toBe('12')

    await input.setValue('')

    expect(input.element.value).toBe('')
  })

  it('reopening the same account rehydrates the OpenAI whitelist from props', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2')

    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2-2025-12-11')

    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      'gpt-5.2': 'gpt-5.2'
    })
  })

  it('preserves model mappings when editing the whitelist', async () => {
    const account = buildAccount()
    account.credentials.model_mapping = {
      'gpt-5.2': 'gpt-5.2',
      'gpt-latest': 'gpt-5.2'
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2')

    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      'gpt-5.2-2025-12-11': 'gpt-5.2-2025-12-11',
      'gpt-latest': 'gpt-5.2'
    })
  })

  it('submits OpenAI compact mode and compact-only model mapping', async () => {
    const account = buildAccount()
    account.extra = {
      openai_compact_mode: 'force_on'
    }
    account.credentials = {
      ...account.credentials,
      compact_model_mapping: {
        'gpt-5.4': 'gpt-5.4-openai-compact'
      }
    }
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_compact_mode).toBe('force_on')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.compact_model_mapping).toEqual({
      'gpt-5.4': 'gpt-5.4-openai-compact'
    })
  })

  it('shows header override for OpenAI API Key and OAuth edit', async () => {
    const apiKeyWrapper = mountModal(buildAccount())
    expect(apiKeyWrapper.text()).toContain('admin.accounts.headerOverride.title')

    const oauthWrapper = mountModal(buildAccount({
      name: 'OpenAI OAuth',
      type: 'oauth',
      credentials: {
        refresh_token: 'rt-test',
        model_mapping: { 'gpt-5.2': 'gpt-5.2' }
      }
    }))
    expect(oauthWrapper.text()).toContain('admin.accounts.headerOverride.title')
  })

  it('persists model-scoped header overrides when saving OpenAI OAuth accounts', async () => {
    const account = buildAccount({
      name: 'OpenAI OAuth',
      type: 'oauth',
      credentials: {
        refresh_token: 'rt-test',
        model_mapping: { 'gpt-5.2': 'gpt-5.2' },
        header_override_enabled: true,
        header_overrides: { 'user-agent': 'ua', 'X-Trace: Model-A ': ' trace ' }
      }
    })
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const credentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    expect(credentials?.header_override_enabled).toBe(true)
    expect(credentials?.header_overrides).toEqual({ 'user-agent': 'ua', 'x-trace:Model-A': 'trace' })
    expect(credentials?.model_mapping).toEqual({
      'gpt-5.2': 'gpt-5.2'
    })
    wrapper.unmount()
  })

  it('loads and submits Grok OAuth model mapping edits', async () => {
    const account = buildGrokOAuthAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.text()).toContain('Imagine Image')
    expect(wrapper.text()).toContain('Imagine Video')

    const inputWithValue = (value: string) => {
      const input = wrapper
        .findAll('input')
        .find((input) => (input.element as HTMLInputElement).value === value)
      expect(input).toBeTruthy()
      return input!
    }

    await inputWithValue('grok-latest').setValue('grok')
    await inputWithValue('grok-4.3').setValue('grok-build-0.1')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      grok: 'grok-build-0.1'
    })
  })

  it('uses the official xAI base URL when a Grok API-key account omits base_url', async () => {
    const account = buildGrokAPIKeyAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect((wrapper.get('input[placeholder="https://api.x.ai/v1"]').element as HTMLInputElement).value)
      .toBe('https://api.x.ai/v1')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.base_url).toBe('https://api.x.ai/v1')
  })

  it('only submits model mapping credentials when saving an OpenAI spark shadow account', async () => {
    authIsSimpleMode.value = false
    const account = buildOpenAISparkShadowAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="set-shadow-group"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.group_ids).toEqual([7])
    expect(payload?.credentials).toEqual({
      model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark'
      },
      compact_model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark-compact'
      }
    })
  })

  it('submits OpenAI APIKey Responses support override mode', async () => {
    const account = buildAccount()
    account.extra = {
      openai_responses_mode: 'force_chat_completions',
      openai_responses_supported: false
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="openai-responses-mode-select"]').setValue('force_responses')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_mode).toBe('force_responses')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_supported).toBe(false)
  })

  it('clears OpenAI APIKey Responses override when set back to auto', async () => {
    const account = buildAccount()
    account.extra = {
      openai_responses_mode: 'force_chat_completions',
      openai_responses_supported: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="openai-responses-mode-select"]').setValue('auto')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_responses_mode')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_supported).toBe(true)
  })

  it('submits OpenAI APIKey endpoint capabilities from credentials', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['chat_completions']
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.findAll('input[type="checkbox"]').some((input) => (input.element as HTMLInputElement).checked)).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'chat_completions'
    ])
  })

	it('submits OpenAI quota auto-pause thresholds in extra', async () => {
	  const account = buildAccount()
	  account.extra = {
		auto_pause_5h_threshold: 0.9,
		auto_pause_7d_threshold: 0.8
	  }
	  updateAccountMock.mockReset()
	  checkMixedChannelRiskMock.mockReset()
	  checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
	  updateAccountMock.mockResolvedValue(account)

	  const wrapper = mountModal(account)

	  await wrapper.get('[data-testid="auto-pause-5h-threshold"]').setValue('95')
	  await wrapper.get('[data-testid="auto-pause-7d-threshold"]').setValue('96')
	  await wrapper.get('form#edit-account-form').trigger('submit.prevent')

	  expect(updateAccountMock).toHaveBeenCalledTimes(1)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_5h_threshold).toBe(0.95)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_7d_threshold).toBe(0.96)
	})

	it('submits OpenAI quota auto-pause disable flag in extra', async () => {
	  // Toggling the per-account disable flag must persist as auto_pause_5h_disabled
	  // so an admin can exempt one account from auto-pause even when a global default
	  // threshold is configured (otherwise leaving the threshold blank would silently
	  // fall back to the global default).
	  const account = buildAccount()
	  updateAccountMock.mockReset()
	  checkMixedChannelRiskMock.mockReset()
	  checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
	  updateAccountMock.mockResolvedValue(account)

	  const wrapper = mountModal(account)

	  await wrapper.get('[data-testid="auto-pause-5h-disabled"]').trigger('click')
	  await wrapper.get('form#edit-account-form').trigger('submit.prevent')

	  expect(updateAccountMock).toHaveBeenCalledTimes(1)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_5h_disabled).toBe(true)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_7d_disabled).toBeUndefined()
	})

  it('keeps at least one OpenAI APIKey endpoint capability selected', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['chat_completions']
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    const chatCheckbox = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-chat_completions"]'
    )
    const embeddingsCheckbox = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-embeddings"]'
    )

    expect(chatCheckbox.element.checked).toBe(true)
    expect(embeddingsCheckbox.element.checked).toBe(false)

    await chatCheckbox.setValue(false)

    expect(chatCheckbox.element.checked).toBe(true)
    expect(embeddingsCheckbox.element.checked).toBe(false)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'chat_completions'
    ])
  })

  it('disables text generation protocol when only embeddings requests are accepted', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['embeddings']
    account.extra = {
      openai_responses_mode: 'force_responses',
      openai_responses_supported: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    const responsesModeSelect = wrapper.get<HTMLSelectElement>(
      '[data-testid="openai-responses-mode-select"]'
    )

    expect(responsesModeSelect.element.disabled).toBe(true)
    expect(wrapper.find('[data-testid="openai-responses-mode-not-applicable"]').exists()).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'embeddings'
    ])
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_responses_mode')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_supported).toBe(true)
  })

  it('submits Codex image tool force-inject mode as bridge override', async () => {
    const account = buildAccount()
    account.extra = {
      codex_image_generation_bridge: false,
      codex_image_generation_bridge_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('button[data-testid="codex-image-tool-enabled"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_image_generation_bridge).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_bridge_enabled')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_explicit_tool_policy')
  })

  it('submits Codex image tool no-injection mode without strip policy', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('button[data-testid="codex-image-tool-disabled"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_image_generation_bridge).toBe(false)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_explicit_tool_policy')
  })

  it('submits Codex image tool block mode as strip policy and clears bridge override', async () => {
    const account = buildAccount()
    account.extra = {
      codex_image_generation_bridge: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('button[data-testid="codex-image-tool-block"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_image_generation_explicit_tool_policy).toBe('strip')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_bridge')
  })

  it('loads strip policy as block mode and clears both keys when reset to inherit', async () => {
    const account = buildAccount()
    account.extra = {
      codex_image_generation_explicit_tool_policy: 'strip'
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('button[data-testid="codex-image-tool-inherit"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_explicit_tool_policy')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_bridge')
  })

  it('setup-token account can select and submit OAuth WS mode', async () => {
    const account = buildOpenAISetupTokenAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="edit-openai-ws-mode-select"]').setValue('http_bridge')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_oauth_responses_websockets_v2_mode).toBe('http_bridge')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_oauth_responses_websockets_v2_enabled).toBe(true)
  })

  it('allows saving apikey account when backend redacted api_key but credentials_status reports it exists', async () => {
    // 新前端 + 新后端：响应已脱敏，credentials 里没有 api_key，credentials_status.has_api_key=true
    const account = buildAccount()
    account.credentials = {
      base_url: 'https://api.openai.com',
      model_mapping: { 'gpt-5.2': 'gpt-5.2' }
    }
    account.credentials_status = { has_api_key: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    // 用户未输入新 key 时，payload 不应带 api_key，由后端合并保留旧值
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('api_key')
  })

  it('hides account scheduling threshold override for OpenAI Web accounts', () => {
    const type = 'web'
    const wrapper = mountModal(buildAccount({
      name: 'OpenAI Web',
      type,
      credentials: {
        account_scheduling_threshold: 42
      }
    }))

    expect(wrapper.find('[data-testid="account-scheduling-threshold-section"]').exists()).toBe(false)
  })

  it('keeps account scheduling threshold override visible for supported non-Web accounts', () => {
    const accounts = [
      buildAccount({
        credentials: {
          api_key: 'sk-test',
          base_url: 'https://api.openai.com',
          account_scheduling_threshold: 42
        }
      }),
      buildAccount({
        name: 'Anthropic OAuth',
        platform: 'anthropic',
        type: 'oauth',
        credentials: {
          refresh_token: 'anthropic-rt',
          account_scheduling_threshold: 42
        }
      }),
      buildGrokOAuthAccount()
    ]
    accounts[2].credentials.account_scheduling_threshold = 42

    for (const account of accounts) {
      const wrapper = mountModal(account)
      expect(wrapper.find('[data-testid="account-scheduling-threshold-section"]').exists()).toBe(true)
      wrapper.unmount()
    }
  })

  it('loads OpenAI Web accounts and preserves the canonical type when saving', async () => {
    const account = buildAccount({
      name: 'OpenAI Web',
      type: 'web',
      credentials: {
        email: 'web@example.com',
        mail_provider_id: 1,
        mailbox_id: 10
      }
    })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue({ ...account, type: 'web' })

    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="openai-login-email"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-login-provider-mailbox"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.openaiLogin.summaryDescription')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.codexCLIOnly')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]).toMatchObject({ type: 'web' })
    expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('credentials')
  })

  it('loads and saves OpenAI Web model mappings without returning sensitive credentials', async () => {
    const account = buildAccount({
      name: 'OpenAI Web Mapping',
      type: 'web',
      credentials: {
        access_token: 'secret-access',
        cookie_header: 'session=secret',
        model_mapping: {
          'gpt-latest': 'gpt-5.4'
        },
        account_scheduling_threshold: 42
      }
    })
    updateAccountMock.mockResolvedValue(account)
    getAvailableModelsMock.mockRejectedValueOnce(new Error('use defaults'))

    const wrapper = mountModal(account)

    const whitelistButton = wrapper.findAll('button').find((button) => button.text() === 'admin.accounts.modelWhitelist')
    expect(whitelistButton).toBeDefined()
    await whitelistButton!.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="model-whitelist-available-models"]').text()).toBe('')
    const mappingButton = wrapper.findAll('button').find((button) => button.text() === 'admin.accounts.modelMapping')
    await mappingButton!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toEqual({
      model_mapping: {
        'gpt-latest': 'gpt-5.4'
      }
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty(
      'account_scheduling_threshold'
    )
  })

  it('builds Web presets from the actual account image catalog and retains manual whitelist edits', async () => {
    let resolveCatalog!: (models: Array<{ id: string }>) => void
    getAvailableModelsMock.mockImplementationOnce(() => new Promise(resolve => { resolveCatalog = resolve }))
    const account = buildAccount({ type: 'web', credentials: { client_id: 'platform-client', model_mapping: { 'saved-image': 'saved-image' } } })
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    const selector = wrapper.getComponent({ name: 'ModelWhitelistSelector' })
    selector.vm.$emit('update:modelValue', ['manual-image'])
    await flushPromises()
    resolveCatalog([{ id: 'image-alias' }, { id: 'gpt-image-2' }])
    await flushPromises()
    expect(wrapper.get('[data-testid="model-whitelist-available-models"]').text()).toBe('image-alias,gpt-image-2')
    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('manual-image')
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    expect(wrapper.findAll('button').some(button => button.text().includes('GPT-5'))).toBe(false)
    await wrapper.findAll('button').find(button => button.text() === '+ image-alias')!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      'manual-image': 'manual-image', 'image-alias': 'image-alias'
    })
    wrapper.unmount()
  })

  it('keeps Codex presets for Web Agent Identity with a normalized auth mode', async () => {
    const wrapper = mountModal(buildAccount({ type: 'web', credentials: { auth_mode: ' AgentIdentity ' } }))
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.modelMapping')!.trigger('click')
    expect(wrapper.findAll('button').some(button => button.text().includes('GPT-5'))).toBe(true)
    wrapper.unmount()
  })

  it('allows saving apikey account against legacy backend without credentials_status', async () => {
    // 新前端 + 旧后端：credentials_status 缺失，但 credentials.api_key 仍是明文，应允许保存
    const account = buildAccount()
    // 显式确保没有 credentials_status
    expect(account.credentials_status).toBeUndefined()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    // 旧后端响应未脱敏，原 api_key 会随 currentCredentials 一起传回去（旧行为，等价于无操作）
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.api_key).toBe('sk-test')
  })

  it('blocks apikey save when neither credentials_status nor legacy api_key indicates existence', async () => {
    const account = buildAccount()
    account.credentials = {
      base_url: 'https://api.openai.com'
    }
    // 既没有 credentials_status 也没有旧的 api_key
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).not.toHaveBeenCalled()
  })

  it('allows saving Vertex SA account when backend redacted service_account_json but credentials_status reports it exists', async () => {
    // 新前端 + 新后端：响应已脱敏，credentials 里没有 service_account_json，credentials_status.has_service_account_json=true
    const account = buildVertexAccount()
    account.credentials = {
      project_id: 'demo-project',
      client_email: 'sa@example.iam.gserviceaccount.com',
      location: 'us-central1',
      tier_id: 'vertex'
    }
    account.credentials_status = { has_service_account_json: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.project_id).toBe('demo-project')
  })

  it('allows saving Vertex SA account against legacy backend without credentials_status', async () => {
    // 新前端 + 旧后端：credentials_status 缺失，但 credentials.service_account_json 仍是明文，应允许保存
    const account = buildVertexAccount()
    expect(account.credentials_status).toBeUndefined()
    expect(account.credentials.service_account_json).toBeTruthy()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
  })

  it('blocks Vertex SA save when neither credentials_status nor legacy json indicates existence', async () => {
    const account = buildVertexAccount()
    account.credentials = {
      project_id: 'demo-project',
      client_email: 'sa@example.iam.gserviceaccount.com',
      location: 'us-central1',
      tier_id: 'vertex'
    }
    // 既没有 credentials_status 也没有旧的 service_account_json
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).not.toHaveBeenCalled()
  })

  it('loads and submits Antigravity configured project fallback', async () => {
    const account = buildAntigravityAccount('configured-project')
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const input = wrapper.get<HTMLInputElement>('[data-testid="antigravity-project-id-input"]')
    expect(input.element.value).toBe('configured-project')

    await input.setValue('  updated-project  ')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.antigravity_project_id).toBe(
      'updated-project'
    )
  })

  it('clears Antigravity configured project fallback when input is empty', async () => {
    const account = buildAntigravityAccount('configured-project')
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const input = wrapper.get<HTMLInputElement>('[data-testid="antigravity-project-id-input"]')

    await input.setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty(
      'antigravity_project_id'
    )
  })

  it('preserves empty OpenAI OAuth model mapping when saving without editing models', async () => {
    const account = buildAccount({
      type: 'oauth',
      credentials: {
        access_token: 'oauth-token',
        base_url: 'https://api.openai.com'
      }
    })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('model_mapping')
  })

  it('uses OpenAI API Key upstream protocol to hide conflicting controls and submit explicit chat_completions payload', async () => {
    const account = buildAccount({
      credentials: {
        api_key: 'sk-test',
        base_url: 'https://api.openai.com',
        model_mapping: {
          'gpt-5.2': 'gpt-5.2'
        },
        compact_model_mapping: {
          'gpt-5.4': 'gpt-5.4-openai-compact'
        }
      },
      extra: {
        openai_responses_mode: 'force_chat_completions',
        openai_passthrough: true,
        openai_compact_mode: 'force_on',
        openai_apikey_responses_websockets_v2_mode: 'passthrough',
        openai_apikey_responses_websockets_v2_enabled: true
      }
    })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.text()).not.toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactModelMapping')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.imagesBackend')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_responses_mode: 'force_chat_completions',
      openai_apikey_responses_websockets_v2_mode: 'off',
      openai_apikey_responses_websockets_v2_enabled: false
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_passthrough')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_compact_mode')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('compact_model_mapping')
  })

  it('initializes and submits OpenAI OAuth web backend setting', async () => {
    const account = buildAccount({
      type: 'oauth',
      credentials: {
        access_token: 'oauth-token',
        base_url: 'https://api.openai.com'
      },
      extra: {
        openai_oauth_web_backend_enabled: true
      }
    })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[aria-label="admin.accounts.openai.imagesBackend"]')

    expect(toggle.attributes('aria-checked')).toBe('true')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_oauth_web_backend_enabled: true
    })
  })

  it('treats legacy-only OpenAI OAuth images backend as enabled and rewrites canonical web key on save', async () => {
    const account = buildAccount({
      type: 'oauth',
      credentials: {
        access_token: 'oauth-token',
        base_url: 'https://api.openai.com'
      },
      extra: {
        openai_oauth_images_backend_enabled: true
      }
    })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[aria-label="admin.accounts.openai.imagesBackend"]')

    expect(toggle.attributes('aria-checked')).toBe('true')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_oauth_web_backend_enabled: true
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })

  it('does not leak OpenAI Login session or cookie credentials when saving', async () => {
    const account = buildAccount({
      name: 'OpenAI Login',
      type: 'web',
      credentials: {
        email: 'login@example.com',
        mail_provider_id: 1,
        mailbox_id: 10,
        access_token: 'secret-access',
        session: {
          cookie_header: 'session=secret',
          cookies: [{ name: 'session', value: 'secret' }]
        },
        cookie_header: 'session=secret'
      },
      extra: {
        openai_login_backend_enabled: true
      }
    })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.text()).not.toContain('admin.accounts.openaiLogin.summaryDescription')
    expect(wrapper.text()).not.toContain('admin.accounts.openaiLogin.providerMailbox')
    expect(wrapper.text()).not.toContain('login@example.com')
    expect(wrapper.find('[data-testid="auto-pause-5h-threshold"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="auto-pause-7d-threshold"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.autoPauseOnExpired')
    expect(wrapper.text()).not.toContain('secret-access')
    expect(wrapper.text()).not.toContain('session=secret')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload).not.toHaveProperty('credentials')
    expect(payload).not.toHaveProperty('auto_pause_on_expired')
    expect(payload).not.toHaveProperty('extra')
  })

  it('submits explicit false when disabling OpenAI OAuth web backend', async () => {
    const account = buildAccount({
      type: 'oauth',
      credentials: {
        access_token: 'oauth-token',
        base_url: 'https://api.openai.com'
      },
      extra: {
        openai_oauth_web_backend_enabled: true
      }
    })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[aria-label="admin.accounts.openai.imagesBackend"]')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_oauth_web_backend_enabled: false
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })
})
