import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'

beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(getGoogleSettings).mockReset().mockResolvedValue({ antigravity_model_ids: ['configured-ag'], antigravity_hidden_quota_windows: [] })
  vi.mocked(updateGoogleSettings).mockReset()
})
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  BUILTIN_PLATFORM_CATALOG,
  resetPlatformCatalog,
  setPlatformCatalog,
} from '@/constants/platformCatalog'

const {
  createAccountMock,
  probeUpstreamBillingMock,
  previewUpstreamGroup,
  syncUpstreamModelsMock,
  syncUpstreamModelsPreviewMock,
  showWarningMock,
  showSuccessMock,
  importCodexSessionMock,
  createOpenAICodexPATMock,
  authIsSimpleMode,
} = vi.hoisted(() => ({
  createAccountMock: vi.fn(),
  probeUpstreamBillingMock: vi.fn(),
  previewUpstreamGroup: vi.fn(),
  syncUpstreamModelsMock: vi.fn(),
  syncUpstreamModelsPreviewMock: vi.fn(),
  showWarningMock: vi.fn(),
  showSuccessMock: vi.fn(),
  importCodexSessionMock: vi.fn(),
  createOpenAICodexPATMock: vi.fn(),
  authIsSimpleMode: { value: true },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: showSuccessMock,
    showInfo: vi.fn(),
    showWarning: showWarningMock,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    get isSimpleMode() {
      return authIsSimpleMode.value
    },
  }),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    antigravity: {
      generateAuthUrl: vi.fn().mockResolvedValue({ auth_url: 'https://auth.example', session_id: 'ag-session', state: 'ag-state' }),
      exchangeCode: vi.fn().mockResolvedValue({ access_token: 'ag-access' }),
      refreshAntigravityToken: vi.fn().mockResolvedValue({ access_token: 'ag-access' }),
    },
    grok: { createFromSSO: createAccountMock },
    accounts: {
      create: createAccountMock,
      exchangeCode: vi.fn().mockResolvedValue({ access_token: 'cookie-access' }),
      probeUpstreamBilling: probeUpstreamBillingMock,
      previewUpstreamGroup,
      syncUpstreamModels: syncUpstreamModelsMock,
      checkMixedChannelRisk: vi.fn().mockResolvedValue({ has_risk: false }),
      importCodexSession: importCodexSessionMock,
      createOpenAICodexPAT: createOpenAICodexPATMock,
    },
    settings: {
      getWebSearchEmulationConfig: vi.fn().mockResolvedValue({ enabled: false, providers: [] }),
      getSettings: vi.fn().mockResolvedValue({}),
      getOpenAISettings: vi.fn().mockResolvedValue({
        openai_free_model_ids: [],
        openai_paid_model_ids: [],
      }),
    },
    tlsFingerprintProfiles: {
      list: vi.fn().mockResolvedValue([]),
    },
  },
}))

vi.mock('@/api/admin/settings', async () => ({
  ...await vi.importActual('@/api/admin/settings'),
  getGoogleSettings: vi.fn().mockResolvedValue({
    antigravity_model_ids: ['configured-ag'],
    antigravity_hidden_quota_windows: [],
  }),
  updateGoogleSettings: vi.fn(),
  getOpenAISettings: vi.fn().mockResolvedValue({
    openai_intelligence_detection: { engine: 'lm-detector', enabled: false, rules: [] },
  }),
  getIntelligenceBank: vi.fn<typeof import('@/api/admin/settings').getIntelligenceBank>().mockResolvedValue({
    engine: 'lm-detector',
    configured: false,
    models: [],
    hash: '',
    activation_revision: '',
    available: false,
    source: '',
    auto_update_enabled: false,
  }),
}))

vi.mock('@/api/admin/accounts', () => ({
  accountsAPI: { syncUpstreamModels: syncUpstreamModelsMock, syncUpstreamModelsPreview: syncUpstreamModelsPreviewMock },
  getAntigravityDefaultModelMapping: vi.fn().mockResolvedValue({ 'custom-*': 'upstream-target', 'hidden-default': 'hidden-target' }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const { ref } = await vi.importActual<typeof import('vue')>('vue')
  const locale = ref('en')
  return {
    ...actual,
    useI18n: () => ({
      locale,
      t: (key: string) => key.startsWith('admin.accounts.antigravityRequestMode') && locale.value !== 'en'
        ? `${locale.value}:${key}` : key,
    }),
  }
})

import CreateAccountModal from '../CreateAccountModal.vue'
import { adminAPI } from '@/api/admin'
import { getAntigravityDefaultModelMapping } from '@/api/admin/accounts'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import { getGoogleSettings, updateGoogleSettings } from '@/api/admin/settings'
import { resolveOpenAIEndpointCapabilities, isOpenAITextAsImageEligible } from '../credentialsBuilder'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})

const OAuthAuthorizationFlowStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    showManualOption: Boolean,
    showCodexSessionImportOption: Boolean,
    showAgentIdentityOption: Boolean,
    showCodexPatOption: Boolean,
    initialInputMethod: String,
  },
  data: () => ({ inputMethod: 'manual' }),
  emits: ['import-codex-session', 'import-codex-pat', 'validate-refresh-token'],
  methods: {
    reset() {
      this.inputMethod = 'manual'
    },
  },
  template: `
    <div>
      <button data-testid="import-codex-session" @click="$emit('import-codex-session', 'session-json')">session</button>
      <button data-testid="import-codex-pat" @click="$emit('import-codex-pat', 'pat-token')">pat</button>
    </div>
  `,
})

const ProxySelectorStub = defineComponent({
  name: 'ProxySelector',
  props: {
    modelValue: { type: Number, default: null },
    proxies: { type: Array, default: () => [] }
  },
  emits: ['update:modelValue'],
  template: `
    <div data-testid="create-proxy-selector">
      <button type="button" data-testid="create-select-pool" @click="$emit('update:modelValue', 9)">pool</button>
      <button type="button" data-testid="create-select-http" @click="$emit('update:modelValue', 10)">http</button>
    </div>
  `
})

const GroupSelectorStub = defineComponent({
  name: 'GroupSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
  },
  emits: ['update:modelValue'],
  template: `
    <button
      type="button"
      data-testid="select-pricing-groups"
      @click="$emit('update:modelValue', [1, 2])"
    >
      groups
    </button>
  `,
})

const ModelWhitelistSelectorStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
    platform: String,
    syncCredentials: Object,
  },
  emits: ['update:modelValue', 'upstream-synced'],
  template: `<button
    type="button"
    data-testid="model-whitelist-selector"
    @click="$emit('update:modelValue', ['public-glm']); $emit('upstream-synced')"
  >models</button>`,
})

function mountModal(groups: any[] = [], proxies: any[] = [], realModels = false, realSelect = false) {
  return mount(CreateAccountModal, {
    attachTo: realSelect ? document.body : undefined,
    props: { show: true, proxies, groups },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        OAuthAuthorizationFlow: OAuthAuthorizationFlowStub,
        ConfirmDialog: true,
        Select: !realSelect,
        Icon: true,
        PlatformIcon: true,
        ProxySelector: ProxySelectorStub,
        ProxyAdBanner: true,
        GroupSelector: GroupSelectorStub,
        ModelWhitelistSelector: realModels ? false : ModelWhitelistSelectorStub,
        QuotaLimitCard: true,
      },
    },
  })
}

async function selectAntigravityRequestMode(wrapper: ReturnType<typeof mountModal>, mode: 'default' | 'ide') {
  wrapper.getComponent('[data-testid="antigravity-request-mode"]').vm.$emit('update:modelValue', mode)
  await nextTick()
}

async function selectButtonByText(wrapper: ReturnType<typeof mountModal>, text: string) {
  const button = wrapper.findAll('button').find((candidate) => candidate.text().includes(text))
  expect(button).toBeDefined()
  await button?.trigger('click')
}

async function submitApiKeyAccount(
  platform: 'openai' | 'anthropic',
  enableLongContextBilling = false,
  disableUpstreamBillingProbe = false
) {
  const wrapper = mountModal()
  await selectButtonByText(wrapper, platform === 'openai' ? 'OpenAI' : 'admin.accounts.claudeConsole')
  if (platform === 'openai') {
    await selectButtonByText(wrapper, 'API Key')
  }
  await wrapper.get('form#create-account-form input[type="text"]').setValue(`${platform} account`)
  await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
  if (enableLongContextBilling) {
    await wrapper.get('[data-testid="openai-long-context-billing-toggle"]').trigger('click')
  }
  if (disableUpstreamBillingProbe) {
    await wrapper.get('[data-testid="upstream-billing-auto-probe"]').trigger('click')
  }
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  await flushPromises()
  return wrapper
}

async function submitAntigravityUpstreamAccount(disableUpstreamBillingProbe = false) {
  const wrapper = mountModal()
  await selectButtonByText(wrapper, 'Antigravity')
  await selectButtonByText(wrapper, 'admin.accounts.types.antigravityApikey')
  await wrapper.get('form#create-account-form input[type="text"]').setValue('antigravity relay')
  const baseInput = wrapper
    .findAll('input')
    .find((candidate) => candidate.attributes('placeholder') === 'https://cloudcode-pa.googleapis.com')
  expect(baseInput).toBeDefined()
  await baseInput?.setValue('https://relay.example')
  await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-upstream')
  if (disableUpstreamBillingProbe) {
    await wrapper.get('[data-testid="upstream-billing-auto-probe-antigravity"]').trigger('click')
  }
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  await flushPromises()
  return wrapper
}

async function openCodexImportStep(toggleClicks = 0) {
  const wrapper = mountModal()
  await selectButtonByText(wrapper, 'OpenAI')
  for (let click = 0; click < toggleClicks; click += 1) {
    await wrapper.get('[data-testid="openai-long-context-billing-toggle"]').trigger('click')
  }
  await wrapper.get('form#create-account-form input[type="text"]').setValue('Codex import')
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  return wrapper
}

describe('CreateAccountModal OpenAI long-context billing', () => {

  it('selects IDE through the shared request-mode Select keyboard controls and updates translated labels', async () => {
    const wrapper = mountModal([], [], false, true)
    const { locale } = useI18n()
    try {
      await selectButtonByText(wrapper, 'Antigravity')
      await flushPromises()
      const trigger = wrapper.get<HTMLButtonElement>('button#create-antigravity-request-mode')
      expect(trigger.attributes('aria-label')).toBe('admin.accounts.antigravityRequestMode')
      trigger.element.focus()
      await trigger.trigger('keydown', { key: 'ArrowDown' })
      await flushPromises()
      const listbox = document.querySelector<HTMLElement>('[role="listbox"]')!
      listbox.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
      listbox.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
      await nextTick()
      expect((wrapper.vm as any).$.setupState.buildAntigravityExtra()).toEqual({ antigravity_request_mode: 'ide' })

      locale.value = 'zh-CN'
      await nextTick()
      expect(trigger.text()).toBe('zh-CN:admin.accounts.antigravityRequestModeIDE')
      await trigger.trigger('keydown', { key: 'ArrowDown' })
      await flushPromises()
      const options = document.querySelectorAll<HTMLElement>('[role="listbox"] [role="option"]')
      expect(Array.from(options, option => option.textContent?.trim())).toEqual([
        'zh-CN:admin.accounts.antigravityRequestModeDefault', 'zh-CN:admin.accounts.antigravityRequestModeIDE'
      ])
    } finally {
      locale.value = 'en'
      wrapper.unmount()
    }
  })

  it('creates a Claude account with its lm-detector detection policy', async () => {
    const wrapper = mountModal()
    try {
      createAccountMock.mockResolvedValueOnce({ id: 71 })
      await selectButtonByText(wrapper, 'admin.accounts.claudeConsole')
      await flushPromises()
      await wrapper.get('form#create-account-form input[type="text"]').setValue('Claude detector')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      const detectionMode = wrapper.getComponent('[data-testid="intelligence-account-mode"]')
      expect(detectionMode.props('disabled')).toBe(false)
      detectionMode.vm.$emit('update:modelValue', 'disabled')
      await flushPromises()
      await wrapper.get('form#create-account-form').trigger('submit.prevent'); await flushPromises()
      const key = 'intelligence_detection_lm_detector_config'
      const other = 'unrelated_config'
      expect(createAccountMock.mock.calls[0][0]).toMatchObject({ platform: 'anthropic', extra: { [key]: { mode: 'disabled' } } })
      expect(createAccountMock.mock.calls[0][0].extra).not.toHaveProperty(other)
    } finally { wrapper.unmount() }
  })

  it.each([
    ['code', 'default'], ['code', 'ide'], ['refresh', 'default'], ['refresh', 'ide']
  ] as const)('saves %s Antigravity OAuth accounts using %s mode', async (path, mode) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'AG mode'
    if (path === 'code') {
      setup.mixedScheduling = true
      setup.allowOverages = true
    }
    await selectAntigravityRequestMode(wrapper, mode)
    if (path === 'code') {
      await setup.handleGenerateUrl()
      expect(adminAPI.antigravity.generateAuthUrl).toHaveBeenLastCalledWith(mode === 'ide' ? { request_mode: 'ide' } : {})
      await setup.handleAntigravityExchange('auth-code')
      expect(adminAPI.antigravity.exchangeCode).toHaveBeenLastCalledWith({
        code: 'auth-code', session_id: 'ag-session', state: 'ag-state',
        ...(mode === 'ide' ? { request_mode: 'ide' } : {})
      })
    } else {
      await setup.handleAntigravityValidateRT('refresh-one\nrefresh-two')
      expect(adminAPI.antigravity.refreshAntigravityToken).toHaveBeenLastCalledWith('refresh-two', null, mode)
    }
    expect(createAccountMock).toHaveBeenCalledTimes(path === 'refresh' ? 2 : 1)
    for (const [payload] of createAccountMock.mock.calls) {
      expect(payload).toMatchObject({ platform: 'antigravity', type: 'oauth' })
      if (path === 'code') expect(payload.extra).toMatchObject({ mixed_scheduling: true, allow_overages: true })
      if (mode === 'ide') expect(payload.extra.antigravity_request_mode).toBe('ide')
      else expect(payload.extra?.antigravity_request_mode).toBeUndefined()
    }
    wrapper.unmount()
  })

  it.each(['default', 'ide'] as const)('preserves options in the %s batch refresh-token payload', async mode => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'AG batch'
    await selectAntigravityRequestMode(wrapper, mode)
    for (const key of ['mixedScheduling', 'allowOverages']) {
      const label = wrapper.findAll('label').find(candidate => candidate.text() === `admin.accounts.${key}`)
      expect(label).toBeDefined()
      await label!.get('input[type="checkbox"]').setValue(true)
    }
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue('x-trace-id')
    await setup.handleAntigravityValidateRT('refresh-one\nrefresh-two')
    expect(createAccountMock).toHaveBeenCalledTimes(2)
    for (const [payload] of createAccountMock.mock.calls) {
      expect(payload.extra).toEqual({
        mixed_scheduling: true,
        allow_overages: true,
        upstream_request_id_header: 'x-trace-id',
        ...(mode === 'ide' ? { antigravity_request_mode: 'ide' } : {}),
      })
    }
    wrapper.unmount()
  })

  it.each(['mode', 'platform', 'close'] as const)('reports accounts already created when a batch is interrupted by %s', async interrupt => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'AG batch'
    let resolveSecond!: (value: { access_token: string }) => void
    vi.mocked(adminAPI.antigravity.refreshAntigravityToken)
      .mockResolvedValueOnce({ access_token: 'first-access' })
      .mockReturnValueOnce(new Promise(resolve => { resolveSecond = resolve }))
    const batch = setup.handleAntigravityValidateRT('first\nsecond\nthird')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(adminAPI.antigravity.refreshAntigravityToken).toHaveBeenCalledTimes(2)
    if (interrupt === 'mode') await selectAntigravityRequestMode(wrapper, 'ide')
    else if (interrupt === 'platform') await selectButtonByText(wrapper, 'OpenAI')
    else await wrapper.setProps({ show: false })
    resolveSecond({ access_token: 'second-access' })
    await batch
    expect(adminAPI.antigravity.refreshAntigravityToken).toHaveBeenCalledTimes(2)
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('created')).toHaveLength(1)
    expect(showSuccessMock).toHaveBeenCalledWith('admin.accounts.oauth.batchSuccess')
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(setup.antigravityOAuth.error.value).toBe('')
    wrapper.unmount()
  })

  it.each([
    ['code', 'generate'], ['code', 'exchange'], ['refresh', 'generate'], ['refresh', 'exchange']
  ] as const)('preserves new %s/%s loading when an older mode completes', async (oldPath, newOperation) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'AG concurrent'
    let resolveOld!: (value: { access_token: string }) => void
    const oldResponse = new Promise<{ access_token: string }>(resolve => { resolveOld = resolve })
    let oldRequest: Promise<void>
    if (oldPath === 'code') {
      await setup.handleGenerateUrl()
      vi.mocked(adminAPI.antigravity.exchangeCode).mockReturnValueOnce(oldResponse)
      oldRequest = setup.handleAntigravityExchange('old-code')
    } else {
      vi.mocked(adminAPI.antigravity.refreshAntigravityToken).mockReturnValueOnce(oldResponse)
      oldRequest = setup.handleAntigravityValidateRT('old-refresh')
    }
    expect(setup.antigravityOAuth.loading.value).toBe(true)
    await selectAntigravityRequestMode(wrapper, 'ide')
    let resolveNew!: () => void
    let newRequest: Promise<void>
    if (newOperation === 'generate') {
      vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReturnValueOnce(new Promise(resolve => {
        resolveNew = () => resolve({ auth_url: 'https://new-auth.example', session_id: 'new-session', state: 'new-state' })
      }))
      newRequest = setup.handleGenerateUrl()
    } else {
      await setup.handleGenerateUrl()
      vi.mocked(adminAPI.antigravity.exchangeCode).mockReturnValueOnce(new Promise(resolve => {
        resolveNew = () => resolve({ access_token: 'new-access' })
      }))
      newRequest = setup.handleAntigravityExchange('new-code')
    }
    expect(setup.antigravityOAuth.loading.value).toBe(true)
    resolveOld({ access_token: 'old-access' })
    await oldRequest
    expect(setup.antigravityOAuth.loading.value).toBe(true)
    expect(createAccountMock).not.toHaveBeenCalled()
    resolveNew()
    await newRequest
    expect(setup.antigravityOAuth.loading.value).toBe(false)
    expect(createAccountMock).toHaveBeenCalledTimes(newOperation === 'exchange' ? 1 : 0)
    wrapper.unmount()
  })

  it.each([
    ['default', 'ide', 'generate'], ['ide', 'default', 'generate'],
    ['default', 'ide', 'exchange'], ['ide', 'default', 'exchange'],
    ['default', 'ide', 'create'], ['ide', 'default', 'create']
  ] as const)('keeps %s-to-%s %s authorization active when an older account creation finishes', async (oldMode, newMode, newOperation) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'AG delayed creation'
    await selectAntigravityRequestMode(wrapper, oldMode)
    await setup.handleGenerateUrl()
    let resolveOldCreate!: (value: any) => void
    createAccountMock.mockReturnValueOnce(new Promise(resolve => { resolveOldCreate = resolve }))
    const oldRequest = setup.handleAntigravityExchange('old-code')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(setup.submitting).toBe(true)
    await selectAntigravityRequestMode(wrapper, newMode)
    let resolveNew!: () => void
    let newRequest: Promise<void>
    if (newOperation === 'generate') {
      vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReturnValueOnce(new Promise(resolve => {
        resolveNew = () => resolve({ auth_url: 'https://new-auth.example', session_id: 'new-session', state: 'new-state' })
      }))
      newRequest = setup.handleGenerateUrl()
    } else {
      await setup.handleGenerateUrl()
      if (newOperation === 'exchange') {
        vi.mocked(adminAPI.antigravity.exchangeCode).mockReturnValueOnce(new Promise(resolve => {
          resolveNew = () => resolve({ access_token: 'new-access' })
        }))
      } else {
        createAccountMock.mockReturnValueOnce(new Promise(resolve => {
          resolveNew = () => resolve({ id: 102, platform: 'antigravity', type: 'oauth' })
        }))
      }
      newRequest = setup.handleAntigravityExchange('new-code')
      await flushPromises()
    }
    const currentLoading = setup.antigravityOAuth.loading.value
    const currentSubmitting = setup.submitting
    const currentSession = setup.antigravityOAuth.sessionId.value
    const currentState = setup.antigravityOAuth.state.value
    expect(newOperation === 'create' ? currentSubmitting : currentLoading).toBe(true)
    resolveOldCreate({ id: 101, platform: 'antigravity', type: 'oauth' })
    await oldRequest
    expect(showSuccessMock).toHaveBeenCalledWith('admin.accounts.accountCreated')
    expect(wrapper.emitted('created')).toHaveLength(1)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(setup.antigravityRequestMode).toBe(newMode)
    expect(setup.antigravityOAuth.loading.value).toBe(currentLoading)
    expect(setup.submitting).toBe(currentSubmitting)
    expect(setup.antigravityOAuth.sessionId.value).toBe(currentSession)
    expect(setup.antigravityOAuth.state.value).toBe(currentState)
    resolveNew()
    await newRequest
    expect(setup.antigravityOAuth.loading.value).toBe(false)
    expect(setup.submitting).toBe(false)
    expect(wrapper.emitted('created')).toHaveLength(newOperation === 'generate' ? 1 : 2)
    expect(wrapper.emitted('close')?.length ?? 0).toBe(newOperation === 'generate' ? 0 : 1)
    wrapper.unmount()
  })

  it('resets the authorization session when the request mode changes', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    const setup = (wrapper.vm as any).$.setupState
    await setup.handleGenerateUrl()
    expect(setup.antigravityOAuth.sessionId.value).toBe('ag-session')
    wrapper.getComponent('[data-testid="antigravity-request-mode"]').vm.$emit('update:modelValue', 'unsupported')
    await nextTick()
    expect(setup.antigravityRequestMode).toBe('default')
    expect(setup.antigravityOAuth.sessionId.value).toBe('ag-session')
    await selectAntigravityRequestMode(wrapper, 'ide')
    expect(setup.antigravityOAuth.sessionId.value).toBe('')
    expect(setup.antigravityOAuth.state.value).toBe('')
    await setup.handleAntigravityExchange('old-code')
    expect(createAccountMock).not.toHaveBeenCalled()
    await setup.handleGenerateUrl()
    expect(adminAPI.antigravity.generateAuthUrl).toHaveBeenLastCalledWith({ request_mode: 'ide' })
    wrapper.unmount()
  })

  it('clears IDE mode across platform, authentication and modal changes', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    const selector = () => wrapper.getComponent('[data-testid="antigravity-request-mode"]')
    await selectAntigravityRequestMode(wrapper, 'ide')
    await selectButtonByText(wrapper, 'admin.accounts.types.antigravityApikey')
    expect(wrapper.find('[data-testid="antigravity-request-mode"]').exists()).toBe(false)
    expect((wrapper.vm as any).$.setupState.buildAntigravityExtra()?.antigravity_request_mode).toBeUndefined()
    await selectButtonByText(wrapper, 'admin.accounts.types.antigravityOauth')
    expect(selector().props('modelValue')).toBe('default')
    await selectAntigravityRequestMode(wrapper, 'ide')
    await selectButtonByText(wrapper, 'OpenAI')
    expect(wrapper.find('[data-testid="antigravity-request-mode"]').exists()).toBe(false)
    await selectButtonByText(wrapper, 'Antigravity')
    expect(selector().props('modelValue')).toBe('default')
    await selectAntigravityRequestMode(wrapper, 'ide')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await selectButtonByText(wrapper, 'Antigravity')
    expect(selector().props('modelValue')).toBe('default')
    wrapper.unmount()

  })

  it('creates Antigravity accounts with inherited models until a model is selected', async () => {
    const wrapper = await submitAntigravityUpstreamAccount()
    expect(getGoogleSettings).toHaveBeenCalledTimes(1)
    expect(getAntigravityDefaultModelMapping).not.toHaveBeenCalled()
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).not.toHaveProperty('model_mapping')
    await wrapper.get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    expect(wrapper.findAll('button').some(button => button.text() === '+ configured-ag')).toBe(true)
    wrapper.unmount()
  })

  it('refreshes the Antigravity catalog on reopening and preserves mapping drafts across settings saves', async () => {
    const settings = useGoogleSettingsStore()
    const load = vi.spyOn(settings, 'load')
    const wrapper = mountModal()
    expect(getGoogleSettings).not.toHaveBeenCalled()
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    await wrapper.get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    await selectButtonByText(wrapper, 'admin.accounts.addMapping')
    await wrapper.get('input[placeholder="admin.accounts.requestModel"]').setValue('custom-*')
    await wrapper.get('input[placeholder="admin.accounts.actualModel"]').setValue('upstream-target')
    const mappings = ['custom-*']
    const setup = (wrapper.vm as any).$.setupState
    for (const mode of ['ide', 'default'] as const) {
      await selectAntigravityRequestMode(wrapper, mode)
      expect(setup.antigravityModelDraft.serialize()).toEqual({ 'custom-*': 'upstream-target' })
    }
    expect(wrapper.findAll('button').some(button => button.text() === '+ configured-ag')).toBe(true)
    expect(getGoogleSettings).toHaveBeenCalledTimes(1)
    expect(getAntigravityDefaultModelMapping).not.toHaveBeenCalled()
    vi.mocked(updateGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['saved-custom'], antigravity_hidden_quota_windows: []
    })
    await settings.save({ antigravity_model_ids: ['saved-custom'] })
    await flushPromises()
    expect(wrapper.findAll('button').some(button => button.text() === '+ saved-custom')).toBe(true)
    expect(wrapper.findAll<HTMLInputElement>('input[placeholder="admin.accounts.requestModel"]').map(input => input.element.value)).toEqual(mappings)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    vi.mocked(getGoogleSettings).mockResolvedValueOnce({
      antigravity_model_ids: ['reopened-custom'], antigravity_hidden_quota_windows: []
    })
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    expect(load.mock.calls).toEqual([[{ force: true }], [{ force: true }]])
    await wrapper.get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    expect(wrapper.findAll('button').some(button => button.text() === '+ reopened-custom')).toBe(true)
    wrapper.unmount()
  })

  it('syncs the latest shared AG candidates, uses AG preview credentials and clears the entire draft during a request', async () => {
    const wrapper = mountModal([], [], true)
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    const config = () => wrapper.get('[data-testid="antigravity-model-config"]')
    expect(config().find('[data-testid="sync-upstream-models"]').exists()).toBe(false)
    let resolveCatalog!: (settings: any) => void
    vi.mocked(getGoogleSettings).mockReturnValueOnce(new Promise(done => { resolveCatalog = done }))
    await config().get('[data-testid="fill-related-models"]').trigger('click')
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'Pending AG catalog'
    expect(wrapper.get('button[form="create-account-form"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    expect(setup.step).toBe(1)
    expect(createAccountMock).not.toHaveBeenCalled()
    resolveCatalog({ antigravity_model_ids: ['configured-ag', 'new-shared'], antigravity_hidden_quota_windows: [] })
    await flushPromises()
    expect(wrapper.get('button[form="create-account-form"]').attributes('disabled')).toBeUndefined()
    expect(setup.antigravityModelDraft.serialize()).toEqual({ 'configured-ag': 'default-target', 'new-shared': 'new-shared' })
    expect(syncUpstreamModelsMock).not.toHaveBeenCalled()
    await selectButtonByText(wrapper, 'admin.accounts.types.antigravityApikey')
    setup.upstreamBaseUrl = 'https://ag-relay.example'
    setup.upstreamApiKey = 'ag-only-key'
    setup.apiKeyValue = 'generic-key'
    await flushPromises()
    await config().get('[data-testid="sync-upstream-models"]').trigger('click')
    await flushPromises()
    expect(syncUpstreamModelsPreviewMock).toHaveBeenCalledWith(expect.objectContaining({
      platform: 'antigravity', type: 'apikey', base_url: 'https://ag-relay.example', api_key: 'ag-only-key'
    }))
    expect(setup.antigravityModelDraft.serialize()).toHaveProperty('upstream-new', 'upstream-new')
    let resolve!: (value: unknown) => void
    syncUpstreamModelsPreviewMock.mockReturnValueOnce(new Promise(done => { resolve = done }))
    await config().get('[data-testid="sync-upstream-models"]').trigger('click')
    expect(wrapper.get('button[form="create-account-form"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    expect(createAccountMock).not.toHaveBeenCalled()
    await config().get('[data-testid="clear-all-models"]').trigger('click')
    expect(wrapper.get('button[form="create-account-form"]').attributes('disabled')).toBeUndefined()
    resolve({ models: ['late-model'] })
    await flushPromises()
    expect(setup.antigravityModelDraft.serialize()).toBeNull()
    expect(config().get('[data-testid="clear-all-models"]').attributes('title')).toBe('admin.accounts.antigravityEmptyModelsHint')
    setup.form.name = 'Inherited AG'
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls.at(-1)?.[0]?.credentials).not.toHaveProperty('model_mapping')
    wrapper.unmount()
  })

  it('waits for AG alias resolution before another selection and retains custom input on lookup failure', async () => {
    vi.mocked(getGoogleSettings).mockResolvedValueOnce({ antigravity_model_ids: ['configured-ag', 'second-candidate'], antigravity_hidden_quota_windows: [] })
    const wrapper = mountModal([], [], true)
    await selectButtonByText(wrapper, 'Antigravity')
    await flushPromises()
    let resolve!: (mapping: Record<string, string>) => void
    vi.mocked(getAntigravityDefaultModelMapping).mockReturnValueOnce(new Promise(done => { resolve = done }))
    const config = wrapper.get('[data-testid="antigravity-model-config"]')
    await config.get('div.cursor-pointer').trigger('click')
    const [option, secondOption] = config.findAll('[data-testid="select-model"]')
    await option!.trigger('click')
    expect(option!.attributes('disabled')).toBeDefined()
    expect(secondOption!.attributes('disabled')).toBeDefined()
    await secondOption!.trigger('click')
    expect(getAntigravityDefaultModelMapping).toHaveBeenCalledTimes(1)
    expect(config.get('[data-testid="clear-all-models"]').attributes('disabled')).toBeUndefined()
    const submit = wrapper.get('button[form="create-account-form"]')
    expect(submit.attributes('disabled')).toBeDefined()
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'Pending AG'
    setup.antigravityOAuth.validateRefreshToken = vi.fn()
    setup.antigravityOAuth.exchangeAuthCode = vi.fn()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await setup.handleAntigravityValidateRT('refresh-token')
    await setup.handleAntigravityExchange('auth-code')
    expect(setup.step).toBe(1)
    expect(setup.antigravityOAuth.validateRefreshToken).not.toHaveBeenCalled()
    expect(setup.antigravityOAuth.exchangeAuthCode).not.toHaveBeenCalled()
    expect(createAccountMock).not.toHaveBeenCalled()
    resolve({ 'configured-ag': 'default-target' })
    await flushPromises()
    expect(option.attributes('disabled')).toBeUndefined()
    expect(submit.attributes('disabled')).toBeUndefined()
    expect(setup.antigravityModelDraft.serialize()).toEqual({ 'configured-ag': 'default-target' })
    vi.mocked(getAntigravityDefaultModelMapping).mockRejectedValueOnce(new Error('alias unavailable'))
    const input = config.get<HTMLInputElement>('input[placeholder="admin.accounts.enterCustomModelName"]')
    await input.setValue('hand-added')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(input.element.value).toBe('hand-added')
    expect(setup.antigravityModelDraft.serialize()).toEqual({ 'configured-ag': 'default-target' })
    wrapper.unmount()
  })

  it.each(['apikey', 'code', 'refresh'])('saves the same combined AG model configuration through %s creation', async path => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    const setup = (wrapper.vm as any).$.setupState
    setup.form.name = 'Configured AG'
    setup.antigravityModelMappings.push({ from: 'explicit', to: 'user-target' })
    await setup.antigravityModelDraft.updateModels(['configured-ag', 'explicit'], 'selection')
    await wrapper.get('[data-testid="antigravity-mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-mode-whitelist"]').trigger('click')
    if (path === 'apikey') {
      await selectButtonByText(wrapper, 'admin.accounts.types.antigravityApikey')
      setup.upstreamBaseUrl = 'https://ag-relay.example'
      setup.upstreamApiKey = 'ag-key'
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
    } else {
      const client = setup.antigravityOAuth
      client.buildCredentials = () => ({ access_token: 'oauth-token' })
      if (path === 'refresh') {
        client.validateRefreshToken = vi.fn().mockResolvedValue({ access_token: 'oauth-token' })
        await setup.handleAntigravityValidateRT('refresh-token')
      } else {
        client.sessionId.value = 'session'
        client.state.value = 'state'
        client.exchangeAuthCode = vi.fn().mockResolvedValue({ access_token: 'oauth-token' })
        await setup.handleAntigravityExchange('auth-code')
      }
    }
    await flushPromises()
    expect(createAccountMock.mock.calls.at(-1)?.[0]?.credentials.model_mapping).toEqual({
      'configured-ag': 'default-target', explicit: 'user-target'
    })
    wrapper.unmount()
  })

  it.each(['session', 'pat'])('persists credit permission through %s import and resets it on reopen', async method => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    const toggle = wrapper.get('[data-testid="create-openai-allow-credits"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)
    await toggle.setValue(true)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Codex credits')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await wrapper.get(`[data-testid="import-codex-${method}"]`).trigger('click')
    await flushPromises()
    const mock = method === 'session' ? importCodexSessionMock : createOpenAICodexPATMock
    expect(mock.mock.calls[0]?.[0]?.extra?.openai_allow_credits).toBe(true)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await selectButtonByText(wrapper, 'OpenAI')
    expect((wrapper.get('[data-testid="create-openai-allow-credits"]').element as HTMLInputElement).checked).toBe(false)
    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.find('[data-testid="create-openai-allow-credits"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('saves disabled credit permission by default for Codex import', async () => {
    const wrapper = await openCodexImportStep()
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()
    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_allow_credits).toBe(false)
    wrapper.unmount()
  })

  it('creates accounts with inherited detection until a policy is configured', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI'); await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-account-settings"]').exists()).toBe(true)
    expect(wrapper.getComponent('[data-testid="intelligence-account-mode"]').props('modelValue')).toBe('inherit')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Fingerprint draft')
    await wrapper.get('form#create-account-form').trigger('submit.prevent'); await flushPromises()
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click'); await flushPromises()
    expect(importCodexSessionMock.mock.calls[0][0].extra).not.toHaveProperty('intelligence_detection_lm_detector_config')
    await wrapper.setProps({ show: false }); await wrapper.setProps({ show: true })
    await selectButtonByText(wrapper, 'OpenAI'); await flushPromises()
    expect(wrapper.find('[data-testid="intelligence-account-settings"]').exists()).toBe(true)
    expect(wrapper.getComponent('[data-testid="intelligence-account-mode"]').props('modelValue')).toBe('inherit')
    wrapper.unmount()
  })
  it.each(['oauth', 'apikey'] as const)('restores inherited detection configuration for OpenAI %s after reopening', async type => {
    const wrapper = mountModal([], [{ id: 17, name: 'pool', protocol: 'pool', status: 'active' }])
    for (const reopened of [false, true]) {
      if (reopened) {
        await wrapper.setProps({ show: false })
        await wrapper.setProps({ show: true })
      }
      await selectButtonByText(wrapper, 'OpenAI')
      if (type === 'apikey') await selectButtonByText(wrapper, 'API Key')
      await flushPromises()
      expect(wrapper.find('[data-testid="intelligence-account-settings"]').exists()).toBe(true)
      expect(wrapper.getComponent('[data-testid="intelligence-account-mode"]').props('modelValue')).toBe('inherit')
    }
    wrapper.unmount()
  })
  beforeEach(() => {
    authIsSimpleMode.value = true
    createAccountMock.mockReset().mockResolvedValue({ id: 42, platform: 'openai', type: 'apikey' })
    probeUpstreamBillingMock.mockReset().mockResolvedValue({})
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: [], metadata: {} })
    syncUpstreamModelsPreviewMock.mockReset().mockResolvedValue({ models: ['upstream-new'], metadata: {} })
    vi.mocked(getAntigravityDefaultModelMapping).mockReset().mockResolvedValue({ 'configured-ag': 'default-target', hidden: 'hidden-target' })
    showWarningMock.mockReset()
    showSuccessMock.mockReset()
    vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReset().mockResolvedValue({
      auth_url: 'https://auth.example', session_id: 'ag-session', state: 'ag-state'
    })
    vi.mocked(adminAPI.antigravity.exchangeCode).mockReset().mockResolvedValue({ access_token: 'ag-access' })
    vi.mocked(adminAPI.antigravity.refreshAntigravityToken).mockReset().mockResolvedValue({ access_token: 'ag-access' })
    importCodexSessionMock.mockReset().mockResolvedValue({
      created: 1,
      updated: 0,
      skipped: 0,
      failed: 0,
      errors: [],
      warnings: [],
    })
    createOpenAICodexPATMock.mockReset().mockResolvedValue({})
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('fills the name and notes from the unsaved API key and its adaptive Chat URL', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await wrapper.get('[data-testid="cn-adaptive-base-url-chat_completions"]').setValue('https://relay.example/v1')
    await wrapper.get('form input[type="password"]').setValue('test-key')
    previewUpstreamGroup.mockResolvedValue({ name: '标准组', notes: '共享账号' })

    await selectButtonByText(wrapper, 'admin.accounts.upstreamBilling.syncGroup')
    await flushPromises()

    expect(previewUpstreamGroup).toHaveBeenCalledWith({
      platform: 'kimi', base_url: 'https://relay.example/v1', api_key: 'test-key', proxy_id: null
    }, expect.anything())
    expect(wrapper.get<HTMLInputElement>('[data-tour="account-form-name"]').element.value).toBe('标准组')
    expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toBe('共享账号')
    expect(createAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('creates an API key account with group sync only after opt-in', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('[data-tour="account-form-name"]').setValue('local')
    await wrapper.get('form input[type="password"]').setValue('synthetic-key')
    const group = wrapper.get('[data-testid="upstream-billing-group-sync"]')
    const probe = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    expect(group.attributes('aria-checked')).toBe('false')
    await probe.trigger('click')
    await group.trigger('click')
    expect(probe.attributes('aria-checked')).toBe('true')
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      upstream_billing_group_sync_enabled: true, upstream_billing_probe_enabled: true
    })
    wrapper.unmount()
  })

  it('can create a passthrough account with model filtering enabled', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('filtered passthrough')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('synthetic-key')
    await wrapper.get('[data-testid="create-openai-passthrough-toggle"]').trigger('click')
    await wrapper.get('[data-testid="create-openai-passthrough-model-filter"]').setValue(true)
    wrapper.getComponent(ModelWhitelistSelectorStub).vm.$emit('update:modelValue', ['qwen3.8-max'])
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload.extra.openai_passthrough).toBe(true)
    expect(payload.extra.openai_passthrough_model_filter).toBe(true)
    expect(payload.credentials.model_mapping).toEqual({ 'qwen3.8-max': 'qwen3.8-max' })
    wrapper.unmount()
  })

  it('keeps platform rows on one line and all OpenAI account types together on desktop', async () => {
    const wrapper = mountModal()
    const primary = wrapper.get('[data-tour="account-form-platform"]')
    const groups = primary.element.parentElement!.querySelectorAll(':scope > div')

    expect(wrapper.getComponent(BaseDialogStub).attributes('width')).toBe('extra-wide')
    expect(groups).toHaveLength(3)
    expect(Array.from(groups, group => group.querySelectorAll(':scope > button').length)).toEqual([7, 4, 3])
    for (const group of groups) {
      expect(Array.from(group.classList)).toEqual(expect.arrayContaining([
        'flex', 'min-w-0', 'max-w-full', 'flex-nowrap', 'overflow-x-auto',
        'max-sm:[&>button]:flex-none', '[&>button]:whitespace-nowrap',
      ]))
      expect(group.classList.contains('flex-wrap')).toBe(false)
      expect(group.classList.contains('sm:flex-wrap')).toBe(false)
      expect(group.classList.contains('sm:overflow-x-visible')).toBe(false)
    }

    await selectButtonByText(wrapper, 'OpenAI')
    const accountTypes = wrapper.get('[data-tour="account-form-type"]')
    expect(accountTypes.classes()).toEqual(expect.arrayContaining(['grid-cols-1', 'sm:grid-cols-2', 'xl:grid-cols-5']))
    expect(accountTypes.findAll('button')).toHaveLength(5)
    expect(accountTypes.get('[data-testid="openai-firefly-type-option"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('preserves exclusive selection across all three platform groups', async () => {
    const wrapper = mountModal()
    const platformSection = wrapper.get('[data-tour="account-form-platform"]').element.parentElement!
    const buttons = wrapper.findAll('button').filter((button) => platformSection.contains(button.element))
    expect(buttons.map((button) => button.text())).toEqual([
      'Anthropic', 'OpenAI', 'Gemini', 'Kiro', 'Antigravity', 'Grok', 'TypeSafe / Jev',
      'Kimi', 'Zhipu GLM', 'DeepSeek', 'MiniMax',
      'OpenCode', 'Command Code', 'Cline',
    ])

    for (const button of [...buttons, buttons[0]!]) {
      expect(button.attributes('type')).toBe('button')
      await button.trigger('click')
      await flushPromises()
      expect(button.classes()).toContain('bg-white')
      expect(buttons.filter((candidate) => candidate.classes().includes('bg-white'))).toEqual([button])
    }
    expect(createAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['oauth', 'apikey'])('matches upstream runtime field order and keeps unique controls for %s', async (type) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    if (type === 'apikey') await selectButtonByText(wrapper, 'API Key')

    const runtime = wrapper.getComponent({ name: 'AccountRuntimeSettingsFields' })
    const inputs = wrapper.findAll('input[type="datetime-local"]')
    expect(inputs).toHaveLength(1)
    const expiry = inputs[0]!.element.parentElement!
    expect(Array.from(expiry.children).map((element) => element.tagName)).toEqual(['LABEL', 'INPUT', 'DIV', 'P'])
    expect(Array.from(expiry.querySelectorAll('button')).map((button) => button.textContent?.trim())).toEqual(['payment.oneMonth', 'payment.oneYear'])
    expect(expiry.querySelectorAll('.input-hint')).toHaveLength(1)
    expect(expiry.querySelector('.input-hint')?.textContent).toContain('admin.accounts.expiresAtTimezoneHint')
    expect(wrapper.findAll('p').filter((hint) => hint.text().includes('admin.accounts.expiresAtHint'))).toHaveLength(1)
    expect(wrapper.findAll('p').filter((hint) => hint.text().includes('admin.accounts.expiresAtTimezoneHint'))).toHaveLength(1)
    expect(Array.from(expiry.classList)).toEqual(expect.arrayContaining(['border-t', 'border-gray-200', 'pt-4', 'dark:border-dark-600']))
    const runtimeLabels = ['proxy', 'upstreamRequestIdHeader', 'concurrency', 'loadFactor', 'priority', 'billingRateMultiplier', 'expiresAt'].map((key) => `admin.accounts.${key}`)
    expect(runtime.findAll('label').map((label) => label.text())).toEqual(runtimeLabels)
    const upstreamHeaders = wrapper.findAll('[data-testid="upstream-request-id-header"]')
    expect(upstreamHeaders).toHaveLength(1)
    const headerBlock = upstreamHeaders[0]!.element.parentElement!
    expect(headerBlock.previousElementSibling).toBe(wrapper.get('[data-testid="create-proxy-selector"]').element.parentElement)
    expect(headerBlock.nextElementSibling!.nextElementSibling).toBe(expiry)
    const autoPauseLabels = wrapper.findAll('label').filter((label) => label.text() === 'admin.accounts.autoPauseOnExpired')
    expect(autoPauseLabels).toHaveLength(1)
    const autoPause = autoPauseLabels[0]!.element.parentElement!.parentElement!.parentElement!
    expect(autoPause.querySelectorAll('button')).toHaveLength(1)
    const platformSettings = wrapper.get('[data-testid="create-openai-ws-mode"]').element
    expect(expiry.compareDocumentPosition(platformSettings) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(platformSettings.compareDocumentPosition(autoPause) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    if (type === 'apikey') {
      const imageSizeTiers = wrapper.get('[data-testid="openai-image-size-tier-1K"]').element.closest('.border-t')!
      expect(imageSizeTiers.previousElementSibling).toBe(wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]').element.parentElement)
      expect(autoPause.previousElementSibling).toBe(imageSizeTiers)
    }
    expect(autoPause.nextElementSibling).toBe(wrapper.get('[data-testid="select-pricing-groups"]').element.parentElement)
    wrapper.unmount()
  })

  it.each([
    ['payment.oneMonth', '2026-02-28T12:34'],
    ['payment.oneYear', '2027-01-31T12:34'],
  ])('submits %s expiry with auto-pause and upstream header extra', async (label, expected) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-01-31T12:34:00'))
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('expiry account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue(' X-Oneapi-Request-Id ')
    await selectButtonByText(wrapper, label)
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')
    expect(input.element.value).toBe(expected)
    const runtime = wrapper.getComponent({ name: 'AccountRuntimeSettingsFields' })
    const initialAutoPause = runtime.props('autoPauseOnExpired')
    const autoPauseLabel = wrapper.findAll('label').find((label) => label.text() === 'admin.accounts.autoPauseOnExpired')!
    const autoPause = autoPauseLabel.element.parentElement!.parentElement!.querySelector('button')!
    autoPause.click()
    await flushPromises()
    expect(createAccountMock).not.toHaveBeenCalled()

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      expires_at: new Date(expected).getTime() / 1000,
      auto_pause_on_expired: !initialAutoPause,
      extra: { upstream_request_id_header: 'X-Oneapi-Request-Id' },
    })
    wrapper.unmount()
  })

  it('sets month and year expiry presets without submitting the account form', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-01-31T12:34:00'))
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('expiry account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')

    for (const [label, expected] of [
      ['payment.oneMonth', '2026-02-28T12:34'],
      ['payment.oneYear', '2027-01-31T12:34'],
    ]) {
      const button = wrapper.findAll('button').find((candidate) => candidate.text() === label)!
      expect(button.attributes('type')).toBe('button')
      await button.trigger('click')
      expect(input.element.value).toBe(expected)
      expect(createAccountMock).not.toHaveBeenCalled()
    }

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.expires_at).toBe(new Date('2027-01-31T12:34:00').getTime() / 1000)
    wrapper.unmount()
  })

  it('allows a manually entered expiry to override a preset before account creation', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('custom expiry account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await selectButtonByText(wrapper, 'payment.oneMonth')
    await wrapper.get('input[type="datetime-local"]').setValue('2030-04-15T09:20')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.expires_at).toBe(new Date('2030-04-15T09:20:00').getTime() / 1000)
    wrapper.unmount()
  })

  it('hides only the redundant account toggle when every selected group enables tier pricing', async () => {
    authIsSimpleMode.value = false
    const wrapper = mountModal([
      { id: 1, long_context_pricing_enabled: true },
      { id: 2, long_context_pricing_enabled: true },
    ])

    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('[data-testid="select-pricing-groups"]').trigger('click')

    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-openai-ws-mode"]').exists()).toBe(true)
  })

  it('keeps the account toggle when any selected group disables tier pricing', async () => {
    authIsSimpleMode.value = false
    const wrapper = mountModal([
      { id: 1, long_context_pricing_enabled: true },
      { id: 2, long_context_pricing_enabled: false },
    ])

    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('[data-testid="select-pricing-groups"]').trigger('click')

    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="create-openai-ws-mode"]').exists()).toBe(true)
  })

  it.each([false, true])('persists text attachment image opt-in %s', async (enabled) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    expect(toggle.attributes('role')).toBe('switch')
    expect(toggle.attributes('aria-checked')).toBe('false')
    expect(toggle.element.parentElement?.lastElementChild).toBe(toggle.element)
    expect(toggle.element.previousElementSibling?.textContent).toContain('admin.accounts.openai.imagesEditsTextAsImageDesc')
    if (enabled) await toggle.trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Text images')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_images_edits_text_as_image).toBe(enabled)
  })

  it('hides text image opt-in after switching platform and excludes stale enabled state from saving', async () => {
    const wrapper = mountModal()
    const selector = '[data-testid="openai-images-edits-text-as-image"]'
    expect(wrapper.find(selector).exists()).toBe(false)
    await selectButtonByText(wrapper, 'OpenAI')
    expect(wrapper.find(selector).exists()).toBe(false)
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get(selector).trigger('click')
    await selectButtonByText(wrapper, 'Anthropic')
    await selectButtonByText(wrapper, 'admin.accounts.claudeConsole')
    expect(wrapper.find(selector).exists()).toBe(false)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Claude account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
  })

  it('resets text image opt-in to disabled when reopened', async () => {
    const wrapper = mountModal()
    const selector = '[data-testid="openai-images-edits-text-as-image"]'
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get(selector).trigger('click')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('false')
  })

  it.each([
    { capabilities: ['images_generations'], mode: 'auto', eligible: false },
    { capabilities: ['images_edits'], mode: 'auto', eligible: true },
    { capabilities: ['images_generations', 'images_edits'], mode: 'force_chat_completions', eligible: true },
    { capabilities: ['chat_completions', 'embeddings'], mode: 'force_chat_completions', eligible: false },
    { capabilities: ['chat_completions', 'embeddings', 'images_generations', 'images_edits', 'seedance'], mode: 'auto', eligible: true },
    { capabilities: ['seedance'], mode: 'auto', eligible: false },
    { capabilities: ['chat_completions'], mode: 'auto', eligible: true },
    { capabilities: ['chat_completions', 'seedance'], mode: 'force_chat_completions', eligible: false },
    { capabilities: ['embeddings'], mode: 'auto', eligible: false },
    { capabilities: ['chat_completions'], mode: 'force_chat_completions', eligible: false },
    { capabilities: ['chat_completions'], mode: 'force_responses', eligible: true },
  ])('gates text image switch and final create payload: %j', async ({ capabilities, mode, eligible }) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    for (const capability of capabilities) {
      await wrapper.get(`[data-testid="openai-endpoint-capability-${capability}"]`).setValue(true)
    }
    for (const capability of ['chat_completions', 'embeddings', 'images_generations', 'images_edits', 'seedance']) {
      if (!capabilities.includes(capability)) {
        await wrapper.get(`[data-testid="openai-endpoint-capability-${capability}"]`).setValue(false)
      }
    }
    wrapper.findComponent('[data-testid="openai-responses-mode-select"]').vm.$emit('update:modelValue', mode)
    await flushPromises()
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    expect(toggle.attributes('role')).toBe('switch')
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    expect(wrapper.find('[data-testid="text-as-image-unavailable"]').exists()).toBe(!eligible)
    await toggle.trigger('click')
    expect(toggle.attributes('aria-checked')).toBe(String(eligible))
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Capability matrix')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    const saved = createAccountMock.mock.calls[0]?.[0]?.credentials?.openai_capabilities
    expect(saved).toEqual(capabilities.some(value => value !== 'seedance')
      ? capabilities
      : { seedance: true, chat_completions: false, embeddings: false, images_generations: false, images_edits: false })
    expect(resolveOpenAIEndpointCapabilities(saved)).toEqual(capabilities)
    expect(isOpenAITextAsImageEligible('openai', 'apikey', saved, { openai_responses_mode: mode })).toBe(eligible)
    wrapper.unmount()
  })

  it('preserves text conversion while routes are disabled and when restored', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    await toggle.trigger('click')
    await wrapper.get('[data-testid="openai-endpoint-capability-seedance"]').setValue(true)
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('[data-testid="openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('[data-testid="openai-endpoint-capability-images_edits"]').setValue(false)
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(toggle.attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="openai-endpoint-capability-chat_completions"]').setValue(true)
    expect(toggle.attributes('disabled')).toBeUndefined()
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Retained conversion')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_images_edits_text_as_image).toBe(true)
    wrapper.unmount()
  })

  it.each(['first open', 'platform switch', 'reopen'] as const)(
    'defaults to four endpoints with Seedance off on %s',
    async (scenario) => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      if (scenario !== 'first open') {
        await wrapper.get('[data-testid="openai-endpoint-capability-seedance"]').setValue(true)
        await wrapper.get('[data-testid="openai-endpoint-capability-embeddings"]').setValue(false)
        if (scenario === 'platform switch') {
          await selectButtonByText(wrapper, 'Anthropic')
        } else {
          await wrapper.setProps({ show: false })
          await wrapper.setProps({ show: true })
        }
        await selectButtonByText(wrapper, 'OpenAI')
        await selectButtonByText(wrapper, 'API Key')
      }

      const checked = wrapper.findAll<HTMLInputElement>('[data-testid^="openai-endpoint-capability-"]')
        .filter(input => input.element.checked)
        .map(input => input.attributes('data-testid'))
      expect(checked).toEqual([
        'openai-endpoint-capability-chat_completions',
        'openai-endpoint-capability-embeddings',
        'openai-endpoint-capability-images_generations',
        'openai-endpoint-capability-images_edits',
      ])
      await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI defaults')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(createAccountMock).toHaveBeenCalledOnce()
      expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.openai_capabilities).toEqual(['chat_completions', 'embeddings', 'images_generations', 'images_edits'])
      wrapper.unmount()
    },
  )

  it('defaults four endpoints on and submits all four explicitly', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI defaults')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')

    for (const capability of ['chat_completions', 'embeddings', 'images_generations', 'images_edits']) {
      expect(
        wrapper.get<HTMLInputElement>(
          `[data-testid="openai-endpoint-capability-${capability}"]`
        ).element.checked
      ).toBe(true)
    }

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.openai_capabilities).toEqual(['chat_completions', 'embeddings', 'images_generations', 'images_edits'])
  })

  it('submits explicit four-endpoint defaults through the shared creation path', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Shared create defaults')
    const setup = (wrapper.vm as unknown as { $: { setupState: {
      createAccountAndFinish: (platform: string, type: string, credentials: Record<string, unknown>) => Promise<void>
    } } }).$.setupState
    await setup.createAccountAndFinish('openai', 'apikey', { api_key: 'test-key' })
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledOnce()
    expect(createAccountMock.mock.calls[0][0].credentials.openai_capabilities).toEqual(['chat_completions', 'embeddings', 'images_generations', 'images_edits'])
    wrapper.unmount()
  })

  it.each(['form', 'shared'] as const)('saves Seedance-only through the %s creation path with known endpoints explicitly disabled', async path => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('[data-testid="openai-endpoint-capability-seedance"]').setValue(true)
    await wrapper.get('[data-testid="openai-endpoint-capability-chat_completions"]').setValue(false)
    await wrapper.get('[data-testid="openai-endpoint-capability-embeddings"]').setValue(false)
    await wrapper.get('[data-testid="openai-endpoint-capability-images_generations"]').setValue(false)
    await wrapper.get('[data-testid="openai-endpoint-capability-images_edits"]').setValue(false)
    await wrapper.get('[data-testid="openai-endpoint-capability-seedance"]').setValue(false)
    expect(wrapper.get<HTMLInputElement>('[data-testid="openai-endpoint-capability-seedance"]').element.checked).toBe(true)
    expect(wrapper.get('[data-testid="openai-images-edits-text-as-image"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Seedance only')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    if (path === 'form') {
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
    } else {
      const setup = (wrapper.vm as unknown as { $: { setupState: {
        createAccountAndFinish: (platform: string, type: string, credentials: Record<string, unknown>) => Promise<void>
      } } }).$.setupState
      await setup.createAccountAndFinish('openai', 'apikey', { api_key: 'test-key' })
    }
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledOnce()
    const payload = createAccountMock.mock.calls[0][0]
    expect(payload.credentials.openai_capabilities).toEqual({
      seedance: true, chat_completions: false, embeddings: false, images_generations: false, images_edits: false
    })
    expect(resolveOpenAIEndpointCapabilities(payload.credentials.openai_capabilities)).toEqual(['seedance'])
    expect(isOpenAITextAsImageEligible('openai', 'apikey', payload.credentials.openai_capabilities)).toBe(false)
    expect(payload.extra ?? {}).not.toHaveProperty('openai_images_edits_text_as_image')
    wrapper.unmount()
  })

  it.each([
    { path: 'form', enabled: false },
    { path: 'form', enabled: true },
    { path: 'shared', enabled: false },
    { path: 'shared', enabled: true }
  ])('saves Seedream-only with explicit opt-in: %j', async ({ path, enabled }) => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    const checkbox = (value: string) => wrapper.get<HTMLInputElement>(`[data-testid="openai-endpoint-capability-${value}"]`)
    expect(checkbox('seedream').element.checked).toBe(false)
    await checkbox('seedream').setValue(true)
    expect(checkbox('images_generations').element.checked).toBe(false)
    expect(checkbox('images_edits').element.checked).toBe(false)
    for (const image of ['images_generations', 'images_edits']) {
      await checkbox(image).setValue(true)
      expect(checkbox('seedream').element.checked).toBe(false)
      await checkbox('seedream').setValue(true)
      expect(checkbox(image).element.checked).toBe(false)
    }
    await checkbox('chat_completions').setValue(false)
    await checkbox('embeddings').setValue(false)
    await checkbox('seedream').setValue(false)
    expect(checkbox('seedream').element.checked).toBe(true)
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    expect(toggle.attributes('disabled')).toBeUndefined()
    expect(toggle.attributes('aria-checked')).toBe('false')
    expect(wrapper.find('[data-testid="text-as-image-unavailable"]').exists()).toBe(false)
    if (enabled) await toggle.trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Seedream only')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    if (path === 'form') {
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
    } else {
      const setup = (wrapper.vm as unknown as { $: { setupState: {
        buildOpenAIExtra: () => Record<string, unknown> | undefined
        createAccountAndFinish: (platform: string, type: string, credentials: Record<string, unknown>, extra?: Record<string, unknown>) => Promise<void>
      } } }).$.setupState
      await setup.createAccountAndFinish('openai', 'apikey', { api_key: 'test-key', base_url: 'https://custom.example/ark/v3' }, setup.buildOpenAIExtra())
    }
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledOnce()
    const payload = createAccountMock.mock.calls[0][0]
    expect(payload.credentials.openai_capabilities).toEqual({
      seedream: true, chat_completions: false, embeddings: false, images_generations: false, images_edits: false
    })
    if (path === 'shared') expect(payload.credentials.base_url).toBe('https://custom.example/ark/v3')
    expect(payload.extra.openai_images_edits_text_as_image).toBe(enabled)
    expect(resolveOpenAIEndpointCapabilities(payload.credentials.openai_capabilities)).toEqual(['seedream'])
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('[data-testid="openai-endpoint-capability-seedream"]').setValue(true)
    expect(wrapper.get('[data-testid="openai-images-edits-text-as-image"]').attributes('aria-checked')).toBe('false')
    wrapper.unmount()
  })

  it.each(['seedream', 'images_edits', 'images_generations'] as const)('saves text conversion using the final route %s', async finalRoute => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    const checkbox = (value: string) => wrapper.get(`[data-testid="openai-endpoint-capability-${value}"]`)
    await checkbox('seedream').setValue(true)
    await checkbox('chat_completions').setValue(false)
    await checkbox('embeddings').setValue(false)
    const toggle = wrapper.get('[data-testid="openai-images-edits-text-as-image"]')
    await toggle.trigger('click')
    await checkbox('images_generations').setValue(true)
    expect(toggle.attributes('disabled')).toBeDefined()
    expect(toggle.attributes('aria-checked')).toBe('true')
    if (finalRoute !== 'images_generations') await checkbox(finalRoute).setValue(true)
    if (finalRoute === 'images_edits') await checkbox('images_generations').setValue(false)
    const eligible = finalRoute !== 'images_generations'
    expect(toggle.attributes('disabled') !== undefined).toBe(!eligible)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Final image route')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledOnce()
    const payload = createAccountMock.mock.calls[0][0]
    expect(resolveOpenAIEndpointCapabilities(payload.credentials.openai_capabilities)).toEqual([finalRoute])
    expect(payload.extra.openai_images_edits_text_as_image).toBe(eligible ? true : undefined)
    wrapper.unmount()
  })

  it('submits a non-empty OpenAI endpoint subset in fixed order', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI subset')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')

    await wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-embeddings"]'
    ).setValue(false)
    await wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-seedance"]'
    ).setValue(true)
    await wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-chat_completions"]'
    ).setValue(false)
    await wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-chat_completions"]'
    ).setValue(true)

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.openai_capabilities).toEqual([
      'chat_completions',
      'images_generations',
      'images_edits',
      'seedance'
    ])
  })

  it('keeps the last OpenAI endpoint capability selected', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')

    await wrapper.get('[data-testid="openai-endpoint-capability-seedance"]').setValue(true)
    for (const capability of ['embeddings', 'images_generations', 'images_edits', 'seedance']) {
      await wrapper.get<HTMLInputElement>(
        `[data-testid="openai-endpoint-capability-${capability}"]`
      ).setValue(false)
    }
    const chat = wrapper.get<HTMLInputElement>(
      '[data-testid="openai-endpoint-capability-chat_completions"]'
    )
    await chat.setValue(false)

    expect(chat.element.checked).toBe(true)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Last capability')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledOnce()
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.openai_capabilities).toEqual(['chat_completions'])
    wrapper.unmount()
  })

  it('clears proxy pool config when switching from pool proxy to non-pool proxy', async () => {
    const wrapper = mountModal([], [
      { id: 9, name: 'pool', protocol: 'pool' },
      { id: 10, name: 'http', protocol: 'http' }
    ])
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI proxy switch')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')

    await wrapper.get('[data-testid="create-select-pool"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="create-select-http"]').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({ proxy_id: 10 })
    expect(createAccountMock.mock.calls[0]?.[0]?.proxy_pool_config).toBeNull()
  })

  it('sends false explicitly for normal OpenAI account creation by default', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('omits the upstream request id header from extra when left empty', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('upstream_request_id_header')
  })

  it('sends the trimmed upstream request id header in extra when filled', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('openai account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue('  X-Oneapi-Request-Id  ')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.upstream_request_id_header).toBe('X-Oneapi-Request-Id')
  })

  it('shows one URL conversion control only for OpenAI API Key and resets on reopen', async () => {
    const wrapper = mountModal()
    const selector = '[data-testid="openai-images-url-to-b64-json-toggle"]'
    expect(wrapper.findAll(selector)).toHaveLength(0)
    await selectButtonByText(wrapper, 'OpenAI')
    expect(wrapper.findAll(selector)).toHaveLength(0)
    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.findAll(selector)).toHaveLength(1)
    expect(wrapper.get(selector).attributes('aria-label')).toBeTruthy()
    await wrapper.get(selector).trigger('click')
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('true')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.findAll(selector)).toHaveLength(1)
    expect(wrapper.get(selector).attributes('aria-checked')).toBe('false')
    await selectButtonByText(wrapper, 'Anthropic')
    expect(wrapper.findAll(selector)).toHaveLength(0)
    wrapper.unmount()
  })

  it('omits images_url_to_b64_json from extra by default', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('images_url_to_b64_json')
  })

  it('sends images_url_to_b64_json in extra when the toggle is enabled', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('openai account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    expect(wrapper.findAll('[data-testid="openai-images-url-to-b64-json-toggle"]')).toHaveLength(1)
    await wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.images_url_to_b64_json).toBe(true)
  })

  it('omits image size tiers by default and sends restricted tiers when set', async () => {
    await submitApiKeyAccount('openai')
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('openai_image_size_tiers')

    createAccountMock.mockClear()
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('openai account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="openai-image-size-tier-1K"]').setValue(false)
    await wrapper.get('[data-testid="openai-image-size-tier-2K"]').setValue(false)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_image_size_tiers).toEqual(['4K'])
  })

  it('persists upstream model metadata after creating an account from preview', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenCode account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="model-whitelist-selector"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledOnce()
    expect(syncUpstreamModelsMock).toHaveBeenCalledWith(42)
  })

  it('includes the current concrete model mapping in preview credentials', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="model-whitelist-selector"]').trigger('click')
    await flushPromises()

    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('syncCredentials')).toMatchObject({
      model_mapping: { 'public-glm': 'public-glm' }
    })
  })

  it('runs formal capability sync after creating an account with explicit mappings', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Mapped account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await selectButtonByText(wrapper, 'admin.accounts.modelMapping')
    await selectButtonByText(wrapper, 'admin.accounts.addMapping')
    await wrapper.get('input[placeholder="admin.accounts.requestModel"]').setValue('public-glm')
    await wrapper.get('input[placeholder="admin.accounts.actualModel"]').setValue('glm-5.3')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.model_mapping).toEqual({
      'public-glm': 'glm-5.3'
    })
    expect(syncUpstreamModelsMock).toHaveBeenCalledWith(42)
  })

  it('warns when post-create capability metadata remains incomplete', async () => {
    syncUpstreamModelsMock.mockResolvedValue({
      models: ['x-preview-f-free'],
      warnings: [{ code: 'upstream_model_metadata_incomplete', message: 'metadata incomplete' }],
    })
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenCode account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="model-whitelist-selector"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showWarningMock).toHaveBeenCalledWith(
      'admin.accounts.syncUpstreamModelsMetadataIncomplete'
    )
  })

  // namespace 摊平是仅 OAuth 的兼容开关：API Key 走 chat completions 回退桥时由桥自行摊平
  it('shows the Codex namespace flatten toggle only for OpenAI OAuth accounts', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')

    expect(wrapper.find('[data-testid="create-openai-flatten-namespaces-toggle"]').exists()).toBe(
      true
    )

    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.find('[data-testid="create-openai-flatten-namespaces-toggle"]').exists()).toBe(
      false
    )
  })

  it('keeps the Codex fingerprint default off after switching away from and back to OpenAI', async () => {
    const wrapper = mountModal()

    await selectButtonByText(wrapper, 'OpenAI')
    expect(
      wrapper
        .getComponent('[data-testid="create-codex-fingerprint-mode-select"]')
        .props('modelValue')
    ).toBe('off')

    await selectButtonByText(wrapper, 'Anthropic')
    await selectButtonByText(wrapper, 'OpenAI')

    expect(
      wrapper
        .getComponent('[data-testid="create-codex-fingerprint-mode-select"]')
        .props('modelValue')
    ).toBe('off')
  })

  it('accepts transport status 0 in OpenAI pool retry status codes', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI pool account')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="pool-mode-toggle"]').trigger('click')
    await wrapper.get('[data-testid="pool-mode-retry-status-codes"]').setValue('0,401,700,-1,nope,0')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.pool_mode).toBe(true)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.pool_mode_retry_status_codes).toEqual([
      0,
      401,
    ])
  })

  it('explains future Excel shadow inheritance only in the OpenAI login creation flow', async () => {
    const wrapper = mountModal()
    expect(wrapper.find('[data-testid="excel-temp-unsched-create-hint"]').exists()).toBe(false)
    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    expect(wrapper.get('[data-testid="excel-temp-unsched-create-hint"]').text()).toBe('admin.accounts.tempUnschedulable.excelCreateHint')
    const setup = (wrapper.vm as any).$.setupState
    setup.tempUnschedEnabled = false
    const credentials = { access_token: 'test', temp_unschedulable_enabled: true, temp_unschedulable_rules: [{ error_code: 429 }] }
    expect(setup.applyTempUnschedConfig(credentials)).toBe(true)
    expect(credentials).toEqual({ access_token: 'test' })
    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.find('[data-testid="excel-temp-unsched-create-hint"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.tempUnschedulable.hint')
    wrapper.unmount()
  })

  it('creates an explicit transport status 0 temporary-unschedulable rule', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI transport rule')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
    await selectButtonByText(wrapper, 'admin.accounts.tempUnschedulable.presets.transportLabel')

    expect(
      (wrapper.get('[data-testid="temp-unsched-error-code-0"]').element as HTMLInputElement).value
    ).toBe('0')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.temp_unschedulable_enabled).toBe(true)
    expect(
      createAccountMock.mock.calls[0]?.[0]?.credentials?.temp_unschedulable_rules?.[0]
    ).toMatchObject({
      error_code: 0,
      duration_minutes: 10,
      scope: 'model',
    })
  })

  it.each(['429,503', '429,', '429,nope'])('validates multi-code creation input %s before saving any rows', async codes => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('multi-code')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('[data-testid="temp-unsched-toggle"]').trigger('click')
    await selectButtonByText(wrapper, 'admin.accounts.tempUnschedulable.presets.transportLabel')
    await selectButtonByText(wrapper, 'admin.accounts.tempUnschedulable.presets.rateLimitLabel')
    await wrapper.get('[data-testid="temp-unsched-error-code-1"]').setValue(codes)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    if (codes === '429,503') {
      expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.temp_unschedulable_rules.map((rule: any) => rule.error_code)).toEqual([0, 429, 503])
    } else {
      expect(createAccountMock).not.toHaveBeenCalled()
    }
    wrapper.unmount()
  })

  it('rejects missing codes and invalid durations while accepting explicit transport zero', () => {
    const wrapper = mountModal()
    const setup = (wrapper.vm as any).$.setupState
    const rule = { error_code: 0, keywords: '', duration_minutes: 10, description: '', scope: 'model' }
    setup.tempUnschedEnabled = true
    setup.tempUnschedRules = [rule]
    expect(setup.applyTempUnschedConfig({})).toBe(true)
    for (const patch of [{ error_code: null }, { error_code: '' }, { error_code: 429.5 }, { duration_minutes: 0 }, { duration_minutes: 0.5 }]) {
      setup.tempUnschedRules = [rule, { ...rule, ...patch }]
      expect(setup.applyTempUnschedConfig({})).toBe(false)
    }
    wrapper.unmount()
  })

  it.each(['api', 'shared', 'openai-rt', 'antigravity-rt', 'cookie', 'grok-sso'])('creates multi-code status-only scoped rules through %s', async path => {
    const wrapper = mountModal()
    const setup = (wrapper.vm as any).$.setupState
    await selectButtonByText(wrapper, path === 'antigravity-rt' ? 'Antigravity' : path === 'cookie' ? 'Anthropic' : path === 'grok-sso' ? 'Grok' : 'OpenAI')
    if (path === 'api') await selectButtonByText(wrapper, 'API Key')
    setup.form.name = 'status-only'
    setup.tempUnschedEnabled = true
    setup.tempUnschedRules = [{ error_code: '429,503', keywords: '', duration_minutes: 10, description: '', scope: 'account' }]
    if (path === 'api') {
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
    } else if (path === 'shared') {
      await setup.createAccountAndFinish('openai', 'oauth', { access_token: 'test' })
    } else if (path === 'grok-sso') {
      await setup.handleGrokImportSSO('sso-one\nsso-two')
    } else if (path === 'cookie') {
      setup.oauth.parseSessionKeys = () => ['session-one', 'session-two']
      setup.oauth.buildExtraInfo = () => ({})
      await setup.handleCookieAuth('session-one\nsession-two')
    } else {
      const client = path === 'openai-rt' ? setup.openaiOAuth : setup.antigravityOAuth
      client.validateRefreshToken = vi.fn().mockResolvedValue({ access_token: 'test' })
      client.buildCredentials = () => ({ access_token: 'test' })
      if (path === 'openai-rt') client.buildExtraInfo = () => ({})
      await setup[path === 'openai-rt' ? 'handleOpenAIBatchRT' : 'handleAntigravityValidateRT']('rt-one\nrt-two')
    }
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(['api', 'shared', 'grok-sso'].includes(path) ? 1 : 2)
    for (const [payload] of createAccountMock.mock.calls) {
      expect(payload.credentials).toMatchObject({ temp_unschedulable_enabled: true, temp_unschedulable_rules: [429, 503].map(error_code => ({ error_code, keywords: [], duration_minutes: 10, description: '', scope: 'account' })) })
    }
    wrapper.unmount()
  })

  it('enables upstream billing probes by default for new OpenAI API key accounts', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(true)
    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)
  })

  it('waits for the initial upstream billing probe before refreshing the account list', async () => {
    let resolveProbe: (() => void) | undefined
    probeUpstreamBillingMock.mockImplementationOnce(
      () => new Promise<void>((resolve) => {
        resolveProbe = resolve
      })
    )

    const wrapper = await submitApiKeyAccount('openai')

    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)
    expect(wrapper.emitted('created')).toBeUndefined()

    resolveProbe?.()
    await flushPromises()

    expect(wrapper.emitted('created')).toHaveLength(1)
  })

  it('sends an explicit disabled state when the create toggle is turned off', async () => {
    await submitApiKeyAccount('openai', false, true)

    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(false)
    expect(probeUpstreamBillingMock).not.toHaveBeenCalled()
  })

  describe('account scheduling threshold override', () => {
    const toggleSelector = '[data-testid="create-account-scheduling-threshold"]'
    const enabledSelector = '[data-testid="create-account-scheduling-threshold-enabled"]'
    const valueSelector = '[data-testid="create-account-scheduling-threshold-value"]'

    it('is hidden for OAuth-based creation, which never writes the threshold', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      expect(wrapper.find(toggleSelector).exists()).toBe(false)

      await selectButtonByText(wrapper, 'API Key')
      expect(wrapper.find(toggleSelector).exists()).toBe(true)
    })

    it('writes the threshold into credentials for API key accounts', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get(enabledSelector).setValue(true)
      await wrapper.get(valueSelector).setValue(80)
      await wrapper.get('form#create-account-form input[type="text"]').setValue('threshold account')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.account_scheduling_threshold).toBe(80)
    })

    it('does not carry the previous value over to the next created account', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get(enabledSelector).setValue(true)
      await wrapper.get(valueSelector).setValue(80)

      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')

      expect((wrapper.get(enabledSelector).element as HTMLInputElement).checked).toBe(false)
      await wrapper.get(enabledSelector).setValue(true)
      expect((wrapper.get(valueSelector).element as HTMLInputElement).value).toBe('100')
    })
  })

  it('submits OpenCode Zen default protocol rules with adaptive endpoints', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenCode')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('oc')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-opencode-zen')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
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
        { pattern: 'qwen3.8-max', protocol: 'chat_completions' },
        { pattern: 'qwen*', protocol: 'anthropic' }
      ]
    })
  })

  it('submits OpenCode GO endpoints after switching account type', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenCode')
    await selectButtonByText(wrapper, 'admin.accounts.opencodeGo.accountMode.go')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('oc-go')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-opencode-go')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      account_mode: 'go',
      api_protocol: 'adaptive',
      base_url: 'https://opencode.ai/zen/go/v1',
      api_base_urls: {
        chat_completions: 'https://opencode.ai/zen/go/v1',
        anthropic: 'https://opencode.ai/zen/go',
        responses: 'https://opencode.ai/zen/go/v1'
      },
      protocol_rules: [
        { pattern: 'grok-*', protocol: 'responses' },
        { pattern: 'gpt-*', protocol: 'responses' },
        { pattern: 'muse-spark-*', protocol: 'responses' },
        { pattern: 'minimax-*', protocol: 'anthropic' },
        { pattern: 'qwen*', protocol: 'anthropic' }
      ]
    })
  })

  describe('providers using the generic form', () => {
    const serverOnlyProviders = {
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
                  anthropic: 'https://api.acme-router.example/provider',
                },
                protocol_rules: [{ pattern: 'claude-*', protocol: 'anthropic' }],
              },
              {
                mode: 'team',
                base_urls: {
                  chat_completions: 'https://team.acme-router.example/provider/v1',
                  anthropic: 'https://team.acme-router.example/provider',
                },
                protocol_rules: [{ pattern: 'sonnet-*', protocol: 'anthropic' }],
              },
            ],
          },
        },
        {
          id: 'acme_chat',
          display_name: 'Acme Chat',
          gateway: 'openai',
          cn_provider: false,
          multi_protocol: {
            default_mode: 'pass',
            routing: 'by_inbound',
            modes: [{ mode: 'pass', base_urls: { chat_completions: 'https://api.acme-chat.example/v1' } }],
          },
        },
      ],
      composite_precedence: [...BUILTIN_PLATFORM_CATALOG.composite_precedence, 'acme_router', 'acme_chat'],
    }

    beforeEach(() => {
      setPlatformCatalog(serverOnlyProviders)
    })

    afterEach(() => {
      resetPlatformCatalog()
    })

    it('creates a by-model provider account from its profile defaults', async () => {
      const wrapper = mountModal()
      await wrapper.get('[data-testid="platform-button-acme_router"]').trigger('click')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('cc')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-cc')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const payload = createAccountMock.mock.calls[0]?.[0]
      expect(payload?.platform).toBe('acme_router')
      expect(payload?.type).toBe('apikey')
      expect(payload?.credentials).toMatchObject({
        api_key: 'sk-cc',
        account_mode: 'standard',
        api_protocol: 'adaptive',
        base_url: 'https://api.acme-router.example/provider/v1',
        api_base_urls: {
          chat_completions: 'https://api.acme-router.example/provider/v1',
          anthropic: 'https://api.acme-router.example/provider',
        },
        protocol_rules: [{ pattern: 'claude-*', protocol: 'anthropic' }],
      })
      // 该供应商没有原生 Responses 端点，不下发 responses 基址。
      expect(payload?.credentials?.api_base_urls).not.toHaveProperty('responses')
      // 没有内置模型列表时不预填白名单，新账号不限制模型。
      expect(payload?.credentials).not.toHaveProperty('model_mapping')
    })

    it('switches endpoints and default rules with the provider mode', async () => {
      const wrapper = mountModal()
      await wrapper.get('[data-testid="platform-button-acme_router"]').trigger('click')
      await wrapper.get('[data-testid="generic-account-mode"]').findAll('button')[1].trigger('click')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('cc-team')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-cc')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
        account_mode: 'team',
        base_url: 'https://team.acme-router.example/provider/v1',
        api_base_urls: {
          chat_completions: 'https://team.acme-router.example/provider/v1',
          anthropic: 'https://team.acme-router.example/provider',
        },
        protocol_rules: [{ pattern: 'sonnet-*', protocol: 'anthropic' }],
      })
    })

    it('creates a by-inbound provider account without protocol rules', async () => {
      const wrapper = mountModal()
      await wrapper.get('[data-testid="platform-button-acme_chat"]').trigger('click')
      // 单一接入模式时不显示模式选择。
      expect(wrapper.find('[data-testid="generic-account-mode"]').exists()).toBe(false)
      await wrapper.get('form#create-account-form input[type="text"]').setValue('acme-chat')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-acme-chat')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      const credentials = createAccountMock.mock.calls[0]?.[0]?.credentials
      expect(credentials).toMatchObject({
        account_mode: 'pass',
        api_protocol: 'adaptive',
        base_url: 'https://api.acme-chat.example/v1',
        api_base_urls: { chat_completions: 'https://api.acme-chat.example/v1' },
      })
      expect(credentials).not.toHaveProperty('protocol_rules')
    })

    it('falls back to the Kimi default mode after a server-only provider', async () => {
      const wrapper = mountModal()
      await wrapper.get('[data-testid="platform-button-acme_router"]').trigger('click')
      await selectButtonByText(wrapper, 'Kimi')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('kimi')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-kimi')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
        account_mode: 'payg',
        base_url: 'https://api.moonshot.cn/v1',
      })
      expect(createAccountMock.mock.calls[0]?.[0]?.credentials).not.toHaveProperty('protocol_rules')
    })
  })

  it('groups the aggregators on their own row below the CN providers', () => {
    const wrapper = mountModal()
    const labels = (testid: string) =>
      wrapper.get(`[data-testid="${testid}"]`).findAll('button').map(button => button.text().trim())
    expect(labels('platform-row-cn')).toEqual(['Kimi', 'Zhipu GLM', 'DeepSeek', 'MiniMax'])
    expect(labels('platform-row-aggregators')).toEqual(['OpenCode', 'Command Code', 'Cline'])
  })

  it('creates a Cline account without an account type and with only the Chat Completions endpoint', async () => {
    const wrapper = mountModal()
    await wrapper.get('[data-testid="platform-button-cline"]').trigger('click')
    // 积分与 ClinePass 共用同一个 Key，按模型计费，不需要选择账号类型。
    expect(wrapper.find('[data-testid="generic-account-mode"]').exists()).toBe(false)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('cline')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-cline')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload?.platform).toBe('cline')
    expect(payload?.credentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.cline.bot/api/v1',
      api_base_urls: { chat_completions: 'https://api.cline.bot/api/v1' },
    })
    expect(payload?.credentials).not.toHaveProperty('protocol_rules')
    expect(payload?.credentials?.api_base_urls).not.toHaveProperty('responses')
    expect(payload?.credentials?.api_base_urls).not.toHaveProperty('anthropic')
  })

  it('submits adaptive Kimi protocol endpoints', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kimi adaptive')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-kimi')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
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

  it('submits adaptive Kimi Coding Plan Responses endpoint', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await selectButtonByText(wrapper, 'admin.accounts.cnProviders.accountMode.coding')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kimi coding')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-kimi-coding')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      account_mode: 'coding',
      api_protocol: 'adaptive',
      base_url: 'https://api.kimi.com/coding/v1',
      api_base_urls: {
        chat_completions: 'https://api.kimi.com/coding/v1',
        anthropic: 'https://api.kimi.com/coding',
        responses: 'https://api.kimi.com/coding/v1'
      }
    })
  })

  it('submits adaptive MiniMax protocol endpoints', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'MiniMax')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('MiniMax adaptive')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-minimax')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.minimaxi.com/v1',
      api_base_urls: {
        chat_completions: 'https://api.minimaxi.com/v1',
        anthropic: 'https://api.minimaxi.com/anthropic',
        responses: 'https://api.minimaxi.com/v1'
      }
    })
  })

  it('uses the edited adaptive Chat endpoint when previewing upstream models', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await wrapper
      .get('[data-testid="cn-adaptive-base-url-chat_completions"]')
      .setValue('https://relay.example.com/v1')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-relay')

    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('syncCredentials')).toMatchObject({
      platform: 'kimi',
      type: 'apikey',
      base_url: 'https://relay.example.com/v1',
      api_key: 'sk-relay'
    })
  })

  it('exposes Agent Identity in the OpenAI authorization methods', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI account')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')

    const flow = wrapper.getComponent(OAuthAuthorizationFlowStub)
    expect(flow.props('showManualOption')).toBe(true)
    expect(flow.props('showCodexSessionImportOption')).toBe(true)
    expect(flow.props('showAgentIdentityOption')).toBe(true)
    expect(flow.props('showCodexPatOption')).toBe(true)
    expect(flow.props('initialInputMethod')).toBe('manual')
  })

  it.each([
    ['camelCase', { authMode: 'agentIdentity', agentIdentity: { agentRuntimeId: 'runtime' } }],
    ['nested identity without auth_mode', { agent_identity: { agent_runtime_id: 'runtime' } }],
  ])('accepts backend-compatible %s Agent Identity imports', async (_name, content) => {
    const wrapper = await openCodexImportStep()
    const flow = wrapper.getComponent(OAuthAuthorizationFlowStub)
    flow.vm.inputMethod = 'agent_identity'

    flow.vm.$emit('import-codex-session', JSON.stringify(content))
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
  })

  it('sends true explicitly when OpenAI long-context billing is enabled', async () => {
    await submitApiKeyAccount('openai', true)

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(true)
  })

  it('omits the OpenAI setting for non-OpenAI account creation', async () => {
    await submitApiKeyAccount('anthropic')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBeUndefined()
    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(true)
    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)
  })

  it('sends an explicit disabled state when the non-OpenAI create toggle is turned off', async () => {
    await submitApiKeyAccount('anthropic', false, true)

    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(false)
    expect(probeUpstreamBillingMock).not.toHaveBeenCalled()
  })

  it('preserves Antigravity account options for every refresh token imported', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await wrapper.get('[data-tour="account-form-name"]').setValue('Antigravity import')
    for (const option of ['mixedScheduling', 'allowOverages']) {
      const label = wrapper.findAll('label').find(label => label.text() === `admin.accounts.${option}`)
      if (!label) throw new Error(`Missing ${option} checkbox`)
      await label.get('input').setValue(true)
    }
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue('x-trace-id')
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    wrapper.getComponent(OAuthAuthorizationFlowStub).vm.$emit('validate-refresh-token', 'test-one\ntest-two')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(2)
    for (const [payload] of createAccountMock.mock.calls) {
      expect(payload.extra).toEqual({
        mixed_scheduling: true,
        allow_overages: true,
        upstream_request_id_header: 'x-trace-id',
      })
    }
    wrapper.unmount()
  })

  it('enables upstream billing probes by default for Antigravity upstream API key accounts', async () => {
    await submitAntigravityUpstreamAccount()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload?.platform).toBe('antigravity')
    expect(payload?.type).toBe('apikey')
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)
  })

  it('disables upstream billing probes for Antigravity upstream API key accounts', async () => {
    await submitAntigravityUpstreamAccount(true)

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(false)
    expect(probeUpstreamBillingMock).not.toHaveBeenCalled()
  })

  it('leaves Codex session import billing ownership to the backend', async () => {
    const wrapper = await openCodexImportStep()
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBeUndefined()
  })

  it('leaves Codex PAT import billing ownership to the backend', async () => {
    const wrapper = await openCodexImportStep()
    await wrapper.get('[data-testid="import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock).toHaveBeenCalledTimes(1)
    expect(createOpenAICodexPATMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBeUndefined()
  })

  it('sends explicit true for Codex session import after the toggle is enabled', async () => {
    const wrapper = await openCodexImportStep(1)
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(true)
  })

  it('sends explicit false for Codex session import after the toggle is changed back', async () => {
    const wrapper = await openCodexImportStep(2)
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('sends explicit true for Codex PAT import after the toggle is enabled', async () => {
    const wrapper = await openCodexImportStep(1)
    await wrapper.get('[data-testid="import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(true)
  })

  it('sends explicit false for Codex PAT import after the toggle is changed back', async () => {
    const wrapper = await openCodexImportStep(2)
    await wrapper.get('[data-testid="import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })
})

describe('CreateAccountModal gemini explicit cache upstream switch', () => {
  beforeEach(() => {
    authIsSimpleMode.value = true
    createAccountMock.mockReset().mockResolvedValue({ id: 43, platform: 'gemini', type: 'apikey' })
    probeUpstreamBillingMock.mockReset().mockResolvedValue({})
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: [], metadata: {} })
  })

  it('only offers the switch for a custom base url and sends it on create', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.gemini.accountType.apiKeyTitle')
    expect(wrapper.find('[data-testid="explicit-cache-upstream-section"]').exists()).toBe(false)

    const baseUrlInput = wrapper
      .findAll('form#create-account-form input[type="text"]')
      .find((input) => (input.element as HTMLInputElement).value === 'https://generativelanguage.googleapis.com')
    expect(baseUrlInput).toBeDefined()
    await baseUrlInput!.setValue('https://upstream.example.com')
    expect(wrapper.find('[data-testid="explicit-cache-upstream-section"]').exists()).toBe(true)

    await wrapper.get('[data-testid="explicit-cache-upstream-toggle"]').trigger('click')
    await wrapper.get('[data-testid="explicit-cache-upstream-max-ttl"]').setValue('1800')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('gemini upstream gateway')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-upstream')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      base_url: 'https://upstream.example.com',
      explicit_cache_upstream: true,
      explicit_cache_upstream_max_ttl_seconds: 1800
    })
  })

  it('only offers the AI Studio tier for the official base url', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.gemini.accountType.apiKeyTitle')
    expect(wrapper.find('[data-testid="gemini-oauth-tier"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="gemini-apikey-note"]').exists()).toBe(true)
    await wrapper.get('[data-testid="gemini-apikey-tier"]').setValue('aistudio_paid')

    const baseUrlInput = wrapper
      .findAll('form#create-account-form input[type="text"]')
      .find((input) => (input.element as HTMLInputElement).value === 'https://generativelanguage.googleapis.com')
    expect(baseUrlInput).toBeDefined()
    await baseUrlInput!.setValue('https://upstream.example.com')
    expect(wrapper.find('[data-testid="gemini-apikey-tier"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="gemini-apikey-note"]').exists()).toBe(false)

    await wrapper.get('form#create-account-form input[type="text"]').setValue('gemini relay')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-upstream')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const credentials = createAccountMock.mock.calls[0]?.[0]?.credentials
    expect(credentials).toMatchObject({ base_url: 'https://upstream.example.com' })
    expect(credentials).not.toHaveProperty('tier_id')
  })

  it('shows the OAuth tier fallback only on the OAuth form', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.gemini.accountType.oauthTitle')
    expect(wrapper.find('[data-testid="gemini-oauth-tier"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="gemini-apikey-note"]').exists()).toBe(false)
  })

  it('keeps the selected AI Studio tier for the official base url', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.gemini.accountType.apiKeyTitle')
    await wrapper.get('[data-testid="gemini-apikey-tier"]').setValue('aistudio_paid')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('gemini official')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('AIza-official')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      base_url: 'https://generativelanguage.googleapis.com',
      tier_id: 'aistudio_paid'
    })
  })
})

describe('CreateAccountModal Vertex API key auth', () => {
  beforeEach(() => {
    authIsSimpleMode.value = true
    createAccountMock.mockReset().mockResolvedValue({ id: 44, platform: 'gemini', type: 'service_account' })
    probeUpstreamBillingMock.mockReset().mockResolvedValue({})
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: [], metadata: {} })
  })

  async function openGeminiVertexApiKeyForm() {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.vertexLabel')
    await wrapper.get('[data-testid="vertex-auth-mode-apikey"]').setValue(true)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('vertex api key account')
    await wrapper.get('[data-testid="vertex-api-key-input"]').setValue(' vertex-key ')
    return wrapper
  }

  it('creates a Gemini Vertex account with API key auth and no project for the express endpoint', async () => {
    const wrapper = await openGeminiVertexApiKeyForm()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload?.platform).toBe('gemini')
    expect(payload?.type).toBe('service_account')
    expect(payload?.credentials).toEqual({
      auth_mode: 'apikey',
      api_key: 'vertex-key',
      location: 'global',
      tier_id: 'vertex'
    })
  })

  it('sends the project id when an API key account targets a project endpoint', async () => {
    const wrapper = await openGeminiVertexApiKeyForm()
    await wrapper.get('[data-testid="vertex-api-key-project-id-input"]').setValue(' my-project ')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      auth_mode: 'apikey',
      api_key: 'vertex-key',
      project_id: 'my-project',
      location: 'global'
    })
  })

  it('keeps Anthropic Vertex accounts on Service Account JSON only', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'admin.accounts.vertexLabel')
    expect(wrapper.find('[data-testid="vertex-auth-mode-apikey"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="vertex-api-key-input"]').exists()).toBe(false)
  })
})
