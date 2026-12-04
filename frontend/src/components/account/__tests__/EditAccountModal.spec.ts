import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, nextTick } from 'vue'

beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(getGoogleSettings).mockReset().mockResolvedValue({ antigravity_model_ids: ['configured-ag'], antigravity_hidden_quota_windows: [] })
  vi.mocked(updateGoogleSettings).mockReset()
})
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import {
  BUILTIN_PLATFORM_CATALOG,
  resetPlatformCatalog,
  setPlatformCatalog
} from '@/constants/platformCatalog'
import { getGoogleSettings, updateGoogleSettings } from '@/api/admin/settings'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import zhAccountMessages from '@/i18n/locales/zh/admin/accounts'

const { updateAccountMock, checkMixedChannelRiskMock, previewUpstreamGroup, getAvailableModelsMock, syncUpstreamModelsMock, showErrorMock, authIsSimpleMode } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  previewUpstreamGroup: vi.fn(),
  getAvailableModelsMock: vi.fn().mockResolvedValue([]),
  syncUpstreamModelsMock: vi.fn(),
  showErrorMock: vi.fn(),
  checkMixedChannelRiskMock: vi.fn(),
  authIsSimpleMode: { value: true }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
    showInfo: vi.fn()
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
      previewUpstreamGroup,
      getAvailableModels: getAvailableModelsMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock
    },
    settings: {
      getWebSearchEmulationConfig: vi.fn().mockResolvedValue({ enabled: false, providers: [] }),
      getSettings: vi.fn().mockResolvedValue({})
    },
    virtualGroups: {
      list: vi.fn().mockResolvedValue([])
    },
    tlsFingerprintProfiles: {
      list: vi.fn().mockResolvedValue([])
    }
  }
}))

vi.mock('@/api/admin/settings', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/admin/settings')>(),
  getGoogleSettings: vi.fn().mockResolvedValue({
    antigravity_model_ids: ['configured-ag'],
    antigravity_hidden_quota_windows: [],
  }),
  updateGoogleSettings: vi.fn(),
  getOpenAISettings: vi.fn().mockResolvedValue({
    openai_intelligence_detection: { engine: 'lm-detector', enabled: true, rules: [{ model: 'global', mode: 'observe' }] },
  }),
  getIntelligenceBank: vi.fn().mockRejectedValue(new Error('Intelligence bank unavailable')),
}))

vi.mock('@/api/admin/accounts', () => ({
  accountsAPI: { syncUpstreamModels: syncUpstreamModelsMock },
  getAntigravityDefaultModelMapping: vi.fn()
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const poolMessages = zhAccountMessages.accounts.proxyPool
        if (key === 'admin.accounts.proxyPool.count') return poolMessages.count
        if (key === 'admin.accounts.proxyPool.concurrency') return poolMessages.concurrency
        if (key === 'admin.accounts.proxyPool.balanceHint') return poolMessages.balanceHint
        if (key === 'admin.accounts.proxyPool.concurrencyHint') return poolMessages.concurrencyHint
        if (key === 'admin.accounts.proxyPool.effectiveConcurrency') {
          return `${key}:${String(params?.value)}`
        }
        if (key === 'admin.accounts.proxyPool.assigned') {
          return `${key}:${String(params?.assigned)}/${String(params?.desired)}`
        }
        return key
      }
    })
  }
})

import EditAccountModal from '../EditAccountModal.vue'
import { getAntigravityDefaultModelMapping } from '@/api/admin/accounts'
import { resolveOpenAIEndpointCapabilities, isOpenAITextAsImageEligible } from '../credentialsBuilder'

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
    modelMappings: { type: Array, default: () => [] },
    availableModels: Array,
    accountId: Number,
    showUpstreamModelsButton: Boolean,
    modelValue: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue', 'fetch-upstream-models', 'upstream-catalog'],
  template: `
    <div>
      <button v-if="showUpstreamModelsButton" type="button" data-testid="fetch-upstream-models" @click="$emit('fetch-upstream-models')">fetch</button>
      <button
        type="button"
        data-testid="rewrite-to-snapshot"
        @click="$emit('update:modelValue', ['gpt-5.2-2025-12-11'])"
      >
        rewrite
      </button>
      <span data-testid="model-whitelist-value">
        {{ Array.isArray(modelValue) ? modelValue.join(',') : '' }}
      </span>
    </div>
  `
})

const ProxySelectorStub = defineComponent({
  name: 'ProxySelector',
  props: {
    modelValue: {
      type: [Number, null],
      default: null
    },
    proxies: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue'],
  template: `
    <select
      data-testid="proxy-selector"
      :value="modelValue ?? ''"
      @change="$emit('update:modelValue', $event.target.value ? Number($event.target.value) : null)"
    >
      <option value="">none</option>
      <option v-for="proxy in proxies" :key="proxy.id" :value="proxy.id">
        {{ proxy.name }}
      </option>
    </select>
  `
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

function buildAccount() {
  return {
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
  } as any
}

function buildProxyPoolAccount({
  perIPConcurrency = 8,
  assignment = { assigned_count: 1, status: 'ready' }
}: {
  perIPConcurrency?: number
  assignment?: { assigned_count?: number; status?: string } | null
} = {}) {
  const account = buildAccount()
  return {
    ...account,
    proxy_id: 9,
    proxy_pool_config: { count: 8, concurrency: perIPConcurrency },
    proxy_pool_assignment: assignment === null
      ? null
      : {
          desired_count: 8,
          available_count: assignment.assigned_count ?? 0,
          effective_concurrency: 0,
          status: assignment.status ?? 'ready',
          ...assignment
        },
    concurrency: 64
  } as any
}

function buildSIWCProxyPoolAccount(overrides: Record<string, unknown> = {}) {
  return {
    ...buildProxyPoolAccount(),
    type: 'oauth',
    parent_account_id: 2,
    upstream_protocol: 'siwc',
    quota_dimension: 'global',
    credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'pending' },
    ...overrides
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

function buildOpenAIOAuthParentAccount() {
  return {
    ...buildAccount(),
    id: 7,
    name: 'OpenAI OAuth Parent',
    type: 'oauth',
    parent_account_id: null,
    credentials: { access_token: 'oauth-token' },
    extra: {}
  } as any
}

function mountModal(account = buildAccount(), proxies: any[] = [], renderGroupSelector = false, realModels = false, realSelect = false, realDialog = false, idPrefix?: string) {
  return mount(EditAccountModal, {
    attachTo: realSelect ? document.body : undefined,
    props: {
      show: true,
      account,
      proxies,
      groups: []
    },
    global: {
      ...(idPrefix ? { config: { idPrefix } } : {}),
      stubs: {
        BaseDialog: realDialog ? false : BaseDialogStub,
        Select: realSelect ? false : SelectStub,
        Icon: true,
        ProxySelector: ProxySelectorStub,
        GroupSelector: renderGroupSelector ? false : GroupSelectorStub,
        ModelWhitelistSelector: realModels ? false : ModelWhitelistSelectorStub
      }
    }
  })
}

async function settleDialogTransitions() {
  await flushPromises()
  await new Promise<void>(resolve => window.requestAnimationFrame(() => window.requestAnimationFrame(() => resolve())))
  await nextTick()
}

const openAIEndpointCapabilities = [
  'chat_completions',
  'embeddings',
  'images_generations',
  'images_edits',
  'seedance',
  'seedream'
] as const

function getOpenAICapabilityCheckbox(
  wrapper: ReturnType<typeof mountModal>,
  capability: (typeof openAIEndpointCapabilities)[number]
) {
  return wrapper.get<HTMLInputElement>(
    `[data-testid="openai-endpoint-capability-${capability}"]`
  )
}

function expectOpenAICapabilitySelection(
  wrapper: ReturnType<typeof mountModal>,
  selected: readonly (typeof openAIEndpointCapabilities)[number][]
) {
  for (const capability of openAIEndpointCapabilities) {
    expect(getOpenAICapabilityCheckbox(wrapper, capability).element.checked).toBe(
      selected.includes(capability)
    )
  }
}

describe('EditAccountModal', () => {
  it.each(['mixed-scheduling', 'allow-overages'])('keeps Antigravity %s help and drafts through focus, pinning and layered dismissal', async testId => {
    const wrapper = mountModal(buildAntigravityAccount(), [], false, false, true, true)
    try {
      await wrapper.setProps({ onClose: () => { void wrapper.setProps({ show: false }) } })
      await flushPromises()
      const name = new DOMWrapper(document.querySelector<HTMLInputElement>('[data-tour="edit-account-form-name"]')!)
      await name.setValue('Unsaved help draft')
      const trigger = new DOMWrapper(document.querySelector<HTMLButtonElement>(`[data-testid="antigravity-${testId}-help"]`)!)
      const container = new DOMWrapper(trigger.element.parentElement!)
      expect(trigger.attributes('type')).toBe('button')
      const tooltip = document.getElementById(trigger.attributes('aria-controls'))!
      expect(tooltip.closest('#edit-account-form')).toBeNull()
      trigger.element.focus()
      await nextTick()
      await container.trigger('mouseenter')
      await container.trigger('mouseleave')
      expect(tooltip.style.display).not.toBe('none')
      await trigger.trigger('keydown', { key: 'Escape' })
      expect(tooltip.style.display).toBe('none')
      expect(name.element.value).toBe('Unsaved help draft')
      expect(wrapper.emitted('close')).toBeUndefined()
      // JSDOM 不合成触摸后的 click，显式回放轻触和兼容 click。
      for (const open of [true, false, true]) {
        await trigger.trigger('touchstart')
        await trigger.trigger('touchend')
        await trigger.trigger('click')
        expect(tooltip.style.display !== 'none').toBe(open)
      }
      await container.trigger('mouseenter')
      await container.trigger('mouseleave')
      expect(tooltip.style.display).not.toBe('none')
      await trigger.trigger('keydown', { key: 'Escape' })
      expect(tooltip.style.display).toBe('none')
      expect(name.element.value).toBe('Unsaved help draft')
      expect(wrapper.emitted('close')).toBeUndefined()
      await trigger.trigger('keydown', { key: 'Escape' })
      await settleDialogTransitions()
      expect(wrapper.emitted('close')).toHaveLength(1)
      expect(document.querySelector('[aria-modal="true"]')).toBeNull()
    } finally {
      wrapper.unmount()
    }
  })

  it('keeps the edited account draft when Escape dismisses request-mode options before the real dialog', async () => {
    const account = buildAntigravityAccount()
    updateAccountMock.mockClear()
    const wrapper = mountModal(account, [], false, false, true, true)
    try {
      await wrapper.setProps({ onClose: () => { void wrapper.setProps({ show: false }) } })
      await flushPromises()
      const name = new DOMWrapper(document.querySelector<HTMLInputElement>('[data-tour="edit-account-form-name"]')!)
      await name.setValue('Unsaved account draft')
      const trigger = new DOMWrapper(document.querySelector<HTMLButtonElement>('#edit-antigravity-request-mode')!)
      await trigger.trigger('click')
      await nextTick()
      expect(document.activeElement?.getAttribute('role')).toBe('listbox')
      document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      await settleDialogTransitions()
      expect(document.querySelector('[role="listbox"]')).toBeNull()
      expect(document.querySelector('[aria-modal="true"]')).not.toBeNull()
      expect(wrapper.emitted('close')).toBeUndefined()
      expect(name.element.value).toBe('Unsaved account draft')
      expect(document.activeElement).toBe(trigger.element)
      expect(account.name).toBe('Antigravity OAuth')
      expect(updateAccountMock).not.toHaveBeenCalled()

      await trigger.trigger('keydown', { key: 'Escape' })
      await settleDialogTransitions()
      expect(wrapper.emitted('close')).toHaveLength(1)
      expect(document.querySelector('[aria-modal="true"]')).toBeNull()
    } finally {
      wrapper.unmount()
    }
  })

  it('saves the default request mode selected by touch through the shared Select and preserves account data', async () => {
    const account = buildAntigravityAccount()
    account.extra = { antigravity_request_mode: 'ide', keep_me: { retained: true } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account, [], false, false, true)
    const tap = async (element: HTMLElement) => {
      const target = new DOMWrapper(element)
      // JSDOM 不合成触摸后的 click，显式回放轻触和兼容 click。
      await target.trigger('touchstart')
      await target.trigger('touchend')
      await target.trigger('click')
      await flushPromises()
    }
    try {
      await flushPromises()
      await tap(wrapper.get<HTMLButtonElement>('button#edit-antigravity-request-mode').element)
      await tap(document.querySelector<HTMLElement>('[role="listbox"] [role="option"]')!)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      const saved = updateAccountMock.mock.calls.at(-1)![1]
      expect(saved.extra).toMatchObject({ keep_me: { retained: true } })
      expect(saved.extra).not.toHaveProperty('antigravity_request_mode')
      expect(saved.credentials).toMatchObject(account.credentials)
    } finally {
      wrapper.unmount()
    }
  })

  it.each([undefined, '', 'default', 'ide'])('loads Antigravity request mode %s and preserves other extra on save', async mode => {
    const account = buildAntigravityAccount()
    account.extra = { keep_me: { retained: true }, ...(mode === undefined ? {} : { antigravity_request_mode: mode }) }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    const selector = () => wrapper.get<HTMLSelectElement>('[data-testid="antigravity-request-mode"]')
    expect(selector().element.value).toBe(mode === 'ide' ? 'ide' : 'default')
    wrapper.getComponent('[data-testid="antigravity-request-mode"]').vm.$emit('update:modelValue', 'unsupported')
    await nextTick()
    expect(selector().element.value).toBe(mode === 'ide' ? 'ide' : 'default')
    await selector().setValue('ide')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const firstSave = updateAccountMock.mock.calls.at(-1)![1]
    expect(firstSave.extra).toMatchObject({ keep_me: { retained: true }, antigravity_request_mode: 'ide' })
    expect(firstSave.credentials).toMatchObject(account.credentials)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, account: { ...account, extra: firstSave.extra } })
    expect(selector().element.value).toBe('ide')
    await selector().setValue('default')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const secondSave = updateAccountMock.mock.calls.at(-1)![1]
    expect(secondSave.extra).toMatchObject({ keep_me: { retained: true } })
    expect(secondSave.extra).not.toHaveProperty('antigravity_request_mode')
    wrapper.unmount()
  })

  it('shows request mode only for Antigravity OAuth accounts', async () => {
    const account = buildAntigravityAccount()
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.find('[data-testid="antigravity-request-mode"]').exists()).toBe(true)
    await wrapper.setProps({ account: { ...account, type: 'apikey' } })
    expect(wrapper.find('[data-testid="antigravity-request-mode"]').exists()).toBe(false)
    await wrapper.setProps({ account: { ...account, platform: 'gemini' } })
    expect(wrapper.find('[data-testid="antigravity-request-mode"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each(['loaded', 'failed'])('preserves Antigravity account mappings with a %s display catalog', async mode => {
    const account = buildAntigravityAccount()
    account.credentials.model_mapping = { 'custom-*': 'upstream-target', 'hidden-old': 'hidden-target' }
    const settings = useGoogleSettingsStore()
    settings.settings = { antigravity_model_ids: ['last-known'], antigravity_hidden_quota_windows: [] }
    if (mode === 'failed') vi.mocked(getGoogleSettings).mockRejectedValueOnce(new Error('unavailable'))
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const load = vi.spyOn(settings, 'load')
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'tier-candidate' }])
    const wrapper = mountModal(account)
    await flushPromises()
    expect(load).toHaveBeenCalledWith({ force: true })
    expect(getAvailableModelsMock).toHaveBeenCalledWith(account.id, { refresh: true })
    expect(wrapper.findAll('button').some(button => button.text() === '+ tier-candidate')).toBe(true)
    const setup = (wrapper.vm as any).$.setupState
    const mappings = { ...account.credentials.model_mapping }
    const catalogCalls = getAvailableModelsMock.mock.calls.length
    for (const requestMode of ['ide', 'default'] as const) {
      await wrapper.get('[data-testid="antigravity-request-mode"]').setValue(requestMode)
      expect(setup.antigravityModelDraft.serialize()).toEqual(mappings)
    }
    expect(wrapper.findAll('button').some(button => button.text() === '+ tier-candidate')).toBe(true)
    expect(getAvailableModelsMock).toHaveBeenCalledTimes(catalogCalls)
    expect(getAntigravityDefaultModelMapping).not.toHaveBeenCalled()
    vi.mocked(updateGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['saved-custom'], antigravity_hidden_quota_windows: []
    })
    await settings.save({ antigravity_model_ids: ['saved-custom'] })
    await flushPromises()
    expect(wrapper.findAll('button').some(button => button.text() === '+ tier-candidate')).toBe(true)
    expect(wrapper.findAll<HTMLInputElement>('input[placeholder="admin.accounts.requestModel"]').map(input => input.element.value))
      .toEqual(['custom-*', 'hidden-old'])
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials.model_mapping).toEqual(account.credentials.model_mapping)
    wrapper.unmount()
  })

  it('reloads Antigravity candidates each time the saved account editor opens', async () => {
    const settings = useGoogleSettingsStore()
    const load = vi.spyOn(settings, 'load')
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'initial-tier' }])
    const wrapper = mountModal(buildAntigravityAccount())
    await flushPromises()
    await wrapper.setProps({ show: false })
    vi.mocked(getGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['reopened-custom'], antigravity_hidden_quota_windows: []
    })
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'reopened-tier' }])
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(load.mock.calls).toEqual([[{ force: true }], [{ force: true }]])
    expect(getAvailableModelsMock.mock.calls).toEqual([[3, { refresh: true }], [3], [3, { refresh: true }], [3]])
    await wrapper.get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    expect(wrapper.findAll('button').some(button => button.text() === '+ reopened-tier')).toBe(true)
    wrapper.unmount()
  })

  beforeEach(() => {
    authIsSimpleMode.value = true
    getAvailableModelsMock.mockReset().mockResolvedValue([])
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: ['configured-ag', 'upstream-new'] })
    showErrorMock.mockReset()
    vi.mocked(getAntigravityDefaultModelMapping).mockReset().mockResolvedValue({ 'configured-ag': 'default-target', hidden: 'hidden-target' })
  })

  afterEach(() => vi.useRealTimers())

  it('uses the saved connection until the administrator changes the upstream', async () => {
    const account = buildAccount()
    account.notes = 'local notes'
    const wrapper = mountModal(account)
    const sync = wrapper.getComponent({ name: 'UpstreamGroupSyncButton' }).get('button')
    previewUpstreamGroup.mockResolvedValue({ name: 'Updated group' })
    await sync.trigger('click')
    await flushPromises()
    expect(previewUpstreamGroup).toHaveBeenLastCalledWith({ account_id: account.id }, expect.anything())
    expect(wrapper.get<HTMLInputElement>('[data-tour="edit-account-form-name"]').element.value).toBe('Updated group')
    expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toBe('local notes')

    await wrapper.get('input[placeholder="https://api.openai.com"]').setValue('https://new-relay.example')
    expect(sync.element.disabled).toBe(true)
    await wrapper.get('input[type="password"]').setValue('replacement-key')
    await sync.trigger('click')
    expect(previewUpstreamGroup).toHaveBeenLastCalledWith({
      platform: 'openai', base_url: 'https://new-relay.example', api_key: 'replacement-key', proxy_id: null
    }, expect.anything())
    wrapper.unmount()
  })

  it.each(['apikey', 'oauth'])('can opt a passthrough %s account into model filtering without changing groups', async (type) => {
    const account = buildAccount()
    account.type = type
    account.extra = { openai_passthrough: true }
    account.group_ids = [17]
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)

    expect(wrapper.findComponent(ModelWhitelistSelectorStub).exists()).toBe(false)
    await wrapper.get('[data-testid="edit-openai-passthrough-model-filter"]').setValue(true)
    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload.extra.openai_passthrough).toBe(true)
    expect(payload.extra.openai_passthrough_model_filter).toBe(true)
    expect(payload.credentials.model_mapping).toEqual({ 'gpt-5.2-2025-12-11': 'gpt-5.2-2025-12-11' })
    expect(payload.group_ids).toEqual([17])
    wrapper.unmount()
  })

  it('loads the saved model filter and removes it when passthrough is disabled', async () => {
    const account = buildAccount()
    account.extra = { openai_passthrough: true, openai_passthrough_model_filter: true }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)

    expect(wrapper.get<HTMLInputElement>('[data-testid="edit-openai-passthrough-model-filter"]').element.checked).toBe(true)
    expect(wrapper.findComponent(ModelWhitelistSelectorStub).exists()).toBe(true)
    await wrapper.get('[data-testid="edit-openai-passthrough-toggle"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_passthrough_model_filter')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials.model_mapping).toEqual(account.credentials.model_mapping)
    wrapper.unmount()
  })

  it.each([
    { name: 'explicit Chat Completions', mode: 'force_chat_completions', supported: true },
    { name: 'unsupported Responses', mode: 'auto', supported: false }
  ])('preserves the $name protocol when a saved passthrough flag exists', async ({ mode, supported }) => {
    const account = buildAccount()
    account.extra = {
      openai_responses_mode: mode,
      openai_responses_supported: supported,
      openai_passthrough: true,
      openai_passthrough_model_filter: true,
      custom_setting: 'keep'
    }
    account.group_ids = [17]
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="edit-openai-passthrough-toggle"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="edit-openai-passthrough-model-filter"]').exists()).toBe(false)
    expect(wrapper.findComponent(ModelWhitelistSelectorStub).exists()).toBe(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    if (mode === 'auto') expect(payload.extra).not.toHaveProperty('openai_responses_mode')
    else expect(payload.extra.openai_responses_mode).toBe(mode)
    expect(payload.extra.openai_responses_supported).toBe(supported)
    expect(payload.extra.custom_setting).toBe('keep')
    expect(payload.extra).not.toHaveProperty('openai_passthrough')
    expect(payload.extra).not.toHaveProperty('openai_passthrough_model_filter')
    expect(payload.credentials.model_mapping).toEqual(account.credentials.model_mapping)
    expect(payload.group_ids).toEqual([17])
    wrapper.unmount()
  })

  it.each(['oauth', 'apikey'])('merges fresh AG tier candidates and upstream models while preserving explicit mappings for %s', async type => {
    const account = buildAntigravityAccount()
    account.type = type
    if (type === 'apikey') Object.assign(account.credentials, { base_url: 'https://ag-relay.example', api_key: 'ag-key' })
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    account.credentials.model_mapping = { saved: 'saved', explicit: 'user-target' }
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'old-tier' }])
    const wrapper = mountModal(account, [], false, true)
    await flushPromises()
    const config = () => wrapper.get('[data-testid="antigravity-model-config"]')
    await config().get('[data-testid="antigravity-mode-whitelist"]').trigger('click')
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'configured-ag' }, { id: 'configured-ag' }, { id: 'fresh-tier' }, { id: 'explicit' }])
    await config().get('[data-testid="fill-related-models"]').trigger('click')
    await flushPromises()
    const setup = (wrapper.vm as any).$.setupState
    expect(setup.antigravityModelDraft.serialize()).toEqual({ saved: 'saved', explicit: 'user-target', 'configured-ag': 'default-target', 'fresh-tier': 'fresh-tier' })
    expect(syncUpstreamModelsMock).not.toHaveBeenCalled()
    await config().get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    await config().get('[data-testid="sync-upstream-models"]').trigger('click')
    await flushPromises()
    expect(syncUpstreamModelsMock).toHaveBeenCalledWith(account.id)
    expect(setup.antigravityModelDraft.serialize()).toMatchObject({ explicit: 'user-target', 'configured-ag': 'default-target', 'upstream-new': 'upstream-new' })
    await config().get('[data-testid="antigravity-mode-whitelist"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(showErrorMock.mock.calls).toEqual([])
    expect(updateAccountMock.mock.calls.at(-1)?.[1]?.credentials.model_mapping).toEqual(setup.antigravityModelDraft.serialize())
    const savedMapping = { ...updateAccountMock.mock.calls.at(-1)![1].credentials.model_mapping }
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, account: { ...account, credentials: { ...account.credentials, model_mapping: savedMapping } } })
    await flushPromises()
    await config().get('[data-testid="antigravity-mode-whitelist"]').trigger('click')
    expect(setup.antigravityWhitelistModels).toEqual(expect.arrayContaining(['configured-ag', 'explicit']))
    await config().get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    const aliasInput = config().findAll<HTMLInputElement>('input[placeholder="admin.accounts.requestModel"]').find(input => input.element.value === 'configured-ag')!
    await aliasInput.setValue('renamed-alias')
    await config().get('[data-testid="antigravity-mode-whitelist"]').trigger('click')
    expect(setup.antigravityWhitelistModels).toContain('renamed-alias')
    expect(setup.antigravityWhitelistModels).not.toContain('configured-ag')
    const selectedAlias = config().findAll('span.inline-flex').find(chip => chip.text().includes('renamed-alias'))!
    await selectedAlias.get('button').trigger('click')
    await flushPromises()
    expect(setup.antigravityModelDraft.serialize()).not.toHaveProperty('renamed-alias')
    expect(setup.antigravityModelDraft.serialize()).not.toHaveProperty('configured-ag')
    expect(setup.antigravityModelDraft.serialize()).toHaveProperty('explicit', 'user-target')
    await config().get('[data-testid="clear-all-models"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1]?.credentials).not.toHaveProperty('model_mapping')
    expect(updateAccountMock.mock.calls.at(-1)?.[1]?.status).toBe('active')
    expect(account.credentials.model_mapping).toEqual({ saved: 'saved', explicit: 'user-target' })
    wrapper.unmount()
  })

  it('retains legacy AG whitelist entries and leaves the draft intact if selected alias lookup fails', async () => {
    const account = buildAntigravityAccount()
    account.credentials = { model_whitelist: ['legacy'] }
    getAvailableModelsMock.mockResolvedValue([{ id: 'configured-ag' }])
    const wrapper = mountModal(account, [], false, true)
    await flushPromises()
    vi.mocked(getAntigravityDefaultModelMapping).mockRejectedValueOnce(new Error('alias unavailable'))
    await wrapper.get('[data-testid="antigravity-model-config"] [data-testid="fill-related-models"]').trigger('click')
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledWith('alias unavailable')
    const setup = (wrapper.vm as any).$.setupState
    expect(setup.antigravityModelDraft.serialize()).toEqual({ legacy: 'legacy' })
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1]?.credentials).toMatchObject({ model_mapping: { legacy: 'legacy' } })
    expect(updateAccountMock.mock.calls.at(-1)?.[1]?.credentials).not.toHaveProperty('model_whitelist')
    wrapper.unmount()
  })

  it('ignores delayed AG catalogs after clearing, account changes or manual mapping edits', async () => {
    const account = buildAntigravityAccount()
    account.credentials.model_mapping = { explicit: 'user-target' }
    const wrapper = mountModal(account, [], false, true)
    await flushPromises()
    const config = () => wrapper.get('[data-testid="antigravity-model-config"]')
    let resolve!: (value: unknown) => void
    for (const action of ['edit', 'clear', 'switch'] as const) {
      syncUpstreamModelsMock.mockReturnValueOnce(new Promise(done => { resolve = done }))
      await config().get('[data-testid="sync-upstream-models"]').trigger('click')
      const submit = wrapper.get('button[form="edit-account-form"]')
      expect(submit.attributes('disabled')).toBeDefined()
      updateAccountMock.mockClear()
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      expect(updateAccountMock).not.toHaveBeenCalled()
      if (action === 'edit') await config().get('input[placeholder="admin.accounts.actualModel"]').setValue('edited-target')
      if (action === 'clear') await config().get('[data-testid="clear-all-models"]').trigger('click')
      if (action === 'switch') await wrapper.setProps({ account: { ...account, id: 4, credentials: { model_mapping: { next: 'next' } } } })
      resolve({ models: ['late-model'] })
      await flushPromises()
      const draft = (wrapper.vm as any).$.setupState.antigravityModelDraft.serialize()
      expect(draft ?? {}).not.toHaveProperty('late-model')
      if (action === 'edit') expect(draft).toEqual({ explicit: 'edited-target' })
      if (action === 'clear') expect(draft).toBeNull()
      if (action === 'switch') expect(draft).toEqual({ next: 'next' })
      expect(submit.attributes('disabled')).toBeUndefined()
    }
    wrapper.unmount()
  })

  it('passes existing non-identity mappings to the whitelist selector and preserves them on save', async () => {
    const account = buildAccount()
    account.credentials.model_mapping = { 'gpt-5.2': 'gpt-5.2', 'gpt-latest': 'deepseek-chat' }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('modelMappings')).toEqual([
      { from: 'gpt-latest', to: 'deepseek-chat' }
    ])
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual(account.credentials.model_mapping)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, account: { ...account } })
    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('modelMappings')).toEqual([
      { from: 'gpt-latest', to: 'deepseek-chat' }
    ])
  })

  it.each(['anthropic', 'gemini', 'antigravity', 'grok', 'kiro', 'deepseek'])('saves detection policy for %s accounts', async platform => {
    const account = { ...buildAccount(), platform, type: 'apikey', extra: { keep_me: true } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'disabled')
    await flushPromises()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent'); await flushPromises()
    expect(updateAccountMock.mock.calls[0][1].extra.intelligence_detection_lm_detector_config).toEqual({ mode: 'disabled' })
    expect(updateAccountMock.mock.calls[0][1].extra.keep_me).toBe(true)
    wrapper.unmount()
  })

  it('edits the selected lm-detector policy while preserving unrelated account configuration', async () => {
    const key = 'intelligence_detection_lm_detector_config'
    const other = 'unrelated_config'
    const account = { ...buildAccount(), extra: { [key]: { mode: 'enabled', rules: [{ model: 'selected-model', mode: 'observe' }] }, [other]: { mode: 'enabled', rules: [{ model: 'other-model', mode: 'disabled' }] }, keep_me: true } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    try {
      await flushPromises()
      wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', 'disabled')
      await flushPromises()
      await wrapper.get('form#edit-account-form').trigger('submit.prevent'); await flushPromises()
      expect(updateAccountMock.mock.calls[0][1].extra[key]).toEqual({ mode: 'disabled', rules: [{ model: 'selected-model', mode: 'observe' }] })
      expect(updateAccountMock.mock.calls[0][1].extra[other]).toEqual(account.extra[other])
      expect(updateAccountMock.mock.calls[0][1].extra.keep_me).toBe(true)
      expect(account.extra[key].mode).toBe('enabled')
    } finally { wrapper.unmount() }
  })

  it.each(['inherit', 'enabled', 'disabled'])('saves fingerprint mode %s with its rule policy while preserving other extra', async mode => {
    const account = { ...buildAccount(), type: 'oauth', extra: { intelligence_detection_lm_detector_config: { mode: 'inherit', activation_revision: 'server-revision' }, keep_me: true } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', mode)
    await flushPromises()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent'); await flushPromises()
    expect(updateAccountMock.mock.calls[0][1].extra.intelligence_detection_lm_detector_config).toEqual({ mode, ...(mode === 'inherit' ? { rules: null } : mode === 'enabled' ? { rules: [{ model: 'global', mode: 'observe' }] } : {}) })
    expect(updateAccountMock.mock.calls[0][1].extra.keep_me).toBe(true)
    expect(account.extra.intelligence_detection_lm_detector_config.activation_revision).toBe('server-revision')
    wrapper.unmount()
  })

  it.each(['saved', 'inherit', 'disabled'])('saves configured detection rules with account mode action: %s', async action => {
    const rules = [{ model: 'custom', mode: 'disabled' }, { model: 'second', mode: 'observe' }]
    const account = { ...buildAccount(), type: 'oauth', extra: { intelligence_detection_lm_detector_config: { mode: 'enabled', rules, activation_revision: 'server' } } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account); await flushPromises()
    expect(wrapper.get('[data-testid="intelligence-model-tags"]').text()).toContain('custom')
    expect(wrapper.get('[data-testid="intelligence-model-tags"]').text()).toContain('second')
    expect(getAvailableModelsMock).toHaveBeenCalledWith(account.id)
    expect(wrapper.find('[data-testid="intelligence-model-source"]').exists()).toBe(false)
    if (action !== 'saved') wrapper.getComponent('[data-testid="intelligence-account-mode"]').vm.$emit('update:modelValue', action)
    await flushPromises()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent'); await flushPromises()
    expect(updateAccountMock.mock.calls[0][1].extra.intelligence_detection_lm_detector_config).toEqual(action === 'inherit' ? { mode: 'inherit', rules: null } : { mode: action === 'saved' ? 'enabled' : action, rules })
    expect(account.extra.intelligence_detection_lm_detector_config.rules).toEqual(rules)
    wrapper.unmount()
  })

  it.each(['inherit', 'enabled', 'disabled'].flatMap(mode => ['global', undefined].map(quota_dimension => ({ mode, quota_dimension }))))('saves Excel fingerprint mode $mode on the child with quota $quota_dimension', async ({ mode, quota_dimension }) => {
    const inheritedExtra = {
      intelligence_detection_lm_detector_config: { mode: 'enabled', activation_revision: 'server-revision' },
      openai_passthrough: true,
      quota_limit: 100
    }
    const originalExtra = structuredClone(inheritedExtra)
    const account = { ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension, extra: inheritedExtra }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    const field = wrapper.getComponent('[data-testid="intelligence-account-mode"]')
    expect(field.props('modelValue')).toBe('enabled')
    field.vm.$emit('update:modelValue', mode)
    await flushPromises()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(account.id).not.toBe(account.parent_account_id)
    expect(updateAccountMock.mock.calls[0][0]).toBe(account.id)
    expect(updateAccountMock.mock.calls[0][1].extra).toEqual({ openai_image_size_tiers: [], intelligence_detection_lm_detector_config: { mode, ...(mode === 'inherit' ? { rules: null } : mode === 'enabled' ? { rules: [{ model: 'global', mode: 'observe' }] } : {}) } })
    expect(account.extra).toEqual(originalExtra)
    expect(account.extra.intelligence_detection_lm_detector_config.activation_revision).toBe('server-revision')
    wrapper.unmount()
  })



  it('sets expiry presets from now instead of extending the saved expiry', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2028-02-29T12:34:00'))
    const account = buildAccount()
    account.expires_at = new Date('2030-06-15T09:00:00').getTime() / 1000
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')

    for (const [label, expected] of [
      ['payment.oneMonth', '2028-03-29T12:34'],
      ['payment.oneYear', '2029-02-28T12:34'],
    ]) {
      const button = wrapper.findAll('button').find((candidate) => candidate.text() === label)!
      expect(button.attributes('type')).toBe('button')
      await button.trigger('click')
      expect(input.element.value).toBe(expected)
      expect(updateAccountMock).not.toHaveBeenCalled()
    }

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.expires_at).toBe(new Date('2029-02-28T12:34:00').getTime() / 1000)
    wrapper.unmount()
  })

  it('can clear a selected expiry preset before saving the account', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const button = wrapper.findAll('button').find((candidate) => candidate.text() === 'payment.oneYear')!
    await button.trigger('click')
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')
    expect(input.element.value).not.toBe('')
    await input.setValue('')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.expires_at).toBe(0)
    wrapper.unmount()
  })

  it('allows removing assigned inactive groups and undoing the selection before saving', async () => {
    authIsSimpleMode.value = false
    const account = buildAccount()
    const activeGroup = {
      id: 1,
      name: 'Active group',
      platform: 'openai',
      status: 'active',
      subscription_type: 'standard',
      rate_multiplier: 1
    }
    const inactiveGroup = { ...activeGroup, id: 2, name: 'Paused group', status: 'inactive' }
    account.group_ids = [1, 2]
    account.groups = [
      { ...activeGroup, name: 'Outdated name' },
      inactiveGroup,
      inactiveGroup,
      { ...inactiveGroup, id: 3, name: 'Unassigned paused group' }
    ]
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account, [], true)
    await wrapper.setProps({ groups: [activeGroup] as any })
    const selector = wrapper.get('[data-tour="account-form-groups"]')
    expect(selector.findAll('input[type="checkbox"]').map(input => input.attributes('value')))
      .toEqual(['1', '2'])
    expect(selector.text()).toContain('Active group')
    expect(selector.text()).not.toContain('Outdated name')
    const pausedCheckbox = selector.get<HTMLInputElement>('input[value="2"]')
    expect(pausedCheckbox.element.checked).toBe(true)

    await pausedCheckbox.setValue(false)
    expect(selector.get<HTMLInputElement>('input[value="2"]').element.checked).toBe(false)
    await pausedCheckbox.setValue(true)
    expect(pausedCheckbox.element.checked).toBe(true)
    await pausedCheckbox.setValue(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.group_ids).toEqual([1])
    expect(account.group_ids).toEqual([1, 2])
  })

  const proxyPools = [
    { id: 9, name: 'pool-9', protocol: 'pool' },
    { id: 10, name: 'pool-10', protocol: 'pool' }
  ]

  const expectProxyPoolEffectiveConcurrency = (
    wrapper: ReturnType<typeof mountModal>,
    value: number | string
  ) => {
    expect(wrapper.get('[data-testid="proxy-pool-effective-concurrency"]').text()).toBe(
      `admin.accounts.proxyPool.effectiveConcurrency:${value}`
    )
  }

  it('calculates proxy pool capacity from the current assignment count', () => {
    const wrapper = mountModal(
      buildProxyPoolAccount({ assignment: { assigned_count: 2, status: 'ready' } }),
      proxyPools
    )

    expectProxyPoolEffectiveConcurrency(wrapper, 16)
    expect(wrapper.get('[data-testid="proxy-pool-assignment-summary"]').text()).toBe(
      'admin.accounts.proxyPool.assigned:2/8'
    )
  })

  it('falls back to the target count for an invalid assignment', () => {
    const wrapper = mountModal(
      buildProxyPoolAccount({ assignment: { assigned_count: Number.NaN, status: 'degraded' } }),
      proxyPools
    )

    expectProxyPoolEffectiveConcurrency(wrapper, 64)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-status"]').exists()).toBe(false)
  })

  it('rejects out-of-range proxy pool input until corrected to the allowed maximum', async () => {
    const account = buildProxyPoolAccount()
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account, proxyPools)
    const [countInput, concurrencyInput] = wrapper.findAll<HTMLInputElement>('input[max="256"]')

    expect(countInput).toBeTruthy()
    expect(concurrencyInput).toBeTruthy()

    await countInput!.setValue('257')
    await concurrencyInput!.setValue('999')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect(countInput!.element.value).toBe('257')
    expect(concurrencyInput!.element.value).toBe('999')
    expect(wrapper.get('[data-testid="proxy-pool-config-error"]').text()).toBe('admin.accounts.proxyPool.invalidConfig')

    await countInput!.setValue('256')
    await concurrencyInput!.setValue('256')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.proxy_pool_config).toEqual({ count: 256, concurrency: 256 })
    wrapper.unmount()
  })

  describe('proxy pool submission validation', () => {
    const invalidValues = [
      { label: 'fraction', value: 1.5 }, { label: 'negative', value: -1 },
      { label: 'NaN', value: Number.NaN }, { label: 'positive infinity', value: Infinity },
      { label: 'negative infinity', value: -Infinity }, { label: 'over maximum', value: 257 }
    ]
    const cases = ['ordinary', 'excel', 'siwc'].flatMap(kind => ['count', 'concurrency'].flatMap(field =>
      invalidValues.map(invalid => ({ kind, field, ...invalid }))
    ))
    const buildAccountWithPool = (kind: string, config: { count: number; concurrency: number }) => kind === 'excel'
      ? { ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension: 'global', proxy_id: 9, proxy_pool_config: config }
      : kind === 'siwc'
        ? buildSIWCProxyPoolAccount({ proxy_pool_config: config })
        : { ...buildProxyPoolAccount(), proxy_pool_config: config }

    it.each(cases)('rejects $kind pool $field with $label without updating', async ({ kind, field, value }) => {
      const config = { count: 1, concurrency: 0, [field]: value }
      const account = buildAccountWithPool(kind, config)
      updateAccountMock.mockReset().mockResolvedValue(account)
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      expect(wrapper.get('[data-testid="proxy-pool-config-error"]').text()).toBe('admin.accounts.proxyPool.invalidConfig')
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).not.toHaveBeenCalled()
      expect(wrapper.emitted('updated')).toBeUndefined()
      expect(account.proxy_pool_config).toEqual(config)
      const inputs = wrapper.findAll('input[max="256"]')
      await inputs[field === 'count' ? 0 : 1]!.setValue('0')
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      expect(updateAccountMock.mock.calls[0][1].proxy_pool_config).toEqual({ ...config, [field]: 0 })
      wrapper.unmount()
    })

    it.each(['count', 'concurrency'])('rejects fractional %s typed into the pool form without changing the draft', async field => {
      const account = buildAccountWithPool('excel', { count: 1, concurrency: 0 })
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      const input = wrapper.findAll<HTMLInputElement>('input[max="256"]')[field === 'count' ? 0 : 1]!
      await input.setValue('1.5')
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(input.element.value).toBe('1.5')
      expect(updateAccountMock).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it.each(['fixed', 'direct', 'unresolved'])('keeps %s proxy behavior independent of hidden pool draft values', async mode => {
      const account = buildAccountWithPool('excel', { count: 1.5, concurrency: Infinity })
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account, [...proxyPools, { id: 11, name: 'fixed', protocol: 'http' }])
      await flushPromises()
      if (mode === 'unresolved') await wrapper.setProps({ proxies: [] })
      else await wrapper.get('[data-testid="proxy-selector"]').setValue(mode === 'fixed' ? '11' : '')
      expect(wrapper.find('[data-testid="proxy-pool-config-error"]').exists()).toBe(false)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      const payload = updateAccountMock.mock.calls[0][1]
      expect(payload.proxy_id).toBe(mode === 'unresolved' ? 9 : mode === 'fixed' ? 11 : 0)
      if (mode === 'unresolved') expect(payload).not.toHaveProperty('proxy_pool_config')
      else expect(payload.proxy_pool_config).toEqual({ count: 0, concurrency: 0 })
      wrapper.unmount()
    })
  })

  it('does not reuse the original assignment summary after switching pools', async () => {
    const account = buildProxyPoolAccount({
      assignment: { assigned_count: 1, status: 'degraded' }
    })
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account, proxyPools)
    expectProxyPoolEffectiveConcurrency(wrapper, 8)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-status"]').exists()).toBe(true)

    await wrapper.get('[data-testid="proxy-selector"]').setValue('10')

    expectProxyPoolEffectiveConcurrency(wrapper, 64)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-assignment-status"]').exists()).toBe(false)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]).toMatchObject({
      proxy_id: 10,
      proxy_pool_config: { count: 8, concurrency: 8 }
    })
    expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('effective_concurrency')
    expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('proxy_pool_assignment')
  })

  describe('SIWC proxy pool editing', () => {
    beforeEach(() => {
      updateAccountMock.mockReset()
      showErrorMock.mockReset()
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    })

    const poolInputs = (wrapper: ReturnType<typeof mountModal>) => {
      const inputs = wrapper.findAll<HTMLInputElement>('input[max="256"]')
      expect(inputs).toHaveLength(2)
      return { count: inputs[0]!, concurrency: inputs[1]! }
    }

    it.each([
      { field: 'count', label: zhAccountMessages.accounts.proxyPool.count, description: zhAccountMessages.accounts.proxyPool.balanceHint },
      { field: 'concurrency', label: zhAccountMessages.accounts.proxyPool.concurrency, description: zhAccountMessages.accounts.proxyPool.concurrencyHint }
    ])('exposes SIWC $field pool help to keyboard, touch and screen readers', async ({ field, label, description }) => {
      // 每次 mount 都创建独立 Vue app；为 Teleport 的 useId 关联分配独立前缀。
      const wrapper = mountModal(buildSIWCProxyPoolAccount(), proxyPools, false, false, true, false, `siwc-pool-${field}`)
      try {
        await flushPromises()
        expect(wrapper.findAll('[data-testid^="siwc-proxy-pool-"]')).toHaveLength(2)
        const trigger = wrapper.get<HTMLButtonElement>(`[data-testid="siwc-proxy-pool-${field}-help"]`)
        const input = wrapper.get<HTMLInputElement>(`#edit-account-proxy-pool-${field}`)
        await input.setValue('4')
        await wrapper.get('#edit-account-name').setValue('Tooltip draft')
        expect(trigger.element.tagName).toBe('BUTTON')
        expect(trigger.attributes('type')).toBe('button')
        expect(trigger.element.tabIndex).toBe(0)
        expect(trigger.attributes('aria-label')).toBe(label)
        const tooltipId = trigger.attributes('aria-controls')
        const tooltip = document.getElementById(tooltipId)!
        expect(tooltip).not.toBeNull()
        expect(tooltip.getAttribute('role')).toBe('tooltip')
        expect(tooltip.textContent).toContain(description)
        expect(trigger.attributes('aria-describedby')).toBe(tooltipId)
        const hint = document.getElementById(input.attributes('aria-describedby'))!
        expect(hint).not.toBeNull()
        expect(hint.classList.contains('sr-only')).toBe(true)
        expect(hint.textContent).toBe(description)
        if (field === 'concurrency') expect(hint.textContent).toContain('0 = 不限制')
        expect(tooltip.style.display).toBe('none')
        trigger.element.focus()
        await nextTick()
        expect(document.activeElement).toBe(trigger.element)
        expect(tooltip.style.display).not.toBe('none')
        expect(trigger.attributes('aria-expanded')).toBe('true')

        // JSDOM 不合成按钮的键盘/触摸 click，显式回放浏览器的兼容 click。
        for (const key of ['Enter', ' ']) {
          await trigger.trigger('keydown', { key })
          await trigger.trigger('click')
          expect(tooltip.style.display).not.toBe('none')
          await trigger.trigger('keydown', { key: 'Escape' })
          expect(tooltip.style.display).toBe('none')
          expect(trigger.attributes('aria-expanded')).toBe('false')
          expect(document.activeElement).toBe(trigger.element)
          expect(wrapper.emitted('close')).toBeUndefined()
        }

        input.element.focus()
        await nextTick()
        const container = new DOMWrapper(trigger.element.parentElement!)
        await container.trigger('mouseenter')
        expect(tooltip.style.display).not.toBe('none')
        await container.trigger('mouseleave')
        expect(tooltip.style.display).toBe('none')
        for (const open of [true, false]) {
          await trigger.trigger('touchstart')
          await trigger.trigger('touchend')
          await trigger.trigger('click')
          expect(tooltip.style.display !== 'none').toBe(open)
          expect(trigger.attributes('aria-expanded')).toBe(String(open))
          await container.trigger('mouseleave')
          expect(tooltip.style.display !== 'none').toBe(open)
        }
        expect(input.element.value).toBe('4')
        expect(wrapper.get<HTMLInputElement>('#edit-account-name').element.value).toBe('Tooltip draft')
        expect(updateAccountMock).not.toHaveBeenCalled()
        expect(wrapper.emitted('close')).toBeUndefined()
      } finally {
        wrapper.unmount()
      }
    })

    it.each(['count', 'concurrency'])('dismisses hovered SIWC %s help before the real editor on Escape with input focus', async field => {
      const wrapper = mountModal(buildSIWCProxyPoolAccount(), proxyPools, false, false, true, true, `siwc-hover-escape-${field}`)
      try {
        await wrapper.setProps({ onClose: () => { void wrapper.setProps({ show: false }) } })
        await settleDialogTransitions()
        const dialog = new DOMWrapper(document.querySelector<HTMLElement>('[aria-modal="true"]')!)
        expect(dialog.findAll('[data-testid^="siwc-proxy-pool-"]')).toHaveLength(2)
        const name = dialog.get<HTMLInputElement>('#edit-account-name')
        const input = dialog.get<HTMLInputElement>(`#edit-account-proxy-pool-${field}`)
        const trigger = dialog.get<HTMLButtonElement>(`[data-testid="siwc-proxy-pool-${field}-help"]`)
        const tooltip = document.getElementById(trigger.attributes('aria-controls'))!
        await name.setValue('Unsaved SIWC hover draft')
        await input.setValue('4')
        input.element.focus()
        await nextTick()
        await new DOMWrapper(trigger.element.parentElement!).trigger('mouseenter')
        expect(document.activeElement).toBe(input.element)
        expect(tooltip.style.display).not.toBe('none')
        expect(trigger.attributes('aria-expanded')).toBe('true')

        await input.trigger('keydown', { key: 'Escape' })
        await settleDialogTransitions()
        expect(wrapper.emitted('close')).toBeUndefined()
        expect(document.querySelector('[aria-modal="true"]')).toBe(dialog.element)
        expect(tooltip.style.display).toBe('none')
        expect(trigger.attributes('aria-expanded')).toBe('false')
        expect(document.activeElement).toBe(input.element)
        expect(name.element.value).toBe('Unsaved SIWC hover draft')
        expect(input.element.value).toBe('4')
        expect(updateAccountMock).not.toHaveBeenCalled()

        await input.trigger('keydown', { key: 'Escape' })
        await settleDialogTransitions()
        expect(wrapper.emitted('close')).toHaveLength(1)
        expect(document.querySelector('[aria-modal="true"]')).toBeNull()
      } finally {
        wrapper.unmount()
      }
    })

    it.each(['ordinary', 'siwc'])('saves the default pool count and concurrency for %s accounts', async kind => {
      const account = kind === 'siwc'
        ? buildSIWCProxyPoolAccount({ proxy_pool_config: null, proxy_pool_assignment: null })
        : { ...buildProxyPoolAccount({ assignment: null }), proxy_pool_config: null }
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      const inputs = poolInputs(wrapper)
      expect(inputs.count.element.value).toBe('1')
      expect(inputs.concurrency.element.value).toBe('0')
      expectProxyPoolEffectiveConcurrency(wrapper, 64)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledWith(account.id, expect.objectContaining({
        proxy_id: 9, proxy_pool_config: { count: 1, concurrency: 0 }
      }))
      expect(account.proxy_pool_config).toBeNull()
      wrapper.unmount()
    })

    it('restores SIWC pool inputs and calculates capacity from the current assignment', async () => {
      const account = buildSIWCProxyPoolAccount({
        proxy_pool_config: { count: 6, concurrency: 3 },
        proxy_pool_assignment: { assigned_count: 2, status: 'degraded' }
      })
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      const inputs = poolInputs(wrapper)
      expect(inputs.count.element.value).toBe('6')
      expect(inputs.concurrency.element.value).toBe('3')
      expectProxyPoolEffectiveConcurrency(wrapper, 6)
      expect(wrapper.get('[data-testid="proxy-pool-assignment-summary"]').text()).toBe('admin.accounts.proxyPool.assigned:2/6')
      expect(wrapper.get('[data-testid="proxy-pool-assignment-status"]').text()).toBe('admin.accounts.proxyPool.degraded')
      wrapper.unmount()
    })

    it('uses the SIWC target count when its assignment count is invalid', async () => {
      const wrapper = mountModal(buildSIWCProxyPoolAccount({
        proxy_pool_config: { count: 3, concurrency: 4 },
        proxy_pool_assignment: { assigned_count: Number.NaN, status: 'degraded' }
      }), proxyPools)
      await flushPromises()
      expectProxyPoolEffectiveConcurrency(wrapper, 12)
      expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="proxy-pool-assignment-status"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('drops the original SIWC assignment feedback when switching pools and saves the edited values', async () => {
      const account = buildSIWCProxyPoolAccount()
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      expectProxyPoolEffectiveConcurrency(wrapper, 8)
      await wrapper.get('[data-testid="proxy-selector"]').setValue('10')
      const inputs = poolInputs(wrapper)
      await inputs.count.setValue('4')
      await inputs.concurrency.setValue('3')
      expectProxyPoolEffectiveConcurrency(wrapper, 12)
      expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(false)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      const payload = updateAccountMock.mock.calls[0]?.[1]
      expect(payload).toMatchObject({ proxy_id: 10, proxy_pool_config: { count: 4, concurrency: 3 } })
      expect(payload).not.toHaveProperty('proxy_pool_assignment')
      expect(payload).not.toHaveProperty('effective_concurrency')
      expect(account.proxy_pool_config).toEqual({ count: 8, concurrency: 8 })
      wrapper.unmount()
    })

    it.each(['count', 'concurrency'])('keeps invalid SIWC %s input until corrected to the upper bound', async field => {
      const account = buildSIWCProxyPoolAccount()
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      const input = poolInputs(wrapper)[field as 'count' | 'concurrency']
      for (const value of ['1.5', '-1', '257', '']) {
        await input.setValue(value)
        await wrapper.get('form').trigger('submit')
        await flushPromises()
        expect(updateAccountMock).not.toHaveBeenCalled()
        expect(input.element.value).toBe(value)
        expect(wrapper.get('[data-testid="proxy-pool-config-error"]').text()).toBe('admin.accounts.proxyPool.invalidConfig')
      }
      await input.setValue('256')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0]?.[1]?.proxy_pool_config).toEqual({ count: 8, concurrency: 8, [field]: 256 })
      wrapper.unmount()
    })

    it.each(['direct', 'fixed'])('clears SIWC pool settings when selecting %s', async mode => {
      const account = buildSIWCProxyPoolAccount({ proxy_pool_config: { count: 1.5, concurrency: Infinity } })
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account, [...proxyPools, { id: 11, name: 'fixed', protocol: 'http' }])
      await flushPromises()
      await wrapper.get('[data-testid="proxy-selector"]').setValue(mode === 'fixed' ? '11' : '')
      expect(wrapper.find('[data-testid="proxy-pool-config-error"]').exists()).toBe(false)
      expect(wrapper.findAll('input[max="256"]')).toHaveLength(0)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0]?.[1]).toMatchObject({
        proxy_id: mode === 'fixed' ? 11 : 0,
        proxy_pool_config: { count: 0, concurrency: 0 }
      })
      wrapper.unmount()
    })

    it.each(['not loaded', 'unknown ID', 'list disappears'])('preserves SIWC pool configuration when the proxy list is %s', async mode => {
      const account = buildSIWCProxyPoolAccount()
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account, mode === 'not loaded' ? [] : mode === 'unknown ID' ? [proxyPools[1]] : proxyPools)
      await flushPromises()
      if (mode === 'list disappears') await wrapper.setProps({ proxies: [] })
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0]?.[1]).toMatchObject({ proxy_id: 9 })
      expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('proxy_pool_config')
      wrapper.unmount()
    })

    it('restores SIWC pool inputs when the proxy list finishes loading', async () => {
      const account = buildSIWCProxyPoolAccount()
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account)
      await flushPromises()
      expect(wrapper.findAll('input[max="256"]')).toHaveLength(0)
      await wrapper.setProps({ proxies: proxyPools })
      expect(poolInputs(wrapper).count.element.value).toBe('8')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0]?.[1]?.proxy_pool_config).toEqual({ count: 8, concurrency: 8 })
      wrapper.unmount()
    })

    it('omits inherited proxy fields for a Spark shadow', async () => {
      const account = { ...buildOpenAISparkShadowAccount(), proxy_id: 9 }
      updateAccountMock.mockResolvedValue(account)
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      expect(wrapper.find('[data-testid="proxy-selector"]').exists()).toBe(false)
      expect(wrapper.findAll('input[max="256"]')).toHaveLength(0)
      await wrapper.get('#edit-account-name').setValue('Scheduling draft')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      const payload = updateAccountMock.mock.calls[0]?.[1]
      expect(payload).toMatchObject({ name: 'Scheduling draft' })
      expect(payload).not.toHaveProperty('proxy_id')
      expect(payload).not.toHaveProperty('proxy_pool_config')
      wrapper.unmount()
    })

    it('retains SIWC proxy and scheduling drafts after a failed save and retries them', async () => {
      const account = buildSIWCProxyPoolAccount()
      updateAccountMock.mockRejectedValueOnce(new Error('synthetic save failure')).mockResolvedValueOnce(account)
      const wrapper = mountModal(account, proxyPools)
      await flushPromises()
      await wrapper.get('#edit-account-name').setValue('Unsaved SIWC')
      await wrapper.get('#edit-account-notes').setValue('Unsaved notes')
      await wrapper.get('[data-testid="account-concurrency"]').setValue('24')
      await wrapper.get('[data-testid="proxy-selector"]').setValue('10')
      await poolInputs(wrapper).count.setValue('4')
      await poolInputs(wrapper).concurrency.setValue('3')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(showErrorMock).toHaveBeenCalledWith('synthetic save failure')
      expect(wrapper.emitted('close')).toBeUndefined()
      expect(wrapper.emitted('updated')).toBeUndefined()
      expect(wrapper.get<HTMLInputElement>('#edit-account-name').element.value).toBe('Unsaved SIWC')
      expect(wrapper.get<HTMLTextAreaElement>('#edit-account-notes').element.value).toBe('Unsaved notes')
      expect(wrapper.get<HTMLInputElement>('[data-testid="account-concurrency"]').element.value).toBe('24')
      expect(wrapper.get<HTMLSelectElement>('[data-testid="proxy-selector"]').element.value).toBe('10')
      expect(poolInputs(wrapper).count.element.value).toBe('4')
      expect(poolInputs(wrapper).concurrency.element.value).toBe('3')
      expect(wrapper.get('[data-tour="account-form-submit"]').attributes('disabled')).toBeUndefined()
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(2)
      expect(updateAccountMock.mock.calls[1]?.[1]).toMatchObject({
        name: 'Unsaved SIWC', notes: 'Unsaved notes', concurrency: 24,
        proxy_id: 10, proxy_pool_config: { count: 4, concurrency: 3 }
      })
      expect(wrapper.emitted('close')).toHaveLength(1)
      wrapper.unmount()
    })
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

  it('preserves OpenCode Zen account type and endpoints on submit', async () => {
    const account = buildAccount()
    account.platform = 'opencode_go'
    account.credentials = {
      api_key: 'sk-opencode',
      account_mode: 'zen',
      api_protocol: 'adaptive',
      base_url: 'https://opencode.ai/zen/v1',
      api_base_urls: {
        chat_completions: 'https://opencode.ai/zen/v1',
        anthropic: 'https://opencode.ai/zen',
        responses: 'https://opencode.ai/zen/v1'
      },
      protocol_rules: [
        { pattern: 'grok-*', protocol: 'responses' },
        { pattern: 'gpt-*', protocol: 'responses' },
        { pattern: 'muse-spark-*', protocol: 'responses' },
        { pattern: 'claude-*', protocol: 'anthropic' },
        { pattern: 'qwen*', protocol: 'anthropic' }
      ]
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      account_mode: 'zen',
      api_protocol: 'adaptive',
      base_url: 'https://opencode.ai/zen/v1',
      api_base_urls: {
        chat_completions: 'https://opencode.ai/zen/v1',
        anthropic: 'https://opencode.ai/zen',
        responses: 'https://opencode.ai/zen/v1'
      },
      protocol_rules: [
        { pattern: 'grok-*', protocol: 'responses' },
        { pattern: 'gpt-*', protocol: 'responses' },
        { pattern: 'muse-spark-*', protocol: 'responses' },
        { pattern: 'claude-*', protocol: 'anthropic' },
        { pattern: 'qwen*', protocol: 'anthropic' }
      ]
    })
  })

  it('treats a legacy OpenCode account without account_mode as GO', async () => {
    const account = buildAccount()
    account.platform = 'opencode_go'
    account.credentials = {
      api_key: 'sk-opencode',
      api_protocol: 'adaptive',
      base_url: 'https://opencode.ai/zen/go/v1',
      api_base_urls: {
        chat_completions: 'https://opencode.ai/zen/go/v1',
        anthropic: 'https://opencode.ai/zen/go',
        responses: 'https://opencode.ai/zen/go/v1'
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      account_mode: 'go',
      api_protocol: 'adaptive',
      base_url: 'https://opencode.ai/zen/go/v1'
    })
  })

  describe('providers using the generic form', () => {
    beforeEach(() => {
      setPlatformCatalog({
        platforms: [
          ...BUILTIN_PLATFORM_CATALOG.platforms,
          {
            id: 'acme_router',
            display_name: 'Acme Router',
            gateway: 'openai',
            cn_provider: false,
            multi_protocol: {
              default_mode: 'standard',
              routing: 'by_model',
              modes: [
                {
                  mode: 'standard',
                  base_urls: {
                    chat_completions: 'https://api.acme-router.example/provider/v1',
                    anthropic: 'https://api.acme-router.example/provider'
                  },
                  protocol_rules: [{ pattern: 'claude-*', protocol: 'anthropic' }]
                },
                {
                  mode: 'team',
                  base_urls: {
                    chat_completions: 'https://team.acme-router.example/provider/v1',
                    anthropic: 'https://team.acme-router.example/provider'
                  },
                  protocol_rules: [{ pattern: 'sonnet-*', protocol: 'anthropic' }]
                }
              ]
            }
          }
        ],
        composite_precedence: [...BUILTIN_PLATFORM_CATALOG.composite_precedence, 'acme_router']
      })
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    })

    afterEach(() => {
      resetPlatformCatalog()
    })

    function commandCodeAccount() {
      const account = buildAccount()
      account.platform = 'acme_router'
      account.credentials = {
        api_key: 'sk-cc',
        account_mode: 'standard',
        api_protocol: 'adaptive',
        base_url: 'https://relay.example.com/v1',
        api_base_urls: {
          chat_completions: 'https://relay.example.com/v1',
          anthropic: 'https://relay.example.com'
        },
        protocol_rules: [{ pattern: 'custom-*', protocol: 'anthropic' }]
      }
      updateAccountMock.mockReset().mockResolvedValue(account)
      return account
    }

    it('preserves stored endpoints and rules on submit', async () => {
      const wrapper = mountModal(commandCodeAccount())
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')

      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
        account_mode: 'standard',
        api_protocol: 'adaptive',
        base_url: 'https://relay.example.com/v1',
        api_base_urls: {
          chat_completions: 'https://relay.example.com/v1',
          anthropic: 'https://relay.example.com'
        },
        protocol_rules: [{ pattern: 'custom-*', protocol: 'anthropic' }]
      })
      expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.api_base_urls).not.toHaveProperty('responses')
    })

    it('offers the provider modes and keeps customised endpoints when switching mode', async () => {
      const wrapper = mountModal(commandCodeAccount())
      const modeButtons = wrapper.get('[data-testid="edit-generic-account-mode"]').findAll('button')
      expect(modeButtons.map(button => button.text())).toEqual(['standard', 'team'])
      await modeButtons[1].trigger('click')
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')

      expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
        account_mode: 'team',
        // 自定义端点与规则不是上一模式的默认值，切换模式时保留。
        api_base_urls: {
          chat_completions: 'https://relay.example.com/v1',
          anthropic: 'https://relay.example.com'
        },
        protocol_rules: [{ pattern: 'custom-*', protocol: 'anthropic' }]
      })
    })
  })

  it('preserves adaptive Kimi Responses endpoint on submit', async () => {
    const account = buildAccount()
    account.platform = 'kimi'
    account.credentials = {
      api_key: 'sk-kimi',
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.moonshot.cn/v1',
      api_base_urls: {
        chat_completions: 'https://api.moonshot.cn/v1',
        anthropic: 'https://api.moonshot.cn/anthropic',
        responses: 'https://api.moonshot.cn/v1'
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.moonshot.cn/v1',
      api_base_urls: {
        chat_completions: 'https://api.moonshot.cn/v1',
        anthropic: 'https://api.moonshot.cn/anthropic',
        responses: 'https://api.moonshot.cn/v1'
      }
    })
  })

  it('preserves adaptive GLM endpoints on submit', async () => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'coding',
      api_protocol: 'adaptive',
      base_url: 'https://open.bigmodel.cn/api/coding/paas/v4',
      api_base_urls: {
        chat_completions: 'https://open.bigmodel.cn/api/coding/paas/v4',
        anthropic: 'https://open.bigmodel.cn/api/anthropic'
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      account_mode: 'coding',
      api_protocol: 'adaptive',
      base_url: 'https://open.bigmodel.cn/api/coding/paas/v4',
      api_base_urls: {
        chat_completions: 'https://open.bigmodel.cn/api/coding/paas/v4',
        anthropic: 'https://open.bigmodel.cn/api/anthropic'
      }
    })
  })

  it.each([
    ['explicit Chat Completions', 'chat_completions'],
    ['legacy missing protocol', undefined]
  ])('preserves a custom CN relay for %s accounts', async (_name, storedProtocol) => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'payg',
      base_url: 'https://relay.example.com/v1'
    }
    if (storedProtocol) {
      account.credentials.api_protocol = storedProtocol
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const submittedCredentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    expect(submittedCredentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'chat_completions',
      base_url: 'https://relay.example.com/v1'
    })
    expect(submittedCredentials).not.toHaveProperty('api_base_urls')
  })

  it('uses the legacy base_url when adaptive endpoints are missing', async () => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://relay.example.com/v1',
      api_base_urls: {
        chat_completions: '   '
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'adaptive',
      base_url: 'https://relay.example.com/v1',
      api_base_urls: {
        chat_completions: 'https://relay.example.com/v1',
        anthropic: 'https://open.bigmodel.cn/api/anthropic'
      }
    })
  })

  it('carries a fixed Chat relay into Adaptive when the user switches protocols', async () => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'payg',
      api_protocol: 'chat_completions',
      base_url: 'https://relay.example.com/v1'
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    const adaptiveButton = wrapper
      .findAll('button')
      .find(button => button.text().includes('admin.accounts.cnProviders.apiProtocol.adaptive'))
    expect(adaptiveButton).toBeDefined()
    await adaptiveButton!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'adaptive',
      base_url: 'https://relay.example.com/v1',
      api_base_urls: {
        chat_completions: 'https://relay.example.com/v1'
      }
    })
  })

  it.each([
    {
      name: 'Anthropic',
      platform: 'zhipu',
      protocol: 'anthropic',
      baseUrl: 'https://relay.example.com/anthropic',
      expectedBaseUrl: 'https://open.bigmodel.cn/api/paas/v4',
      expectedProtocolUrls: {
        chat_completions: 'https://open.bigmodel.cn/api/paas/v4',
        anthropic: 'https://relay.example.com/anthropic'
      }
    },
    {
      name: 'Responses',
      platform: 'deepseek',
      protocol: 'responses',
      baseUrl: 'https://relay.example.com/responses',
      expectedBaseUrl: 'https://api.deepseek.com',
      expectedProtocolUrls: {
        chat_completions: 'https://api.deepseek.com',
        anthropic: 'https://api.deepseek.com/anthropic',
        responses: 'https://relay.example.com/responses'
      }
    }
  ])('keeps a fixed $name relay in its protocol slot when switching to Adaptive', async (testCase) => {
    const account = buildAccount()
    account.platform = testCase.platform
    account.credentials = {
      api_key: 'sk-cn',
      account_mode: 'payg',
      api_protocol: testCase.protocol,
      base_url: testCase.baseUrl
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    const adaptiveButton = wrapper
      .findAll('button')
      .find(button => button.text().includes('admin.accounts.cnProviders.apiProtocol.adaptive'))
    expect(adaptiveButton).toBeDefined()
    await adaptiveButton!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'adaptive',
      base_url: testCase.expectedBaseUrl,
      api_base_urls: testCase.expectedProtocolUrls
    })
  })

  it('loads and preserves transport status 0 in OpenAI pool retry status codes', async () => {
    const account = buildAccount()
    account.credentials = {
      ...account.credentials,
      pool_mode: true,
      pool_mode_retry_status_codes: [0, 429]
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const retryStatusCodes = wrapper.get('[data-testid="pool-mode-retry-status-codes"]')
    expect((retryStatusCodes.element as HTMLInputElement).value).toBe('0, 429')

    await retryStatusCodes.setValue('0, 403, 999, -1, 0')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.pool_mode).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.pool_mode_retry_status_codes).toEqual([
      0,
      403
    ])
  })

  it('loads and preserves an explicit transport status 0 temporary-unschedulable rule', async () => {
    const account = buildAccount()
    account.credentials = {
      ...account.credentials,
      temp_unschedulable_enabled: true,
      temp_unschedulable_rules: [
        {
          error_code: 0,
          keywords: ['timeout', 'connection'],
          duration_minutes: 10,
          description: 'transport failure'
        }
      ]
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect((wrapper.get('[data-testid="temp-unsched-error-code-0"]').element as HTMLInputElement).value).toBe('0')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.temp_unschedulable_enabled).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.temp_unschedulable_rules?.[0]).toMatchObject({
      error_code: 0,
      duration_minutes: 10,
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

  it('loads and submits the per-account OpenAI long-context billing toggle', async () => {
    const account = buildAccount()
    account.extra = {
      openai_long_context_billing_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-long-context-billing-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('true')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('loads and clears the OAuth-only Codex namespace flatten toggle', async () => {
    const account = buildAccount()
    account.type = 'oauth'
    account.extra = {
      openai_responses_flatten_namespaces: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="edit-openai-flatten-namespaces-toggle"]')

    // 关闭后应从 extra 中删除该键，而不是写入 false
    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_responses_flatten_namespaces'
    )
  })

  it('submits the Codex namespace flatten toggle when switched on', async () => {
    const account = buildAccount()
    account.type = 'oauth'
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="edit-openai-flatten-namespaces-toggle"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_flatten_namespaces).toBe(
      true
    )
  })

  it('writes the upstream request id header into extra only when it changes', async () => {
    const account = buildAccount()
    account.extra = { openai_compact_mode: 'force_on' }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const untouched = mountModal(account)
    await untouched.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_request_id_header).toBeUndefined()

    updateAccountMock.mockClear()
    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue(' X-Oneapi-Request-Id ')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_compact_mode: 'force_on',
      upstream_request_id_header: 'X-Oneapi-Request-Id'
    })
  })

  it('removes the upstream request id header from extra when cleared', async () => {
    const account = buildAccount()
    account.extra = { upstream_request_id_header: 'X-Request-ID' }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect((wrapper.get('[data-testid="upstream-request-id-header"]').element as HTMLInputElement).value).toBe('X-Request-ID')
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toBeDefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('upstream_request_id_header')
  })

  it('writes images_url_to_b64_json into extra when toggled on', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.findAll('[data-testid="openai-images-url-to-b64-json-toggle"]')).toHaveLength(1)
    const toggle = wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.images_url_to_b64_json).toBe(true)
    const extra = updateAccountMock.mock.calls[0][1].extra
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, extra }, show: true })
    expect(wrapper.findAll('[data-testid="openai-images-url-to-b64-json-toggle"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]').attributes('aria-checked')).toBe('true')
    wrapper.unmount()
  })

  it.each([
    { platform: 'openai', type: 'oauth' },
    { platform: 'anthropic', type: 'apikey' }
  ] as const)('hides URL conversion for an ineligible account: %j', ({ platform, type }) => {
    const account = buildAccount()
    account.platform = platform
    account.type = type
    const wrapper = mountModal(account)
    expect(wrapper.findAll('[data-testid="openai-images-url-to-b64-json-toggle"]')).toHaveLength(0)
    wrapper.unmount()
  })

  it('removes images_url_to_b64_json from extra when toggled off', async () => {
    const account = buildAccount()
    account.extra = { images_url_to_b64_json: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.findAll('[data-testid="openai-images-url-to-b64-json-toggle"]')).toHaveLength(1)
    const toggle = wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toBeDefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('images_url_to_b64_json')
  })

  it('writes restricted image size tiers into extra', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="openai-image-size-tier-1K"]').setValue(false)
    await wrapper.get('[data-testid="openai-image-size-tier-2K"]').setValue(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_image_size_tiers).toEqual(['4K'])
  })

  it('removes image size tiers from extra when every tier is selected again', async () => {
    const account = buildAccount()
    account.extra = { openai_image_size_tiers: ['1K', '2K'] }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const tier4K = wrapper.get('[data-testid="openai-image-size-tier-4K"]')
    expect((tier4K.element as HTMLInputElement).checked).toBe(false)
    await tier4K.setValue(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toBeDefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_image_size_tiers')
  })

  it.each([
    { draft: ['1K'] },
    { draft: ['1K', '2K', '4K'] }
  ])('preserves original size tiers for an incomplete Excel identity with draft $draft', async ({ draft }) => {
    const originalTiers = [' 2k ', '8K']
    const account = { ...buildAccount(), upstream_protocol: 'excel', extra: { openai_image_size_tiers: originalTiers } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    expect(account).not.toHaveProperty('parent_account_id')
    expect(wrapper.get('[data-testid="openai-image-size-tier-1K"]').element.matches(':disabled')).toBe(true)
    const setup = (wrapper.vm as any).$.setupState
    setup.openAIImageSizeTiers = draft
    await wrapper.get('[data-tour="edit-account-form-name"]').setValue('Renamed account')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].name).toBe('Renamed account')
    expect(updateAccountMock.mock.calls[0][1].extra.openai_image_size_tiers).toEqual(originalTiers)
    expect(account.extra.openai_image_size_tiers).toEqual([' 2k ', '8K'])
    wrapper.unmount()
  })

  describe('Excel independent image size tiers', () => {
    const excel = () => ({ ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension: 'global' })

    it('reads and saves its own tiers with only writable shadow extra', async () => {
      const account = { ...excel(), extra: { openai_image_size_tiers: ['2K'], openai_passthrough: true,
        quota_limit: 100, intelligence_detection_lm_detector_config: { mode: 'disabled', activation_revision: 'server' } } }
      const original = structuredClone(account)
      updateAccountMock.mockReset().mockResolvedValue(account)
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
      const wrapper = mountModal(account)
      await flushPromises()
      for (const tier of ['1K', '2K', '4K']) {
        const input = wrapper.get<HTMLInputElement>(`[data-testid="openai-image-size-tier-${tier}"]`)
        expect(input.element.matches(':disabled')).toBe(false)
        expect(input.element.checked).toBe(tier === '2K')
        expect(input.element.closest('[data-testid="shadow-openai-settings"]')).toBeNull()
      }
      expect(wrapper.find('[data-testid="shadow-openai-settings"]').exists()).toBe(false)
      await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(true)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      expect(updateAccountMock.mock.calls[0][0]).toBe(account.id)
      expect(updateAccountMock.mock.calls[0][1].extra).toEqual({ openai_image_size_tiers: ['2K', '4K'],
        intelligence_detection_lm_detector_config: { mode: 'disabled' } })
      expect(account).toEqual(original)
      wrapper.unmount()
    })

    it('clears its restriction explicitly and displays all tiers on reopen', async () => {
      const account = { ...excel(), extra: { openai_image_size_tiers: ['2K'] } }
      updateAccountMock.mockReset().mockResolvedValue(account)
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
      const wrapper = mountModal(account)
      await flushPromises()
      await wrapper.get('[data-testid="openai-image-size-tier-1K"]').setValue(true)
      await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(true)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      const extra = updateAccountMock.mock.calls[0][1].extra
      expect(extra).toEqual({ openai_image_size_tiers: [] })
      expect(account.extra.openai_image_size_tiers).toEqual(['2K'])
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true, account: { ...account, extra } })
      await flushPromises()
      for (const tier of ['1K', '2K', '4K']) {
        expect(wrapper.get<HTMLInputElement>(`[data-testid="openai-image-size-tier-${tier}"]`).element.checked).toBe(true)
      }
      wrapper.unmount()
    })

    it('keeps Spark sizes disabled and excludes a stale size draft from extra', async () => {
      const account = { ...buildOpenAISparkShadowAccount(), upstream_protocol: 'default', quota_dimension: 'spark',
        extra: { openai_image_size_tiers: ['4K'] } }
      updateAccountMock.mockReset().mockResolvedValue(account)
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
      const wrapper = mountModal(account)
      await flushPromises()
      expect(wrapper.get('[data-testid="openai-image-size-tier-1K"]').element.matches(':disabled')).toBe(true)
      const setup = (wrapper.vm as any).$.setupState
      setup.openAIImageSizeTiers = ['1K']
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      expect(updateAccountMock.mock.calls[0][1]).not.toHaveProperty('extra')
      expect(account.extra.openai_image_size_tiers).toEqual(['4K'])
      wrapper.unmount()
    })
  })

  it('hides the Codex namespace flatten toggle for non-OAuth OpenAI accounts', async () => {
    const account = buildAccount()
    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="edit-openai-flatten-namespaces-toggle"]').exists()).toBe(
      false
    )
  })

  it('defaults legacy OpenAI accounts to long-context billing disabled', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-long-context-billing-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('does not render or submit the long-context billing toggle for Spark shadow accounts', async () => {
    const account = buildOpenAISparkShadowAccount()
    account.extra = {
      openai_long_context_billing_enabled: false
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(false)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('extra')
  })

  it('preserves an explicit OpenAI long-context billing opt-out', async () => {
    const account = buildAccount()
    account.extra = {
      openai_long_context_billing_enabled: false
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-long-context-billing-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it.each([true, 'true', undefined])('loads text image config %s and preserves unrelated extra when disabling', async (value) => {
    const account = buildAccount()
    account.type = 'apikey'
    account.extra = { openai_images_edits_text_as_image: value, custom_setting: 'keep' }
    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    expect(toggle.attributes('role')).toBe('switch')
    expect(toggle.attributes('aria-checked')).toBe(String(value === true))
    expect(toggle.element.parentElement?.lastElementChild).toBe(toggle.element)
    expect(toggle.element.previousElementSibling?.textContent).toContain('admin.accounts.openai.imagesEditsTextAsImageDesc')
    if (value === true) await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({ custom_setting: 'keep' })
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it.each([
    { caps: ['images_edits'], mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: ['chat_completions'], mode: 'auto', supported: undefined, eligible: true },
    { caps: ['chat_completions', 'images_edits'], mode: 'auto', supported: false, eligible: true },
    { caps: ['embeddings'], mode: 'auto', supported: true, eligible: false },
    { caps: ['chat_completions'], mode: 'auto', supported: false, eligible: false },
    { caps: ['chat_completions'], mode: 'force_chat_completions', supported: true, eligible: false },
    { caps: ['chat_completions'], mode: 'force_responses', supported: false, eligible: true },
    { caps: { chat_completions: false, images_edits: false }, mode: 'force_responses', supported: true, eligible: false },
    { caps: null, mode: 'force_chat_completions', supported: false, eligible: true },
    { caps: {}, mode: 'auto', supported: false, eligible: true },
    { caps: [' IMAGES_EDITS '], mode: 'auto', supported: false, eligible: true },
  ])('matches effective backend capabilities for text conversion: %j', async ({ caps, mode, supported, eligible }) => {
    const account = buildAccount()
    account.type = 'apikey'
    account.credentials = { ...account.credentials, openai_capabilities: caps }
    account.extra = { openai_responses_mode: mode, openai_responses_supported: supported, openai_images_edits_text_as_image: true, custom_setting: 'keep' }
    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await flushPromises()
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    expect(toggle.attributes('role')).toBe('switch')
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(wrapper.find('[data-testid="text-as-image-unavailable"]').exists()).toBe(!eligible)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const extra = updateAccountMock.mock.calls[0]?.[1]?.extra
    expect(extra).toMatchObject({ custom_setting: 'keep' })
    expect(extra?.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    wrapper.unmount()
  })

  it('preserves conversion while the last route is unavailable and after it returns', async () => {
    const account = buildAccount()
    account.type = 'apikey'
    account.credentials.openai_capabilities = ['chat_completions', 'embeddings']
    account.extra = { openai_images_edits_text_as_image: true }
    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    await getOpenAICapabilityCheckbox(wrapper, 'seedance').setValue(true)
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('[data-testid="openai-responses-mode-select"]').setValue('force_chat_completions')
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="openai-responses-mode-select"]').setValue('force_responses')
    expect(toggle.attributes('disabled')).toBeUndefined()
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_images_edits_text_as_image: true, openai_responses_mode: 'force_responses'
    })
    wrapper.unmount()
  })

  it('reloads text image opt-in on reopen instead of retaining unsaved changes', async () => {
    const account = buildAccount()
    account.type = 'apikey'
    account.extra = {}
    const wrapper = mountModal(account)
    const selector = '[data-testid="openai-images-edits-text-as-image"]'
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('false')
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('false')
  })

  it.each([
    ['openai', 'oauth'],
    ['anthropic', 'apikey'],
  ] as const)('hides and does not add text image config when switching to %s %s', async (platform, type) => {
    const account = buildAccount()
    account.type = 'apikey'
    account.extra = {}
    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    const selector = '[data-testid="openai-images-edits-text-as-image"]'
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ account: { ...account, id: 99, platform, type } })
    await flushPromises()
    expect(wrapper.find(selector).exists()).toBe(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it('fails closed for malformed OpenAI long-context billing values', async () => {
    const account = buildAccount()
    account.extra = {
      openai_long_context_billing_enabled: 'false'
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="openai-long-context-billing-toggle"]').attributes('aria-checked')).toBe('false')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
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

  it.each(['loaded', 'empty', 'failure'])('普通 OAuth 账号目录 %s 时保留已有白名单', async (result) => {
    const account = { ...buildOpenAISparkShadowAccount(), parent_account_id: null, credentials: { model_mapping: { saved: 'saved' } } }
    let resolveModels!: (models: Array<{ id: string }>) => void
    let rejectModels!: (error: Error) => void
    getAvailableModelsMock.mockImplementationOnce(() => new Promise((resolve, reject) => { resolveModels = resolve; rejectModels = reject }))
    const wrapper = mountModal(account)
    const selector = wrapper.getComponent(ModelWhitelistSelectorStub)
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual(['saved'])
    selector.vm.$emit('update:modelValue', ['manual'])
    await flushPromises()
    if (result === 'failure') rejectModels(new Error('unavailable'))
    else resolveModels(result === 'loaded' ? [{ id: ' account-model ' }, { id: 'account-model' }] : [])
    await flushPromises()
    expect(getAvailableModelsMock).toHaveBeenCalledWith(account.id)
    expect(selector.props('availableModels')).toEqual(result === 'loaded' ? ['account-model'] : [])
    expect(selector.props('modelValue')).toEqual(['manual'])
    wrapper.unmount()
  })

  it('切换账号后忽略旧账号的刷新响应', async () => {
    const account = { ...buildOpenAISparkShadowAccount(), parent_account_id: null, credentials: {} }
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'initial' }])
    const wrapper = mountModal(account)
    await flushPromises()
    let resolveRefresh!: (models: Array<{ id: string }>) => void
    getAvailableModelsMock.mockImplementationOnce(() => new Promise(resolve => { resolveRefresh = resolve }))
    await wrapper.get('[data-testid="fetch-upstream-models"]').trigger('click')
    getAvailableModelsMock.mockResolvedValueOnce([{ id: 'next-account' }])
    await wrapper.setProps({ account: { ...account, id: account.id + 1, credentials: { model_mapping: { saved: 'saved' } } } })
    await flushPromises()
    resolveRefresh([{ id: 'stale-refresh' }])
    await flushPromises()
    const selector = wrapper.getComponent(ModelWhitelistSelectorStub)
    expect(selector.props('availableModels')).toEqual(['next-account'])
    expect(selector.props('modelValue')).toEqual(['saved'])
    wrapper.unmount()
  })

  describe('Excel configured model inheritance', () => {
    const excel = (modelMapping?: Record<string, string>) => ({ ...buildOpenAISparkShadowAccount(),
      upstream_protocol: 'excel', quota_dimension: 'global', credentials: modelMapping ? { model_mapping: modelMapping } : {} })

    it.each([false, true])('keeps configured candidates separate from local models when loading fails=%s', async failed => {
      const account = excel()
      if (failed) getAvailableModelsMock.mockRejectedValue(new Error('unavailable'))
      else getAvailableModelsMock.mockResolvedValue([{ id: 'configured-free-model' }])
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account)
      await flushPromises()
      const selector = wrapper.getComponent(ModelWhitelistSelectorStub)
      expect(selector.props('availableModels')).toEqual(failed ? [] : ['configured-free-model'])
      expect(selector.props('modelValue')).toEqual([])
      expect(selector.props('showUpstreamModelsButton')).toBe(false)
      expect(wrapper.find('[data-testid="fetch-upstream-models"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('admin.accounts.excelModelInheritanceHint')
      expect(wrapper.text()).not.toContain('admin.accounts.shadowInheritedSettings')
      expect(wrapper.text()).not.toContain('admin.accounts.excelIndependentProxyHint')
      expect(wrapper.text()).not.toContain('admin.accounts.openai.testMode')
      expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
      getAvailableModelsMock.mockClear()
      selector.vm.$emit('fetch-upstream-models')
      await flushPromises()
      expect(getAvailableModelsMock).not.toHaveBeenCalled()
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0][1].credentials.model_mapping).toEqual({})
      wrapper.unmount()
    })

    it('uses the Excel shadow ID and keeps live candidates separate until account save', async () => {
      const account = excel({ custom: 'custom', alias: 'target' })
      getAvailableModelsMock.mockResolvedValue([{ id: 'local-model' }])
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account)
      await flushPromises()
      const selector = wrapper.getComponent(ModelWhitelistSelectorStub)
      expect(selector.props('accountId')).toBe(account.id)
      expect(selector.props('accountId')).not.toBe(account.parent_account_id)
      selector.vm.$emit('upstream-catalog', { models: ['future-model'], metadata: { 'future-model': { id: 'future-model', display_name: 'Future', supported_reasoning_levels: ['high'] } } })
      await flushPromises()
      expect(selector.props('availableModels')).toEqual([{ value: 'future-model', label: 'Future' }])
      expect(selector.props('modelValue')).toEqual(['custom'])
      expect(updateAccountMock).not.toHaveBeenCalled()
      selector.vm.$emit('update:modelValue', ['custom', 'future-model'])
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials.model_mapping).toEqual({ custom: 'custom', alias: 'target', 'future-model': 'future-model' })
      selector.vm.$emit('upstream-catalog', { models: [] })
      await flushPromises()
      expect(selector.props('availableModels')).toEqual([])
      expect(selector.props('modelValue')).toEqual(['custom', 'future-model'])
      wrapper.unmount()
    })

    it('saves manual models and explicitly clears them to resume inheritance on reopen', async () => {
      let account = excel({ custom: 'custom' })
      getAvailableModelsMock.mockResolvedValue([{ id: 'configured-paid-model' }])
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account)
      await flushPromises()
      expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('modelValue')).toEqual(['custom'])
      wrapper.getComponent(ModelWhitelistSelectorStub).vm.$emit('update:modelValue', ['manual'])
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials.model_mapping).toEqual({ manual: 'manual' })
      wrapper.getComponent(ModelWhitelistSelectorStub).vm.$emit('update:modelValue', [])
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      const clearedMapping = updateAccountMock.mock.calls.at(-1)?.[1].credentials.model_mapping
      expect(clearedMapping).toEqual({})
      account = excel(clearedMapping)
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true, account })
      await flushPromises()
      expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('modelValue')).toEqual([])
      expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('availableModels')).toEqual(['configured-paid-model'])
      wrapper.unmount()
    })

    it('retains upstream fetching for ordinary OAuth accounts', async () => {
      const account = { ...buildOpenAISparkShadowAccount(), parent_account_id: null, credentials: {} }
      getAvailableModelsMock.mockResolvedValue([{ id: 'upstream-model' }])
      const wrapper = mountModal(account)
      await flushPromises()
      expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('showUpstreamModelsButton')).toBe(true)
      await wrapper.get('[data-testid="fetch-upstream-models"]').trigger('click')
      await flushPromises()
      expect(getAvailableModelsMock).toHaveBeenCalledWith(account.id, { refresh: true })
      expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('modelValue')).toEqual(['upstream-model'])
      wrapper.unmount()
    })
  })

  describe('Excel independent proxy', () => {
    const excel = () => ({ ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension: 'global',
      proxy_id: 9, proxy_pool_config: { count: 2, concurrency: 4 },
      proxy_pool_assignment: { desired_count: 2, assigned_count: 1, available_count: 2, effective_concurrency: 4, status: 'degraded' } })
    const proxies = [...proxyPools, { id: 11, name: 'fixed', protocol: 'http' }]

    it.each(['10', '11', ''])('saves local proxy %s and clears stale assignment display', async (target) => {
      const account = excel()
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account, proxies)
      await flushPromises()
      expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(true)
      await wrapper.get('[data-testid="proxy-selector"]').setValue(target)
      expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(false)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      const payload = updateAccountMock.mock.calls[0][1]
      expect(payload.proxy_id).toBe(Number(target))
      expect(payload.proxy_pool_config).toEqual(target === '10' ? { count: 2, concurrency: 4 } : { count: 0, concurrency: 0 })
      expect(payload).not.toHaveProperty('proxy_pool_assignment')
      expect(payload.extra).toEqual({ openai_image_size_tiers: [] })
      expect(payload).toMatchObject({ concurrency: account.concurrency, load_factor: 0, priority: account.priority, rate_multiplier: account.rate_multiplier })
      expect(payload.credentials).not.toHaveProperty('access_token')
      expect(account.proxy_id).toBe(9)
      wrapper.unmount()
    })

    it('preserves unresolved local proxy ID and its pool config on failed list loading', async () => {
      const account = excel()
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account, [])
      await flushPromises()
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0][1].proxy_id).toBe(9)
      expect(updateAccountMock.mock.calls[0][1]).not.toHaveProperty('proxy_pool_config')
      await wrapper.setProps({ proxies })
      expect(wrapper.find('[data-testid="proxy-pool-assignment-summary"]').exists()).toBe(true)
      const [count, concurrency] = wrapper.findAll('input[max="256"]')
      await count!.setValue('0')
      await concurrency!.setValue('256')
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock.mock.calls.at(-1)?.[1]).toMatchObject({ proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 256 } })
      wrapper.unmount()
    })

    it('uses default pool settings for an Excel account with no custom config', async () => {
      const account = { ...excel(), proxy_pool_config: null }
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account, proxies)
      await flushPromises()
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock.mock.calls[0][1]).toMatchObject({ proxy_id: 9, proxy_pool_config: { count: 1, concurrency: 0 } })
      wrapper.unmount()
    })

    it.each([{ upstream_protocol: undefined }, { type: 'apikey' }, { platform: 'anthropic' }, { quota_dimension: 'spark' }])('keeps invalid or unknown shadows restricted: %j', async override => {
      const account = { ...excel(), ...override }
      updateAccountMock.mockReset().mockResolvedValue(account)
      const wrapper = mountModal(account, proxies)
      await flushPromises()
      expect(wrapper.find('[data-testid="proxy-selector"]').exists()).toBe(false)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      for (const key of ['proxy_id', 'proxy_pool_config', 'extra']) expect(updateAccountMock.mock.calls[0][1]).not.toHaveProperty(key)
      wrapper.unmount()
    })
  })

  it('saves Excel Fast billing overrides and restores inheritance', async () => {
    const account = { ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension: 'global',
      credentials: { model_mapping: { 'gpt-5.6-sol': 'gpt-5.6-sol' }, excel_fast_billing: { enabled: true, models: ['gpt-5.6-sol'] } } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    const mode = wrapper.get('[data-testid="excel-fast-billing-mode"]')
    expect((mode.element as HTMLSelectElement).value).toBe('enabled')
    expect(wrapper.get('[data-testid="excel-fast-billing"]').classes()).toEqual(expect.arrayContaining(['border-t', 'pt-4']))
    expect(wrapper.get('[data-testid="excel-fast-billing-models"]').text()).toContain('gpt-5.6-sol')
    expect(wrapper.get('[data-testid="excel-fast-billing"]').element.compareDocumentPosition(wrapper.get('[data-testid="temp-unsched-toggle"]').element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials.excel_fast_billing).toEqual({ enabled: true, models: ['gpt-5.6-sol'] })
    await mode.setValue('disabled')
    expect(wrapper.find('[data-testid="excel-fast-billing-models"]').exists()).toBe(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials.excel_fast_billing).toEqual({ enabled: false, models: ['gpt-5.6-sol'] })
    await mode.setValue('inherit')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials.excel_fast_billing).toBeNull()
    await mode.setValue('enabled')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials.excel_fast_billing).toEqual({ enabled: true, models: [] })
    expect(account.credentials.excel_fast_billing).toEqual({ enabled: true, models: ['gpt-5.6-sol'] })
    await wrapper.setProps({ account: buildOpenAISparkShadowAccount() })
    expect(wrapper.find('[data-testid="excel-fast-billing"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each(['disabled', 'empty'])('restores Excel global temporary rules for %s local configuration by removing credential keys', async mode => {
    const account = { ...buildOpenAISparkShadowAccount(), upstream_protocol: 'excel', quota_dimension: 'global',
      credentials: { temp_unschedulable_enabled: true, temp_unschedulable_rules: [{ error_code: 503, keywords: [], duration_minutes: 9, description: 'local' }] } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.tempUnschedulable.excelInheritanceHint')
    if (mode === 'disabled') await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
    else (wrapper.vm as any).$.setupState.tempUnschedRules = []
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const credentials = updateAccountMock.mock.calls[0][1].credentials
    expect(credentials).not.toHaveProperty('temp_unschedulable_enabled')
    expect(credentials).not.toHaveProperty('temp_unschedulable_rules')
    expect(credentials).not.toHaveProperty('openai_excel_temp_unschedulable_rules')
    wrapper.unmount()
  })

  it.each(['ordinary', 'spark', 'parentless-excel'])('keeps the ordinary temporary-rule guidance for %s accounts', async kind => {
    const account = { ...buildOpenAISparkShadowAccount(),
      parent_account_id: kind === 'spark' ? 10 : null,
      upstream_protocol: kind === 'parentless-excel' ? 'excel' : 'default',
      quota_dimension: kind === 'spark' ? 'spark' : 'global' }
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.tempUnschedulable.excelInheritanceHint')
    expect(wrapper.text()).toContain('admin.accounts.tempUnschedulable.hint')
    wrapper.unmount()
  })
  it('saves Excel local scheduling and routing while retaining inherited extra settings', async () => {
    authIsSimpleMode.value = false
    const inheritedExtra = { openai_passthrough: true, auto_reset_credit_enabled: true,
      auto_reset_credit_5h_threshold: 0, quota_limit: 100, openai_compact_mode: 'force_on' }
    const account = {
      ...buildOpenAISparkShadowAccount(), name: 'Excel route',
      upstream_protocol: 'excel', quota_dimension: 'global',
      proxy_id: 9, proxy_pool_config: { count: 2, concurrency: 4 },
      concurrency: 8, load_factor: 3, priority: 2, rate_multiplier: 1.5,
      extra: inheritedExtra
    }
    const rule = { error_code: 403, keywords: ['excel'], duration_minutes: 5, description: '' }
    Object.assign(account.credentials, { temp_unschedulable_enabled: true, temp_unschedulable_rules: [rule] })
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal({ ...account, parent_account_id: null, upstream_protocol: 'default' })
    await flushPromises()
    await wrapper.setProps({ account })
    await flushPromises()
    for (const selector of ['[data-testid="shadow-openai-settings"]', '[data-testid="account-compact-mode"]', '[data-testid="account-scheduling-threshold-section"]']) {
      expect(wrapper.find(selector).exists()).toBe(false)
    }
    expect(wrapper.get('[data-testid="temp-unsched-toggle"]').element.matches(':disabled')).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.tempUnschedulable.excelInheritanceHint')
    await wrapper.get('[data-tour="account-form-priority"]').setValue(7)
    await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue(429)
    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    expect(wrapper.find('[data-testid="proxy-selector"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.autoPause5hThreshold')
    await wrapper.get('[data-tour="edit-account-form-name"]').setValue('Excel routing name')
    await wrapper.get('[data-testid="set-shadow-group"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0][1]
    expect(payload.name).toBe('Excel routing name')
    expect(payload.group_ids).toEqual([7])
    expect(payload.priority).toBe(7)
    expect(payload.proxy_id).toBe(9)
    expect(payload).not.toHaveProperty('proxy_pool_config') // The proxy list is unavailable; preserve its config.
    expect(payload).toMatchObject({ concurrency: 8, load_factor: 3, rate_multiplier: 1.5 })
    expect(payload.extra).toEqual({ openai_image_size_tiers: [] })
    expect(payload.credentials).toEqual({ model_mapping: { 'gpt-5.2-2025-12-11': 'gpt-5.2-2025-12-11' },
      temp_unschedulable_enabled: true, temp_unschedulable_rules: [{ ...rule, error_code: 429, scope: 'model' }] })
    await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls.at(-1)?.[1].credentials).toEqual({ model_mapping: payload.credentials.model_mapping })
    expect(account.extra).toEqual(inheritedExtra)
    wrapper.unmount()
  })

  it.each(['spark', 'excel'])('initializes and saves %s shadow local scheduling fields including zero multiplier', async kind => {
    const parent = { ...buildOpenAISparkShadowAccount(), id: 50, parent_account_id: null, concurrency: 99, load_factor: 88, priority: 77, rate_multiplier: 9 }
    const shadow = { ...buildOpenAISparkShadowAccount(), id: 51, parent_account_id: 50,
      upstream_protocol: kind === 'excel' ? 'excel' : 'default', quota_dimension: kind === 'excel' ? 'global' : 'spark',
      concurrency: 7, load_factor: 4, priority: 3, rate_multiplier: 0 }
    updateAccountMock.mockReset().mockResolvedValue(shadow)
    const wrapper = mountModal(parent)
    await flushPromises()
    await wrapper.setProps({ account: shadow })
    await flushPromises()
    for (const [selector, value] of [
      ['[data-testid="account-concurrency"]', '7'], ['[data-testid="account-load-factor"]', '4'],
      ['[data-tour="account-form-priority"]', '3'], ['[data-testid="account-rate-multiplier"]', '0']
    ]) {
      const input = wrapper.get(selector)
      expect((input.element as HTMLInputElement).value).toBe(value)
      expect(input.element.matches(':disabled')).toBe(false)
    }
    await wrapper.get('[data-testid="account-concurrency"]').setValue(6)
    await wrapper.get('[data-testid="account-load-factor"]').setValue(2)
    await wrapper.get('[data-tour="account-form-priority"]').setValue(5)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledWith(51, expect.objectContaining({ concurrency: 6, load_factor: 2, priority: 5, rate_multiplier: 0 }))
    expect(parent).toMatchObject({ concurrency: 99, load_factor: 88, priority: 77, rate_multiplier: 9 })
    expect(wrapper.text()).toContain('admin.accounts.shadowBillingRateMultiplierHint')
    wrapper.unmount()
  })

  it('keeps default-protocol Spark resources independently editable', async () => {
    const account = { ...buildOpenAISparkShadowAccount(), quota_dimension: 'spark' }
    updateAccountMock.mockReset().mockResolvedValue(account)
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.get('[data-testid="account-concurrency"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="account-rate-multiplier"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="account-concurrency"]').setValue(5)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0][1].concurrency).toBe(5)
    expect(updateAccountMock.mock.calls[0][1]).not.toHaveProperty('proxy_id')
    wrapper.unmount()
  })

  describe.each(['spark', 'excel'])('%s shadow header overrides', (kind) => {
    function buildShadow() {
      return {
        ...buildOpenAISparkShadowAccount(),
        upstream_protocol: kind === 'excel' ? 'excel' : undefined,
        quota_dimension: kind === 'excel' ? 'global' : 'spark',
        proxy_id: 9,
        proxy_pool_config: { count: 2, concurrency: 4 },
        extra: { openai_passthrough: false, quota_limit: 100 }
      }
    }

    it('enables, reloads, edits and disables its own headers without writing inherited settings', async () => {
      const account = buildShadow()
      const originalCredentials = structuredClone(account.credentials)
      updateAccountMock.mockReset().mockResolvedValue(account)
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
      let wrapper = mountModal(account)
      await flushPromises()
      const getToggle = () => wrapper.findAll('button').find(button =>
        button.element.parentElement?.textContent?.includes('admin.accounts.headerOverride.title')
      )!
      const submit = async (expectedHeaders?: Record<string, string>) => {
        updateAccountMock.mockClear()
        await wrapper.get('form#edit-account-form').trigger('submit.prevent')
        await flushPromises()
        expect(updateAccountMock).toHaveBeenCalledTimes(1)
        const payload = updateAccountMock.mock.calls[0][1]
        expect(payload.credentials).toEqual({
          model_mapping: originalCredentials.model_mapping,
          ...(kind === 'spark' ? { compact_model_mapping: originalCredentials.compact_model_mapping } : {}),
          ...(expectedHeaders ? { header_override_enabled: true, header_overrides: expectedHeaders } : {})
        })
        for (const key of kind === 'excel' ? ['proxy_pool_config'] : ['extra', 'proxy_id', 'proxy_pool_config']) expect(payload).not.toHaveProperty(key)
        if (kind === 'excel') {
          expect(payload.proxy_id).toBe(9)
          expect(payload.extra).toEqual({ openai_image_size_tiers: [] })
        }
        return payload
      }

      expect(wrapper.findComponent({ name: 'HeaderOverrideEditor' }).exists()).toBe(false)
      expect(getToggle().element.matches(':disabled')).toBe(false)
      await getToggle().trigger('click')
      const editor = wrapper.getComponent({ name: 'HeaderOverrideEditor' })
      expect(editor.props('rows')).toEqual([])
      editor.vm.$emit('update:rows', [
        { name: ' X-Shadow ', value: ' own-value ' },
        { name: 'X-Custom-Header: Model-A ', value: ' state ' },
        { name: 'X-Remove', value: '' }
      ])
      const headers = { 'x-shadow': 'own-value', 'x-custom-header:Model-A': 'state', 'x-remove': '' }
      const saved = await submit(headers)
      expect(account.credentials).toEqual(originalCredentials)
      wrapper.unmount()

      wrapper = mountModal({ ...account, credentials: saved.credentials })
      await flushPromises()
      expect(wrapper.getComponent({ name: 'HeaderOverrideEditor' }).props('rows')).toEqual(
        Object.entries(headers).sort(([a], [b]) => a.localeCompare(b)).map(([name, value]) => ({ name, value }))
      )
      await submit(headers)
      const names = wrapper.findAll<HTMLInputElement>('input[placeholder="admin.accounts.headerOverride.namePlaceholder"]')
      const rowIndex = names.findIndex(input => input.element.value === 'x-shadow')
      await wrapper.findAll('input[placeholder="admin.accounts.headerOverride.valuePlaceholder"]')[rowIndex].setValue('edited')
      await submit({ ...headers, 'x-shadow': 'edited' })
      await getToggle().trigger('click')
      expect(wrapper.findComponent({ name: 'HeaderOverrideEditor' }).exists()).toBe(false)
      await submit()
      wrapper.unmount()
    })

    it.each([
      { name: 'Invalid Header Name', value: 'value' },
      { name: 'Authorization', value: 'secret' },
      { name: 'X-Shadow', value: 'bad\r\nvalue' }
    ])('rejects invalid headers: $name / $value', async ({ name, value }) => {
      const account = buildShadow()
      account.credentials.header_override_enabled = true
      account.credentials.header_overrides = { [name]: value }
      updateAccountMock.mockReset().mockResolvedValue(account)
      checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
      const wrapper = mountModal(account)
      await flushPromises()
      expect(wrapper.findComponent({ name: 'HeaderOverrideEditor' }).exists()).toBe(true)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).not.toHaveBeenCalled()
      wrapper.unmount()
    })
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

  it('submits the account upstream billing auto-probe setting', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_enabled).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'upstream_billing_probe_enabled'
    )
  })

  it('exposes the upstream billing auto-probe toggle for non-OpenAI API-key accounts', async () => {
    // 探测已放宽到全部 API-key 平台：grok 账号同样能开启并保存。
    const account = buildAccount()
    account.platform = 'grok'
    account.name = 'grok-relay'
    account.credentials = { api_key: 'sk-grok', base_url: 'https://relay.example/v1' }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_enabled).toBe(true)
  })

  it('opts into group sync independently and clears it when probing stops', async () => {
    const account = buildAccount()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    const group = wrapper.get('[data-testid="upstream-billing-group-sync"]')
    const probe = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    const rate = wrapper.get('[data-testid="upstream-billing-rate-sync"]')
    expect(group.attributes('aria-checked')).toBe('false')
    await group.trigger('click')
    expect(probe.attributes('aria-checked')).toBe('true')
    expect(rate.attributes('aria-checked')).toBe('false')
    await wrapper.get('form').trigger('submit.prevent')
    expect(updateAccountMock.mock.lastCall?.[1]).toMatchObject({
      upstream_billing_group_sync_enabled: true, upstream_billing_rate_sync_enabled: false
    })
    await probe.trigger('click')
    expect(group.attributes('aria-checked')).toBe('false')
    wrapper.unmount()
  })

  it('renders the upstream billing rate sync control outside the four-column input grid', () => {
    const wrapper = mountModal(buildAccount())
    const inputGrid = wrapper.get('[data-testid="account-billing-input-grid"]')
    const syncSection = wrapper.get('[data-testid="upstream-billing-rate-sync-section"]')

    expect(inputGrid.find('[data-testid="account-rate-multiplier"]').exists()).toBe(true)
    expect(inputGrid.find('[data-testid="upstream-billing-rate-sync-section"]').exists()).toBe(false)
    expect(syncSection.element.parentElement).toBe(inputGrid.element.parentElement)
    expect(syncSection.element.lastElementChild?.getAttribute('data-testid')).toBe('upstream-billing-rate-sync')
  })

  it('enabling rate sync also enables probing and stops submitting a manual rate', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const syncToggle = wrapper.get('[data-testid="upstream-billing-rate-sync"]')
    const probeToggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    const rateInput = wrapper.get<HTMLInputElement>('[data-testid="account-rate-multiplier"]')
    expect(syncToggle.attributes('aria-checked')).toBe('false')
    expect(probeToggle.attributes('aria-checked')).toBe('false')
    expect(rateInput.element.disabled).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.billingRateMultiplierHint')
    expect(wrapper.text()).not.toContain('admin.accounts.upstreamBilling.syncRateManagedHint')

    await syncToggle.trigger('click')
    expect(syncToggle.attributes('aria-checked')).toBe('true')
    expect(probeToggle.attributes('aria-checked')).toBe('true')
    expect(rateInput.element.disabled).toBe(true)
    expect(wrapper.text()).toContain('admin.accounts.upstreamBilling.syncRateManagedHint')
    expect(wrapper.get('[data-testid="upstream-billing-rate-sync-section"]').find('[data-testid="upstream-billing-rate-managed-hint"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="account-billing-input-grid"]').text()).not.toContain('admin.accounts.upstreamBilling.syncRateManagedHint')
    expect(wrapper.text()).not.toContain('admin.accounts.billingRateMultiplierHint')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(true)
    expect(payload).not.toHaveProperty('rate_multiplier')
  })

  it('disabling probing also disables rate sync and restores manual rate editing', async () => {
    const account = buildAccount()
    account.extra = {
      upstream_billing_probe_enabled: true,
      upstream_billing_rate_sync_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const syncToggle = wrapper.get('[data-testid="upstream-billing-rate-sync"]')
    const probeToggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    const rateInput = wrapper.get<HTMLInputElement>('[data-testid="account-rate-multiplier"]')
    expect(syncToggle.attributes('aria-checked')).toBe('true')
    expect(rateInput.element.disabled).toBe(true)

    await probeToggle.trigger('click')
    expect(probeToggle.attributes('aria-checked')).toBe('false')
    expect(syncToggle.attributes('aria-checked')).toBe('false')
    expect(rateInput.element.disabled).toBe(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.upstream_billing_probe_enabled).toBe(false)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
    expect(payload?.rate_multiplier).toBe(1)
  })

  it('disabling only rate sync keeps automatic probing enabled', async () => {
    const account = buildAccount()
    account.extra = {
      upstream_billing_probe_enabled: true,
      upstream_billing_rate_sync_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="upstream-billing-rate-sync"]').trigger('click')
    expect(wrapper.get('[data-testid="upstream-billing-auto-probe"]').attributes('aria-checked')).toBe(
      'true'
    )
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
    expect(payload?.rate_multiplier).toBe(1)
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

  it.each([
    ['missing', undefined],
    ['null', null],
    ['empty array', []],
    ['empty object', {}],
    ['object without known keys', { responses_native: true }]
  ])('defaults all OpenAI endpoint capabilities for %s configuration', async (_name, raw) => {
    const account = buildAccount()
    if (raw === undefined) {
      delete account.credentials.openai_capabilities
    } else {
      account.credentials.openai_capabilities = raw
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expectOpenAICapabilitySelection(wrapper, ['chat_completions', 'embeddings', 'images_generations', 'images_edits'])

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const credentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    if (raw === undefined) expect(credentials).not.toHaveProperty('openai_capabilities')
    else expect(credentials.openai_capabilities).toEqual(raw)
  })

  it('preserves an untouched OpenAI text-only capability subset in stored order', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['embeddings', 'chat_completions']
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expectOpenAICapabilitySelection(wrapper, ['chat_completions', 'embeddings'])

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'embeddings',
      'chat_completions'
    ])
  })

  it('preserves legacy OpenAI capability map true and false values', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = {
      chat_completions: false,
      embeddings: true,
      images_generations: false,
      images_edits: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expectOpenAICapabilitySelection(wrapper, ['embeddings', 'images_edits'])

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual(account.credentials.openai_capabilities)
  })

  it('preserves an all-false legacy capability map until edited', async () => {
    const raw = {
      chat_completions: false,
      embeddings: false,
      images_generations: false,
      images_edits: false
    }
    const account = buildAccount()
    account.credentials.openai_capabilities = raw
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expectOpenAICapabilitySelection(wrapper, [])

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual(raw)

    updateAccountMock.mockClear()
    await getOpenAICapabilityCheckbox(wrapper, 'seedance').setValue(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual({ ...raw, seedance: true, seedream: false })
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

  it('adds text and Seedance while retaining the selected image subset', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['embeddings', 'images_generations']
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    expectOpenAICapabilitySelection(wrapper, ['embeddings', 'images_generations'])
    await getOpenAICapabilityCheckbox(wrapper, 'seedance').setValue(true)
    await getOpenAICapabilityCheckbox(wrapper, 'chat_completions').setValue(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const credentials = updateAccountMock.mock.calls[0][1].credentials
    expect(credentials.openai_capabilities).toEqual(['chat_completions', 'embeddings', 'images_generations', 'seedance'])
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials }, show: true })
    expectOpenAICapabilitySelection(wrapper, ['chat_completions', 'embeddings', 'images_generations', 'seedance'])
    wrapper.unmount()
  })

  it.each([
    ['seedream'],
    ['seedream', 'images_edits', 'future_endpoint'],
    { seedream: true, images_generations: true, images_edits: true, future_endpoint: { version: 2 } },
    { ' SEEDREAM ': true, images_edits: false }
  ].map(raw => ({ raw })))('preserves untouched Seedream configuration and custom base URL: %j', async ({ raw }) => {
    const account = buildAccount()
    account.credentials.openai_capabilities = raw
    account.credentials.base_url = 'https://custom.example/ark/v3'
    const original = structuredClone(account.credentials)
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    expectOpenAICapabilitySelection(wrapper, ['seedream'])
    await wrapper.get('form#edit-account-form input[type="text"]').setValue('Renamed Seedream account')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledOnce()
    expect(updateAccountMock.mock.calls[0][1].credentials.openai_capabilities).toEqual(raw)
    expect(updateAccountMock.mock.calls[0][1].credentials.base_url).toBe(original.base_url)
    expect(account.credentials).toEqual(original)
    wrapper.unmount()
  })

  it.each([undefined, false, true])('saves and reopens Seedream-only text conversion opt-in %s', async initial => {
    const account = buildAccount()
    account.credentials.openai_capabilities = { seedream: true, images_edits: false }
    account.extra = { openai_responses_supported: false, custom_setting: 'keep',
      ...(initial === undefined ? {} : { openai_images_edits_text_as_image: initial }) }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const selector = '[data-testid="openai-images-edits-text-as-image"]'
    expect(wrapper.get(selector).attributes('disabled')).toBeUndefined()
    expect(wrapper.get(selector).attributes('aria-checked')).toBe(String(initial === true))
    for (const enabled of [initial === true, true]) {
      if (wrapper.get(selector).attributes('aria-checked') !== String(enabled)) {
        await wrapper.get(selector).trigger('click')
      }
      updateAccountMock.mockClear()
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(updateAccountMock).toHaveBeenCalledOnce()
      const payload = updateAccountMock.mock.calls[0][1]
      expect(payload.extra.openai_images_edits_text_as_image).toBe(enabled ? true : undefined)
      expect(payload.extra.custom_setting).toBe('keep')
      expect(resolveOpenAIEndpointCapabilities(payload.credentials.openai_capabilities)).toEqual(['seedream'])
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ account: { ...account, credentials: payload.credentials, extra: payload.extra }, show: true })
      expect(wrapper.get(selector).attributes('disabled')).toBeUndefined()
      expect(wrapper.get(selector).attributes('aria-checked')).toBe(String(enabled))
    }
    wrapper.unmount()
  })

  it.each(['images_generations', 'images_edits'] as const)('qualifies saved text conversion after switching from Seedream to %s', async image => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['seedream']
    account.extra = { openai_images_edits_text_as_image: true, openai_responses_supported: false }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const selector = '[data-testid="openai-images-edits-text-as-image"]'
    await getOpenAICapabilityCheckbox(wrapper, image).setValue(true)
    const eligible = image === 'images_edits'
    expect(wrapper.get(selector).attributes('disabled') !== undefined).toBe(!eligible)
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('true')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const payload = updateAccountMock.mock.calls[0][1]
    expect(resolveOpenAIEndpointCapabilities(payload.credentials.openai_capabilities)).toEqual([image])
    expect(payload.extra.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials: payload.credentials, extra: payload.extra }, show: true })
    expect(wrapper.get(selector).attributes('aria-checked')).toBe(String(eligible))
    await getOpenAICapabilityCheckbox(wrapper, 'seedream').setValue(true)
    expect(wrapper.get(selector).attributes('disabled')).toBeUndefined()
    expect(wrapper.get(selector).attributes('aria-checked')).toBe(String(eligible))
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[1][1].extra.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    wrapper.unmount()
  })

  it.each(['images_generations', 'images_edits'] as const)('switches Seedream and %s, saves and reloads the chosen route', async image => {
    const account = buildAccount()
    account.credentials.openai_capabilities = { seedream: true, future_endpoint: { version: 2 } }
    account.credentials.base_url = 'https://custom.example/ark/v3'
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await getOpenAICapabilityCheckbox(wrapper, image).setValue(true)
    expectOpenAICapabilitySelection(wrapper, [image])
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const standard = updateAccountMock.mock.calls[0][1].credentials
    expect(standard.openai_capabilities).toEqual({
      chat_completions: false, embeddings: false, images_generations: image === 'images_generations',
      images_edits: image === 'images_edits', seedance: false, seedream: false, future_endpoint: { version: 2 }
    })
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials: standard }, show: true })
    expectOpenAICapabilitySelection(wrapper, [image])
    await getOpenAICapabilityCheckbox(wrapper, 'seedream').setValue(true)
    expectOpenAICapabilitySelection(wrapper, ['seedream'])
    expect(wrapper.get('[data-testid="openai-images-edits-text-as-image"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const credentials = updateAccountMock.mock.calls[1][1].credentials
    expect(credentials.base_url).toBe('https://custom.example/ark/v3')
    expect(credentials.openai_capabilities).toEqual({
      chat_completions: false, embeddings: false, images_generations: false, images_edits: false,
      seedance: false, seedream: true, future_endpoint: { version: 2 }
    })
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials }, show: true })
    expectOpenAICapabilitySelection(wrapper, ['seedream'])
    wrapper.unmount()
  })

  it.each([
    { raw: ['seedance'] },
    { raw: ['embeddings', 'seedance'] },
    { raw: ['images_edits', 'seedance', 'future_endpoint'] },
    { raw: { seedance: true, chat_completions: false, images_edits: false, future_endpoint: { version: 2 } } }
  ])('preserves untouched Seedance and extension credentials: %j', async ({ raw }) => {
    const account = buildAccount()
    account.credentials.openai_capabilities = raw
    const original = structuredClone(raw)
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    expect(getOpenAICapabilityCheckbox(wrapper, 'seedance').element.checked).toBe(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).toHaveBeenCalledOnce()
    expect(updateAccountMock.mock.calls[0][1].credentials.openai_capabilities).toEqual(original)
    expect(account.credentials.openai_capabilities).toEqual(original)
    wrapper.unmount()
  })

  it.each([
    { raw: ['embeddings', 'images_edits', 'future_endpoint'], expected: ['chat_completions', 'embeddings', 'images_edits', 'seedance', 'future_endpoint'] },
    { raw: { embeddings: true, images_edits: true, images_generations: false, future_endpoint: { version: 2 } }, expected: { chat_completions: true, embeddings: true, seedance: true, seedream: false, images_edits: true, images_generations: false, future_endpoint: { version: 2 } } },
    { raw: { embeddings: true, images_edits: false, future_endpoint: false }, expected: { chat_completions: true, embeddings: true, seedance: true, seedream: false, images_edits: false, images_generations: false, future_endpoint: false } }
  ])('updates only visible permissions and retains extensions: %j', async ({ raw, expected }) => {
    const account = buildAccount()
    account.credentials.openai_capabilities = raw
    const original = structuredClone(raw)
    updateAccountMock.mockReset().mockRejectedValueOnce(new Error('save failed')).mockResolvedValueOnce(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await getOpenAICapabilityCheckbox(wrapper, 'seedance').setValue(true)
    await getOpenAICapabilityCheckbox(wrapper, 'chat_completions').setValue(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0][1].credentials.openai_capabilities).toEqual(expected)
    expect(wrapper.emitted('updated')).toBeUndefined()
    expectOpenAICapabilitySelection(wrapper, openAIEndpointCapabilities.filter(value => resolveOpenAIEndpointCapabilities(expected).includes(value)))
    expect(account.credentials.openai_capabilities).toEqual(original)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[1][1].credentials.openai_capabilities).toEqual(expected)
    expect(wrapper.emitted('updated')).toHaveLength(1)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials: { ...account.credentials, openai_capabilities: expected } }, show: true })
    expectOpenAICapabilitySelection(wrapper, openAIEndpointCapabilities.filter(value => resolveOpenAIEndpointCapabilities(expected).includes(value)))
    wrapper.unmount()
  })

  it.each([undefined, null, [], {}, { future_endpoint: true }].map(raw => ({ raw })))('retains effective image permissions on the first visible edit: %j', async ({ raw }) => {
    const account = buildAccount()
    if (raw !== undefined) account.credentials.openai_capabilities = raw
    account.extra = { openai_images_edits_text_as_image: true, openai_responses_supported: false }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await getOpenAICapabilityCheckbox(wrapper, 'chat_completions').setValue(false)
    expectOpenAICapabilitySelection(wrapper, ['embeddings', 'images_generations', 'images_edits'])
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeUndefined()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).toHaveBeenCalledOnce()
    const payload = updateAccountMock.mock.calls[0][1]
    expect(payload.credentials.openai_capabilities).toEqual(raw && !Array.isArray(raw)
      ? { ...raw, chat_completions: false, embeddings: true, seedance: false, seedream: false, images_generations: true, images_edits: true }
      : ['embeddings', 'images_generations', 'images_edits'])
    expect(payload.extra.openai_images_edits_text_as_image).toBe(true)
    wrapper.unmount()
  })

  it.each([
    { raw: ['seedance'], extensions: {} },
    { raw: { seedance: true }, extensions: {} },
    { raw: ['chat_completions', 'embeddings'], extensions: {} },
    { raw: ['embeddings', 'seedance'], extensions: {} },
    { raw: ['embeddings', 'seedance', 'future_endpoint'], extensions: { future_endpoint: true } },
    { raw: { embeddings: true, seedance: true, images_edits: false, future_endpoint: { version: 2 } }, extensions: { future_endpoint: { version: 2 } } }
  ])('saves and reopens Seedance-only selection without enabling hidden endpoints: %j', async ({ raw, extensions }) => {
    const account = buildAccount()
    account.credentials.openai_capabilities = raw
    account.extra = { openai_images_edits_text_as_image: true }
    const original = structuredClone(raw)
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await getOpenAICapabilityCheckbox(wrapper, 'seedance').setValue(true)
    await getOpenAICapabilityCheckbox(wrapper, 'embeddings').setValue(true)
    for (const capability of ['chat_completions', 'embeddings'] as const) {
      if (getOpenAICapabilityCheckbox(wrapper, capability).element.checked) {
        await getOpenAICapabilityCheckbox(wrapper, capability).setValue(false)
      }
    }
    await getOpenAICapabilityCheckbox(wrapper, 'seedance').setValue(false)
    expectOpenAICapabilitySelection(wrapper, ['seedance'])
    expect(wrapper.get('[data-testid="openai-images-edits-text-as-image"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledOnce()
    const payload = updateAccountMock.mock.calls[0][1]
    const expected = {
      ...extensions, ...(raw && !Array.isArray(raw) ? { seedream: false } : {}),
      seedance: true, chat_completions: false, embeddings: false, images_generations: false, images_edits: false
    }
    expect(payload.credentials.openai_capabilities).toEqual(expected)
    expect(resolveOpenAIEndpointCapabilities(payload.credentials.openai_capabilities)).toEqual(['seedance'])
    expect(isOpenAITextAsImageEligible('openai', 'apikey', payload.credentials.openai_capabilities)).toBe(false)
    expect(payload.extra).not.toHaveProperty('openai_images_edits_text_as_image')
    expect(account.credentials.openai_capabilities).toEqual(original)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials: payload.credentials, extra: payload.extra }, show: true })
    expectOpenAICapabilitySelection(wrapper, ['seedance'])
    expect(wrapper.get('[data-testid="openai-images-edits-text-as-image"]').attributes('disabled')).toBeDefined()
    updateAccountMock.mockClear()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0][1].credentials.openai_capabilities).toEqual(expected)
    wrapper.unmount()
  })

  it.each([
    ['images_generations'],
    ['images_edits'],
    ['images_generations', 'images_edits'],
    ['chat_completions', 'embeddings'],
    ['images_generations', 'seedance'],
    openAIEndpointCapabilities.filter(value => value !== 'seedream'),
    ['chat_completions', 'embeddings', 'seedance', 'seedream']
  ].map(selected => ({ selected })))('saves visible image selections and reopens them: %j', async ({ selected }) => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['chat_completions', 'embeddings', 'images_generations', 'images_edits', 'future_endpoint']
    account.extra = { openai_images_edits_text_as_image: true, openai_responses_mode: 'force_chat_completions' }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    for (const capability of openAIEndpointCapabilities) {
      if (selected.includes(capability)) await getOpenAICapabilityCheckbox(wrapper, capability).setValue(true)
    }
    for (const capability of openAIEndpointCapabilities) {
      if (!selected.includes(capability)) await getOpenAICapabilityCheckbox(wrapper, capability).setValue(false)
    }
    const expected = [...selected, 'future_endpoint']
    const eligible = selected.includes('images_edits') || selected.includes('seedream')
    expect(wrapper.get('[data-testid="openai-images-edits-text-as-image"]').attributes('disabled') !== undefined).toBe(!eligible)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const payload = updateAccountMock.mock.calls[0][1]
    expect(payload.credentials.openai_capabilities).toEqual(expected)
    expect(payload.extra.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials: payload.credentials, extra: payload.extra }, show: true })
    expectOpenAICapabilitySelection(wrapper, openAIEndpointCapabilities.filter(value => selected.includes(value)))
    updateAccountMock.mockClear()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0][1].credentials.openai_capabilities).toEqual(expected)
    wrapper.unmount()
  })

  it.each([
    { chat_completions: true, ' IMAGES_EDITS ': true, images_generations: true, future_endpoint: false },
    { chat_completions: true, images_edits: true, images_generations: false, future_endpoint: { version: 2 } }
  ])('turns image permissions off in a legacy map and preserves unknown values: %j', async raw => {
    const account = buildAccount()
    account.credentials.openai_capabilities = raw
    account.extra = { openai_responses_mode: 'force_chat_completions', openai_images_edits_text_as_image: true }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await getOpenAICapabilityCheckbox(wrapper, 'images_edits').setValue(false)
    await getOpenAICapabilityCheckbox(wrapper, 'images_generations').setValue(false)
    expectOpenAICapabilitySelection(wrapper, ['chat_completions'])
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    const payload = updateAccountMock.mock.calls[0][1]
    expect(payload.credentials.openai_capabilities).toEqual({
      chat_completions: true, embeddings: false, images_generations: false, images_edits: false, seedance: false, seedream: false, future_endpoint: raw.future_endpoint
    })
    expect(payload.extra).not.toHaveProperty('openai_images_edits_text_as_image')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ account: { ...account, credentials: payload.credentials, extra: payload.extra }, show: true })
    expectOpenAICapabilitySelection(wrapper, ['chat_completions'])
    wrapper.unmount()
  })

  it('keeps at least one OpenAI APIKey endpoint capability selected', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['chat_completions']
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const chatCheckbox = getOpenAICapabilityCheckbox(wrapper, 'chat_completions')

    expectOpenAICapabilitySelection(wrapper, ['chat_completions'])
    await chatCheckbox.setValue(false)
    expectOpenAICapabilitySelection(wrapper, ['chat_completions'])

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

    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageTool')
    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolDesc')
    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolEnabledDesc')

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

    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolBlock')
    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolBlockDesc')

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

  it('stacks WS mode controls on mobile and constrains desktop widths', () => {
    const wrapper = mountModal(buildOpenAISetupTokenAccount())
    const selectContainer = wrapper.get('[data-testid="edit-openai-ws-mode-select"]').element.parentElement!
    const row = selectContainer.parentElement!

    expect([...row.classList]).toEqual(expect.arrayContaining([
      'min-w-0', 'flex-col', 'gap-3', 'sm:flex-row', 'sm:items-center'
    ]))
    expect(row.firstElementChild!.classList.contains('min-w-0')).toBe(true)
    expect([...selectContainer.classList]).toEqual(expect.arrayContaining([
      'w-full', 'min-w-0', 'sm:w-52', 'sm:shrink-0'
    ]))
    expect(selectContainer.classList.contains('w-52')).toBe(false)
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

  it('shows quota limit card for Vertex SA account and keeps quota limits on save', async () => {
    const account = buildVertexAccount()
    account.extra = { quota_limit: 200, quota_daily_limit: 20, quota_used: 35.5 }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.findComponent({ name: 'QuotaLimitCard' }).exists()).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const extra = updateAccountMock.mock.calls[0]?.[1]?.extra
    expect(extra?.quota_limit).toBe(200)
    expect(extra?.quota_daily_limit).toBe(20)
    expect(extra?.quota_weekly_limit).toBeUndefined()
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

  it('keeps the redacted Vertex API key when saving without entering a new one', async () => {
    const account = buildVertexAccount()
    account.credentials = {
      auth_mode: 'apikey',
      project_id: 'demo-project',
      location: 'us-central1',
      tier_id: 'vertex'
    }
    account.credentials_status = { has_api_key: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.find('[data-testid="edit-vertex-api-key-input"]').exists()).toBe(true)
    await wrapper.get('[data-testid="edit-vertex-api-key-project-id-input"]').setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const credentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    expect(credentials).toMatchObject({ auth_mode: 'apikey', location: 'us-central1', tier_id: 'vertex' })
    expect(credentials).not.toHaveProperty('api_key')
    expect(credentials).not.toHaveProperty('project_id')
  })

  it('submits a rotated Vertex API key', async () => {
    const account = buildVertexAccount()
    account.credentials = { auth_mode: 'apikey', location: 'global', tier_id: 'vertex' }
    account.credentials_status = { has_api_key: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="edit-vertex-api-key-input"]').setValue(' rotated-key ')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.api_key).toBe('rotated-key')
  })

  it('blocks Vertex API key save when no key exists and none is entered', async () => {
    const account = buildVertexAccount()
    account.credentials = { auth_mode: 'apikey', location: 'global', tier_id: 'vertex' }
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
})

describe('EditAccountModal OpenAI 自动使用重置卡', () => {
  beforeEach(() => {
    authIsSimpleMode.value = true
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
  })

  it.each([undefined, false, true, 'true'])('loads strict credit permission %s and saves its inverse', async initial => {
    const account = buildOpenAIOAuthParentAccount()
    account.extra = { openai_allow_credits: initial, retained: 'value' }
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="edit-openai-allow-credits"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(initial === true)
    await toggle.setValue(initial !== true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({ openai_allow_credits: initial !== true, retained: 'value' })
    wrapper.unmount()
  })

  it.each([{ type: 'web' }, { upstream_protocol: 'excel' }, { quota_dimension: 'spark' }, { parent_account_id: 3 }])('hides credit permission for unsupported identity %j', identity => {
    const wrapper = mountModal({ ...buildOpenAIOAuthParentAccount(), ...identity } as ReturnType<typeof buildOpenAIOAuthParentAccount>)
    expect(wrapper.find('[data-testid="edit-openai-allow-credits"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('仅对 OpenAI OAuth 母账号显示，默认关闭且阈值为 100/100', () => {
    const parent = mountModal(buildOpenAIOAuthParentAccount())
    expect(parent.find('[data-testid="auto-reset-credit-settings"]').exists()).toBe(true)
    expect((parent.get('[data-testid="auto-reset-credit-5h-threshold"]').element as HTMLInputElement).value).toBe('100')
    expect((parent.get('[data-testid="auto-reset-credit-7d-threshold"]').element as HTMLInputElement).value).toBe('100')
    expect(parent.get('[data-testid="auto-reset-credit-5h-threshold"]').attributes('disabled')).toBeDefined()
    parent.unmount()

    for (const account of [buildAccount(), buildOpenAISetupTokenAccount(), buildOpenAISparkShadowAccount()]) {
      const wrapper = mountModal(account)
      expect(wrapper.find('[data-testid="auto-reset-credit-settings"]').exists()).toBe(false)
      wrapper.unmount()
    }
  })

  it('独立保存两个阈值，并禁止把运行态回写到管理请求', async () => {
    const account = buildOpenAIOAuthParentAccount()
    account.extra = {
      codex_auto_reset_credit_state: {
        status: 'success',
        trigger_window: '5h',
        available_count: 1
      }
    }
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await wrapper.get('[data-testid="auto-reset-credit-5h-threshold"]').setValue('75.5')
    await wrapper.get('[data-testid="auto-reset-credit-7d-threshold"]').setValue('92')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const extra = updateAccountMock.mock.calls[0]?.[1]?.extra
    expect(extra).toMatchObject({
      auto_reset_credit_enabled: true,
      auto_reset_credit_5h_threshold: 0.755,
      auto_reset_credit_7d_threshold: 0.92
    })
    expect(extra).not.toHaveProperty('codex_auto_reset_credit_state')
    wrapper.unmount()
  })

  it('开启后拒绝超出 0.1–100 范围的任一阈值', async () => {
    const wrapper = mountModal(buildOpenAIOAuthParentAccount())
    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await wrapper.get('[data-testid="auto-reset-credit-5h-threshold"]').setValue('0')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('EditAccountModal gemini explicit cache upstream switch', () => {
  function buildGeminiApiKeyAccount(credentials: Record<string, unknown>) {
    return {
      id: 21,
      name: 'Gemini upstream gateway',
      notes: '',
      platform: 'gemini',
      type: 'apikey',
      credentials: { api_key: 'sk-upstream', ...credentials },
      credentials_status: { has_api_key: true },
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

  beforeEach(() => {
    authIsSimpleMode.value = true
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
  })

  it('hides the switch for the official AI Studio address', () => {
    const wrapper = mountModal(buildGeminiApiKeyAccount({ base_url: 'https://generativelanguage.googleapis.com' }))
    expect(wrapper.find('[data-testid="explicit-cache-upstream-section"]').exists()).toBe(false)
  })

  it('loads and saves the switch and ttl limit for a custom upstream', async () => {
    const account = buildGeminiApiKeyAccount({
      base_url: 'https://upstream.example.com',
      explicit_cache_upstream: true,
      explicit_cache_upstream_max_ttl_seconds: 1800
    })
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="explicit-cache-upstream-section"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="explicit-cache-upstream-toggle"]').attributes('aria-checked')).toBe('true')
    const ttlInput = wrapper.get('[data-testid="explicit-cache-upstream-max-ttl"]')
    expect((ttlInput.element as HTMLInputElement).value).toBe('1800')

    await ttlInput.setValue('3600')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      explicit_cache_upstream: true,
      explicit_cache_upstream_max_ttl_seconds: 3600
    })
  })

  it('removes both fields when the switch is turned off', async () => {
    const account = buildGeminiApiKeyAccount({
      base_url: 'https://upstream.example.com',
      explicit_cache_upstream: true,
      explicit_cache_upstream_max_ttl_seconds: 1800
    })
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="explicit-cache-upstream-toggle"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    const credentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    expect(credentials).not.toHaveProperty('explicit_cache_upstream')
    expect(credentials).not.toHaveProperty('explicit_cache_upstream_max_ttl_seconds')
  })
})

describe('EditAccountModal temp-unschedulable rule scope', () => {
  function buildAccountWithTempUnschedRules(rules: Array<Record<string, unknown>>) {
    const account = buildAccount()
    return {
      ...account,
      credentials: {
        ...account.credentials,
        temp_unschedulable_enabled: true,
        temp_unschedulable_rules: rules
      }
    } as any
  }

  const checkedScopes = (wrapper: ReturnType<typeof mountModal>) =>
    wrapper
      .findAll('[data-testid^="temp-unsched-scope-"][aria-checked="true"]')
      .map((radio) => radio.attributes('data-testid'))

  const savedRules = () =>
    updateAccountMock.mock.calls[0]?.[1]?.credentials?.temp_unschedulable_rules

  beforeEach(() => {
    authIsSimpleMode.value = true
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
  })

  it('shows rules without scope the way the backend treats them and keeps that on save', async () => {
    const account = buildAccountWithTempUnschedRules([
      { error_code: 401, keywords: ['unauthorized'], duration_minutes: 10 },
      { error_code: 503, keywords: ['unavailable'], duration_minutes: 30 }
    ])
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    expect(checkedScopes(wrapper)).toEqual(['temp-unsched-scope-account', 'temp-unsched-scope-model'])

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(savedRules().map((rule: { scope: string }) => rule.scope)).toEqual(['account', 'model'])
    wrapper.unmount()
  })

  it('respects an explicit scope and saves the card the operator picks', async () => {
    const account = buildAccountWithTempUnschedRules([
      { error_code: 401, keywords: ['unauthorized'], duration_minutes: 10, scope: 'model' },
      { error_code: 503, keywords: ['unavailable'], duration_minutes: 30, scope: ' Account ' }
    ])
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    expect(checkedScopes(wrapper)).toEqual(['temp-unsched-scope-model', 'temp-unsched-scope-account'])

    await wrapper.findAll('[data-testid="temp-unsched-scope-model"]')[1].trigger('click')
    expect(checkedScopes(wrapper)).toEqual(['temp-unsched-scope-model', 'temp-unsched-scope-model'])

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(savedRules().map((rule: { scope: string }) => rule.scope)).toEqual(['model', 'model'])
    wrapper.unmount()
  })

  it.each([' 429,503,429 ', '429,', '429,600'])('validates multi-code edits %s before saving any rows', async codes => {
    const account = buildAccountWithTempUnschedRules([
      { error_code: 0, keywords: [], duration_minutes: 10, scope: 'model' },
      { error_code: 429, keywords: [], duration_minutes: 20, scope: 'account', description: 'retry' }
    ])
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="temp-unsched-error-code-1"]').setValue(codes)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    if (codes === ' 429,503,429 ') {
      expect(savedRules()).toEqual([
        expect.objectContaining({ error_code: 0, scope: 'model' }),
        ...[429, 503].map(error_code => ({ error_code, keywords: [], duration_minutes: 20, scope: 'account', description: 'retry' }))
      ])
    } else {
      expect(updateAccountMock).not.toHaveBeenCalled()
    }
    wrapper.unmount()
  })

  it('saves status-only rules and rejects empty status codes', async () => {
    const account = buildAccountWithTempUnschedRules([{ error_code: 429, keywords: [], duration_minutes: 10, scope: 'account' }])
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(savedRules()).toEqual([expect.objectContaining({ error_code: 429, keywords: [], scope: 'account' })])
    updateAccountMock.mockClear()
    await wrapper.get('[data-testid="temp-unsched-error-code-0"]').setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('defaults a newly added rule to model scope', async () => {
    const wrapper = mountModal(buildAccountWithTempUnschedRules([]))

    const addRule = wrapper
      .findAll('button')
      .find((button) => button.text().includes('admin.accounts.tempUnschedulable.addRule'))
    await addRule!.trigger('click')

    expect(checkedScopes(wrapper)).toEqual(['temp-unsched-scope-model'])
    wrapper.unmount()
  })
})
