import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, ref } from 'vue'

beforeEach(() => setActivePinia(createPinia()))
import { flushPromises, mount } from '@vue/test-utils'
import type { OpenAILoginCreateSettings } from '@/composables/useOpenAILogin'

const {
  createAccountMock,
  updateAccountMock,
  cancelSIWCDraftMock,
  showErrorMock,
  showSuccessMock,
  checkMixedChannelRiskMock,
  getWebSearchEmulationConfigMock,
  getSettingsMock,
  getOpenAISettingsMock,
  listTLSFingerprintProfilesMock,
  openAIValidateRefreshTokenMock,
  openAIBuildCredentialsMock,
  openAIBuildExtraInfoMock,
  openAIGenerateAuthUrlMock,
  openAIExchangeAuthCodeMock,
  openAIGenerateWebAuthUrlMock,
  openAIExchangeWebAuthCodeMock,
  openAIResetStateMock,
  openAIOAuthState,
  importCodexSessionMock,
  openAILoginStartMock,
  openAILoginCompleteMock,
  openAILoginCreateMock,
  listMailProvidersMock,
  listMailboxesMock
} = vi.hoisted(() => ({
  createAccountMock: vi.fn(),
  updateAccountMock: vi.fn(),
  cancelSIWCDraftMock: vi.fn(),
  showErrorMock: vi.fn(),
  showSuccessMock: vi.fn(),
  checkMixedChannelRiskMock: vi.fn(),
  getWebSearchEmulationConfigMock: vi.fn(),
  getSettingsMock: vi.fn(),
  getOpenAISettingsMock: vi.fn(),
  listTLSFingerprintProfilesMock: vi.fn(),
  openAIValidateRefreshTokenMock: vi.fn(),
  openAIBuildCredentialsMock: vi.fn(),
  openAIBuildExtraInfoMock: vi.fn(),
  openAIGenerateAuthUrlMock: vi.fn(),
  openAIExchangeAuthCodeMock: vi.fn(),
  openAIGenerateWebAuthUrlMock: vi.fn(),
  openAIExchangeWebAuthCodeMock: vi.fn(),
  openAIResetStateMock: vi.fn(),
  openAIOAuthState: {
    authUrl: { value: '' },
    sessionId: { value: '' },
    oauthState: { value: '' },
    loading: { value: false },
    error: { value: '' }
  },
  importCodexSessionMock: vi.fn(),
  openAILoginStartMock: vi.fn(),
  openAILoginCompleteMock: vi.fn(),
  openAILoginCreateMock: vi.fn(),
  listMailProvidersMock: vi.fn(),
  listMailboxesMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: showSuccessMock,
    showInfo: vi.fn(),
    showWarning: vi.fn()
  })
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    isSimpleMode: true
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      create: createAccountMock,
      update: updateAccountMock,
      cancelOpenAISiwcDraft: cancelSIWCDraftMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock,
      importCodexSession: importCodexSessionMock
    },
    settings: {
      getWebSearchEmulationConfig: getWebSearchEmulationConfigMock,
      getSettings: getSettingsMock,
      getOpenAISettings: getOpenAISettingsMock
    },
    tlsFingerprintProfiles: {
      list: listTLSFingerprintProfilesMock
    },
    kiro: {
      refreshToken: vi.fn(),
      importToken: vi.fn()
    }
  }
}))

vi.mock('@/api/admin/accounts', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/admin/accounts')>(),
  getAntigravityDefaultModelMapping: vi.fn().mockResolvedValue({})
}))

vi.mock('@/composables/useQuotaNotifyState', async () => {
  const { ref } = await vi.importActual<typeof import('vue')>('vue')

  return {
    useQuotaNotifyState: () => ({
      globalEnabled: ref(false),
      state: {
        daily: { enabled: false, threshold: null, thresholdType: 'percentage' },
        weekly: { enabled: false, threshold: null, thresholdType: 'percentage' },
        total: { enabled: false, threshold: null, thresholdType: 'percentage' }
      },
      loadGlobalState: vi.fn(),
      writeToExtra: vi.fn()
    })
  }
})

function createOAuthComposableMock(overrides: Record<string, unknown> = {}) {
  return {
    authUrl: ref(''),
    sessionId: ref(''),
    oauthState: ref(''),
    state: ref(''),
    loading: ref(false),
    error: ref(''),
    resetState: vi.fn(),
    generateAuthUrl: vi.fn(),
    buildCredentials: vi.fn(() => ({})),
    buildExtraInfo: vi.fn(() => ({})),
    exchangeAuthCode: vi.fn(),
    validateRefreshToken: vi.fn(),
    parseSessionKeys: vi.fn(() => []),
    getCapabilities: vi.fn().mockResolvedValue({ ai_studio_oauth_enabled: true }),
    ...overrides
  }
}

vi.mock('@/composables/useAccountOAuth', () => ({
  useAccountOAuth: () => createOAuthComposableMock()
}))

vi.mock('@/composables/useOpenAIOAuth', () => ({
  OPENAI_WEB_PLATFORM_CLIENT_ID: 'app_2SKx67EdpoN0G6j64rFvigXD',
  OPENAI_WEB_CHATGPT_CLIENT_ID: 'app_X8zY6vW2pQ9tR3dE7nK1jL5gH',
  OPENAI_WEB_EXCEL_CLIENT_ID: 'app_fnr0pYvVwwFDocDumLG3H2Bp',
  useOpenAIOAuth: () => createOAuthComposableMock({
    ...openAIOAuthState,
    resetState: openAIResetStateMock,
    generateAuthUrl: openAIGenerateAuthUrlMock,
    exchangeAuthCode: openAIExchangeAuthCodeMock,
    validateRefreshToken: openAIValidateRefreshTokenMock,
    buildCredentials: openAIBuildCredentialsMock,
    buildExtraInfo: openAIBuildExtraInfoMock,
    generateOpenAIWebAuthUrl: openAIGenerateWebAuthUrlMock,
    exchangeOpenAIWebAuthCode: openAIExchangeWebAuthCodeMock
  })
}))

vi.mock('@/composables/useOpenAILogin', async () => {
  const { ref } = await vi.importActual<typeof import('vue')>('vue')
  const actual = await vi.importActual<typeof import('@/composables/useOpenAILogin')>('@/composables/useOpenAILogin')
  return {
    ...actual,
    useOpenAILogin: () => ({
      loading: ref(false),
      error: ref(''),
      loginSession: ref(null),
      startLogin: openAILoginStartMock,
      completeLogin: openAILoginCompleteMock,
      createLogin: openAILoginCreateMock,
      refreshLogin: vi.fn(),
      reset: vi.fn()
    })
  }
})

vi.mock('@/api/admin/mailServices', () => ({
  listProviders: listMailProvidersMock,
  listMailboxes: listMailboxesMock
}))

vi.mock('@/composables/useGeminiOAuth', () => ({
  useGeminiOAuth: () => createOAuthComposableMock()
}))

vi.mock('@/composables/useAntigravityOAuth', () => ({
  useAntigravityOAuth: () => createOAuthComposableMock()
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

import CreateAccountModal from '../CreateAccountModal.vue'
import OpenAIOAuthDefaultsFields from '../OpenAIOAuthDefaultsFields.vue'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import {
  OPENAI_WEB_CHATGPT_CLIENT_ID,
  OPENAI_WEB_EXCEL_CLIENT_ID,
  OPENAI_WEB_PLATFORM_CLIENT_ID
} from '@/composables/useOpenAIOAuth'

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

const SelectStub = defineComponent({
  name: 'SelectStubComponent',
  inheritAttrs: false,
  props: {
    modelValue: {
      type: [String, Number, Boolean],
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
      <option
        v-for="option in options"
        :key="typeof option === 'object' ? option.value : option"
        :value="typeof option === 'object' ? option.value : option"
      >
        {{ typeof option === 'object' ? option.label : option }}
      </option>
    </select>
  `
})

const AccountRuntimeSettingsFieldsStub = defineComponent({
  name: 'AccountRuntimeSettingsFields',
  props: {
    showProxy: { type: Boolean, default: true }
  },
  emits: ['update:proxyId'],
  template: '<div data-testid="runtime-settings"><button v-if="showProxy" type="button" data-testid="select-login-proxy" @click="$emit(\'update:proxyId\', 7)">select proxy</button></div>'
})

const ProxySelectorStub = defineComponent({
  name: 'ProxySelector',
  props: {
    modelValue: { type: [Number, null], default: null },
    nullLabel: { type: String, default: '' }
  },
  emits: ['update:modelValue'],
  template: `
    <div data-testid="proxy-selector" :data-null-label="nullLabel" :data-model-value="String(modelValue)">
      <button type="button" data-testid="select-oauth-proxy" @click="$emit('update:modelValue', 8)">select oauth proxy</button>
      <button type="button" data-testid="clear-oauth-proxy" @click="$emit('update:modelValue', null)">clear oauth proxy</button>
    </div>
  `
})

const KiroAccountFieldsStub = defineComponent({
  name: 'KiroAccountFields',
  props: {
    credentials: { type: Object, default: () => ({}) },
    extra: { type: Object, default: () => ({}) },
    proxyId: { type: [Number, null], default: null },
    accountType: { type: String, default: 'oauth' }
  },
  emits: ['update:credentials', 'update:extra'],
  template: `
    <div data-testid="kiro-account-fields" :data-account-type="accountType">
      Kiro fields
      <button
        type="button"
        data-testid="kiro-fill-oauth-fields"
        @click="
          $emit('update:credentials', {
            access_token: 'kiro-access-token',
            refresh_token: 'kiro-refresh-token',
            region: 'us-west-2',
            profile_arn: 'arn:aws:codewhisperer:us-west-2:123456789012:profile/test',
            model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
          });
          $emit('update:extra', { quota_limit: 123, kiro_note: 'from-fields' })
        "
      >
        fill Kiro OAuth fields
      </button>
      <button
        type="button"
        data-testid="kiro-fill-api-key-fields"
        @click="
          $emit('update:credentials', {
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
            region: 'us-west-2',
            profile_arn: 'arn:aws:codewhisperer:us-west-2:123456789012:profile/test',
            model_mapping: { 'claude-sonnet-4-6': 'claude-sonnet-4.6' }
          });
          $emit('update:extra', { quota_limit: 123, kiro_note: 'from-api-key-fields' })
        "
      >
        fill Kiro API Key fields
      </button>
    </div>
  `
})

const KiroOAuthPanelStub = defineComponent({
  name: 'KiroOAuthPanel',
  props: { credentials: { type: Object, default: () => ({}) } },
  emits: ['update:credentials', 'authorized'],
  template: `
    <div>
      <button
        type="button"
        data-testid="kiro-oauth-panel"
        @click="
          $emit('update:credentials', { ...credentials, access_token: 'kiro-access-token', refresh_token: 'kiro-refresh-token' });
          $emit('authorized', { ...credentials, access_token: 'kiro-access-token', refresh_token: 'kiro-refresh-token' })
        "
      >authorize Kiro</button>
      <button
        type="button"
        data-testid="kiro-refresh-token-auth"
        @click="
          $emit('update:credentials', { ...credentials, access_token: 'kiro-refresh-access', refresh_token: 'kiro-refresh-imported', auth_method: 'social' });
          $emit('authorized', { ...credentials, access_token: 'kiro-refresh-access', refresh_token: 'kiro-refresh-imported', auth_method: 'social' })
        "
      >authorize Kiro RefreshToken</button>
    </div>
  `
})

const OpenAIOAuthDefaultsFieldsStub = defineComponent({
  name: 'OpenAIOAuthDefaultsFields',
  props: {
    openaiImagesBackendEnabled: {
      type: Boolean,
      default: false
    },
    showImagesBackendToggle: {
      type: Boolean,
      default: false
    },
    showPassthrough: {
      type: Boolean,
      default: true
    },
    showWsMode: {
      type: Boolean,
      default: true
    },
    showCodexOnly: {
      type: Boolean,
      default: true
    },
    availableModels: {
      type: Array,
      default: undefined
    },
    allowedModels: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:openaiImagesBackendEnabled', 'update:allowedModels', 'update:modelRestrictionMode', 'update:modelMappings'],
  template: `
    <div
      data-testid="openai-oauth-defaults-fields"
      :data-show-passthrough="String(showPassthrough)"
      :data-show-ws-mode="String(showWsMode)"
      :data-show-codex-only="String(showCodexOnly)"
    >
      <template v-if="showImagesBackendToggle">
        <span>admin.accounts.openai.imagesBackend</span>
        <button
          id="create-openai-images-backend-toggle"
          type="button"
          :aria-checked="openaiImagesBackendEnabled"
          aria-label="admin.accounts.openai.imagesBackend"
          @click="$emit('update:openaiImagesBackendEnabled', !openaiImagesBackendEnabled)"
        >
          toggle images backend
        </button>
      </template>
      <span data-testid="openai-oauth-defaults-available-models">
        {{ Array.isArray(availableModels) ? availableModels.join(',') : '' }}
      </span>
      <span data-testid="openai-oauth-defaults-allowed-models">
        {{ Array.isArray(allowedModels) ? allowedModels.join(',') : '' }}
      </span>
    </div>
  `
})

const ModelWhitelistSelectorAvailableModelsStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    availableModels: {
      type: Array,
      default: undefined
    }
  },
  template: `
    <span data-testid="openai-oauth-fields-available-models">
      {{ Array.isArray(availableModels) ? availableModels.join(',') : '' }}
    </span>
  `
})

const OpenAILoginFlowLogModalStub = defineComponent({
  name: 'OpenAILoginFlowLogModal',
  props: {
    show: { type: Boolean, default: false },
    mode: { type: String, default: '' },
    payload: { type: Object, default: null }
  },
  emits: ['close', 'completed'],
  template: `
    <div v-if="show" data-testid="openai-login-flow-log-modal">
      <span data-testid="openai-login-flow-mode">{{ mode }}</span>
      <pre data-testid="openai-login-flow-payload">{{ JSON.stringify(payload) }}</pre>
      <button type="button" data-testid="openai-login-flow-complete" @click="$emit('completed', { id: 99, name: 'Login Account' })">complete</button>
    </div>
  `
})

const OAuthAuthorizationFlowCodexStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    showCodexSessionImportOption: { type: Boolean, default: false },
    showEmailOtpOauthOption: { type: Boolean, default: false }
  },
  emits: ['import-codex-session', 'update:inputMethod'],
  setup(_, { emit }) {
    const importCodex = () => {
      emit('update:inputMethod', 'codex_session')
      emit('import-codex-session', 'raw-login-access-token')
    }
    return { importCodex }
  },
  template: `
    <div
      data-testid="oauth-flow"
      :data-show-codex-session-import="String(showCodexSessionImportOption)"
      :data-show-email-otp-oauth="String(showEmailOtpOauthOption)"
    >
      <button type="button" data-testid="import-codex-session" @click="importCodex">import codex</button>
    </div>
  `
})

let createOAuthFlowMountId = 0

const OAuthAuthorizationFlowOptionsStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    authUrl: { type: String, default: '' },
    sessionId: { type: String, default: '' },
    initialInputMethod: { type: String, default: undefined },
    showEmailOtpOauthOption: { type: Boolean, default: false },
    showManualOption: { type: Boolean, default: true },
    showRefreshTokenOption: { type: Boolean, default: false },
    showMobileRefreshTokenOption: { type: Boolean, default: false },
    showCodexSessionImportOption: { type: Boolean, default: false },
    showAgentIdentityOption: { type: Boolean, default: false },
    showCodexPatOption: { type: Boolean, default: false }
  },
  emits: ['update:inputMethod'],
  data() {
    return {
      authCode: '',
      oauthState: '',
      inputMethod: this.initialInputMethod || (this.showEmailOtpOauthOption ? 'email_otp_oauth' : 'manual'),
      mountId: ++createOAuthFlowMountId
    }
  },
  mounted() {
    this.$emit('update:inputMethod', this.inputMethod)
  },
  methods: {
    setInputMethod(method: string) {
      this.inputMethod = method
      this.$emit('update:inputMethod', method)
    },
    setManualCallback(code: string, state: string) {
      this.authCode = code
      this.oauthState = state
    }
  },
  template: `
    <div
      data-testid="oauth-flow"
      :data-auth-url="authUrl"
      :data-session-id="sessionId"
      :data-mount-id="mountId"
      :data-initial-input-method="initialInputMethod"
      :data-input-method="inputMethod"
      :data-show-email-otp-oauth="String(showEmailOtpOauthOption)"
      :data-show-manual="String(showManualOption)"
      :data-show-refresh-token="String(showRefreshTokenOption)"
      :data-show-mobile-refresh-token="String(showMobileRefreshTokenOption)"
      :data-show-codex-session-import="String(showCodexSessionImportOption)"
      :data-show-agent-identity="String(showAgentIdentityOption)"
      :data-show-codex-pat="String(showCodexPatOption)"
    >
      <button v-if="showManualOption" type="button" data-testid="select-manual-method" @click="setInputMethod('manual')">manual</button>
      <button v-if="showEmailOtpOauthOption" type="button" data-testid="select-email-method" @click="setInputMethod('email_otp_oauth')">email</button>
      <button v-if="showRefreshTokenOption" type="button" data-testid="select-refresh-method" @click="setInputMethod('refresh_token')">refresh</button>
      <button v-if="showMobileRefreshTokenOption" type="button" data-testid="select-mobile-refresh-method" @click="setInputMethod('mobile_refresh_token')">mobile refresh</button>
      <button v-if="showCodexSessionImportOption" type="button" data-testid="select-codex-method" @click="setInputMethod('codex_session')">codex</button>
      <button v-if="showAgentIdentityOption" type="button" data-testid="select-agent-method" @click="setInputMethod('agent_identity')">agent</button>
      <button v-if="showCodexPatOption" type="button" data-testid="select-pat-method" @click="setInputMethod('codex_pat')">pat</button>
      <slot v-if="inputMethod === 'refresh_token'" name="refresh-token-config" />
      <slot v-if="inputMethod === 'codex_session'" name="codex-session-config" />
      <p v-if="inputMethod === 'manual'" data-testid="manual-oauth-instructions">follow steps</p>
      <slot v-if="inputMethod === 'manual'" name="manual-oauth" />
      <div v-if="inputMethod === 'manual'" data-testid="manual-oauth-step-one">1</div>
      <slot v-if="inputMethod === 'email_otp_oauth'" name="email-otp-oauth" />
    </div>
  `
})

const OAuthAuthorizationFlowManualStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    authUrl: { type: String, default: '' },
    sessionId: { type: String, default: '' }
  },
  emits: ['generate-url', 'exchange-code', 'update:inputMethod'],
  setup(_, { emit, expose }) {
    const authCode = ref('web-auth-code')
    const oauthState = ref('web-state')
    const generate = () => {
      emit('update:inputMethod', 'manual')
      emit('generate-url')
    }
    const exchange = () => {
      emit('update:inputMethod', 'manual')
      emit('exchange-code', authCode.value)
    }
    expose({
      authCode,
      oauthState,
      projectId: ref(''),
      sessionKey: ref(''),
      refreshToken: ref(''),
      sessionToken: ref(''),
      codexSession: ref(''),
      inputMethod: ref('manual'),
      reset: vi.fn()
    })
    return { generate, exchange }
  },
  template: `
    <div data-testid="oauth-flow" :data-auth-url="authUrl" :data-session-id="sessionId">
      <slot name="manual-oauth" />
      <button type="button" data-testid="generate-manual-url" @click="generate">generate</button>
      <button type="button" data-testid="exchange-manual-code" @click="exchange">exchange</button>
    </div>
  `
})

const OAuthAuthorizationFlowEmailOtpStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    initialInputMethod: { type: String, default: undefined },
    showEmailOtpOauthOption: { type: Boolean, default: false },
    showManualOption: { type: Boolean, default: true },
    showRefreshTokenOption: { type: Boolean, default: false },
    showMobileRefreshTokenOption: { type: Boolean, default: false },
    emailOtpOauthAuthLabel: { type: String, default: '' }
  },
  emits: ['update:inputMethod'],
  setup(props, { emit }) {
    const inputMethod = ref(props.initialInputMethod || 'manual')
    const selectEmailOtpOAuth = () => {
      inputMethod.value = 'email_otp_oauth'
      emit('update:inputMethod', 'email_otp_oauth')
    }
    const reset = () => { inputMethod.value = props.initialInputMethod || 'manual' }
    return { inputMethod, selectEmailOtpOAuth, reset }
  },
  template: `
    <div
      data-testid="oauth-flow"
      :data-show-email-otp-oauth="String(showEmailOtpOauthOption)"
      :data-show-manual="String(showManualOption)"
      :data-show-refresh-token="String(showRefreshTokenOption)"
      :data-show-mobile-refresh-token="String(showMobileRefreshTokenOption)"
      :data-email-otp-oauth-auth-label="emailOtpOauthAuthLabel"
    >
      <button type="button" data-testid="select-email-otp-oauth" @click="selectEmailOtpOAuth">select email otp oauth</button>
      <button type="button" data-testid="select-password-totp" @click="inputMethod = 'password_totp'; $emit('update:inputMethod', 'password_totp')">password</button>
      <div v-if="inputMethod === 'manual'" data-testid="manual-oauth-slot">
        <slot name="manual-oauth" />
      </div>
      <div v-if="inputMethod === 'email_otp_oauth' || inputMethod === 'password_totp'" data-testid="email-otp-oauth-slot">
        <slot name="email-otp-oauth" />
      </div>
    </div>
  `
})

function mountModal(props: Record<string, unknown> = {}, stubsOverride: Record<string, unknown> = {}) {
  return mount(CreateAccountModal, {
    props: {
      show: true,
      proxies: [],
      groups: [],
      ...props
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        Select: SelectStub,
        Icon: true,
        GroupSelector: true,
        ModelWhitelistSelector: true,
        QuotaLimitCard: true,
        AccountRuntimeSettingsFields: AccountRuntimeSettingsFieldsStub,
        ProxySelector: ProxySelectorStub,
        KiroAccountFields: KiroAccountFieldsStub,
        KiroOAuthPanel: KiroOAuthPanelStub,
        OpenAIOAuthDefaultsFields: OpenAIOAuthDefaultsFieldsStub,
        OpenAILoginFlowLogModal: OpenAILoginFlowLogModalStub,
        OAuthAuthorizationFlow: true,
        ...stubsOverride
      }
    }
  })
}

function mountOpenAIOAuthDefaultsFields(props: Record<string, unknown> = {}) {
  return mount(OpenAIOAuthDefaultsFields, {
    props: {
      openaiPassthroughEnabled: false,
      openaiResponsesWebSocketV2Mode: 'off',
      codexCliOnlyEnabled: false,
      openaiImagesBackendEnabled: false,
      modelRestrictionMode: 'whitelist',
      allowedModels: [],
      modelMappings: [],
      ...props
    },
    global: {
      stubs: {
        Icon: true,
        ModelWhitelistSelector: ModelWhitelistSelectorAvailableModelsStub,
        Select: SelectStub
      }
    }
  })
}

function findButtonByText(wrapper: ReturnType<typeof mount>, text: string) {
  const button = wrapper.findAll('button').find((node) => node.text().includes(text))
  expect(button, `button containing ${text}`).toBeTruthy()
  return button!
}

function authorizedSIWC<T extends { credentials: Record<string, unknown> }>(account: T) {
  return { ...account, credentials: { ...account.credentials, siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: { version: 1, eligible: true, credential_epoch: 'synthetic-epoch' } }
}

async function openSIWCDraft(name = '') {
  createAccountMock.mockImplementationOnce(async payload => ({ id: 41, ...payload }))
  const wrapper = mountModal({}, { OpenAISiwcAuthorizationPanel: true })
  await findButtonByText(wrapper, 'OpenAI').trigger('click')
  await wrapper.get('[data-testid="openai-siwc-type-option"]').trigger('click')
  await wrapper.get('[data-tour="account-form-name"]').setValue(name)
  expect(wrapper.get('[data-tour="account-form-name"]').attributes()).not.toHaveProperty('required')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  return wrapper
}

async function selectOpenAILoginFirstStep(wrapper: ReturnType<typeof mount>) {
  await findButtonByText(wrapper, 'OpenAI').trigger('click')
  await flushPromises()
  await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
  await flushPromises()
}

async function advanceOpenAILoginEmailOtpStep(wrapper: ReturnType<typeof mount>) {
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  await flushPromises()
  await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
  await flushPromises()
}

interface CreateAccountModalSetupState {
  openaiOAuth: {
    sessionId: { value: string }
  }
}

async function createManualOpenAIOAuthAccount(name: string, tokenInfo: { email?: string }) {
  openAIExchangeAuthCodeMock.mockResolvedValueOnce(tokenInfo)
  const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowManualStub })

  await findButtonByText(wrapper, 'OpenAI').trigger('click')
  await flushPromises()
  if (name) {
    await wrapper.get('[data-tour="account-form-name"]').setValue(name)
  }
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  await flushPromises()

  const setupState = (wrapper.vm as unknown as { $: { setupState: CreateAccountModalSetupState } }).$.setupState
  setupState.openaiOAuth.sessionId.value = 'oauth-session-id'

  await wrapper.get('[data-testid="exchange-manual-code"]').trigger('click')
  await flushPromises()
  return wrapper
}

describe('OpenAIOAuthDefaultsFields', () => {
  it('keeps passthrough, WS mode and Codex-only fields visible by default', () => {
    const wrapper = mountOpenAIOAuthDefaultsFields()

    expect(wrapper.text()).toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).toContain('admin.accounts.openai.codexCLIOnly')
  })

  it('can hide passthrough, WS mode and Codex-only fields independently', () => {
    const wrapper = mountOpenAIOAuthDefaultsFields({
      showPassthrough: false,
      showWsMode: false,
      showCodexOnly: false
    })

    expect(wrapper.text()).not.toContain('admin.accounts.openai.oauthPassthrough')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.codexCLIOnly')
  })

  it('默认不渲染 OpenAI images backend toggle，避免公共链接表单出现死控件', () => {
    const wrapper = mountOpenAIOAuthDefaultsFields()

    expect(wrapper.text()).not.toContain('admin.accounts.openai.imagesBackend')
    expect(wrapper.find('[aria-label="admin.accounts.openai.imagesBackend"]').exists()).toBe(false)
  })

  it('uses the configured OpenAI OAuth model list instead of the full OpenAI catalog', () => {
    const wrapper = mountOpenAIOAuthDefaultsFields({
      availableModels: ['gpt-local-free', 'gpt-local-paid']
    })

    expect(wrapper.get('[data-testid="openai-oauth-fields-available-models"]').text()).toBe(
      'gpt-local-free,gpt-local-paid'
    )
  })
})

describe('OpenAI Web account type labels', () => {
  it('uses Web and Platform Oauth in both English and Chinese', () => {
    expect(enAccounts.accounts.openaiLogin.webTitle).toBe('Web')
    expect(enAccounts.accounts.openaiLogin.webDesc).toBe('Platform Oauth')
    expect(zhAccounts.accounts.openaiLogin.webTitle).toBe('Web')
    expect(zhAccounts.accounts.openaiLogin.webDesc).toBe('Platform Oauth')
  })

  it.each([['en', enAccounts], ['zh', zhAccounts]] as const)('uses consistent OAuth client names in %s', (_locale, messages) => {
    expect(messages.accounts.openaiLogin.oauthClient).toMatchObject({
      excel: 'Excel App',
      platform: 'OpenAI Platform',
      chatgpt: 'ChatGPT Web'
    })
    expect(messages.accounts.excelShadow).toBe('Excel')
  })
})

describe('CreateAccountModal', () => {
  afterEach(() => {
    for (const mock of [createAccountMock, importCodexSessionMock]) {
      for (const [payload] of mock.mock.calls) {
        expect(payload.extra ?? {}).not.toHaveProperty('intelligence_detection_lm_detector_config')
      }
    }
  })

  beforeEach(() => {
    createAccountMock.mockReset()
    updateAccountMock.mockReset()
    cancelSIWCDraftMock.mockReset().mockResolvedValue(undefined)
    showErrorMock.mockReset()
    showSuccessMock.mockReset()
    updateAccountMock.mockResolvedValue({ id: 1 })
    checkMixedChannelRiskMock.mockReset()
    getWebSearchEmulationConfigMock.mockReset()
    getSettingsMock.mockReset()
    getOpenAISettingsMock.mockReset()
    listTLSFingerprintProfilesMock.mockReset()
    openAIValidateRefreshTokenMock.mockReset()
    openAIBuildCredentialsMock.mockReset()
    openAIBuildExtraInfoMock.mockReset()
    openAIGenerateAuthUrlMock.mockReset()
    openAIExchangeAuthCodeMock.mockReset()
    openAIGenerateWebAuthUrlMock.mockReset()
    openAIExchangeWebAuthCodeMock.mockReset()
    openAIResetStateMock.mockReset()
    openAIOAuthState.authUrl.value = ''
    openAIOAuthState.sessionId.value = ''
    openAIOAuthState.oauthState.value = ''
    openAIOAuthState.loading.value = false
    openAIOAuthState.error.value = ''
    openAIResetStateMock.mockImplementation(() => {
      openAIOAuthState.authUrl.value = ''
      openAIOAuthState.sessionId.value = ''
      openAIOAuthState.oauthState.value = ''
      openAIOAuthState.loading.value = false
      openAIOAuthState.error.value = ''
    })
    importCodexSessionMock.mockReset()
    openAILoginStartMock.mockReset()
    openAILoginCompleteMock.mockReset()
    openAILoginCreateMock.mockReset()
    listMailProvidersMock.mockReset()
    listMailboxesMock.mockReset()

    createAccountMock.mockResolvedValue({ id: 1 })
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    getWebSearchEmulationConfigMock.mockResolvedValue({ enabled: false, providers: [] })
    getSettingsMock.mockResolvedValue({})
    getOpenAISettingsMock.mockResolvedValue({
      openai_free_model_ids: [],
      openai_paid_model_ids: []
    })
    listTLSFingerprintProfilesMock.mockResolvedValue([])
    openAIValidateRefreshTokenMock.mockResolvedValue({ email: 'oauth@example.com' })
    openAIBuildCredentialsMock.mockReturnValue({ refresh_token: 'rt-test' })
    openAIBuildExtraInfoMock.mockReturnValue({})
    openAIGenerateAuthUrlMock.mockResolvedValue(true)
    openAIExchangeAuthCodeMock.mockResolvedValue({ email: 'oauth@example.com' })
    openAIGenerateWebAuthUrlMock.mockResolvedValue(true)
    openAIExchangeWebAuthCodeMock.mockResolvedValue({ id: 99, name: 'OpenAI Web' })
    importCodexSessionMock.mockResolvedValue({ total: 1, created: 1, updated: 0, skipped: 0, failed: 0 })
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' }
    ])
    listMailboxesMock.mockResolvedValue([
      { id: 10, provider_id: 1, email: 'login@example.com', mailbox: 'login', status: 'active', created_at: '', updated_at: '' }
    ])
    localStorage.clear()
    openAILoginStartMock.mockResolvedValue({
      login_session_id: 'login-session-1',
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      expires_at: '2026-05-02T12:00:00Z',
      status: 'pending'
    })
    openAILoginCompleteMock.mockResolvedValue({ id: 99 })
    openAILoginCreateMock.mockResolvedValue({ id: 99 })
  })

  it('authorizes an SIWC configuration copy with its own draft and clears it before a normal create', async () => {
    const copy = { name: 'Copied SIWC', notes: 'copied notes', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc', access_token: 'synthetic-source-token' }, proxy_id: 7, proxy_pool_config: { count: 2, concurrency: 3 }, concurrency: 8, load_factor: 4, priority: 6, rate_multiplier: 0, group_ids: [9], expires_at: 1800000123, auto_pause_on_expired: false }
    createAccountMock.mockImplementationOnce(async payload => ({ id: 41, ...payload }))
    const wrapper = mountModal({ siwcCopyConfig: copy, proxies: [{ id: 7, name: 'Pool', protocol: 'pool' }] }, { OpenAISiwcAuthorizationPanel: true })
    await flushPromises()
    expect((wrapper.vm as any).$.setupState.accountCategory).toBe('siwc')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledWith(expect.objectContaining({ ...copy, credentials: { oauth_flow: 'siwc' }, schedulable: false, siwc_draft_token: expect.stringMatching(/^[a-f0-9]{64}$/) }))
    expect(wrapper.emitted('created')).toBeUndefined()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    panel.vm.$emit('authorized', authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'new@example.invalid' } }))
    await flushPromises()
    expect(wrapper.emitted('created')).toHaveLength(1)
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect(cancelSIWCDraftMock).not.toHaveBeenCalled()
    expect(copy.credentials.access_token).toBe('synthetic-source-token')
    await wrapper.setProps({ show: false, siwcCopyConfig: null })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    expect(state.form.name).toBe('')
    expect(state.form.platform).toBe('anthropic')
    expect(state.form.proxy_id).toBeNull()
    expect(state.form.group_ids).toEqual([])
    wrapper.unmount()
  })

  it('keeps an unauthenticated SIWC draft out of the created-account result', async () => {
    const wrapper = await openSIWCDraft()
    expect(wrapper.emitted('created')).toBeUndefined()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    panel.vm.$emit('updated', { ...panel.props('account'), credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'scope_insufficient' } })
    await flushPromises()
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
    wrapper.unmount()
  })

  it.each(['close', 'hide', 'unmount', 'provider'])('cancels only its own unauthenticated SIWC draft on %s', async action => {
    const wrapper = await openSIWCDraft()
    const token = createAccountMock.mock.calls[0][0].siwc_draft_token
    if (action === 'close') (wrapper.vm as any).$.setupState.handleClose()
    else if (action === 'hide') await wrapper.setProps({ show: false })
    else if (action === 'provider') (wrapper.vm as any).$.setupState.form.platform = 'anthropic'
    else wrapper.unmount()
    await flushPromises()
    expect(cancelSIWCDraftMock).toHaveBeenCalledWith(41, expect.stringMatching(/^[a-f0-9]{64}$/))
    expect(cancelSIWCDraftMock).toHaveBeenCalledWith(41, token)
    expect(wrapper.emitted('created')).toBeUndefined()
    if (action !== 'unmount') wrapper.unmount()
    expect(cancelSIWCDraftMock).toHaveBeenCalledTimes(1)
  })

  it('rejects an authorized event without the authoritative SIWC eligibility result', async () => {
    const wrapper = await openSIWCDraft('My account')
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    panel.vm.$emit('authorized', { ...panel.props('account'), credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized', access_token: 'synthetic' } })
    await flushPromises()
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
    wrapper.unmount()
  })

  it.each(['missing flow', 'different provider', 'different draft ID'])('ignores a completion for %s', async scenario => {
    const wrapper = await openSIWCDraft('My account')
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc' } })
    if (scenario === 'missing flow') delete (result.credentials as Record<string, unknown>).oauth_flow
    if (scenario === 'different provider') result.platform = 'anthropic'
    if (scenario === 'different draft ID') result.id = 99
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount.id).toBe(41)
    wrapper.unmount()
    expect(cancelSIWCDraftMock).toHaveBeenCalledWith(41, createAccountMock.mock.calls[0][0].siwc_draft_token)
  })

  it('creates a disabled SIWC draft before authorization and reuses it after going back', async () => {
    const draft = { id: 41, name: 'SIWC draft', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' }, schedulable: false, proxy_id: 7 }
    createAccountMock.mockResolvedValue(draft)
    updateAccountMock.mockImplementationOnce(async (_id, payload) => ({ ...draft, ...payload }))
    const proxies = [{ id: 9, name: 'Authorization proxy', protocol: 'direct' }]
    const wrapper = mountModal({ proxies }, { OpenAISiwcAuthorizationPanel: true })
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-siwc-type-option"]').trigger('click')
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    state.form.name = 'SIWC draft'
    state.form.proxy_id = 7
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0][0]).toMatchObject({ platform: 'openai', type: 'oauth', schedulable: false, credentials: { oauth_flow: 'siwc' }, proxy_id: 7 })
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('account')).toEqual(draft)
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('proxies')).toEqual(proxies)
    await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    state.form.proxy_id = 9
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock).toHaveBeenCalledWith(41, expect.objectContaining({ proxy_id: 9 }))
    expect(updateAccountMock).toHaveBeenCalledWith(41, expect.not.objectContaining({ credentials: expect.anything() }))
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('account').proxy_id).toBe(9)
    wrapper.unmount()
  })

  it('creates an SIWC draft with the OAuth fallback when the account name is empty', async () => {
    const wrapper = await openSIWCDraft()
    expect(createAccountMock).toHaveBeenCalledWith(expect.objectContaining({ name: 'OpenAI OAuth Account', credentials: { oauth_flow: 'siwc' } }))
    expect((wrapper.vm as any).$.setupState.form.name).toBe('')
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('account').name).toBe('OpenAI OAuth Account')
    wrapper.unmount()
  })

  it.each(['authorized', 'scope_insufficient'])('saves the claims email as the SIWC name for %s before completing authorization', async status => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = { ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'claims@example.invalid', siwc_authorization_status: status }, openai_siwc_eligibility: { version: 1, eligible: status === 'authorized', credential_epoch: 'synthetic-epoch' } }
    let resolve!: (value: unknown) => void
    updateAccountMock.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    panel.vm.$emit('updated', result)
    if (status === 'authorized') panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock).toHaveBeenCalledWith(41, { name: 'claims@example.invalid' })
    expect(wrapper.emitted('close')).toBeUndefined()
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount.credentials.email).toBe('claims@example.invalid')
    resolve({ ...result, name: 'claims@example.invalid' })
    await flushPromises()
    expect((wrapper.vm as any).$.setupState.form.name).toBe('claims@example.invalid')
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount.name).toBe('claims@example.invalid')
    expect(wrapper.emitted('close')?.length ?? 0).toBe(status === 'authorized' ? 1 : 0)
    expect(wrapper.emitted('created')?.length ?? 0).toBe(status === 'authorized' ? 1 : 0)
    wrapper.unmount()
  })

  it('preserves an explicitly entered SIWC name after claims arrive', async () => {
    const wrapper = await openSIWCDraft('My SIWC account')
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'claims@example.invalid' } })
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect((wrapper.vm as any).$.setupState.form.name).toBe('My SIWC account')
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps the SIWC fallback when claims email is absent despite other email fields', async () => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', client_email: 'other@example.invalid' }, extra: { email: 'extra@example.invalid', client_email: 'extra-client@example.invalid' } })
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount.name).toBe('OpenAI OAuth Account')
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps the SIWC fallback when returning to a draft with only other email fields', async () => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = { ...panel.props('account'), credentials: { oauth_flow: 'siwc', client_email: 'other@example.invalid' }, extra: { email: 'extra@example.invalid' } }
    panel.vm.$emit('updated', result)
    await flushPromises()
    expect(updateAccountMock).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    updateAccountMock.mockResolvedValueOnce(result)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledWith(41, expect.objectContaining({ name: 'OpenAI OAuth Account' }))
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('saves an explicit SIWC name after the pending automatic name write settles', async () => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'claims@example.invalid' } })
    let resolveAutomatic!: (value: unknown) => void
    let resolveExplicit!: (value: unknown) => void
    updateAccountMock.mockImplementationOnce(() => new Promise(done => { resolveAutomatic = done }))
      .mockImplementationOnce(() => new Promise(done => { resolveExplicit = done }))
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    await wrapper.get('[data-tour="account-form-name"]').setValue('My explicit name')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect((wrapper.vm as any).$.setupState.submitting).toBe(true)

    resolveAutomatic({ ...result, name: 'claims@example.invalid' })
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(2)
    expect(updateAccountMock).toHaveBeenLastCalledWith(41, expect.objectContaining({ name: 'My explicit name' }))
    expect((wrapper.vm as any).$.setupState.form.name).toBe('My explicit name')
    expect(wrapper.emitted('close')).toBeUndefined()
    resolveExplicit({ ...result, name: 'My explicit name' })
    await flushPromises()
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount.name).toBe('My explicit name')
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('drops a draft update waiting for its automatic name write after the modal is reopened', async () => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'old@example.invalid' } })
    let resolve!: (value: unknown) => void
    updateAccountMock.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    panel.vm.$emit('updated', result)
    await flushPromises()
    await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    await wrapper.get('[data-tour="account-form-name"]').setValue('Old explicit name')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await wrapper.get('[data-tour="account-form-name"]').setValue('Current draft')
    resolve({ ...result, name: 'old@example.invalid' })
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect((wrapper.vm as any).$.setupState.form.name).toBe('Current draft')
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount).toBeNull()
    expect(wrapper.emitted('close')).toBeUndefined()
    wrapper.unmount()
  })

  it('preserves a completed SIWC account when closing after its automatic name save fails', async () => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'claims@example.invalid' } })
    updateAccountMock.mockRejectedValueOnce({ message: 'synthetic name update failure' })
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(wrapper.emitted('created')).toBeUndefined()
    ;(wrapper.vm as any).$.setupState.handleClose()
    await flushPromises()
    expect(wrapper.emitted('created')).toHaveLength(1)
    expect(cancelSIWCDraftMock).not.toHaveBeenCalled()
    wrapper.unmount()
    expect(cancelSIWCDraftMock).not.toHaveBeenCalled()
  })

  it('retains authorized credentials after a name save failure and reuses the draft for a manual name', async () => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: `${'x'.repeat(100)}@example.invalid`, access_token: 'synthetic-authorized', siwc_authorization_status: 'authorized' } })
    updateAccountMock.mockRejectedValueOnce({ message: 'Name exceeds 100 characters' })
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.accountName: Name exceeds 100 characters')
    expect(wrapper.emitted('close')).toBeUndefined()
    expect((wrapper.vm as any).$.setupState.siwcPendingAccount.credentials).toEqual(result.credentials)
    expect(createAccountMock).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    await wrapper.get('[data-tour="account-form-name"]').setValue('Short account name')
    updateAccountMock.mockResolvedValueOnce({ ...result, name: 'Short account name' })
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenLastCalledWith(41, expect.objectContaining({ name: 'Short account name' }))
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const retriedPanel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    retriedPanel.vm.$emit('updated', { ...result, name: 'Short account name' })
    retriedPanel.vm.$emit('authorized', { ...result, name: 'Short account name' })
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(2)
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it.each(['back', 'reopen'])('ignores a stale SIWC name save after %s', async action => {
    const wrapper = await openSIWCDraft()
    const panel = wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    const result = authorizedSIWC({ ...panel.props('account'), credentials: { oauth_flow: 'siwc', email: 'old@example.invalid' } })
    let resolve!: (value: unknown) => void
    updateAccountMock.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    panel.vm.$emit('updated', result)
    panel.vm.$emit('authorized', result)
    await flushPromises()
    if (action === 'back') {
      await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    } else {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
    }
    await wrapper.get('[data-tour="account-form-name"]').setValue('Current draft name')
    resolve({ ...result, name: 'old@example.invalid' })
    await flushPromises()
    expect((wrapper.vm as any).$.setupState.form.name).toBe('Current draft name')
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(showSuccessMock).not.toHaveBeenCalledWith('admin.accounts.siwc.authorizationComplete')
    wrapper.unmount()
  })

  it.each(['close', 'unmount'])('cleans up a late SIWC creation response after %s', async action => {
    let resolve!: (account: unknown) => void
    createAccountMock.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const wrapper = mountModal({}, { OpenAISiwcAuthorizationPanel: true })
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-siwc-type-option"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    if (action === 'close') (wrapper.vm as any).$.setupState.handleClose()
    else wrapper.unmount()
    resolve({ id: 41, platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } })
    await flushPromises()
    expect(cancelSIWCDraftMock).toHaveBeenCalledWith(41, createAccountMock.mock.calls[0][0].siwc_draft_token)
    expect(wrapper.emitted('created')).toBeUndefined()
    if (action === 'close') wrapper.unmount()
    expect(cancelSIWCDraftMock).toHaveBeenCalledTimes(1)
  })

  it.each([true, false].flatMap(oldFirst => [true, false].map(sameId => ({ oldFirst, sameId }))))('isolates stale SIWC draft responses after reopening (old first: $oldFirst, same ID: $sameId)', async ({ oldFirst, sameId }) => {
    let resolveOld!: (account: unknown) => void
    let resolveNew!: (account: unknown) => void
    createAccountMock.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
      .mockImplementationOnce(() => new Promise(resolve => { resolveNew = resolve }))
    const wrapper = mountModal({}, { OpenAISiwcAuthorizationPanel: true })
    const state = (wrapper.vm as any).$.setupState
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-siwc-type-option"]').trigger('click')
    state.form.name = 'Old draft'
    await wrapper.get('form').trigger('submit')
    expect(state.submitting).toBe(true)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(state.submitting).toBe(false)
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-siwc-type-option"]').trigger('click')
    state.form.name = 'New draft'
    await wrapper.get('form').trigger('submit')
    const oldDraft = { id: 41, platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } }
    const newDraft = { id: sameId ? 41 : 42, platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } }
    if (oldFirst) {
      resolveOld(oldDraft)
      await flushPromises()
      expect(state.siwcPendingAccount).toBeNull()
      expect(state.step).toBe(1)
      expect(state.submitting).toBe(true)
      resolveNew(newDraft)
    } else {
      resolveNew(newDraft)
      await flushPromises()
      resolveOld(oldDraft)
    }
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(2)
    expect(state.siwcPendingAccount).toEqual(newDraft)
    expect(state.step).toBe(2)
    expect(state.submitting).toBe(false)
    const oldToken = createAccountMock.mock.calls[0][0].siwc_draft_token
    const newToken = createAccountMock.mock.calls[1][0].siwc_draft_token
    expect(oldToken).not.toBe(newToken)
    expect(cancelSIWCDraftMock).toHaveBeenCalledTimes(1)
    expect(cancelSIWCDraftMock).toHaveBeenCalledWith(41, oldToken)
    expect(wrapper.emitted('created')).toBeUndefined()
    wrapper.unmount()
    expect(cancelSIWCDraftMock).toHaveBeenLastCalledWith(newDraft.id, newToken)
  })

  it('creates Adobe Firefly with only login credentials and clears Cookie when leaving login mode', async () => {
    const wrapper = mountModal()
    expect(wrapper.find('[data-testid="firefly-auth-fields"]').exists()).toBe(false)
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-firefly-type-option"]').trigger('click')
    await flushPromises()
    const authModeGrid = wrapper.get('[data-testid="firefly-auth-fields"] .grid')
    expect(authModeGrid.classes()).toEqual(expect.arrayContaining(['grid-cols-1', 'sm:grid-cols-2']))
    expect(authModeGrid.classes()).not.toContain('xl:grid-cols-4')
    expect(authModeGrid.findAll('button')).toHaveLength(2)
    expect(authModeGrid.get('[data-testid="firefly-auth-adobe"]').exists()).toBe(true)
    for (const mode of ['adobe', 'anonymous'] as const) {
      const description = authModeGrid.get(`[data-testid="firefly-auth-${mode}"] .text-xs`)
      expect(description.text()).toBe(`admin.accounts.firefly.${mode}Desc`)
      expect(description.classes()).toEqual(expect.arrayContaining(['text-gray-500', 'dark:text-gray-400']))
      expect(enAccounts.accounts.firefly[`${mode}Desc`]).toBeTruthy()
      expect(zhAccounts.accounts.firefly[`${mode}Desc`]).toBeTruthy()
    }
    expect(authModeGrid.get('[data-testid="firefly-auth-anonymous"]').attributes('aria-pressed')).toBe('true')
    await wrapper.get('[data-testid="firefly-anonymous-credential-count"]').setValue(-1)
    await wrapper.get('[data-testid="firefly-auth-adobe"]').trigger('click')
    expect(wrapper.find('[data-testid="firefly-anonymous-credential-count"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-account-scheduling-threshold"]').exists()).toBe(false)
    await wrapper.get('[data-testid="firefly-cookie"]').setValue('ims=test')
    await wrapper.get('[data-testid="firefly-auth-anonymous"]').trigger('click')
    await wrapper.get('[data-testid="firefly-auth-adobe"]').trigger('click')
    expect((wrapper.get('[data-testid="firefly-cookie"]').element as HTMLTextAreaElement).value).toBe('')
    await wrapper.get('[data-testid="firefly-cookie"]').setValue('ims=valid')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Adobe')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({ platform: 'openai', type: 'firefly' })
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toEqual({ auth_mode: 'adobe', cookie_header: 'ims=valid' })
    wrapper.unmount()
  })

  it('creates Firefly anonymously by default without login credentials', async () => {
    const wrapper = mountModal()
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-firefly-type-option"]').trigger('click')
    expect(wrapper.find('[data-testid="create-account-scheduling-threshold"]').exists()).toBe(false)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Anonymous')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toEqual({ auth_mode: 'anonymous', anonymous_credential_count: 8 })
    wrapper.unmount()
  })

  it('retains Cookie on a failed create and clears it on type switch and close', async () => {
    createAccountMock.mockRejectedValueOnce({ response: { data: { message: 'Invalid Cookie' } } })
    const wrapper = mountModal()
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-firefly-type-option"]').trigger('click')
    await wrapper.get('[data-testid="firefly-auth-adobe"]').trigger('click')
    await wrapper.get('[data-testid="firefly-cookie"]').setValue('ims=invalid')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Adobe')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect((wrapper.get('[data-testid="firefly-cookie"]').element as HTMLTextAreaElement).value).toBe('ims=invalid')
    await findButtonByText(wrapper, 'API Key').trigger('click')
    expect(wrapper.find('[data-testid="firefly-auth-fields"]').exists()).toBe(false)
    await wrapper.get('[data-testid="openai-firefly-type-option"]').trigger('click')
    expect((wrapper.get('[data-testid="firefly-cookie"]').element as HTMLTextAreaElement).value).toBe('')
    await wrapper.get('[data-testid="firefly-cookie"]').setValue('ims=close')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-firefly-type-option"]').trigger('click')
    await wrapper.get('[data-testid="firefly-auth-adobe"]').trigger('click')
    expect((wrapper.get('[data-testid="firefly-cookie"]').element as HTMLTextAreaElement).value).toBe('')
    wrapper.unmount()
  })

  it.each(['oauth', 'web'])('uses the matching normalized catalog for OpenAI %s availability and automatic whitelist', async (accountType) => {
    let resolveOpenAISettings!: (settings: Record<string, unknown>) => void
    getOpenAISettingsMock.mockImplementationOnce(
      () => new Promise(resolve => { resolveOpenAISettings = resolve })
    )
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()

    if (accountType === 'web') {
      await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    }

    expect(wrapper.get('[data-testid="openai-oauth-defaults-available-models"]').text()).toBe('')
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe('')
    resolveOpenAISettings({
      openai_free_model_ids: ['free-only-model', 'shared-model'],
      openai_paid_model_ids: [' paid-model-a ', '', 'paid-model-b', 'paid-model-a', ' shared-model '],
      openai_web_image_model_ids: [' image-alias ', 'gpt-image-2', '', 'image-alias']
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-oauth-defaults-available-models"]').text()).toBe(
      accountType === 'web' ? 'image-alias,gpt-image-2' : 'paid-model-a,paid-model-b,shared-model'
    )
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe(
      accountType === 'web' ? 'image-alias,gpt-image-2' : 'paid-model-a,paid-model-b,shared-model'
    )
  })

  it.each(['oauth', 'web'])('preserves a manually changed OpenAI %s whitelist when settings load later', async (accountType) => {
    let resolveOpenAISettings!: (settings: Record<string, unknown>) => void
    getOpenAISettingsMock.mockImplementationOnce(
      () => new Promise(resolve => { resolveOpenAISettings = resolve })
    )
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()

    if (accountType === 'web') {
      await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    }
    wrapper.findComponent({ name: 'OpenAIOAuthDefaultsFields' }).vm.$emit(
      'update:allowedModels',
      ['user-selected-model']
    )
    await flushPromises()

    resolveOpenAISettings({
      openai_free_model_ids: ['free-only-model'],
      openai_paid_model_ids: ['paid-model-a', 'paid-model-b'],
      openai_web_image_model_ids: ['image-alias']
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-oauth-defaults-available-models"]').text()).toBe(
      accountType === 'web' ? 'image-alias' : 'paid-model-a,paid-model-b'
    )
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe(
      'user-selected-model'
    )
  })

  it.each(['empty', 'failure'])('keeps manual models when the backend catalog is %s', async (result) => {
    let resolveSettings!: (settings: Record<string, unknown>) => void
    let rejectSettings!: (error: Error) => void
    getOpenAISettingsMock.mockImplementationOnce(() => new Promise((resolve, reject) => {
      resolveSettings = resolve
      rejectSettings = reject
    }))
    const wrapper = mountModal()
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    wrapper.findComponent({ name: 'OpenAIOAuthDefaultsFields' }).vm.$emit('update:allowedModels', ['manual-model'])
    await flushPromises()
    if (result === 'failure') rejectSettings(new Error('catalog unavailable'))
    else resolveSettings({ openai_free_model_ids: ['free-only'], openai_paid_model_ids: [] })
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-oauth-defaults-available-models"]').text()).toBe('')
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe('manual-model')
    wrapper.unmount()
  })

  it('switches the automatic whitelist between OAuth and Web image catalogs', async () => {
    getOpenAISettingsMock.mockResolvedValueOnce({
      openai_free_model_ids: ['free-model'],
      openai_paid_model_ids: ['paid-model'],
      openai_web_image_model_ids: ['image-alias']
    })
    const wrapper = mountModal()
    await flushPromises()
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe('image-alias')
    await findButtonByText(wrapper, 'OAuth').trigger('click')
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe('paid-model')
    wrapper.unmount()
  })

  it('preserves an explicitly cleared whitelist through late settings and type changes', async () => {
    let resolveSettings!: (settings: Record<string, unknown>) => void
    getOpenAISettingsMock.mockImplementationOnce(() => new Promise(resolve => { resolveSettings = resolve }))
    const wrapper = mountModal()
    await selectOpenAILoginFirstStep(wrapper)
    wrapper.getComponent({ name: 'OpenAIOAuthDefaultsFields' }).vm.$emit('update:allowedModels', [])
    await flushPromises()
    resolveSettings({ openai_paid_model_ids: ['paid-model'], openai_web_image_model_ids: ['image-alias'] })
    await flushPromises()
    await findButtonByText(wrapper, 'OAuth').trigger('click')
    await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe('')
    wrapper.unmount()
  })

  it('keeps manual mapping while late settings populate the Web catalog', async () => {
    let resolveSettings!: (settings: Record<string, unknown>) => void
    getOpenAISettingsMock.mockImplementationOnce(() => new Promise(resolve => { resolveSettings = resolve }))
    const wrapper = mountModal()
    await selectOpenAILoginFirstStep(wrapper)
    const fields = wrapper.getComponent({ name: 'OpenAIOAuthDefaultsFields' })
    fields.vm.$emit('update:modelRestrictionMode', 'mapping')
    fields.vm.$emit('update:modelMappings', [{ from: 'custom-image', to: 'image-alias' }])
    await flushPromises()
    resolveSettings({ openai_paid_model_ids: ['paid-model'], openai_web_image_model_ids: ['image-alias'] })
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    expect(state.modelMappings).toEqual([{ from: 'custom-image', to: 'image-alias' }])
    expect(state.allowedModels).toEqual([])
    wrapper.unmount()
  })

  it('lets mixed Web auth.json entries use their own default catalogs', async () => {
    getOpenAISettingsMock.mockResolvedValueOnce({ openai_paid_model_ids: ['paid-model'], openai_web_image_model_ids: ['image-alias'] })
    const wrapper = mountModal()
    await selectOpenAILoginFirstStep(wrapper)
    expect(wrapper.get('[data-testid="openai-oauth-defaults-allowed-models"]').text()).toBe('image-alias')
    const content = JSON.stringify([{ access_token: 'web-token' }, { auth_mode: 'AgentIdentity', access_token: 'agent-token' }])
    await (wrapper.vm as any).$.setupState.handleOpenAIImportCodexSession(content)
    expect(importCodexSessionMock).toHaveBeenCalledWith(expect.objectContaining({ type: 'web', content }))
    expect(importCodexSessionMock.mock.calls[0]?.[0]?.credential_extras?.model_mapping).toBeUndefined()
    wrapper.unmount()
  })

  it('includes only explicitly configured mapping in shared Web import extras', async () => {
    getOpenAISettingsMock.mockResolvedValueOnce({ openai_paid_model_ids: ['paid-model'], openai_web_image_model_ids: ['image-alias'] })
    const wrapper = mountModal()
    await selectOpenAILoginFirstStep(wrapper)
    const fields = wrapper.getComponent({ name: 'OpenAIOAuthDefaultsFields' })
    fields.vm.$emit('update:modelRestrictionMode', 'mapping')
    fields.vm.$emit('update:modelMappings', [{ from: 'custom-image', to: 'image-alias' }])
    await flushPromises()
    await (wrapper.vm as any).$.setupState.handleOpenAIImportCodexSession('{"access_token":"web-token"}')
    expect(importCodexSessionMock.mock.calls[0]?.[0]?.credential_extras?.model_mapping).toEqual({ 'custom-image': 'image-alias' })
    wrapper.unmount()
  })

  it('hides passthrough, WS mode and Codex-only only while creating OpenAI Web accounts', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()

    let defaultsFields = wrapper.get('[data-testid="openai-oauth-defaults-fields"]')
    expect(defaultsFields.attributes('data-show-passthrough')).toBe('true')
    expect(defaultsFields.attributes('data-show-ws-mode')).toBe('true')
    expect(defaultsFields.attributes('data-show-codex-only')).toBe('true')

    await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    await flushPromises()

    defaultsFields = wrapper.get('[data-testid="openai-oauth-defaults-fields"]')
    expect(defaultsFields.attributes('data-show-passthrough')).toBe('false')
    expect(defaultsFields.attributes('data-show-ws-mode')).toBe('false')
    expect(defaultsFields.attributes('data-show-codex-only')).toBe('false')
  })

  it('shows header override for OpenAI OAuth and API Key creation', async () => {
    const wrapper = mountModal()
    await flushPromises()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.headerOverride.title')

    await findButtonByText(wrapper, 'API Key').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.headerOverride.title')

    await wrapper.get('[data-tour="account-form-name"]').setValue('OpenAI API Key')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-test')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      platform: 'openai',
      type: 'apikey'
    })
  })

  it('does not submit header override fields for OpenAI OAuth creation', async () => {
    const wrapper = mountModal()
    await flushPromises()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('[data-tour="account-form-name"]').setValue('OpenAI OAuth')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).not.toHaveBeenCalled()
    expect(wrapper.find('o-auth-authorization-flow-stub').exists()).toBe(true)
    expect(wrapper.html()).not.toContain('header_override_enabled')
    expect(wrapper.html()).not.toContain('header_overrides')
  })

  it('renders the expired auto-pause scheduling control only once in the create form', async () => {
    const wrapper = mountModal({}, { AccountRuntimeSettingsFields: false, ProxySelector: true })
    await flushPromises()

    const labels = wrapper
      .findAll('label')
      .filter((label) => label.text().trim() === 'admin.accounts.autoPauseOnExpired')
    expect(labels).toHaveLength(1)
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await findButtonByText(wrapper, 'API Key').trigger('click')
    const runtime = wrapper.getComponent({ name: 'AccountRuntimeSettingsFields' })
    expect(runtime.props('autoPauseOnExpired')).toBe(true)
    const pauseLabel = wrapper.findAll('label').find(label => label.text() === 'admin.accounts.autoPauseOnExpired')!
    const pauseButton = pauseLabel.element.parentElement!.parentElement!.querySelector('button')!
    pauseButton.click()
    await flushPromises()
    expect(runtime.props('autoPauseOnExpired')).toBe(false)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Expiry scheduling')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledOnce()
    expect(createAccountMock.mock.calls[0][0].auto_pause_on_expired).toBe(false)
    wrapper.unmount()
  })

  it('shows Kiro platform option and keeps OAuth credentials off the first step', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'Kiro').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="kiro-platform-option"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-account-fields"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-token-import-panel"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('admin.accounts.kiro.createOAuthNextHint')
  })

  it('moves Kiro OAuth authorization to the second step and can return to the first step', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'Kiro').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kiro OAuth')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="kiro-account-fields"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-refresh-token-auth"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-token-import-panel"]').exists()).toBe(false)

    await wrapper.get('[data-testid="account-oauth-step-back"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('form#create-account-form').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(false)

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="kiro-oauth-panel"]').trigger('click')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      name: 'Kiro OAuth',
      platform: 'kiro',
      type: 'oauth',
      credentials: {
        access_token: 'kiro-access-token',
        refresh_token: 'kiro-refresh-token'
      }
    })
  })

  it('does not render a top-level Kiro auth method selector in the second step', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'Kiro').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kiro OAuth')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.find('[data-testid="kiro-step-auth-method-oauth"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-step-auth-method-token-import"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-token-import-step-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-oauth-panel"]').exists()).toBe(true)
  })

  it('creates Kiro OAuth accounts from the unified second-step Kiro OAuth panel', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'Kiro').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kiro RefreshToken')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.find('[data-testid="kiro-step-auth-method-token-import"]').exists()).toBe(false)
    expect(createAccountMock).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="kiro-refresh-token-auth"]').trigger('click')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      name: 'Kiro RefreshToken',
      platform: 'kiro',
      type: 'oauth',
      credentials: {
        access_token: 'kiro-refresh-access',
        refresh_token: 'kiro-refresh-imported',
        auth_method: 'social'
      }
    })
  })

  it('creates Kiro API Key accounts with api_key credentials only', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'Kiro').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="kiro-api-key-type-option"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="kiro-fill-api-key-fields"]').trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kiro API Key')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload).toMatchObject({
      name: 'Kiro API Key',
      platform: 'kiro',
      type: 'apikey'
    })
    expect(payload?.credentials?.api_key).toBe('kiro-api-key')
    expect(payload?.credentials).not.toHaveProperty('access_token')
    expect(payload?.credentials).not.toHaveProperty('refresh_token')
    expect(payload?.credentials).not.toHaveProperty('expires_at')
    expect(payload?.credentials).not.toHaveProperty('client_id')
    expect(payload?.credentials).not.toHaveProperty('client_secret')
    expect(payload?.credentials).not.toHaveProperty('token_type')
    expect(payload?.credentials).not.toHaveProperty('scope')
    expect(payload?.credentials).not.toHaveProperty('expires_in')
    expect(payload?.credentials).not.toHaveProperty('base_url')
  })

  it('does not keep mailbox-filled OpenAI Login email when switching provider during creation', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    listMailboxesMock.mockImplementation(async (providerId: number) => providerId === 1
      ? [{ id: 10, provider_id: 1, email: 'mailbox-one@example.com', mailbox: 'one', status: 'active', created_at: '', updated_at: '' }]
      : [{ id: 20, provider_id: 2, email: 'mailbox-two@example.com', mailbox: 'two', status: 'active', created_at: '', updated_at: '' }]
    )
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('[data-tour="account-form-name"]').setValue('account@example.com')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await flushPromises()

    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('mailbox')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('mailbox-one@example.com')

    await wrapper.get('[data-testid="openai-email-otp-oauth-provider-select"]').setValue('2')
    await flushPromises()

    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('account@example.com')
  })

  it('keeps manually typed OpenAI Login email when switching provider during creation', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await flushPromises()

    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('manual@example.com')
    await wrapper.get('[data-testid="openai-email-otp-oauth-provider-select"]').setValue('2')
    await flushPromises()

    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('manual@example.com')
  })

  it('extracts the email from a decorated OpenAI Login account name for email OTP', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('[data-tour="account-form-name"]').setValue('azxfe7p4yc@ioy3dg8b.uobv.edu.kg Team')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await flushPromises()

    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('azxfe7p4yc@ioy3dg8b.uobv.edu.kg')
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({
      email: 'azxfe7p4yc@ioy3dg8b.uobv.edu.kg',
      name: 'azxfe7p4yc@ioy3dg8b.uobv.edu.kg Team'
    })
  })

  it.each([',', '----'])('creates an unnamed OpenAI password account from %s-separated credentials using its email', async (separator) => {
    listMailProvidersMock.mockResolvedValue([])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    await wrapper.get('[data-testid="openai-totp-mode"]').setValue('manual')
    await wrapper.get('[data-testid="openai-password-email"]').setValue(`person@example.com${separator}  password  ${separator}JBSWY3DPEHPK3PXP`)
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('person@example.com')
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({ name: 'person@example.com', email: 'person@example.com', password: { password: '  password  ' }, totp_secret: 'JBSWY3DPEHPK3PXP', totp_mode: 'auto' })
  })

  it.each([
    { target: 'web', method: 'email_otp' },
    { target: 'web', method: 'password_totp' },
    { target: 'oauth', method: 'email_otp' },
    { target: 'oauth', method: 'password_totp' }
  ] as const)('carries selected image size tiers into a single $target $method login', async ({ target, method }) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    if (target === 'web') await selectOpenAILoginFirstStep(wrapper)
    else {
      await findButtonByText(wrapper, 'OpenAI').trigger('click')
      await flushPromises()
    }
    await wrapper.get('[data-tour="account-form-name"]').setValue('Image size login')
    await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(false)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    if (method === 'password_totp') {
      await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
      await wrapper.get('[data-testid="openai-password-email"]').setValue('image-size@example.com')
      await wrapper.get('[data-testid="openai-password-input"]').setValue('password')
    } else {
      await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
      await flushPromises()
      await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    }
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe(target === 'web' ? 'create-login' : 'create-oauth')
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload.extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
    const state = (wrapper.vm as any).$.setupState
    state.openAIImageSizeTiers.push('4K')
    expect(state.openAILoginFlowPayload.extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
    wrapper.unmount()
  })

  it.each(['web', 'oauth'])('distinguishes untouched and explicitly unrestricted image size settings for %s login', async (target) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    if (target === 'web') await selectOpenAILoginFirstStep(wrapper)
    else {
      await findButtonByText(wrapper, 'OpenAI').trigger('click')
      await flushPromises()
    }
    const state = (wrapper.vm as any).$.setupState
    const mode = target === 'web' ? 'create-login' : 'create-oauth'
    expect(state.snapshotOpenAILoginCreateSettings(mode)).not.toHaveProperty('extra')
    await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(false)
    expect(state.snapshotOpenAILoginCreateSettings(mode).extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
    await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(true)
    expect(state.snapshotOpenAILoginCreateSettings(mode).extra).toEqual({ openai_image_size_tiers: [] })
    await wrapper.setProps({ show: false })
    expect(state.snapshotOpenAILoginCreateSettings(mode)).not.toHaveProperty('extra')
    wrapper.unmount()
  })

  it.each([OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID])('creates a Web password login without a mail provider using client %s', async (clientId) => {
    listMailProvidersMock.mockResolvedValue([])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Password Web')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toBe('admin.accounts.openaiLogin.createButton')
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(clientId)
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toBe('admin.accounts.openaiLogin.passwordTotp.createButton')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('password@example.com')
    await wrapper.get('[data-testid="openai-password-input"]').setValue('  password  ')
    await wrapper.get('[data-testid="openai-totp-mode"]').setValue('manual')
    expect(wrapper.find('[data-testid="openai-email-otp-oauth-provider-select"]').exists()).toBe(false)
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({ login_method: 'password_totp', email: 'password@example.com', password: { password: '  password  ' }, totp_mode: 'manual', name: 'Password Web' })
    expect(payload.client_id).toBe(clientId)
    expect(payload.mail_provider_id).toBeUndefined()
    expect(wrapper.emitted('batch-login')).toBeUndefined()
  })

  it('starts a single OAuth password login from the default single mode', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-password-mode-single"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('single-oauth@example.com')
    await wrapper.get('[data-testid="openai-password-input"]').setValue(' DemoPassword ')
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('create-oauth')
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({
      login_method: 'password_totp', email: 'single-oauth@example.com', name: 'single-oauth@example.com', password: { password: ' DemoPassword ' }
    })
    expect(wrapper.emitted('batch-login')).toBeUndefined()
    wrapper.unmount()
  })

  it.each(['web', 'oauth'])('switches the %s password form inline and submits batch rows with an isolated settings snapshot', async (target) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    if (target === 'web') await selectOpenAILoginFirstStep(wrapper)
    else {
      await findButtonByText(wrapper, 'OpenAI').trigger('click')
      await flushPromises()
    }
    await wrapper.get('[data-tour="account-form-name"]').setValue(' Shared batch ')
    await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(false)
    const state = (wrapper.vm as any).$.setupState
    state.form.proxy_id = 7
    state.form.concurrency = 13
    state.form.priority = 6
    state.form.group_ids = [21, 22]
    await advanceOpenAILoginEmailOtpStep(wrapper)
    expect(wrapper.find('[data-testid="openai-password-login-mode"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-email-login-mode"]').exists()).toBe(target === 'web')
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('single@example.com')
    await wrapper.get('[data-testid="openai-password-input"]').setValue(' single-password ')
    await wrapper.get('[data-testid="openai-totp-secret"]').setValue('single-secret')
    await wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"] [data-testid="select-oauth-proxy"]').trigger('click')
    if (target === 'web') await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_CHATGPT_CLIENT_ID)
    const tabs = wrapper.get('[data-testid="openai-password-login-mode"]')
    expect(tabs.classes()).toEqual(expect.arrayContaining(['flex', 'w-full']))
    expect(tabs.classes()).not.toContain('inline-flex')
    for (const tab of tabs.findAll('[role="tab"]')) {
      expect(tab.classes()).toEqual(expect.arrayContaining(['flex-1', 'min-w-0', 'text-center']))
    }
    expect(wrapper.get('[data-testid="openai-password-mode-single"]').attributes('aria-selected')).toBe('true')
    expect(tabs.element.nextElementSibling?.querySelector('[data-testid="openai-password-email"]')).toBe(wrapper.get('[data-testid="openai-password-email"]').element)
    const providerLoads = listMailProvidersMock.mock.calls.length
    await wrapper.get('[data-testid="openai-password-mode-batch"]').trigger('click')
    expect(wrapper.find('[data-testid="openai-password-email"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-password-input"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="openai-password-mode-batch"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.findAll('[data-testid="openai-email-otp-oauth-proxy-selector"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    expect(wrapper.emitted('batch-login')).toBeUndefined()
    expect(listMailProvidersMock).toHaveBeenCalledTimes(providerLoads)
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('batch@example.com---- Batch password ----JBSWY3DPEHPK3PXP')
    await wrapper.get('[data-test="bulk-reauth-concurrency-input"]').setValue('8')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toContain('admin.accounts.openaiLogin.batchCreate.start')
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')

    const settings = wrapper.emitted('batch-login')?.[0]?.[0] as OpenAILoginCreateSettings
    expect(settings).toEqual({
      mode: target === 'web' ? 'create-login' : 'create-oauth', name: 'Shared batch',
      mail_provider_id: 1, proxy_id: 7, oauth_proxy_id: 8,
      ...(target === 'web' ? { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID } : {}),
      concurrency: 13, priority: 6, group_ids: [21, 22],
      extra: { openai_image_size_tiers: ['1K', '2K'] }
    })
    for (const field of ['email', 'password', 'totp_secret', 'totp_mode', 'mailbox_id']) {
      expect(settings).not.toHaveProperty(field)
    }
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.find('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(false)
    expect(wrapper.emitted('batch-login')?.[0]?.slice(1)).toEqual([
      [{ line: 1, email: 'batch@example.com', password: ' Batch password ', totp_secret: 'JBSWY3DPEHPK3PXP', totp_mode: 'auto' }],
      8,
      'password_totp'
    ])
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toContain('Batch password')
    await wrapper.get('[data-testid="openai-password-mode-single"]').trigger('click')
    expect(wrapper.find('[data-test="bulk-create-credentials"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="openai-password-input"]').element as HTMLInputElement).value).toBe(' single-password ')
    expect((wrapper.get('[data-testid="openai-totp-secret"]').element as HTMLInputElement).value).toBe('single-secret')
    await wrapper.get('[data-testid="openai-password-mode-batch"]').trigger('click')
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toContain('Batch password')
    expect((wrapper.get('[data-test="bulk-reauth-concurrency-input"]').element as HTMLInputElement).value).toBe('8')
    expect(state.form.name.trim()).toBe('Shared batch')
    state.form.group_ids.push(23)
    state.openAIImageSizeTiers.push('4K')
    expect(settings.group_ids).toEqual([21, 22])
    expect(settings.extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(createAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['inbucket', 'manual'])('submits a Web email batch with %s service and an isolated shared settings snapshot', async (service) => {
    if (service === 'manual') listMailProvidersMock.mockResolvedValue([])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('[data-tour="account-form-name"]').setValue(' Shared email batch ')
    await wrapper.get('[data-testid="openai-image-size-tier-4K"]').setValue(false)
    const state = (wrapper.vm as any).$.setupState
    Object.assign(state.form, { proxy_id: 7, concurrency: 13, priority: 6, group_ids: [21, 22] })
    await advanceOpenAILoginEmailOtpStep(wrapper)
    expect(wrapper.get('[data-testid="openai-email-mode-single"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('single@example.com')
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    expect(wrapper.find('[data-testid="openai-email-otp-oauth-email-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-password-input"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="openai-email-otp-oauth-provider-select"]')).toHaveLength(1)
    expect(wrapper.text()).toContain(`admin.accounts.openaiLogin.batchCreate.${service === 'manual' ? 'emailManualHint' : 'emailProviderHint'}`)
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue(' first@example.com \n\nsecond@example.com')
    await wrapper.get('[data-test="bulk-reauth-concurrency-input"]').setValue('8')
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_CHATGPT_CLIENT_ID)
    await wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"] [data-testid="select-oauth-proxy"]').trigger('click')
    await wrapper.get('[data-testid="openai-email-mode-single"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('single@example.com')
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toContain('batchCreate.emailStart')
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    const [settings, rows, concurrency, method] = wrapper.emitted('batch-login')![0]!
    expect(settings).toEqual({
      mode: 'create-login', name: 'Shared email batch', ...(service === 'inbucket' ? { mail_provider_id: 1 } : {}),
      proxy_id: 7, oauth_proxy_id: 8, client_id: OPENAI_WEB_CHATGPT_CLIENT_ID, concurrency: 13, priority: 6, group_ids: [21, 22],
      extra: { openai_image_size_tiers: ['1K', '2K'] }
    })
    expect(rows).toEqual([{ line: 1, email: 'first@example.com' }, { line: 3, email: 'second@example.com' }])
    expect([concurrency, method]).toEqual([8, 'email_otp'])
    state.form.group_ids.push(23)
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('changed@example.com')
    expect((settings as OpenAILoginCreateSettings).group_ids).toEqual([21, 22])
    state.openAIImageSizeTiers.push('4K')
    expect((settings as OpenAILoginCreateSettings).extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
    expect(rows).toHaveLength(2)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(createAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['outlook', 'imap'])('revalidates loaded %s mailbox IDs for each Web email batch row', async (type) => {
    const provider = { id: 1, name: type, enabled: true, type, is_default: true, config: {}, created_at: '', updated_at: '' }
    const first = { id: 10, provider_id: 1, email: 'first@example.com', mailbox: 'first', status: 'active', credentials_configured: true, created_at: '', updated_at: '' }
    const second = { ...first, id: 11, email: 'second@example.com' }
    listMailProvidersMock.mockResolvedValue([provider, { ...provider, id: 2, name: 'Other provider' }])
    listMailboxesMock.mockResolvedValue([first, second])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('FIRST@example.com\nsecond@example.com')
    let resolveMailboxes!: (value: unknown[]) => void
    listMailboxesMock.mockImplementationOnce(() => new Promise(resolve => { resolveMailboxes = resolve }))
    await wrapper.get('[data-testid="openai-email-otp-oauth-provider-select"]').setValue('2')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-test="bulk-create-input-error"]').exists()).toBe(false)
    ;(wrapper.vm as any).$.setupState.handleOpenAIBatchLogin()
    expect(wrapper.emitted('batch-login')).toBeUndefined()
    resolveMailboxes([{ ...first, id: 20, provider_id: 2 }, { ...second, id: 21, provider_id: 2 }])
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    expect(wrapper.emitted('batch-login')?.[0]?.slice(1)).toEqual([
      [{ line: 1, email: 'FIRST@example.com', mailbox_id: 20 }, { line: 2, email: 'second@example.com', mailbox_id: 21 }], 5, 'email_otp'
    ])
    expect(wrapper.emitted('batch-login')?.[0]?.[0]).not.toHaveProperty('name')
    wrapper.unmount()
  })

  it.each(['outlook', 'imap'])('reloads pending %s mailboxes after switching from email to password and back', async (type) => {
    listMailProvidersMock.mockResolvedValue([{ id: 1, name: type, enabled: true, type, is_default: true, config: {}, created_at: '', updated_at: '' }])
    const mailbox = { id: 10, provider_id: 1, email: 'ready@example.com', mailbox: 'ready', status: 'active', credentials_configured: true, created_at: '', updated_at: '' }
    const pending: Array<(value: unknown[]) => void> = []
    listMailboxesMock.mockImplementation(() => new Promise(resolve => { pending.push(resolve) }))
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    const requestsBeforeSwitch = pending.length
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    expect(pending.length).toBeGreaterThan(requestsBeforeSwitch)
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('ready@example.com')
    for (const resolve of pending.slice(0, -1)) resolve([{ ...mailbox, id: 99 }])
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-test="bulk-create-input-error"]').exists()).toBe(false)
    pending[pending.length - 1]!([mailbox])
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    expect(wrapper.emitted('batch-login')?.[0]?.slice(1)).toEqual([[{ line: 1, email: 'ready@example.com', mailbox_id: 10 }], 5, 'email_otp'])
    wrapper.unmount()
  })

  it('selects and focuses email mode tabs with the keyboard', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    const element = wrapper.element
    document.body.appendChild(element)
    try {
      await selectOpenAILoginFirstStep(wrapper)
      await advanceOpenAILoginEmailOtpStep(wrapper)
      const single = wrapper.get('[data-testid="openai-email-mode-single"]')
      const batch = wrapper.get('[data-testid="openai-email-mode-batch"]')
      expect(single.attributes('tabindex')).toBe('0')
      expect(batch.attributes('tabindex')).toBe('-1')
      ;(single.element as HTMLButtonElement).focus()
      for (const [key, mode] of [['ArrowRight', 'batch'], ['ArrowRight', 'single'], ['ArrowLeft', 'batch'], ['Home', 'single'], ['End', 'batch']]) {
        await wrapper.get('[data-testid="openai-email-login-mode"] [tabindex="0"]').trigger('keydown', { key })
        const selected = wrapper.get(`[data-testid="openai-email-mode-${mode}"]`)
        expect(selected.attributes('aria-selected')).toBe('true')
        expect(selected.attributes('tabindex')).toBe('0')
        expect(document.activeElement).toBe(selected.element)
        expect(wrapper.findAll('[data-testid="openai-email-login-mode"] [tabindex="0"]')).toHaveLength(1)
      }
    } finally {
      wrapper.unmount()
      element.remove()
    }
  })

  it('guards a running batch without blocking single email login and clears email drafts on reopen', async () => {
    const wrapper = mountModal({ bulkOperationRunning: true }, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('single@example.com')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    for (const value of ['', 'invalid', 'one@example.com\nONE@example.com', 'one@example.com----hidden-password----secret', 'one@example.com']) {
      await wrapper.get('[data-test="bulk-create-credentials"]').setValue(value)
      expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    }
    const state = (wrapper.vm as any).$.setupState
    state.handleOpenAIBatchLogin()
    expect(wrapper.emitted('batch-login')).toBeUndefined()
    await wrapper.setProps({ bulkOperationRunning: false })
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeUndefined()
    state.openAILoginProviders = []
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    state.handleOpenAIBatchLogin()
    expect(wrapper.emitted('batch-login')).toBeUndefined()
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.find('[data-test="bulk-create-credentials"]').exists()).toBe(false)
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-mode-single"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe('')
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('old@example.com')
    await wrapper.setProps({ show: false })
    expect(state.openAIBatchEmailText).toBe('')
    await wrapper.setProps({ show: true })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    expect(wrapper.get('[data-testid="openai-email-mode-single"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-testid="openai-email-mode-batch"]').trigger('click')
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe('')
    wrapper.unmount()
  })

  it.each(['empty', 'automatic', 'custom-email'])('uses the %s account-name source when starting inline batch login', async (nameSource) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await selectOpenAILoginFirstStep(wrapper)
    if (nameSource === 'custom-email') await wrapper.get('[data-tour="account-form-name"]').setValue('custom@example.com')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    if (nameSource === 'automatic') {
      await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('automatic@example.com')
      await flushPromises()
      expect((wrapper.vm as any).$.setupState.form.name).toBe('automatic@example.com')
    }
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="openai-password-mode-batch"]').trigger('click')
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('batch@example.com----DemoPassword----JBSWY3DPEHPK3PXP')
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')

    const settings = wrapper.emitted('batch-login')?.[0]?.[0] as OpenAILoginCreateSettings
    if (nameSource === 'custom-email') expect(settings.name).toBe('custom@example.com')
    else expect(settings).not.toHaveProperty('name')
    expect(wrapper.emitted('close')).toBeUndefined()
    await wrapper.get('[data-testid="openai-password-mode-single"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('')
    wrapper.unmount()
  })

  it.each(['web', 'oauth'])('disables invalid %s batch input and clears drafts when leaving password login or reopening', async (target) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    if (target === 'web') await selectOpenAILoginFirstStep(wrapper)
    else await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    await wrapper.get('[data-testid="openai-password-mode-batch"]').trigger('click')
    for (const text of ['', 'invalid', 'one@example.com----Password----', 'one@example.com----Password----SECRET\nONE@example.com----Other----SECRET']) {
      await wrapper.get('[data-test="bulk-create-credentials"]').setValue(text)
      expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').attributes('disabled')).toBeDefined()
    }
    expect(wrapper.emitted('batch-login')).toBeUndefined()
    expect(createAccountMock).not.toHaveBeenCalled()
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('one@example.com----Password----SECRET')
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-password-mode-single"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-testid="openai-password-mode-batch"]').trigger('click')
    expect((wrapper.get('[data-test="bulk-create-credentials"]').element as HTMLTextAreaElement).value).toBe('')
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('one@example.com----Password----SECRET')
    await wrapper.setProps({ show: false })
    const state = (wrapper.vm as any).$.setupState
    expect(state.openAIBatchCredentialText).toBe('')
    expect(state.openAIPasswordLoginMode).toBe('single')
    await wrapper.setProps({ show: true })
    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-password-mode-single"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-testid="openai-password-mode-batch"]').trigger('click')
    await wrapper.get('[data-test="bulk-create-credentials"]').setValue('one@example.com----Password----SECRET')
    state.form.platform = 'anthropic'
    await flushPromises()
    expect(state.openAIBatchCredentialText).toBe('')
    expect(state.openAIPasswordLoginMode).toBe('single')
    wrapper.unmount()
  })

  it.each([
    ['outlook', 'web'], ['imap', 'web'], ['outlook', 'oauth'], ['imap', 'oauth']
  ])('requires an imported configured %s mailbox for %s email OTP creation', async (type, target) => {
    listMailProvidersMock.mockResolvedValue([{ id: 1, name: type, enabled: true, type, is_default: true, config: {}, created_at: '', updated_at: '' }])
    const ready = { id: 10, provider_id: 1, email: 'ready+tag@example.com', mailbox: 'ready+tag@example.com', status: 'active', credentials_configured: true, created_at: '', updated_at: '' }
    listMailboxesMock.mockResolvedValue([
      ready,
      { ...ready, id: 11, email: 'pending@example.com', credentials_configured: false },
      { ...ready, id: 12, email: 'disabled@example.com', status: 'disabled' },
      { ...ready, id: 13, email: 'bound@example.com', bound_account_id: 42 }
    ])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    if (target === 'web') await selectOpenAILoginFirstStep(wrapper)
    else {
      await findButtonByText(wrapper, 'OpenAI').trigger('click')
      await flushPromises()
    }
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Configured mailbox')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    const input = wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]')
    const submit = wrapper.get('[data-testid="openai-email-otp-oauth-start"]')
    await input.trigger('focus')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').exists()).toBe(true)
    for (const id of [11, 12, 13]) expect(wrapper.find(`[data-testid="openai-email-otp-oauth-mailbox-option-${id}"]`).exists()).toBe(false)
    await input.setValue('unknown@example.com')
    await flushPromises()
    expect((submit.element as HTMLButtonElement).disabled).toBe(true)
    await submit.trigger('click')
    expect(wrapper.find('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(false)
    await input.setValue('ready@example.com')
    await flushPromises()
    expect((submit.element as HTMLButtonElement).disabled).toBe(true)
    await input.setValue('READY+TAG@EXAMPLE.COM')
    await flushPromises()
    expect((submit.element as HTMLButtonElement).disabled).toBe(false)
    await submit.trigger('click')
    await flushPromises()
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({ email: 'ready+tag@example.com', mail_provider_id: 1, mailbox_id: 10 })
    expect(payload).not.toHaveProperty('credentials')
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe(target === 'web' ? 'create-login' : 'create-oauth')
    wrapper.unmount()
  })

  it('ignores mailboxes already bound to another account for OpenAI Login creation', async () => {
    listMailboxesMock.mockResolvedValue([
      { id: 10, provider_id: 1, email: 'bound@example.com', mailbox: 'bound', status: 'active', bound_account_id: 42, created_at: '', updated_at: '' },
      { id: 11, provider_id: 1, email: 'free@example.com', mailbox: 'free', status: 'active', bound_account_id: null, created_at: '', updated_at: '' }
    ])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Free Login')
    await advanceOpenAILoginEmailOtpStep(wrapper)

    expect(wrapper.text()).not.toContain('bound@example.com')
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('free')
    await flushPromises()
    expect(wrapper.text()).toContain('free@example.com')

    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-11"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-payload"]').text()).toContain('free@example.com')
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({ mailbox_id: 11 })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
  })

  it('places the selected proxy inside the OpenAI Login email OTP card and passes it to the flow payload', async () => {
    const wrapper = mountModal({
      proxies: [
        { id: 7, name: 'Login Proxy', protocol: 'http', host: 'proxy.local', port: 8080, enabled: true }
      ]
    }, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    expect(wrapper.find('[data-testid="select-login-proxy"]').exists()).toBe(true)
    await wrapper.get('[data-testid="select-login-proxy"]').trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Login Account')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-oauth-account-proxy-selector"]').exists()).toBe(false)

    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    const emailOtpSlotHtml = wrapper.get('[data-testid="email-otp-oauth-slot"]').html()
    expect(emailOtpSlotHtml.indexOf('openai-email-otp-oauth-email-input')).toBeLessThan(
      emailOtpSlotHtml.indexOf('openai-email-otp-oauth-proxy-selector')
    )
    const proxySelector = wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"]')
    expect(proxySelector.attributes('data-null-label')).toBe('admin.accounts.openaiLogin.useAccountProxy')
    await proxySelector.get('[data-testid="select-oauth-proxy"]').trigger('click')
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      proxy_id: 7,
      oauth_proxy_id: 8
    })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(openAILoginStartMock).not.toHaveBeenCalled()
    expect(openAILoginCompleteMock).not.toHaveBeenCalled()
  })

  it.each(['manual', 'email_otp_oauth', 'password_totp'])('defaults to Excel App with the same client order for %s on first open and reopen', async (method) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: false })
    const expectedOptions = [
      [OPENAI_WEB_EXCEL_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.excel'],
      [OPENAI_WEB_PLATFORM_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.platform'],
      [OPENAI_WEB_CHATGPT_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.chatgpt']
    ]

    for (const opening of ['first', 'reopen']) {
      if (opening === 'reopen') {
        await wrapper.setProps({ show: false })
        await flushPromises()
        await wrapper.setProps({ show: true })
        await flushPromises()
      }
      await selectOpenAILoginFirstStep(wrapper)
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()
      expect((wrapper.get('input[value="email_otp_oauth"]').element as HTMLInputElement).checked).toBe(true)
      await wrapper.get(`input[value="${method}"]`).setValue(true)
      const selector = wrapper.get('[data-testid="openai-web-oauth-client-select"]')
      expect(selector.findAll('option').map(option => [option.attributes('value'), option.text()])).toEqual(expectedOptions)
      expect((selector.element as HTMLSelectElement).value).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
      expect(wrapper.get('[data-testid="openai-web-oauth-client-field"]').text()).toContain('admin.accounts.openaiLogin.oauthClient.excelHint')
      await selector.setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)
      expect((wrapper.get(`input[value="${method}"]`).element as HTMLInputElement).checked).toBe(true)
    }
    wrapper.unmount()
  })

  it('renders the manual OAuth client as styled step 0 between the instructions and step 1', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')

    const stepZero = wrapper.get('[data-testid="openai-web-oauth-client-field"]')
    expect(stepZero.classes()).toEqual(
      expect.arrayContaining(['rounded-lg', 'border', 'border-blue-300', 'bg-white/80', 'p-4'])
    )
    const stepZeroBadge = stepZero
      .findAll('div')
      .find((node) => node.text().trim() === '0' && node.classes().includes('rounded-full'))
    expect(stepZeroBadge).toBeTruthy()
    expect(stepZeroBadge?.classes()).toEqual(
      expect.arrayContaining(['h-6', 'w-6', 'bg-blue-600', 'text-white'])
    )
    expect(wrapper.findAll('[data-testid="openai-web-oauth-client-select"]')).toHaveLength(1)
    expect(stepZero.element.previousElementSibling).toBe(
      wrapper.get('[data-testid="manual-oauth-instructions"]').element
    )
    expect(stepZero.element.nextElementSibling).toBe(
      wrapper.get('[data-testid="manual-oauth-step-one"]').element
    )

    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)
    for (const [testId, selector] of [['select-refresh-method', 'openai-web-rt-client-select'], ['select-codex-method', 'openai-web-import-client-select']]) {
      await wrapper.get(`[data-testid="${testId}"]`).trigger('click')
      expect(wrapper.findAll(`[data-testid="${selector}"]`)).toHaveLength(1)
    }

    await wrapper.get('[data-testid="select-email-method"]').trigger('click')
    expect(
      (wrapper.get('[data-testid="openai-web-oauth-client-select"]').element as HTMLSelectElement).value
    ).toBe(OPENAI_WEB_PLATFORM_CLIENT_ID)
    expect(wrapper.findAll('[data-testid="openai-web-oauth-client-select"]')).toHaveLength(1)

    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')
    expect(
      (wrapper.get('[data-testid="openai-web-oauth-client-select"]').element as HTMLSelectElement).value
    ).toBe(OPENAI_WEB_PLATFORM_CLIENT_ID)
  })

  it.each([
    ['Platform→ChatGPT', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID],
    ['ChatGPT→Platform', OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID],
    ['Platform→Excel', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID],
    ['Excel→Platform', OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID]
  ])('clears stale parent OAuth state and rebuilds manual input when switching create client %s', async (_direction, fromClientId, toClientId) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(fromClientId)
    await flushPromises()
    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')

    openAIOAuthState.authUrl.value = `https://openai.example/oauth?client_id=${fromClientId}&state=old-state`
    openAIOAuthState.sessionId.value = 'old-session-id'
    openAIOAuthState.oauthState.value = 'old-state'
    await flushPromises()

    const previousFlow = wrapper.getComponent(OAuthAuthorizationFlowOptionsStub)
    const previousMountId = previousFlow.attributes('data-mount-id')
    ;(previousFlow.vm as any).setManualCallback('old-code', 'old-state')
    expect(openAIOAuthState.authUrl.value).toContain(fromClientId)
    expect(openAIOAuthState.sessionId.value).toBe('old-session-id')
    openAIResetStateMock.mockClear()

    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(toClientId)
    await flushPromises()

    const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowOptionsStub)
    expect(openAIResetStateMock).toHaveBeenCalledTimes(1)
    expect(openAIOAuthState.authUrl.value).toBe('')
    expect(openAIOAuthState.sessionId.value).toBe('')
    expect(openAIOAuthState.oauthState.value).toBe('')
    expect(rebuiltFlow.attributes('data-mount-id')).not.toBe(previousMountId)
    expect(rebuiltFlow.attributes('data-initial-input-method')).toBe('manual')
    expect(rebuiltFlow.attributes('data-input-method')).toBe('manual')
    expect((rebuiltFlow.vm as any).authCode).toBe('')
    expect((rebuiltFlow.vm as any).oauthState).toBe('')
  })

  it('hides only Mobile RT, Agent Identity and Codex PAT for the OpenAI Web Platform client', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)
    await flushPromises()

    const oauthFlow = wrapper.get('[data-testid="oauth-flow"]')
    expect(oauthFlow.attributes('data-show-manual')).toBe('true')
    expect(oauthFlow.attributes('data-show-email-otp-oauth')).toBe('true')
    expect(oauthFlow.attributes('data-show-codex-session-import')).toBe('true')
    expect(oauthFlow.attributes('data-show-refresh-token')).toBe('true')
    expect(oauthFlow.attributes('data-show-mobile-refresh-token')).toBe('false')
    expect(oauthFlow.attributes('data-show-agent-identity')).toBe('false')
    expect(oauthFlow.attributes('data-show-codex-pat')).toBe('false')
    expect(wrapper.find('[data-testid="select-codex-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="select-refresh-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="select-mobile-refresh-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="select-agent-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="select-pat-method"]').exists()).toBe(false)
  })

  it('keeps Mobile RT, Agent Identity, Codex PAT, Codex Session and Refresh Token for ordinary OpenAI OAuth', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    const oauthFlow = wrapper.get('[data-testid="oauth-flow"]')
    expect(oauthFlow.attributes('data-show-refresh-token')).toBe('true')
    expect(oauthFlow.attributes('data-show-mobile-refresh-token')).toBe('true')
    expect(oauthFlow.attributes('data-show-codex-session-import')).toBe('true')
    expect(oauthFlow.attributes('data-show-agent-identity')).toBe('true')
    expect(oauthFlow.attributes('data-show-codex-pat')).toBe('true')
    expect(wrapper.find('[data-testid="select-mobile-refresh-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="select-agent-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="select-pat-method"]').exists()).toBe(true)
  })

  it('keeps Web RT available with its separate issuing-client selection', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_CHATGPT_CLIENT_ID)
    await flushPromises()

    const oauthFlow = wrapper.get('[data-testid="oauth-flow"]')
    expect(oauthFlow.attributes('data-show-manual')).toBe('true')
    expect(oauthFlow.attributes('data-show-email-otp-oauth')).toBe('true')
    expect(oauthFlow.attributes('data-show-codex-session-import')).toBe('true')
    expect(oauthFlow.attributes('data-show-refresh-token')).toBe('true')
    expect(oauthFlow.attributes('data-show-mobile-refresh-token')).toBe('false')
    expect(oauthFlow.attributes('data-show-agent-identity')).toBe('false')
    expect(oauthFlow.attributes('data-show-codex-pat')).toBe('false')
  })

  it('moves OpenAI Login email OTP creation to the second step without requiring a first-step name', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.openaiLogin.webTitle')
    expect(wrapper.find('[data-testid="openai-login-email-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-login-mailbox-select"]').exists()).toBe(false)
    expect(wrapper.find('form#create-account-form input[type="password"]').exists()).toBe(false)
    expect(wrapper.get('[data-tour="account-form-submit"]').text()).toContain('common.next')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-email-otp-oauth')).toBe('true')
    expect(wrapper.find('[data-testid="openai-oauth-account-proxy-selector"]').exists()).toBe(false)
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('create-login')
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID,
      name: 'login@example.com',
      concurrency: 10,
      priority: 1,
      group_ids: []
    })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(openAILoginStartMock).not.toHaveBeenCalled()
    expect(openAILoginCompleteMock).not.toHaveBeenCalled()
    expect(createAccountMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="openai-login-flow-complete"]').trigger('click')
    await flushPromises()

    expect(showSuccessMock).toHaveBeenCalledWith('admin.accounts.openaiLogin.accountAddedOrUpdated')
    expect(wrapper.emitted('created')).toEqual([[]])
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('imports Codex JSON as OpenAI OAuth accounts without showing the email OTP proxy outside the email OTP card', async () => {
    const wrapper = mountModal({
      proxies: [
        { id: 8, name: 'OAuth Proxy', protocol: 'http', host: 'oauth-proxy.local', port: 8080, enabled: true }
      ]
    }, { OAuthAuthorizationFlow: OAuthAuthorizationFlowCodexStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OAuth Codex')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.find('[data-testid="openai-oauth-account-proxy-selector"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-email-otp-oauth-proxy-selector"]').exists()).toBe(false)
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
    expect(importCodexSessionMock.mock.calls[0]?.[0]).toMatchObject({
      type: 'oauth',
      content: 'raw-login-access-token'
    })
    expect(importCodexSessionMock.mock.calls[0]?.[0]).not.toHaveProperty('client_id')
  })

  it('uses the exchanged email for unnamed manual OpenAI OAuth accounts', async () => {
    await createManualOpenAIOAuthAccount('', { email: '  oauth-user@example.com  ' })

    expect(openAIExchangeAuthCodeMock).toHaveBeenCalledWith(
      'web-auth-code',
      'oauth-session-id',
      'web-state',
      null
    )
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      name: 'oauth-user@example.com',
      platform: 'openai',
      type: 'oauth'
    })
    expect(openAIExchangeWebAuthCodeMock).not.toHaveBeenCalled()
  })

  it('uses a stable placeholder for unnamed manual OpenAI OAuth accounts without email', async () => {
    await createManualOpenAIOAuthAccount('', {})

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      name: 'OpenAI OAuth Account',
      platform: 'openai',
      type: 'oauth'
    })
    expect(openAIExchangeWebAuthCodeMock).not.toHaveBeenCalled()
  })

  it('prefers the trimmed user name for manual OpenAI OAuth accounts', async () => {
    await createManualOpenAIOAuthAccount('  User OpenAI OAuth  ', { email: 'oauth-user@example.com' })

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      name: 'User OpenAI OAuth',
      platform: 'openai',
      type: 'oauth'
    })
    expect(openAIExchangeWebAuthCodeMock).not.toHaveBeenCalled()
  })

  it('creates OpenAI Web accounts with canonical web type', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowCodexStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-login-type-option"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-login-codex-import-option"]').exists()).toBe(false)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-codex-session-import')).toBe('true')
    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-email-otp-oauth')).toBe('true')

    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
    expect(importCodexSessionMock.mock.calls[0]?.[0]).toMatchObject({
      type: 'web',
      content: 'raw-login-access-token'
    })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(createAccountMock).not.toHaveBeenCalled()
  })

  it('requires an explicit Web RT client and preserves input while switching clients in the real flow', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: false })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('input[value="refresh_token"]').setValue(true)
    await wrapper.get('textarea').setValue('rt-web')
    expect(wrapper.findAll('[data-testid="openai-web-rt-client-select"]')).toHaveLength(1)
    const selector = wrapper.get('[data-testid="openai-web-rt-client-select"]')
    expect((selector.element as HTMLSelectElement).value).toBe('')
    expect(selector.findAll('option').map(option => [option.attributes('value'), option.text()])).toEqual([
      ['', 'admin.accounts.openaiLogin.oauthClient.selectRequired'],
      [OPENAI_WEB_EXCEL_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.excel'],
      [OPENAI_WEB_PLATFORM_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.platform']
    ])
    const submit = wrapper.findAll('button').find(button => button.text().includes('validateAndCreate'))!
    expect(submit.attributes('disabled')).toBeDefined()
    await submit.trigger('click')
    expect(openAIValidateRefreshTokenMock).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="openai-web-rt-client-select"]').setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)
    await wrapper.get('[data-testid="openai-web-rt-client-select"]').setValue(OPENAI_WEB_EXCEL_CLIENT_ID)
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('rt-web')
    expect((wrapper.get('input[value="refresh_token"]').element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.get('[data-testid="openai-web-rt-client-select"]').text()).not.toContain('oauthClient.chatgpt')
    await submit.trigger('click')
    await flushPromises()

    expect(openAIValidateRefreshTokenMock).toHaveBeenCalledWith(
      'rt-web',
      null,
      OPENAI_WEB_EXCEL_CLIENT_ID
    )
    expect(createAccountMock.mock.calls[0]?.[0].credentials.client_id).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      platform: 'openai',
      type: 'web'
    })
    expect(createAccountMock.mock.calls[0]?.[0]).not.toMatchObject({ type: 'oauth' })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
  })

  it('shows client mismatch errors without completing auth.json creation', async () => {
    openAIOAuthState.error = ref('')
    importCodexSessionMock.mockResolvedValue({ created: 0, updated: 0, failed: 1, errors: [{ index: 1, message: 'client_id mismatch' }], warnings: [] })
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: false })
    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('input[value="codex_session"]').setValue(true)
    await wrapper.get('[data-testid="openai-web-import-client-select"]').setValue(OPENAI_WEB_EXCEL_CLIENT_ID)
    await wrapper.get('textarea').setValue('{"access_token":"at-platform"}')
    await wrapper.findAll('button').find(button => button.text().includes('codexSessionImport'))!.trigger('click')
    await flushPromises()
    wrapper.vm.$forceUpdate()
    await flushPromises()
    expect(wrapper.text()).toContain('client_id mismatch')
    expect(wrapper.emitted('created')).toBeFalsy()
    expect(wrapper.emitted('close')).toBeFalsy()
    expect(createAccountMock).not.toHaveBeenCalled()
  })

  it.each(['', OPENAI_WEB_CHATGPT_CLIENT_ID])('imports Web auth.json with optional fallback client in the real flow: %s', async (clientId) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: false })
    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('input[value="codex_session"]').setValue(true)
    const selector = wrapper.get('[data-testid="openai-web-import-client-select"]')
    expect((selector.element as HTMLSelectElement).value).toBe('')
    expect(selector.findAll('option').map(option => [option.attributes('value'), option.text()])).toEqual([
      ['', 'admin.accounts.openaiLogin.oauthClient.automatic'],
      [OPENAI_WEB_EXCEL_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.excel'],
      [OPENAI_WEB_PLATFORM_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.platform'],
      [OPENAI_WEB_CHATGPT_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.chatgpt']
    ])
    await selector.setValue(clientId)
    await wrapper.get('textarea').setValue('{"access_token":"at-test"}')
    const submit = wrapper.findAll('button').find(button => button.text().includes('codexSessionImport'))!
    await submit.trigger('click')
    await flushPromises()
    expect(importCodexSessionMock).toHaveBeenCalledWith(expect.objectContaining({ type: 'web', content: '{"access_token":"at-test"}' }))
    expect(importCodexSessionMock.mock.calls[0]?.[0].client_id).toBe(clientId || undefined)
  })

  it('uses OpenAI Web manual auth methods when creating OpenAI Web accounts', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowManualStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)

    await wrapper.get('[data-testid="generate-manual-url"]').trigger('click')
    await flushPromises()

    expect(openAIGenerateWebAuthUrlMock).toHaveBeenCalledWith({
      proxyId: null,
      clientId: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(openAIGenerateAuthUrlMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="exchange-manual-code"]').trigger('click')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledWith(expect.objectContaining({
      platform: 'openai',
      type: 'web',
      credentials: { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }
    }))
    expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledWith(
      1,
      'web-auth-code',
      '',
      'web-state',
      null,
      OPENAI_WEB_PLATFORM_CLIENT_ID
    )
    expect(openAIExchangeAuthCodeMock).not.toHaveBeenCalled()
    expect(wrapper.emitted('created')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it.each(['', 'Custom Web'])('finishes a new manual Web account with email fallback and preserves name %s', async (name) => {
    openAIExchangeWebAuthCodeMock.mockResolvedValueOnce({ id: 1, credentials: { email: 'web@example.com' } })
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowManualStub })
    await selectOpenAILoginFirstStep(wrapper)
    if (name) await wrapper.get('[data-tour="account-form-name"]').setValue(name)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="generate-manual-url"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="exchange-manual-code"]').trigger('click')
    await flushPromises()
    if (name) {
      expect(createAccountMock).toHaveBeenCalledWith(expect.objectContaining({ name }))
      expect(updateAccountMock).not.toHaveBeenCalled()
    } else {
      expect(updateAccountMock).toHaveBeenCalledWith(1, { name: 'web@example.com' })
    }
    expect(wrapper.emitted('created')).toBeTruthy()
  })

  it('keeps the OpenAI Web create flow open and reuses its placeholder after exchange failure', async () => {
    openAIExchangeWebAuthCodeMock.mockResolvedValueOnce(null)
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowManualStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="generate-manual-url"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="exchange-manual-code"]').trigger('click')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledWith(expect.objectContaining({
      platform: 'openai',
      type: 'web'
    }))
    expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('created')).toBeFalsy()
    expect(wrapper.emitted('close')).toBeFalsy()

    await wrapper.get('[data-testid="exchange-manual-code"]').trigger('click')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledTimes(2)
    expect(wrapper.emitted('created')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('switches the Codex create button between password login and email OTP', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })
    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toBe('admin.accounts.oauth.openai.emailOtpOAuthStart')
    await wrapper.get('[data-testid="select-password-totp"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toBe('admin.accounts.openaiLogin.passwordTotp.createOAuthButton')
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-start"]').text()).toBe('admin.accounts.oauth.openai.emailOtpOAuthStart')
  })

  it('moves OpenAI OAuth email OTP creation to the OAuth second step without requiring a first-step name', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-login-target-oauth"]').exists()).toBe(false)

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-email-otp-oauth')).toBe('true')
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-web-oauth-client-select"]').exists()).toBe(false)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('create-oauth')
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      name: 'login@example.com',
      concurrency: 10,
      priority: 1,
      group_ids: []
    })
    expect(payload).not.toHaveProperty('client_id')
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(createAccountMock).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="openai-login-flow-complete"]').trigger('click')
    await flushPromises()
    expect(showSuccessMock).toHaveBeenCalledWith('admin.accounts.openaiLogin.accountAddedOrUpdated')
    expect(wrapper.emitted('created')).toEqual([[]])
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('uses searchable email combobox and in-card proxy when creating OpenAI OAuth via email OTP', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="select-login-proxy"]').exists()).toBe(true)
    await wrapper.get('[data-testid="select-login-proxy"]').trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OAuth Email OTP')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-oauth-account-proxy-selector"]').exists()).toBe(false)
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    const proxySelector = wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"]')
    expect(proxySelector.attributes('data-null-label')).toBe('admin.accounts.openaiLogin.useAccountProxy')
    await proxySelector.get('[data-testid="select-oauth-proxy"]').trigger('click')

    expect(wrapper.find('[data-testid="openai-email-otp-oauth-mailbox-select"]').exists()).toBe(false)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      proxy_id: 7,
      oauth_proxy_id: 8,
      name: 'OAuth Email OTP',
      concurrency: 10,
      priority: 1,
      group_ids: []
    })
    expect(payload).not.toHaveProperty('client_id')
  })

  it('restores the last non-account OpenAI email OTP OAuth proxy selection from local storage', async () => {
    localStorage.setItem('openai-email-otp-oauth-proxy-id', '8')
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OAuth Email OTP')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"]').attributes('data-model-value')).toBe('8')
  })

  it('persists the selected non-account OpenAI email OTP OAuth proxy and clears cached account-proxy selection', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OAuth Email OTP')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()

    const proxySelector = wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"]')
    await proxySelector.get('[data-testid="select-oauth-proxy"]').trigger('click')
    await flushPromises()
    expect(localStorage.getItem('openai-email-otp-oauth-proxy-id')).toBe('8')

    await proxySelector.get('[data-testid="clear-oauth-proxy"]').trigger('click')
    await flushPromises()
    expect(localStorage.getItem('openai-email-otp-oauth-proxy-id')).toBeNull()
  })

  it('clears selected mailbox when manually editing the OpenAI OAuth email combobox', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Manual OAuth')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('typed@example.com')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({
      email: 'typed@example.com',
      mail_provider_id: 1,
      name: 'Manual OAuth'
    })
    expect(payload).not.toHaveProperty('mailbox_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
  })

  it('renders the OpenAI Web email OTP OAuth client first before provider and email', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-web-oauth-client-field"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="openai-web-oauth-client-select"]').element as HTMLSelectElement).value).toBe(
      OPENAI_WEB_EXCEL_CLIENT_ID
    )

    const emailOtpSlot = wrapper.get('[data-testid="email-otp-oauth-slot"]')
    const fieldOrder = Array.from(emailOtpSlot.element.querySelectorAll([
      '[data-testid="openai-web-oauth-client-field"]',
      '[data-testid="openai-email-otp-oauth-provider-select"]',
      '[data-testid="openai-email-otp-oauth-email-input"]'
    ].join(', '))).map((element) => element.getAttribute('data-testid'))
    expect(fieldOrder).toEqual([
      'openai-web-oauth-client-field',
      'openai-email-otp-oauth-provider-select',
      'openai-email-otp-oauth-email-input'
    ])
  })

  it.each([
    [OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID],
    [OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID],
    [OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID]
  ])('clears stale shared OAuth state when switching email OTP client from %s to %s', async (fromClientId, toClientId) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-method"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(fromClientId)
    await flushPromises()
    openAIOAuthState.authUrl.value = `https://openai.example/oauth?client_id=${fromClientId}&state=old-state`
    openAIOAuthState.sessionId.value = 'old-session-id'
    openAIOAuthState.oauthState.value = 'old-state'
    await flushPromises()

    expect(openAIOAuthState.authUrl.value).toContain(fromClientId)
    expect(openAIOAuthState.sessionId.value).toBe('old-session-id')
    expect(openAIOAuthState.oauthState.value).toBe('old-state')
    openAIResetStateMock.mockClear()

    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(toClientId)
    await flushPromises()

    expect(openAIResetStateMock).toHaveBeenCalledTimes(1)
    expect(openAIOAuthState.authUrl.value).toBe('')
    expect(openAIOAuthState.sessionId.value).toBe('')
    expect(openAIOAuthState.oauthState.value).toBe('')
    expect(
      (wrapper.get('[data-testid="openai-web-oauth-client-select"]').element as HTMLSelectElement).value
    ).toBe(toClientId)

    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')
    await flushPromises()

    expect(openAIOAuthState.authUrl.value).toBe('')
    expect(openAIOAuthState.sessionId.value).toBe('')
    expect(openAIOAuthState.oauthState.value).toBe('')
    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('manual')
    expect(
      (wrapper.get('[data-testid="openai-web-oauth-client-select"]').element as HTMLSelectElement).value
    ).toBe(toClientId)
  })

  it('preserves the Excel client and shared session across manual and email OTP mode switches', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowOptionsStub })
    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')
    const selector = () => wrapper.get('[data-testid="openai-web-oauth-client-select"]')
    expect(selector().find(`option[value="${OPENAI_WEB_EXCEL_CLIENT_ID}"]`).exists()).toBe(true)
    await selector().setValue(OPENAI_WEB_EXCEL_CLIENT_ID)
    openAIOAuthState.authUrl.value = 'https://openai.example/oauth?state=excel-state'
    openAIOAuthState.sessionId.value = 'excel-session'
    openAIOAuthState.oauthState.value = 'excel-state'
    openAIResetStateMock.mockClear()

    await wrapper.get('[data-testid="select-email-method"]').trigger('click')
    await flushPromises()

    expect(selector().find(`option[value="${OPENAI_WEB_EXCEL_CLIENT_ID}"]`).exists()).toBe(true)
    expect((selector().element as HTMLSelectElement).value).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('email_otp_oauth')

    await selector().setValue(OPENAI_WEB_EXCEL_CLIENT_ID)
    await wrapper.get('[data-testid="select-manual-method"]').trigger('click')
    await flushPromises()

    expect((selector().element as HTMLSelectElement).value).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('manual')
    expect(openAIOAuthState.authUrl.value).toBe('https://openai.example/oauth?state=excel-state')
    expect(openAIOAuthState.sessionId.value).toBe('excel-session')
    expect(openAIOAuthState.oauthState.value).toBe('excel-state')
    expect(openAIResetStateMock).not.toHaveBeenCalled()
  })

  it.each([
    OPENAI_WEB_PLATFORM_CLIENT_ID,
    OPENAI_WEB_CHATGPT_CLIENT_ID,
    OPENAI_WEB_EXCEL_CLIENT_ID
  ])('passes selected client %s when starting the OpenAI Web email OTP OAuth create flow', async (clientId) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Web Email OTP')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(clientId)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('create-login')
    expect(payload).toMatchObject({
      email: 'login@example.com',
      name: 'Web Email OTP',
      client_id: clientId
    })
  })

  it.each([OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID])('passes selected client %s through the OpenAI Web browser code flow', async (clientId) => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowManualStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="openai-web-oauth-client-select"]').setValue(clientId)

    await wrapper.get('[data-testid="generate-manual-url"]').trigger('click')
    await flushPromises()

    expect(openAIGenerateWebAuthUrlMock).toHaveBeenCalledWith({
      proxyId: null,
      clientId
    })

    await wrapper.get('[data-testid="exchange-manual-code"]').trigger('click')
    await flushPromises()

    expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledWith(
      1,
      'web-auth-code',
      '',
      'web-state',
      null,
      clientId
    )
  })

  it('offers email OTP OAuth inside the OpenAI OAuth create flow', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="select-login-proxy"]').trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OAuth Email OTP')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-email-otp-oauth')).toBe('true')

    await wrapper.get('[data-testid="select-email-otp-oauth"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-email-otp-oauth-proxy-selector"]').attributes('data-null-label')).toBe('admin.accounts.openaiLogin.useAccountProxy')
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('create-oauth')
    expect(payload).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      proxy_id: 7,
      name: 'OAuth Email OTP',
      concurrency: 10,
      priority: 1,
      group_ids: []
    })
    expect(payload).not.toHaveProperty('client_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
    expect(openAIValidateRefreshTokenMock).not.toHaveBeenCalled()
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(createAccountMock).not.toHaveBeenCalled()
  })

  it('creates OpenAI Login with custom email without selecting mailbox', async () => {
    listMailboxesMock.mockResolvedValue([])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('custom@example.com')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({
      email: 'custom@example.com',
      mail_provider_id: 1,
      name: 'custom@example.com'
    })
    expect(payload).not.toHaveProperty('proxy_id')
    expect(payload).not.toHaveProperty('mailbox_id')
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
    expect(openAILoginStartMock).not.toHaveBeenCalled()
    expect(openAILoginCompleteMock).not.toHaveBeenCalled()
  })

  it('keeps manually typed email when switching OpenAI Login mail provider', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('manual@example.com')
    await wrapper.get('[data-testid="openai-email-otp-oauth-provider-select"]').setValue('2')
    await flushPromises()

    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('manual@example.com')
  })

  it('auto-fills OpenAI email OTP input from email-like account name without overriding manual input', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('named@example.com')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('named@example.com')

    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('manual@example.com')
    const setupState = (wrapper.vm as any).$?.setupState
    setupState.form.name = 'changed@example.com'
    await flushPromises()

    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('manual@example.com')
  })

  it('fills custom email input when selecting mailbox', async () => {
    const wrapper = mountModal({}, { OAuthAuthorizationFlow: OAuthAuthorizationFlowEmailOtpStub })

    await selectOpenAILoginFirstStep(wrapper)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Mailbox Login')
    await advanceOpenAILoginEmailOtpStep(wrapper)
    await wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').setValue('log')
    await flushPromises()
    await wrapper.get('[data-testid="openai-email-otp-oauth-mailbox-option-10"]').trigger('click')
    await flushPromises()

    expect((wrapper.get('[data-testid="openai-email-otp-oauth-email-input"]').element as HTMLInputElement).value).toBe('login@example.com')

    await wrapper.get('[data-testid="openai-email-otp-oauth-start"]').trigger('click')
    await flushPromises()

    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      name: 'Mailbox Login'
    })
    expect(openAILoginCreateMock).not.toHaveBeenCalled()
  })

  it('switches OpenAI API Key back from chat_completions and submits an explicit Responses mode', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await findButtonByText(wrapper, 'API Key').trigger('click')

    const responsesMode = wrapper.get('[data-testid="openai-responses-mode-select"]')
    expect(wrapper.text()).toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).toContain('admin.accounts.openai.compactModelMapping')

    await responsesMode.setValue('force_chat_completions')
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactModelMapping')

    await responsesMode.setValue('force_responses')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).toContain('admin.accounts.openai.compactModelMapping')

    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI API Key')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-test')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      platform: 'openai',
      type: 'apikey',
      extra: {
        openai_responses_mode: 'force_responses'
      }
    })
  })

  it('omits OpenAI compact config for API Key chat_completions submissions', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await findButtonByText(wrapper, 'API Key').trigger('click')

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.openAIResponsesMode = 'force_chat_completions'
    setupState.openAICompactMode = 'force_on'
    setupState.openAICompactModelMappings = [{ from: 'gpt-5.4', to: 'gpt-5.4-openai-compact' }]
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactMode')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactModelMapping')

    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI API Key')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-test')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).toMatchObject({
      openai_apikey_responses_websockets_v2_mode: 'off',
      openai_apikey_responses_websockets_v2_enabled: false
    })
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('openai_compact_mode')
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).not.toHaveProperty('compact_model_mapping')
  })

  it('omits OpenAI OAuth web backend key by default when creating via refresh token', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI OAuth')

    const setupState = (wrapper.vm as any).$?.setupState
    await setupState.handleOpenAIBatchRT('rt-test')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      platform: 'openai',
      type: 'oauth'
    })
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty(
      'openai_oauth_web_backend_enabled'
    )
  })

  it('writes OpenAI OAuth web backend key when enabled during create', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')
    expect(wrapper.find('#create-openai-images-backend-toggle').exists()).toBe(true)
    await wrapper.get('#create-openai-images-backend-toggle').trigger('click')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI OAuth')

    const setupState = (wrapper.vm as any).$?.setupState
    await setupState.handleOpenAIBatchRT('rt-test')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).toMatchObject({
      openai_oauth_web_backend_enabled: true
    })
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty(
      'openai_oauth_images_backend_enabled'
    )
  })

  it('does not show or write OpenAI web backend for stale setup-token mode', async () => {
    const wrapper = mountModal()

    await findButtonByText(wrapper, 'OpenAI').trigger('click')

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.addMethod = 'setup-token'
    setupState.openaiOAuthImagesBackendEnabled = true
    await wrapper.vm.$nextTick()

    expect(wrapper.find('#create-openai-images-backend-toggle').exists()).toBe(false)

    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI OAuth')
    await setupState.handleOpenAIBatchRT('rt-test')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({
      platform: 'openai',
      type: 'oauth'
    })
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty(
      'openai_oauth_web_backend_enabled'
    )
  })
})
