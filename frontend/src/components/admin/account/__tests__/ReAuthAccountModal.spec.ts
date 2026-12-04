import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const {
  refreshLoginMock,
  reauthorizeLoginMock,
  convertToOAuthMock,
  listMailProvidersMock,
  listMailboxesMock,
  clearErrorMock,
  updateAccountMock,
  applyOAuthCredentialsMock,
  importCodexSessionMock,
  createOpenAICodexPATMock,
  createGrokFromSSOMock,
  grokValidateSSOTokenMock,
  grokBuildCredentialsMock,
  grokBuildExtraInfoMock,
  openAIValidateRefreshTokenMock,
  openAIGenerateAuthUrlMock,
  openAIGenerateWebAuthUrlMock,
  openAIExchangeAuthCodeMock,
  openAIExchangeWebAuthCodeMock,
  openAIBuildCredentialsMock,
  openAIBuildExtraInfoMock,
  openAIResetStateMock,
  openAIOAuthState,
  claudeOAuthState,
  OPENAI_WEB_PLATFORM_CLIENT_ID,
  OPENAI_WEB_CHATGPT_CLIENT_ID,
  OPENAI_WEB_EXCEL_CLIENT_ID
} = vi.hoisted(() => ({
  refreshLoginMock: vi.fn(),
  reauthorizeLoginMock: vi.fn(),
  convertToOAuthMock: vi.fn(),
  listMailProvidersMock: vi.fn(),
  listMailboxesMock: vi.fn(),
  clearErrorMock: vi.fn(),
  updateAccountMock: vi.fn(),
  applyOAuthCredentialsMock: vi.fn(),
  importCodexSessionMock: vi.fn(),
  createOpenAICodexPATMock: vi.fn(),
  createGrokFromSSOMock: vi.fn(),
  grokValidateSSOTokenMock: vi.fn(),
  grokBuildCredentialsMock: vi.fn(),
  grokBuildExtraInfoMock: vi.fn(),
  openAIValidateRefreshTokenMock: vi.fn(),
  openAIGenerateAuthUrlMock: vi.fn(),
  openAIGenerateWebAuthUrlMock: vi.fn(),
  openAIExchangeAuthCodeMock: vi.fn(),
  openAIExchangeWebAuthCodeMock: vi.fn(),
  openAIBuildCredentialsMock: vi.fn(),
  openAIBuildExtraInfoMock: vi.fn(),
  openAIResetStateMock: vi.fn(),
  openAIOAuthState: {
    authUrl: { value: '' },
    sessionId: { value: '' },
    oauthState: { value: '' },
    state: { value: '' },
    loading: { value: false },
    error: { value: '' }
  },
  claudeOAuthState: {
    authUrl: { value: '' },
    sessionId: { value: '' },
    oauthState: { value: '' },
    state: { value: '' },
    loading: { value: false },
    error: { value: '' }
  },
  OPENAI_WEB_PLATFORM_CLIENT_ID: 'app_2SKx67EdpoN0G6j64rFvigXD',
  OPENAI_WEB_CHATGPT_CLIENT_ID: 'app_X8zY6vW2pQ9tR3dE7nK1jL5gH',
  OPENAI_WEB_EXCEL_CLIENT_ID: 'app_fnr0pYvVwwFDocDumLG3H2Bp'
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn()
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    antigravity: {
      generateAuthUrl: vi.fn(),
      exchangeCode: vi.fn(),
      refreshAntigravityToken: vi.fn()
    },
    accounts: {
      update: updateAccountMock,
      applyOAuthCredentials: applyOAuthCredentialsMock,
      clearError: clearErrorMock,
      exchangeCode: vi.fn(),
      importCodexSession: importCodexSessionMock,
      createOpenAICodexPAT: createOpenAICodexPATMock
    },
    grok: {
      createFromSSO: createGrokFromSSOMock
    }
  }
}))

vi.mock('@/api/admin/mailServices', () => ({
  listProviders: listMailProvidersMock,
  listMailboxes: listMailboxesMock
}))

function createOAuthMock(overrides: Record<string, unknown> = {}) {
  return {
    authUrl: { value: '' },
    sessionId: { value: '' },
    oauthState: { value: '' },
    state: { value: '' },
    loading: { value: false },
    error: { value: '' },
    resetState: vi.fn(),
    generateAuthUrl: vi.fn(),
    generateOpenAIWebAuthUrl: vi.fn(),
    exchangeAuthCode: vi.fn(),
    exchangeOpenAIWebAuthCode: vi.fn(),
    validateRefreshToken: vi.fn(),
    buildCredentials: vi.fn(() => ({})),
    buildExtraInfo: vi.fn(() => ({})),
    ...overrides
  }
}

vi.mock('@/composables/useAccountOAuth', () => ({
  useAccountOAuth: () => createOAuthMock(claudeOAuthState)
}))

vi.mock('@/composables/useOpenAIOAuth', () => ({
  OPENAI_WEB_PLATFORM_CLIENT_ID,
  OPENAI_WEB_CHATGPT_CLIENT_ID,
  OPENAI_WEB_EXCEL_CLIENT_ID,
  useOpenAIOAuth: () => createOAuthMock({
    ...openAIOAuthState,
    resetState: openAIResetStateMock,
    generateAuthUrl: openAIGenerateAuthUrlMock,
    generateOpenAIWebAuthUrl: openAIGenerateWebAuthUrlMock,
    validateRefreshToken: openAIValidateRefreshTokenMock,
    exchangeAuthCode: openAIExchangeAuthCodeMock,
    exchangeOpenAIWebAuthCode: openAIExchangeWebAuthCodeMock,
    buildCredentials: openAIBuildCredentialsMock,
    buildExtraInfo: openAIBuildExtraInfoMock
  })
}))

vi.mock('@/composables/useGeminiOAuth', () => ({
  useGeminiOAuth: () => createOAuthMock()
}))

vi.mock('@/composables/useGrokOAuth', () => ({
  useGrokOAuth: () => createOAuthMock({
    validateSSOToken: grokValidateSSOTokenMock,
    buildCredentials: grokBuildCredentialsMock,
    buildExtraInfo: grokBuildExtraInfoMock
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
      startLogin: vi.fn(),
      completeLogin: vi.fn(),
      refreshLogin: refreshLoginMock,
      reauthorizeLogin: reauthorizeLoginMock,
      convertToOAuth: convertToOAuthMock,
      reset: vi.fn()
    })
  }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

import ReAuthAccountModal from '../ReAuthAccountModal.vue'
import { adminAPI } from '@/api/admin'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: {
      type: Boolean,
      default: false
    },
    width: {
      type: String,
      default: 'normal'
    }
  },
  template: '<div v-if="show" data-testid="base-dialog" :data-width="width"><slot /><slot name="footer" /></div>'
})

const OpenAILoginFlowLogModalStub = defineComponent({
  name: 'OpenAILoginFlowLogModal',
  props: {
    show: { type: Boolean, default: false },
    mode: { type: String, default: '' },
    payload: { type: Object, default: null },
    accountId: { type: Number, default: null }
  },
  emits: ['close', 'completed'],
  template: `
    <div v-if="show" data-testid="openai-login-flow-log-modal">
      <span data-testid="openai-login-flow-mode">{{ mode }}</span>
      <span data-testid="openai-login-flow-account-id">{{ accountId }}</span>
      <pre data-testid="openai-login-flow-payload">{{ JSON.stringify(payload) }}</pre>
      <button type="button" data-testid="openai-login-flow-complete" @click="$emit('completed', { id: accountId, name: 'OpenAI OAuth', type: 'oauth' })">complete</button>
    </div>
  `
})

const ProxySelectorStub = defineComponent({
  name: 'ProxySelector',
  props: {
    modelValue: { type: [Number, null], default: null },
    nullLabel: { type: String, default: '' }
  },
  emits: ['update:modelValue'],
  template: `
    <div data-testid="reauth-openai-oauth-proxy-selector" :data-null-label="nullLabel" :data-model-value="modelValue ?? ''">
      <button type="button" data-testid="reauth-select-oauth-proxy" @click="$emit('update:modelValue', 9)">select oauth proxy</button>
      <button type="button" data-testid="reauth-clear-oauth-proxy" @click="$emit('update:modelValue', null)">clear oauth proxy</button>
    </div>
  `
})

let oauthFlowMountId = 0

const OAuthAuthorizationFlowStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    platform: { type: String, default: '' },
    authUrl: { type: String, default: '' },
    sessionId: { type: String, default: '' },
    loading: { type: Boolean, default: false },
    error: { type: String, default: '' },
    mode: { type: String, default: 'default' },
    showManualOption: { type: Boolean, default: true },
    showRefreshTokenOption: { type: Boolean, default: false },
    showMobileRefreshTokenOption: { type: Boolean, default: false },
    showCodexSessionImportOption: { type: Boolean, default: false },
    showAgentIdentityOption: { type: Boolean, default: false },
    showCodexPatOption: { type: Boolean, default: false },
    showSsoOption: { type: Boolean, default: false },
    initialInputMethod: { type: String, default: undefined },
    showEmailOtpOauthOption: { type: Boolean, default: false },
    showCookieOption: { type: Boolean, default: false },
    allowMultiple: { type: Boolean, default: false },
    emailOtpOauthAuthLabel: { type: String, default: '' }
  },
  emits: ['generate-url', 'exchange-code', 'validate-refresh-token', 'validate-mobile-refresh-token', 'import-codex-session', 'import-codex-pat', 'import-sso', 'update:inputMethod'],
  data() {
    return {
      authCode: '',
      oauthState: '',
      inputMethod: this.normalizeInputMethod(this.initialInputMethod || this.defaultInputMethod()),
      mountId: ++oauthFlowMountId
    }
  },
  watch: {
    initialInputMethod(newValue: string | undefined) {
      this.setInputMethod(newValue || this.defaultInputMethod())
    }
  },
  mounted() {
    this.$emit('update:inputMethod', this.inputMethod)
  },
  methods: {
    defaultInputMethod() {
      if (this.showEmailOtpOauthOption) return 'email_otp_oauth'
      if (this.showManualOption) return 'manual'
      if (this.showRefreshTokenOption) return 'refresh_token'
      if (this.showMobileRefreshTokenOption) return 'mobile_refresh_token'
      return 'manual'
    },
    normalizeInputMethod(method: string) {
      if (method === 'mobile_refresh_token' && !this.showMobileRefreshTokenOption) return 'manual'
      if (method === 'agent_identity' && !this.showAgentIdentityOption) return 'manual'
      if (method === 'codex_pat' && !this.showCodexPatOption) return 'manual'
      return method
    },
    setInputMethod(method: string) {
      const normalizedMethod = this.normalizeInputMethod(method)
      this.inputMethod = normalizedMethod
      this.$emit('update:inputMethod', normalizedMethod)
    },
    setManualCallback(code: string, state: string) {
      this.authCode = code
      this.oauthState = state
    },
    reset() {
      this.authCode = ''
      this.oauthState = ''
    }
  },
  template: `
    <div
      :data-testid="mode === 'openai_web_manual' ? 'openai-web-oauth-authorize' : 'oauth-flow'"
      :data-mode="mode"
      :data-mount-id="mountId"
      :data-platform="platform"
      :data-auth-url="authUrl"
      :data-session-id="sessionId"
      :data-loading="String(loading)"
      :data-error="error"
      :data-show-manual-option="String(showManualOption)"
      :data-show-refresh-token-option="String(showRefreshTokenOption)"
      :data-show-mobile-refresh-token-option="String(showMobileRefreshTokenOption)"
      :data-show-codex-session-import-option="String(showCodexSessionImportOption)"
      :data-show-agent-identity-option="String(showAgentIdentityOption)"
      :data-show-codex-pat-option="String(showCodexPatOption)"
      :data-show-sso-option="String(showSsoOption)"
      :data-initial-input-method="initialInputMethod"
      :data-input-method="inputMethod"
      :data-show-email-otp-oauth-option="String(showEmailOtpOauthOption)"
      :data-show-cookie-option="String(showCookieOption)"
      :data-allow-multiple="String(allowMultiple)"
      :data-email-otp-oauth-auth-label="emailOtpOauthAuthLabel"
    >
      <slot v-if="inputMethod === 'refresh_token'" name="refresh-token-config" />
      <slot v-if="inputMethod === 'codex_session'" name="codex-session-config" />
      <button v-if="showManualOption" type="button" data-testid="emit-manual-method" @click="setInputMethod('manual')">manual method</button>
      <button type="button" data-testid="emit-generate-url" @click="$emit('generate-url')">generate</button>
      <button v-if="showEmailOtpOauthOption" type="button" data-testid="emit-email-otp-method" @click="setInputMethod('email_otp_oauth')">email method</button>
      <button v-if="showEmailOtpOauthOption" type="button" data-testid="emit-password-method" @click="setInputMethod('password_totp')">password</button>
      <button v-if="showCodexSessionImportOption" type="button" data-testid="emit-codex-method" @click="setInputMethod('codex_session')">codex method</button>
      <button v-if="showAgentIdentityOption" type="button" data-testid="emit-agent-method" @click="setInputMethod('agent_identity')">agent method</button>
      <button v-if="showCodexPatOption" type="button" data-testid="emit-pat-method" @click="setInputMethod('codex_pat')">pat method</button>
      <button v-if="showRefreshTokenOption" type="button" data-testid="emit-refresh-method" @click="setInputMethod('refresh_token')">refresh method</button>
      <button v-if="showMobileRefreshTokenOption" type="button" data-testid="emit-mobile-refresh-method" @click="setInputMethod('mobile_refresh_token')">mobile refresh method</button>
      <button v-if="showCodexSessionImportOption" type="button" data-testid="codex-cli-only-toggle">codex controls</button>
      <button type="button" data-testid="emit-validate-refresh-token" @click="$emit('validate-refresh-token', 'new-refresh')">rt</button>
      <button type="button" data-testid="emit-validate-mobile-refresh-token" @click="$emit('validate-mobile-refresh-token', 'mobile-refresh')">mobile rt</button>
      <button type="button" data-testid="emit-import-codex-session" @click="$emit('import-codex-session', 'codex-session-json')">codex</button>
      <button type="button" data-testid="emit-import-codex-pat" @click="$emit('import-codex-pat', 'at-personal-token')">pat</button>
      <button type="button" data-testid="emit-import-sso" @click="$emit('import-sso', 'sso-token')">sso</button>
      <button type="button" data-testid="emit-exchange-code" @click="$emit('exchange-code', 'oauth-code')">code</button>
      <p v-if="inputMethod === 'manual'" data-testid="reauth-manual-oauth-instructions">follow steps</p>
      <slot v-if="inputMethod === 'manual'" name="manual-oauth" />
      <div v-if="inputMethod === 'manual'" data-testid="reauth-manual-oauth-step-one">1</div>
      <slot v-if="inputMethod === 'email_otp_oauth' || inputMethod === 'password_totp'" name="email-otp-oauth" />
    </div>
  `
})

function makeOpenAILoginAccount() {
  return {
    id: 42,
    name: 'OpenAI Login',
    platform: 'openai',
    type: 'web',
    proxy_id: 7,
    credentials: {
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10
    }
  } as any
}

function makeOpenAIWebAccount(credentials: Record<string, unknown> = {}) {
  return {
    ...makeOpenAILoginAccount(),
    name: 'OpenAI Web',
    type: 'web',
    credentials: {
      ...makeOpenAILoginAccount().credentials,
      ...credentials
    }
  } as any
}

function makeOpenAIOAuthAccount() {
  return {
    id: 43,
    name: 'OpenAI OAuth',
    platform: 'openai',
    type: 'oauth',
    proxy_id: 8,
    credentials: {
      email: 'oauth@example.com',
      access_token: 'old-access',
      refresh_token: 'old-refresh'
    }
  } as any
}

function mountModal(account: any = makeOpenAILoginAccount(), props: Record<string, unknown> = {}, realFlow = false) {
  return mount(ReAuthAccountModal, {
    props: {
      show: true,
      account,
      ...props
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Icon: true,
        OAuthAuthorizationFlow: realFlow ? false : OAuthAuthorizationFlowStub,
        ProxySelector: ProxySelectorStub,
        OpenAISiwcAuthorizationPanel: true,
        KiroOAuthPanel: {
          template: '<div data-testid="admin-kiro-oauth-panel"><button data-testid="admin-kiro-oauth-authorize" @click="$emit(\'authorized\', { region: \'us-east-1\', access_token: \'kiro-oauth-access\' })">authorize</button></div>',
          props: ['credentials'],
          emits: ['authorized', 'update:credentials']
        },
        KiroTokenImportPanel: {
          template: '<div data-testid="admin-kiro-token-import-panel"><textarea data-testid="kiro-token-json-input"></textarea><button data-testid="admin-kiro-import-submit" @click="$emit(\'imported\', { region: \'us-east-1\', refresh_token: \'kiro-import-refresh\' })">import</button></div>',
          props: ['credentials'],
          emits: ['imported', 'update:credentials']
        },
        OpenAILoginFlowLogModal: OpenAILoginFlowLogModalStub
      }
    }
  })
}

describe('admin/account/ReAuthAccountModal', () => {
  it('forwards an SIWC state update while keeping the reauthorization dialog open', async () => {
    const account = { ...makeOpenAIOAuthAccount(), parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc', client_id: 'own-registration' } }
    const proxies = [{ id: 9, name: 'Authorization proxy', protocol: 'direct' }]
    const wrapper = mountModal(account, { proxies })
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('proxies')).toEqual(proxies)
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('managed')).toBe(false)
    const result = { ...account, credentials: { ...account.credentials, siwc_authorization_status: 'authorized' }, openai_siwc_eligibility: { version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' } }
    wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).vm.$emit('updated', result)
    await flushPromises()
    expect(wrapper.emitted('updated')).toEqual([[result]])
    expect(wrapper.emitted('reauthorized')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
    wrapper.unmount()
  })

  it('forwards hosted startup and progress requests only through its explicit opt-in', async () => {
    const account = { ...makeOpenAIOAuthAccount(), parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc' } }
    const wrapper = mountModal(account, { managedSIWC: true, siwcLoginActive: true, siwcLoginRunning: true, siwcLoginAccountId: account.id })
    const panel = wrapper.getComponent({ name: 'OpenAISiwcAuthorizationPanel' })
    expect(panel.props()).toMatchObject({ managed: true, managedActive: true, managedRunning: true, managedAccountId: account.id })
    const request = { account, payload: { account_id: account.id, oauth_flow: 'siwc' } }
    panel.vm.$emit('start-login', request)
    panel.vm.$emit('view-login')
    await flushPromises()
    expect(wrapper.emitted('start-siwc-login')).toEqual([[request]])
    expect(wrapper.emitted('view-siwc-login')).toEqual([[]])
    wrapper.unmount()
  })

  beforeEach(() => {
    vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReset().mockResolvedValue({
      auth_url: 'https://auth.example', session_id: 'ag-session', state: 'ag-state'
    })
    vi.mocked(adminAPI.antigravity.exchangeCode).mockReset().mockResolvedValue({ access_token: 'ag-access' })
    vi.mocked(adminAPI.antigravity.refreshAntigravityToken).mockReset().mockResolvedValue({ access_token: 'ag-access' })
    localStorage.clear()
    refreshLoginMock.mockReset()
    reauthorizeLoginMock.mockReset()
    convertToOAuthMock.mockReset()
    listMailProvidersMock.mockReset()
    listMailboxesMock.mockReset()
    clearErrorMock.mockReset()
    updateAccountMock.mockReset()
    applyOAuthCredentialsMock.mockReset()
    importCodexSessionMock.mockReset()
    createOpenAICodexPATMock.mockReset()
    createGrokFromSSOMock.mockReset()
    grokValidateSSOTokenMock.mockReset()
    grokBuildCredentialsMock.mockReset()
    grokBuildExtraInfoMock.mockReset()
    openAIValidateRefreshTokenMock.mockReset()
    openAIGenerateAuthUrlMock.mockReset()
    openAIGenerateWebAuthUrlMock.mockReset()
    openAIExchangeAuthCodeMock.mockReset()
    openAIExchangeWebAuthCodeMock.mockReset()
    openAIBuildCredentialsMock.mockReset()
    openAIBuildExtraInfoMock.mockReset()
    openAIResetStateMock.mockReset()
    Object.assign(openAIOAuthState.authUrl, { value: '' })
    Object.assign(openAIOAuthState.sessionId, { value: '' })
    Object.assign(openAIOAuthState.oauthState, { value: '' })
    Object.assign(openAIOAuthState.state, { value: '' })
    Object.assign(openAIOAuthState.loading, { value: false })
    Object.assign(openAIOAuthState.error, { value: '' })
    openAIResetStateMock.mockImplementation(() => {
      openAIOAuthState.authUrl.value = ''
      openAIOAuthState.sessionId.value = ''
      openAIOAuthState.oauthState.value = ''
      openAIOAuthState.loading.value = false
      openAIOAuthState.error.value = ''
    })
    Object.assign(claudeOAuthState.authUrl, { value: '' })
    Object.assign(claudeOAuthState.sessionId, { value: '' })
    Object.assign(claudeOAuthState.oauthState, { value: '' })
    Object.assign(claudeOAuthState.state, { value: '' })
    Object.assign(claudeOAuthState.loading, { value: false })
    Object.assign(claudeOAuthState.error, { value: '' })

    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' }
    ])
    listMailboxesMock.mockResolvedValue([
      { id: 10, provider_id: 1, email: 'login@example.com', mailbox: 'login', status: 'active', created_at: '', updated_at: '' }
    ])
    refreshLoginMock.mockResolvedValue({ id: 42, name: 'OpenAI Login' })
    reauthorizeLoginMock.mockResolvedValue({ id: 42, name: 'OpenAI Login' })
    convertToOAuthMock.mockResolvedValue({ id: 42, name: 'OpenAI OAuth', type: 'oauth' })
    applyOAuthCredentialsMock.mockResolvedValue({ id: 43, name: 'OpenAI OAuth', type: 'oauth' })
    importCodexSessionMock.mockResolvedValue({ total: 1, created: 0, updated: 1, skipped: 0, failed: 0 })
    createOpenAICodexPATMock.mockResolvedValue({ id: 43, name: 'OpenAI OAuth', type: 'oauth' })
    openAIGenerateAuthUrlMock.mockResolvedValue(true)
    openAIGenerateWebAuthUrlMock.mockResolvedValue(true)
    openAIValidateRefreshTokenMock.mockResolvedValue({ access_token: 'new-access', expires_at: 123, email: 'oauth@example.com' })
    openAIExchangeAuthCodeMock.mockResolvedValue({ access_token: 'code-access', refresh_token: 'code-refresh', email: 'oauth@example.com' })
    openAIExchangeWebAuthCodeMock.mockResolvedValue({ access_token: 'web-access', refresh_token: 'web-refresh', email: 'web@example.com' })
    openAIBuildCredentialsMock.mockImplementation((tokenInfo: Record<string, unknown>) => ({
      access_token: tokenInfo.access_token,
      expires_at: tokenInfo.expires_at,
      ...(tokenInfo.refresh_token ? { refresh_token: tokenInfo.refresh_token } : {})
    }))
    openAIBuildExtraInfoMock.mockImplementation((tokenInfo: Record<string, unknown>) => ({
      ...(tokenInfo.email ? { email: tokenInfo.email } : {})
    }))
  })

  it.each([undefined, 'default', 'ide'] as const)('inherits Antigravity request mode %s through OAuth and refresh-token reauthorization', async mode => {
    const account = {
      ...makeOpenAIOAuthAccount(), platform: 'antigravity', proxy_id: 7,
      extra: { keep_me: true, ...(mode ? { antigravity_request_mode: mode } : {}) }
    }
    const wrapper = mountModal(account)
    const setup = (wrapper.vm as any).$.setupState
    const flow = wrapper.getComponent(OAuthAuthorizationFlowStub)
    await setup.handleGenerateUrl()
    expect(adminAPI.antigravity.generateAuthUrl).toHaveBeenLastCalledWith({
      proxy_id: 7, ...(mode === 'ide' ? { request_mode: 'ide' } : {})
    })
    await flow.setData({ authCode: 'code' })
    await setup.handleExchangeCode()
    expect(adminAPI.antigravity.exchangeCode).toHaveBeenLastCalledWith({
      code: 'code', session_id: 'ag-session', state: 'ag-state', proxy_id: 7,
      ...(mode === 'ide' ? { request_mode: 'ide' } : {})
    })
    await setup.handleValidateRefreshToken('refresh-token')
    expect(adminAPI.antigravity.refreshAntigravityToken).toHaveBeenLastCalledWith('refresh-token', 7, mode === 'ide' ? 'ide' : 'default')
    expect(applyOAuthCredentialsMock).toHaveBeenLastCalledWith(account.id, expect.objectContaining({
      credentials: expect.objectContaining({ access_token: 'ag-access', refresh_token: 'refresh-token' })
    }))
    expect(updateAccountMock.mock.calls.at(-1)![1]).not.toHaveProperty('extra')
    expect(applyOAuthCredentialsMock.mock.calls.at(-1)![1]).not.toHaveProperty('extra')
    expect(account.extra.keep_me).toBe(true)
    wrapper.unmount()
  })

  it('resets the Antigravity authorization session when the account mode changes', async () => {
    const account = { ...makeOpenAIOAuthAccount(), platform: 'antigravity', extra: { antigravity_request_mode: 'ide' } }
    const wrapper = mountModal(account)
    const setup = (wrapper.vm as any).$.setupState
    await setup.handleGenerateUrl()
    expect(setup.antigravityOAuth.sessionId.value).toBe('ag-session')
    await wrapper.setProps({ account: { ...account, extra: { antigravity_request_mode: 'default' } } })
    expect(setup.antigravityOAuth.sessionId.value).toBe('')
    expect(setup.antigravityOAuth.state.value).toBe('')
    wrapper.unmount()
  })

  it.each([null, makeOpenAIOAuthAccount()])('mounts initially closed and resets OAuth state for account %j', async (account) => {
    openAIOAuthState.authUrl.value = 'https://example.com/stale-auth'
    openAIOAuthState.sessionId.value = 'stale-session'

    const wrapper = mountModal(account, { show: false })
    await flushPromises()

    expect(wrapper.find('[data-testid="base-dialog"]').exists()).toBe(false)
    expect(openAIResetStateMock).toHaveBeenCalledOnce()
    expect(openAIOAuthState.authUrl.value).toBe('')
    expect(openAIOAuthState.sessionId.value).toBe('')
    expect(listMailProvidersMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('mounts initially open and clears authorization state on close before reopening', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('email_otp_oauth')
    expect(openAIResetStateMock).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
    const flow = wrapper.getComponent(OAuthAuthorizationFlowStub)
    flow.vm.setManualCallback('pending-code', 'pending-state')
    openAIOAuthState.authUrl.value = 'https://example.com/pending-auth'
    openAIOAuthState.sessionId.value = 'pending-session'

    await wrapper.setProps({ show: false })

    expect(wrapper.find('[data-testid="base-dialog"]').exists()).toBe(false)
    expect(openAIResetStateMock).toHaveBeenCalledOnce()
    expect(openAIOAuthState.authUrl.value).toBe('')
    expect(openAIOAuthState.sessionId.value).toBe('')
    expect(flow.vm.authCode).toBe('')
    expect(flow.vm.oauthState).toBe('')

    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('email_otp_oauth')
    expect(wrapper.getComponent(OAuthAuthorizationFlowStub).vm.authCode).toBe('')
    expect(listMailProvidersMock).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('Kiro re-auth exposes Token Import and its input fields', async () => {
    updateAccountMock.mockResolvedValue({})
    clearErrorMock.mockResolvedValue({})
    const wrapper = mountModal({
      id: 77,
      name: 'Kiro OAuth',
      platform: 'kiro',
      type: 'oauth',
      proxy_id: null,
      credentials: { region: 'us-east-1', refresh_token: 'old-refresh' }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="base-dialog"]').attributes('data-width')).toBe('wide')
    expect(wrapper.find('[data-testid="reauth-kiro-oauth-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reauth-kiro-token-import-method"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="reauth-kiro-method-selector"]').classes()).toEqual(expect.arrayContaining(['border-[#b07fff]', 'bg-[#211d25]']))
    expect(wrapper.get('[data-testid="reauth-kiro-oauth-method-label"]').classes()).toEqual(expect.arrayContaining(['border-[#9f63ff]', 'bg-[#352f3d]']))
    expect(wrapper.find('[data-testid="admin-kiro-oauth-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="admin-kiro-token-import-panel"]').exists()).toBe(false)

    await wrapper.get('[data-testid="reauth-kiro-token-import-method"]').setValue(true)
    await flushPromises()

    expect(wrapper.find('[data-testid="admin-kiro-oauth-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-kiro-token-import-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-token-json-input"]').exists()).toBe(true)

    await wrapper.get('[data-testid="admin-kiro-import-submit"]').trigger('click')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledWith(77, {
      type: 'oauth',
      credentials: { region: 'us-east-1', refresh_token: 'kiro-import-refresh' }
    })
    expect(clearErrorMock).toHaveBeenCalledWith(77)
  })

  it('reauthorizes the current Grok account from a single SSO token', async () => {
    const account = {
      id: 55,
      name: 'Grok OAuth',
      platform: 'grok',
      type: 'oauth',
      proxy_id: 9,
      credentials: { access_token: 'old-access', refresh_token: 'old-refresh' }
    } as any
    const tokenInfo = {
      access_token: 'new-access',
      refresh_token: 'new-refresh',
      email: 'grok@example.com'
    }
    const credentials = { access_token: 'new-access', refresh_token: 'new-refresh' }
    const extra = { email: 'grok@example.com' }
    const updated = { ...account, credentials }
    grokValidateSSOTokenMock.mockResolvedValue(tokenInfo)
    grokBuildCredentialsMock.mockReturnValue(credentials)
    grokBuildExtraInfoMock.mockReturnValue(extra)
    applyOAuthCredentialsMock.mockResolvedValue(updated)
    const wrapper = mountModal(account)
    await flushPromises()

    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-refresh-token-option')).toBe('true')
    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-sso-option')).toBe('true')
    await wrapper.get('[data-testid="emit-import-sso"]').trigger('click')
    await flushPromises()

    expect(grokValidateSSOTokenMock).toHaveBeenCalledWith('sso-token', 9)
    expect(grokBuildCredentialsMock).toHaveBeenCalledWith(tokenInfo)
    expect(grokBuildExtraInfoMock).toHaveBeenCalledWith(tokenInfo)
    expect(applyOAuthCredentialsMock).toHaveBeenCalledWith(55, {
      type: 'oauth',
      credentials,
      extra
    })
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual(updated)
    expect(createGrokFromSSOMock).not.toHaveBeenCalled()
  })

  it.each([
    ['outlook', 'web'], ['imap', 'web'], ['outlook', 'oauth'], ['imap', 'oauth']
  ])('requires a configured eligible %s mailbox for %s email OTP reauthorization', async (type, target) => {
    const account = target === 'web' ? makeOpenAILoginAccount() : makeOpenAIOAuthAccount()
    listMailProvidersMock.mockResolvedValue([{ id: 1, name: type, enabled: true, type, is_default: true, config: {}, created_at: '', updated_at: '' }])
    const ready = { id: 10, provider_id: 1, email: 'login@example.com', mailbox: 'login@example.com', status: 'active', credentials_configured: true, bound_account_id: account.id, created_at: '', updated_at: '' }
    listMailboxesMock.mockResolvedValue([
      ready,
      { ...ready, id: 11, email: 'free+tag@example.com', bound_account_id: null },
      { ...ready, id: 12, email: 'pending@example.com', credentials_configured: false },
      { ...ready, id: 13, email: 'disabled@example.com', status: 'disabled' },
      { ...ready, id: 14, email: 'other@example.com', bound_account_id: 99 }
    ])
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await flushPromises()
    expect(listMailboxesMock).toHaveBeenCalledWith(1)
    const input = wrapper.get('[data-testid="reauth-openai-login-email-input"]')
    const submit = wrapper.get('[data-testid="reauth-openai-submit"]')
    await input.setValue('')
    await input.trigger('focus')
    await flushPromises()
    expect(wrapper.find('[data-testid="reauth-openai-login-mailbox-option-10"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reauth-openai-login-mailbox-option-11"]').exists()).toBe(true)
    for (const id of [12, 13, 14]) expect(wrapper.find(`[data-testid="reauth-openai-login-mailbox-option-${id}"]`).exists()).toBe(false)
    await input.setValue('unknown@example.com')
    await flushPromises()
    expect((submit.element as HTMLButtonElement).disabled).toBe(true)
    await submit.trigger('click')
    expect(wrapper.find('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(false)
    await input.setValue('free@example.com')
    await flushPromises()
    expect((submit.element as HTMLButtonElement).disabled).toBe(true)
    await input.setValue('FREE+TAG@EXAMPLE.COM')
    await flushPromises()
    expect((submit.element as HTMLButtonElement).disabled).toBe(false)
    await submit.trigger('click')
    await flushPromises()
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({ email: 'free+tag@example.com', mail_provider_id: 1, mailbox_id: 11 })
    wrapper.unmount()
  })

  it.each(['outlook', 'imap'])('uses the existing %s binding for conversion without expanding the payload', async type => {
    listMailProvidersMock.mockResolvedValue([{ id: 1, name: type, enabled: true, type, is_default: true, config: {}, created_at: '', updated_at: '' }])
    listMailboxesMock.mockResolvedValue([])
    const wrapper = mountModal()
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-convert-oauth"]').trigger('click')
    await flushPromises()
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toEqual({ proxy_id: 7 })
    wrapper.unmount()
  })

  it('keeps only unbound or same-account mailboxes for OpenAI Login re-auth', async () => {
    listMailboxesMock.mockResolvedValue([
      { id: 10, provider_id: 1, email: 'same@example.com', mailbox: 'same', status: 'active', bound_account_id: 42, created_at: '', updated_at: '' },
      { id: 11, provider_id: 1, email: 'free@example.com', mailbox: 'free', status: 'active', bound_account_id: null, created_at: '', updated_at: '' },
      { id: 12, provider_id: 1, email: 'other@example.com', mailbox: 'other', status: 'active', bound_account_id: 99, created_at: '', updated_at: '' }
    ])

    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('1')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('same')
    await flushPromises()
    expect(wrapper.text()).toContain('same@example.com')
    expect(wrapper.text()).not.toContain('other@example.com')

    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('free')
    await flushPromises()
    expect(wrapper.text()).toContain('free@example.com')
    expect(wrapper.text()).not.toContain('other@example.com')
  })

  it('initializes OpenAI Login re-auth email from account name when credentials email is empty', async () => {
    const account = { ...makeOpenAILoginAccount(), name: 'fallback@example.com', credentials: { mail_provider_id: 1, mailbox_id: 10 } }
    const wrapper = mountModal(account)
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('fallback@example.com')
  })

  it('uses saved mailbox metadata without loading mailbox options until the picker is opened', async () => {
    const wrapper = mountModal(makeOpenAILoginAccount())
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('login@example.com')
    expect(listMailboxesMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
    })

    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').trigger('focus')
    await flushPromises()
    expect(listMailboxesMock).toHaveBeenCalledTimes(1)
    expect(listMailboxesMock).toHaveBeenCalledWith(1)

    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').trigger('focus')
    await flushPromises()
    expect(listMailboxesMock).toHaveBeenCalledTimes(1)
  })

  it('loads mailbox options for a new provider only after the picker is opened', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    const wrapper = mountModal(makeOpenAILoginAccount())
    await flushPromises()

    expect(listMailboxesMock).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('2')
    await flushPromises()
    expect(listMailboxesMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').trigger('focus')
    await flushPromises()
    expect(listMailboxesMock).toHaveBeenCalledTimes(1)
    expect(listMailboxesMock).toHaveBeenCalledWith(2)
  })

  it('does not override manually typed re-auth email when account name changes', async () => {
    const account = { ...makeOpenAILoginAccount(), name: 'first@example.com', credentials: { mail_provider_id: 1, mailbox_id: 10 } }
    const wrapper = mountModal(account)
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('manual@example.com')
    await wrapper.setProps({ account: { ...account, name: 'second@example.com' } })
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('manual@example.com')
  })

  it('initializes OpenAI OAuth email OTP re-auth email from account name when credentials email is empty', async () => {
    const account = { ...makeOpenAIOAuthAccount(), name: 'oauth-name@example.com', credentials: { access_token: 'old-access', refresh_token: 'old-refresh' } }
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('oauth-name@example.com')
  })

  it('uses the saved OpenAI Login mail provider without loading mailboxes immediately', async () => {
    const wrapper = mountModal()
    await flushPromises()

    const providerSelect = wrapper.get('[data-testid="reauth-openai-login-provider-select"]').element as HTMLSelectElement
    expect(providerSelect.selectedIndex).toBe(1)
    expect(providerSelect.value).toBe('1')
    expect(providerSelect.selectedOptions[0]?.textContent).toContain('Inbucket')
    expect(listMailboxesMock).not.toHaveBeenCalled()
    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('login@example.com')
  })

  it('shows the convert-to-OAuth action for OpenAI Web accounts', async () => {
    const wrapper = mountModal()
    await flushPromises()

    expect(wrapper.get('[data-testid="reauth-openai-login-convert-oauth"]').text()).toContain('admin.accounts.openaiLogin.convertToOAuthButton')
    expect(wrapper.text()).not.toContain('admin.accounts.openaiLogin.convertToOAuthHint')
    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-show-codex-session-import-option')).toBe('true')
    expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('false')
    expect(flow.attributes('data-show-agent-identity-option')).toBe('false')
    expect(flow.attributes('data-show-codex-pat-option')).toBe('false')
  })

  it('shows multiple authorization methods for canonical OpenAI Web accounts', async () => {
    const wrapper = mountModal(makeOpenAIWebAccount())
    await flushPromises()

    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-mode')).toBe('default')
    expect(flow.attributes('data-show-manual-option')).toBe('true')
    expect(flow.attributes('data-show-email-otp-oauth-option')).toBe('true')
    expect(flow.attributes('data-show-codex-session-import-option')).toBe('true')
    expect(flow.attributes('data-show-agent-identity-option')).toBe('false')
    expect(flow.attributes('data-show-codex-pat-option')).toBe('false')
    expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('false')
    expect(wrapper.find('[data-testid="emit-codex-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="emit-refresh-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="emit-mobile-refresh-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="emit-agent-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="emit-pat-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="codex-cli-only-toggle"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reauth-openai-login-convert-oauth"]').exists()).toBe(true)
  })

  it('keeps Mobile RT, Agent Identity, Codex PAT, Codex Session and Refresh Token for ordinary OpenAI OAuth', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-codex-session-import-option')).toBe('true')
    expect(flow.attributes('data-show-agent-identity-option')).toBe('true')
    expect(flow.attributes('data-show-codex-pat-option')).toBe('true')
    expect(wrapper.find('[data-testid="emit-mobile-refresh-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="emit-agent-method"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="emit-pat-method"]').exists()).toBe(true)
  })

  it('uses OpenAI Web manual OAuth endpoints for canonical Web accounts', async () => {
    openAIOAuthState.sessionId.value = 'openai-session-id'
    openAIOAuthState.oauthState.value = 'openai-state'
    const updatedWebAccount = { id: 42, name: 'OpenAI Web', type: 'web', credentials: { access_token: 'server-applied' } }
    openAIExchangeWebAuthCodeMock.mockResolvedValue(updatedWebAccount)
    const wrapper = mountModal(makeOpenAIWebAccount())
    await flushPromises()

    await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
    await wrapper.get('[data-testid="emit-generate-url"]').trigger('click')
    ;(wrapper.getComponent(OAuthAuthorizationFlowStub).vm as any).setManualCallback('web-code', 'callback-state')
    await wrapper.get('[data-testid="emit-exchange-code"]').trigger('click')
    await flushPromises()

    expect(openAIGenerateWebAuthUrlMock).toHaveBeenCalledWith({
      proxyId: 7,
      clientId: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(openAIGenerateAuthUrlMock).not.toHaveBeenCalled()
    expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledWith(
      42,
      'web-code',
      'openai-session-id',
      'callback-state',
      7,
      OPENAI_WEB_PLATFORM_CLIENT_ID
    )
    expect(openAIExchangeAuthCodeMock).not.toHaveBeenCalled()
    expect(applyOAuthCredentialsMock).not.toHaveBeenCalled()
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual(updatedWebAccount)
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toMatchObject({ type: 'web' })
  })

  it.each(['rejected', 'empty'])('does not emit reauthorization success after a %s Web authorization response', async (response) => {
    openAIOAuthState.sessionId.value = 'openai-session-id'
    openAIOAuthState.oauthState.value = 'openai-state'
    if (response === 'rejected') openAIExchangeWebAuthCodeMock.mockRejectedValue(new Error('authorization failed'))
    else openAIExchangeWebAuthCodeMock.mockResolvedValue(null)
    const account = { ...makeOpenAIWebAccount(), status: 'error' as const, error_message: 'expired' }
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
    await wrapper.get('[data-testid="emit-generate-url"]').trigger('click')
    ;(wrapper.getComponent(OAuthAuthorizationFlowStub).vm as any).setManualCallback('web-code', 'callback-state')
    await wrapper.get('[data-testid="emit-exchange-code"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('reauthorized')).toBeFalsy()
    expect(wrapper.props('account')).toMatchObject({ status: 'error', error_message: 'expired' })
  })

  describe('OpenAI Web reauth client', () => {
    it.each([
      ['manual', 'emit-manual-method'],
      ['email_otp_oauth', 'emit-email-otp-method'],
      ['password_totp', 'emit-password-method']
    ])('keeps Excel App first while restoring the saved client for %s', async (method, testId) => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID }))
      await flushPromises()
      await wrapper.get(`[data-testid="${testId}"]`).trigger('click')
      const selector = wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]')
      expect(selector.findAll('option').map(option => [option.attributes('value'), option.text()])).toEqual([
        [OPENAI_WEB_EXCEL_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.excel'],
        [OPENAI_WEB_PLATFORM_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.platform'],
        [OPENAI_WEB_CHATGPT_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.chatgpt']
      ])
      expect((selector.element as HTMLSelectElement).value).toBe(OPENAI_WEB_CHATGPT_CLIENT_ID)
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe(method)
      wrapper.unmount()
    })

    it.each(['web', 'oauth'])('authorizes the resolved %s parent using its own client and account ID', async (type) => {
      const account = type === 'web' ? makeOpenAIWebAccount({ client_id: OPENAI_WEB_EXCEL_CLIENT_ID }) : makeOpenAIOAuthAccount()
      const wrapper = mountModal(account, {}, true)
      await flushPromises()
      await wrapper.get('input[value="refresh_token"]').setValue(true)
      expect(wrapper.find('[data-testid="openai-web-rt-client-select"]').exists()).toBe(type === 'web')
      await wrapper.get('textarea').setValue('rt-parent')
      await wrapper.findAll('button').find(button => button.text().includes('validateAndCreate'))!.trigger('click')
      await flushPromises()
      expect(applyOAuthCredentialsMock).toHaveBeenCalledWith(account.id, expect.objectContaining({ type }))
      expect(openAIValidateRefreshTokenMock).toHaveBeenCalledWith('rt-parent', account.proxy_id, type === 'web' ? OPENAI_WEB_EXCEL_CLIENT_ID : undefined)
    })

    it('keeps auth.json open and displays a server client mismatch error', async () => {
      openAIOAuthState.error = ref('')
      importCodexSessionMock.mockResolvedValue({ created: 0, updated: 0, failed: 1, errors: [{ index: 1, message: 'client_id mismatch' }], warnings: [] })
      const wrapper = mountModal(makeOpenAIWebAccount(), {}, true)
      await flushPromises()
      await wrapper.get('input[value="codex_session"]').setValue(true)
      await wrapper.get('[data-testid="openai-web-import-client-select"]').setValue(OPENAI_WEB_EXCEL_CLIENT_ID)
      await wrapper.get('textarea').setValue('{"access_token":"at-platform"}')
      await wrapper.findAll('button').find(button => button.text().includes('codexSessionImport'))!.trigger('click')
      await flushPromises()
      wrapper.vm.$forceUpdate()
      await flushPromises()
      expect(wrapper.text()).toContain('client_id mismatch')
      expect(wrapper.emitted('reauthorized')).toBeFalsy()
      expect(wrapper.emitted('close')).toBeFalsy()
      expect(applyOAuthCredentialsMock).not.toHaveBeenCalled()
    })
    it.each([{}, { session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, { client_id: 'unknown', session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }])('requires or restores a valid RT client in the real flow: %j', async (credentials) => {
      const wrapper = mountModal(makeOpenAIWebAccount(credentials), {}, true)
      await flushPromises()
      await wrapper.get('input[value="refresh_token"]').setValue(true)
      await wrapper.get('textarea').setValue('rt-preserved')
      const selector = wrapper.get('[data-testid="openai-web-rt-client-select"]')
      expect(wrapper.findAll('[data-testid="openai-web-rt-client-select"]')).toHaveLength(1)
      expect(selector.findAll('option').map(option => [option.attributes('value'), option.text()])).toEqual([
        ['', 'admin.accounts.openaiLogin.oauthClient.selectRequired'],
        [OPENAI_WEB_EXCEL_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.excel'],
        [OPENAI_WEB_PLATFORM_CLIENT_ID, 'admin.accounts.openaiLogin.oauthClient.platform']
      ])
      const saved = 'session' in credentials
      expect((selector.element as HTMLSelectElement).value).toBe(saved ? OPENAI_WEB_EXCEL_CLIENT_ID : '')
      const submit = wrapper.findAll('button').find(button => button.text().includes('validateAndCreate'))!
      expect(submit.attributes('disabled') !== undefined).toBe(!saved)
      if (!saved) {
        await submit.trigger('click')
        expect(openAIValidateRefreshTokenMock).not.toHaveBeenCalled()
      }
      await selector.setValue(OPENAI_WEB_PLATFORM_CLIENT_ID)
      await selector.setValue(OPENAI_WEB_EXCEL_CLIENT_ID)
      expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('rt-preserved')
      expect((wrapper.get('input[value="refresh_token"]').element as HTMLInputElement).checked).toBe(true)
      await submit.trigger('click')
      await flushPromises()
      expect(openAIValidateRefreshTokenMock).toHaveBeenCalledWith('rt-preserved', 7, OPENAI_WEB_EXCEL_CLIENT_ID)
      expect(applyOAuthCredentialsMock).toHaveBeenCalledWith(expect.any(Number), expect.objectContaining({ credentials: expect.objectContaining({ client_id: OPENAI_WEB_EXCEL_CLIENT_ID }) }))
    })

    it.each(['', OPENAI_WEB_CHATGPT_CLIENT_ID])('sends optional auth.json fallback from the real flow: %s', async (clientId) => {
      const wrapper = mountModal(makeOpenAIWebAccount(), {}, true)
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

    it('shows one shared OAuth client selector only for manual and email OTP authorization', async () => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }))
      await flushPromises()

      expect(wrapper.findAll('[data-testid="reauth-openai-web-oauth-client-select"]')).toHaveLength(1)

      await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
      const stepZero = wrapper.get('[data-testid="reauth-openai-web-oauth-client-field"]')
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
      expect(stepZero.element.previousElementSibling).toBe(
        wrapper.get('[data-testid="reauth-manual-oauth-instructions"]').element
      )
      expect(stepZero.element.nextElementSibling).toBe(
        wrapper.get('[data-testid="reauth-manual-oauth-step-one"]').element
      )
      expect(
        (wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').element as HTMLSelectElement).value
      ).toBe(OPENAI_WEB_PLATFORM_CLIENT_ID)

      for (const [testId, selector] of [['emit-refresh-method', 'openai-web-rt-client-select'], ['emit-codex-method', 'openai-web-import-client-select']]) {
        await wrapper.get(`[data-testid="${testId}"]`).trigger('click')
        expect(wrapper.findAll(`[data-testid="${selector}"]`)).toHaveLength(1)
      }

      await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')

      await wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').setValue(
        OPENAI_WEB_CHATGPT_CLIENT_ID
      )
      await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
      expect(
        (wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').element as HTMLSelectElement).value
      ).toBe(OPENAI_WEB_CHATGPT_CLIENT_ID)
      expect(wrapper.findAll('[data-testid="reauth-openai-web-oauth-client-select"]')).toHaveLength(1)
    })

    it.each([
      ['Platform→ChatGPT', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID],
      ['ChatGPT→Platform', OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID],
      ['Platform→Excel', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID],
      ['Excel→Platform', OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID]
    ])('keeps manual authorization selected when switching OAuth client %s', async (_direction, fromClientId, toClientId) => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: fromClientId }))
      await flushPromises()

      await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
      const previousMountId = wrapper.getComponent(OAuthAuthorizationFlowStub).attributes('data-mount-id')
      await wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').setValue(toClientId)
      await flushPromises()

      const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(rebuiltFlow.attributes('data-mount-id')).not.toBe(previousMountId)
      expect(rebuiltFlow.attributes('data-initial-input-method')).toBe('manual')
      expect(rebuiltFlow.attributes('data-input-method')).toBe('manual')
      expect(wrapper.find('[data-testid="reauth-openai-web-oauth-client-select"]').exists()).toBe(true)
    })

    it.each([
      ['Platform→ChatGPT', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID],
      ['ChatGPT→Platform', OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID]
    ])('keeps email OTP authorization selected when switching OAuth client %s', async (_direction, fromClientId, toClientId) => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: fromClientId }))
      await flushPromises()

      const previousFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      const previousMountId = previousFlow.attributes('data-mount-id')
      expect(previousFlow.attributes('data-input-method')).toBe('email_otp_oauth')
      await wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').setValue(toClientId)
      await flushPromises()

      const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(rebuiltFlow.attributes('data-mount-id')).not.toBe(previousMountId)
      expect(rebuiltFlow.attributes('data-initial-input-method')).toBe('email_otp_oauth')
      expect(rebuiltFlow.attributes('data-input-method')).toBe('email_otp_oauth')
      expect(wrapper.find('[data-testid="reauth-openai-submit"]').exists()).toBe(true)
    })

    it.each([
      ['Platform→ChatGPT', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_CHATGPT_CLIENT_ID],
      ['ChatGPT→Platform', OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID],
      ['Platform→Excel', OPENAI_WEB_PLATFORM_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID],
      ['Excel→Platform', OPENAI_WEB_EXCEL_CLIENT_ID, OPENAI_WEB_PLATFORM_CLIENT_ID]
    ])('clears stale OpenAI OAuth URL, session and state before rebuilding for client switch %s', async (_direction, fromClientId, toClientId) => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: fromClientId }))
      await flushPromises()

      await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
      openAIResetStateMock.mockClear()
      openAIOAuthState.authUrl.value = `https://openai.example/oauth?client_id=${fromClientId}&state=old-state`
      openAIOAuthState.sessionId.value = 'old-session-id'
      openAIOAuthState.oauthState.value = 'old-state'
      const previousFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      const previousMountId = previousFlow.attributes('data-mount-id')
      ;(previousFlow.vm as any).setManualCallback('old-code', 'old-state')

      await wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').setValue(toClientId)
      await flushPromises()

      const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(openAIResetStateMock).toHaveBeenCalledTimes(1)
      expect(openAIOAuthState.authUrl.value).toBe('')
      expect(openAIOAuthState.sessionId.value).toBe('')
      expect(openAIOAuthState.oauthState.value).toBe('')
      expect(rebuiltFlow.attributes('data-mount-id')).not.toBe(previousMountId)
      expect((rebuiltFlow.vm as any).authCode).toBe('')
      expect((rebuiltFlow.vm as any).oauthState).toBe('')

      ;(rebuiltFlow.vm as any).setManualCallback('old-code', 'old-state')
      await wrapper.get('[data-testid="emit-exchange-code"]').trigger('click')
      await flushPromises()
      expect(openAIExchangeWebAuthCodeMock).not.toHaveBeenCalled()
    })

    it('clears shared OAuth state and rebuilds the flow when account id changes under the same client', async () => {
      const account = makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID })
      const wrapper = mountModal(account)
      await flushPromises()

      openAIOAuthState.authUrl.value = 'https://openai.example/oauth?client_id=platform&state=account-a-state'
      openAIOAuthState.sessionId.value = 'account-a-session'
      openAIOAuthState.oauthState.value = 'account-a-state'
      await flushPromises()

      const previousFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      const previousMountId = previousFlow.attributes('data-mount-id')
      ;(previousFlow.vm as any).setManualCallback('old-account-code', 'old-account-state')
      expect(openAIOAuthState.authUrl.value).toContain('account-a-state')
      expect(openAIOAuthState.sessionId.value).toBe('account-a-session')
      openAIResetStateMock.mockClear()

      await wrapper.setProps({
        account: {
          ...account,
          id: 99,
          name: 'OpenAI Web B',
          credentials: { ...account.credentials, client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }
        }
      })
      await flushPromises()

      const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(openAIResetStateMock).toHaveBeenCalledTimes(1)
      expect(openAIOAuthState.authUrl.value).toBe('')
      expect(openAIOAuthState.sessionId.value).toBe('')
      expect(openAIOAuthState.oauthState.value).toBe('')
      expect(rebuiltFlow.attributes('data-mount-id')).not.toBe(previousMountId)
      expect((rebuiltFlow.vm as any).authCode).toBe('')
      expect((rebuiltFlow.vm as any).oauthState).toBe('')
    })

    it.each([
      { label: 'Web compatibility changes while account id and client stay the same', nextType: 'oauth' }
    ])('clears shared OAuth state and rebuilds the flow when $label', async ({ nextType }) => {
      const account = makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID })
      const wrapper = mountModal(account)
      await flushPromises()

      openAIOAuthState.authUrl.value = 'https://openai.example/oauth?client_id=platform&state=old-context-state'
      openAIOAuthState.sessionId.value = 'old-context-session'
      openAIOAuthState.oauthState.value = 'old-context-state'
      await flushPromises()

      const previousFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      const previousMountId = previousFlow.attributes('data-mount-id')
      ;(previousFlow.vm as any).setManualCallback('old-context-code', 'old-context-state')
      openAIResetStateMock.mockClear()

      await wrapper.setProps({
        account: {
          ...account,
          type: nextType,
          credentials: { ...account.credentials, client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }
        }
      })
      await flushPromises()

      const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(openAIResetStateMock).toHaveBeenCalledTimes(1)
      expect(openAIOAuthState.authUrl.value).toBe('')
      expect(openAIOAuthState.sessionId.value).toBe('')
      expect(openAIOAuthState.oauthState.value).toBe('')
      expect(rebuiltFlow.attributes('data-mount-id')).not.toBe(previousMountId)
      expect((rebuiltFlow.vm as any).authCode).toBe('')
      expect((rebuiltFlow.vm as any).oauthState).toBe('')
    })

    it.each([
      ['mobile_refresh_token', 'data-show-mobile-refresh-token-option'],
      ['agent_identity', 'data-show-agent-identity-option'],
      ['codex_pat', 'data-show-codex-pat-option']
    ])('defensively falls back from hidden %s to manual when an ordinary OAuth account changes to Web', async (method, hiddenProp) => {
      const wrapper = mountModal(makeOpenAIOAuthAccount())
      await flushPromises()

      ;(wrapper.getComponent(OAuthAuthorizationFlowStub).vm as any).setInputMethod(method)
      await flushPromises()

      await wrapper.setProps({
        account: {
          ...makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }),
          id: 44
        }
      })
      await flushPromises()

      const rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(rebuiltFlow.attributes(hiddenProp)).toBe('false')
      expect(rebuiltFlow.attributes('data-initial-input-method')).toBe('manual')
      expect(rebuiltFlow.attributes('data-input-method')).toBe('manual')
      expect(wrapper.find('[data-testid="reauth-openai-web-oauth-client-select"]').exists()).toBe(true)
    })

    it('falls back from Refresh Token to manual when the Web client changes to ChatGPT', async () => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }))
      await flushPromises()

      await wrapper.get('[data-testid="emit-refresh-method"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="reauth-openai-web-oauth-client-select"]').exists()).toBe(false)

      await wrapper.setProps({
        account: {
          ...makeOpenAIWebAccount({ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID }),
          id: 44
        }
      })
      await flushPromises()

      let rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(rebuiltFlow.attributes('data-show-refresh-token-option')).toBe('true')
      expect(rebuiltFlow.attributes('data-show-mobile-refresh-token-option')).toBe('false')
      expect(rebuiltFlow.attributes('data-initial-input-method')).toBe('manual')
      expect(rebuiltFlow.attributes('data-input-method')).toBe('manual')

      await wrapper.setProps({
        account: {
          ...makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }),
          id: 45
        }
      })
      await flushPromises()

      rebuiltFlow = wrapper.getComponent(OAuthAuthorizationFlowStub)
      expect(rebuiltFlow.attributes('data-show-refresh-token-option')).toBe('true')
      expect(rebuiltFlow.attributes('data-show-mobile-refresh-token-option')).toBe('false')
      expect(rebuiltFlow.attributes('data-initial-input-method')).toBe('manual')
      expect(rebuiltFlow.attributes('data-input-method')).toBe('manual')
    })

    it('restores Excel manual authorization on reopen and retains Excel for email OTP', async () => {
      const account = makeOpenAIWebAccount({ client_id: OPENAI_WEB_EXCEL_CLIENT_ID })
      const wrapper = mountModal(account)
      await flushPromises()
      const selector = () => wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]')
      expect((selector().element as HTMLSelectElement).value).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('manual')
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-refresh-token-option')).toBe('true')

      openAIOAuthState.authUrl.value = 'https://openai.example/oauth?state=excel-state'
      openAIOAuthState.sessionId.value = 'excel-session'
      openAIOAuthState.oauthState.value = 'excel-state'
      await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
      await flushPromises()
      expect(selector().find(`option[value="${OPENAI_WEB_EXCEL_CLIENT_ID}"]`).exists()).toBe(true)
      expect((selector().element as HTMLSelectElement).value).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
      await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
      await flushPromises()
      expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({
        client_id: OPENAI_WEB_EXCEL_CLIENT_ID
      })
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('email_otp_oauth')

      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true, account })
      await flushPromises()
      expect((selector().element as HTMLSelectElement).value).toBe(OPENAI_WEB_EXCEL_CLIENT_ID)
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe('manual')
    })

    it.each([
      [{ session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, OPENAI_WEB_EXCEL_CLIENT_ID],
      [{ session: { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID } }, OPENAI_WEB_PLATFORM_CLIENT_ID],
      [{ client_id: 123, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, OPENAI_WEB_EXCEL_CLIENT_ID],
      [{ client_id: ' ', session: { client_id: OPENAI_WEB_CHATGPT_CLIENT_ID } }, OPENAI_WEB_CHATGPT_CLIENT_ID],
      [{ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, OPENAI_WEB_PLATFORM_CLIENT_ID],
      [{ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID, session: { client_id: OPENAI_WEB_EXCEL_CLIENT_ID } }, OPENAI_WEB_CHATGPT_CLIENT_ID],
      [{ client_id: ` ${OPENAI_WEB_EXCEL_CLIENT_ID} `, session: { client_id: OPENAI_WEB_PLATFORM_CLIENT_ID } }, OPENAI_WEB_EXCEL_CLIENT_ID],
      [{ session: 'invalid' }, OPENAI_WEB_PLATFORM_CLIENT_ID],
      [{ client_id: 'unknown', session: { client_id: 'unknown-session' } }, OPENAI_WEB_PLATFORM_CLIENT_ID],
      [{ client_id: '' }, OPENAI_WEB_PLATFORM_CLIENT_ID],
      [{}, OPENAI_WEB_PLATFORM_CLIENT_ID]
    ])('restores the persisted client with safe session fallback on first open and reopen: %j', async (credentials, clientId) => {
      const account = makeOpenAIWebAccount(credentials)
      const wrapper = mountModal(account)
      await flushPromises()
      const selector = () => wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]')
      expect((selector().element as HTMLSelectElement).value).toBe(clientId)
      await selector().setValue(clientId === OPENAI_WEB_EXCEL_CLIENT_ID ? OPENAI_WEB_PLATFORM_CLIENT_ID : OPENAI_WEB_EXCEL_CLIENT_ID)
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true, account })
      await flushPromises()
      expect((selector().element as HTMLSelectElement).value).toBe(clientId)
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-input-method')).toBe(
        clientId === OPENAI_WEB_EXCEL_CLIENT_ID ? 'manual' : 'email_otp_oauth'
      )
      wrapper.unmount()
    })

    it.each([
      {
        label: 'rotated token and readonly session metadata',
        tokenInfo: { refresh_token: 'rotated-refresh', expires_at: 123 },
        storedCredentials: { session: Object.freeze({ client_id: OPENAI_WEB_EXCEL_CLIENT_ID }) },
        expectedCredentials: { refresh_token: 'rotated-refresh', expires_at: 123 }
      },
      {
        label: 'omitted token and redacted empty session',
        tokenInfo: {},
        storedCredentials: { session: Object.freeze({}) },
        expectedCredentials: { refresh_token: 'new-refresh' }
      },
      {
        label: 'empty token and missing session',
        tokenInfo: { refresh_token: '' },
        storedCredentials: {},
        expectedCredentials: { refresh_token: 'new-refresh' }
      }
    ])('only saves refreshed Web credentials for $label', async ({ tokenInfo, storedCredentials, expectedCredentials }) => {
      openAIValidateRefreshTokenMock.mockResolvedValue({ access_token: 'renewed', ...tokenInfo })
      openAIBuildExtraInfoMock.mockReturnValue(undefined)
      const account = makeOpenAIWebAccount({
        client_id: OPENAI_WEB_EXCEL_CLIENT_ID,
        expires_at: 100,
        ...storedCredentials
      })
      const wrapper = mountModal({ ...account, credentials_status: { has_refresh_token: true } })
      await flushPromises()
      await wrapper.get('[data-testid="emit-validate-refresh-token"]').trigger('click')
      await flushPromises()

      expect(applyOAuthCredentialsMock.mock.calls).toStrictEqual([[account.id, {
        type: 'web',
        credentials: {
          access_token: 'renewed',
          client_id: OPENAI_WEB_EXCEL_CLIENT_ID,
          ...expectedCredentials
        }
      }]])
      wrapper.unmount()
    })

    it('restores saved ChatGPT OAuth client and offers a separate Web RT client choice', async () => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID }))
      await flushPromises()

      expect((wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').element as HTMLSelectElement).value).toBe(
        OPENAI_WEB_CHATGPT_CLIENT_ID
      )
      const flow = wrapper.get('[data-testid="oauth-flow"]')
      expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
      expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('false')
    })

    it('restores saved ChatGPT client when reopening the same account after close', async () => {
      const account = makeOpenAIWebAccount({ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID })
      const wrapper = mountModal(account)
      await flushPromises()

      expect((wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').element as HTMLSelectElement).value).toBe(
        OPENAI_WEB_CHATGPT_CLIENT_ID
      )

      await wrapper.setProps({ show: false })
      await flushPromises()
      await wrapper.setProps({ show: true, account })
      await flushPromises()

      expect((wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').element as HTMLSelectElement).value).toBe(
        OPENAI_WEB_CHATGPT_CLIENT_ID
      )
      expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-refresh-token-option')).toBe('true')

      await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
      await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
      await flushPromises()

      expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({
        client_id: OPENAI_WEB_CHATGPT_CLIENT_ID
      })
    })

    it.each([OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID])('passes selected client %s to Web auth URL and code exchange', async (clientId) => {
      openAIGenerateWebAuthUrlMock.mockImplementation(async () => {
        openAIOAuthState.authUrl.value = 'https://openai.example/oauth?client_id=chatgpt&state=chatgpt-state'
        openAIOAuthState.sessionId.value = 'chatgpt-session-id'
        openAIOAuthState.oauthState.value = 'chatgpt-state'
        return true
      })
      openAIExchangeWebAuthCodeMock.mockResolvedValue({ id: 42, name: 'OpenAI Web', type: 'web' })
      const wrapper = mountModal(makeOpenAIWebAccount())
      await flushPromises()

      await wrapper.get('[data-testid="emit-manual-method"]').trigger('click')
      await wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').setValue(clientId)
      await wrapper.get('[data-testid="emit-generate-url"]').trigger('click')
      await flushPromises()
      ;(wrapper.getComponent(OAuthAuthorizationFlowStub).vm as any).setManualCallback('web-code', 'callback-state')
      await wrapper.get('[data-testid="emit-exchange-code"]').trigger('click')
      await flushPromises()

      expect(openAIGenerateWebAuthUrlMock).toHaveBeenCalledWith({
        proxyId: 7,
        clientId
      })
      expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledWith(
        42,
        'web-code',
        'chatgpt-session-id',
        'callback-state',
        7,
        clientId
      )
    })

    it('keeps ordinary Refresh Token for Platform client and sends client_id in email OTP payload', async () => {
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }))
      await flushPromises()

      expect((wrapper.get('[data-testid="reauth-openai-web-oauth-client-select"]').element as HTMLSelectElement).value).toBe(
        OPENAI_WEB_PLATFORM_CLIENT_ID
      )
      const flow = wrapper.get('[data-testid="oauth-flow"]')
      expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
      expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('false')

      await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
      await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
      await flushPromises()

      expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toMatchObject({
        client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
      })
    })

    it('validates Web refresh tokens with the selected Platform client', async () => {
      applyOAuthCredentialsMock.mockResolvedValue({ id: 42, name: 'OpenAI Web', type: 'web' })
      const wrapper = mountModal(makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID }))
      await flushPromises()

      await wrapper.get('[data-testid="emit-validate-refresh-token"]').trigger('click')
      await flushPromises()

      expect(openAIValidateRefreshTokenMock).toHaveBeenCalledWith(
        'new-refresh',
        7,
        OPENAI_WEB_PLATFORM_CLIENT_ID
      )
      expect(applyOAuthCredentialsMock).toHaveBeenCalledWith(42, expect.objectContaining({
        type: 'web',
        credentials: expect.objectContaining({
          refresh_token: 'new-refresh',
          client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
        })
      }))
      expect(updateAccountMock).not.toHaveBeenCalled()
      expect(clearErrorMock).not.toHaveBeenCalled()
    })
  })

  it('imports Codex sessions as web when reauthorizing canonical OpenAI Web accounts', async () => {
    clearErrorMock.mockResolvedValue({ id: 42, name: 'OpenAI Web', type: 'web' })
    const wrapper = mountModal(makeOpenAIWebAccount())
    await flushPromises()

    await wrapper.get('[data-testid="emit-import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledWith(expect.objectContaining({
      account_id: 42,
      type: 'web',
      content: 'codex-session-json',
      name: 'OpenAI Web',
      proxy_id: 7,
      update_existing: true
    }))
    expect(clearErrorMock).not.toHaveBeenCalled()
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual(expect.objectContaining({
      id: 42,
      name: 'OpenAI Web',
      type: 'web',
      status: 'active',
      error_message: ''
    }))
  })

  it('updates the current OpenAI account when importing a Codex PAT', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    await wrapper.get('[data-testid="emit-import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock).toHaveBeenCalledWith({
      account_id: 43,
      access_token: 'at-personal-token',
      proxy_id: 8
    })
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toMatchObject({ id: 43, type: 'oauth' })
  })

  it('binds OpenAI Web manual auth UI and exchange to OpenAI OAuth state instead of Claude state without applying OAuth credentials', async () => {
    openAIOAuthState.authUrl.value = 'https://openai.example/oauth?state=openai-state'
    openAIOAuthState.sessionId.value = 'openai-session-id'
    openAIOAuthState.oauthState.value = 'openai-state'
    openAIOAuthState.loading.value = true
    openAIOAuthState.error.value = 'openai-error'
    claudeOAuthState.authUrl.value = 'https://claude.example/oauth?state=claude-state'
    claudeOAuthState.sessionId.value = 'claude-session-id'
    claudeOAuthState.oauthState.value = 'claude-state'
    claudeOAuthState.loading.value = false
    claudeOAuthState.error.value = 'claude-error'
    const updatedWebAccount = { id: 42, name: 'OpenAI Web', type: 'web', credentials: { access_token: 'server-applied' } }
    openAIExchangeWebAuthCodeMock.mockResolvedValue(updatedWebAccount)

    const wrapper = mountModal(makeOpenAIWebAccount())
    await flushPromises()

    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-mode')).toBe('default')
    expect(flow.attributes('data-auth-url')).toBe('https://openai.example/oauth?state=openai-state')
    expect(flow.attributes('data-session-id')).toBe('openai-session-id')
    expect(flow.attributes('data-loading')).toBe('true')
    expect(flow.attributes('data-error')).toBe('openai-error')
    expect(flow.attributes('data-auth-url')).not.toBe('https://claude.example/oauth?state=claude-state')

    ;(wrapper.getComponent(OAuthAuthorizationFlowStub).vm as any).setManualCallback('web-code', 'callback-state')
    await wrapper.get('[data-testid="emit-exchange-code"]').trigger('click')
    await flushPromises()

    expect(openAIExchangeWebAuthCodeMock).toHaveBeenCalledWith(
      42,
      'web-code',
      'openai-session-id',
      'callback-state',
      7,
      OPENAI_WEB_PLATFORM_CLIENT_ID
    )
    expect(openAIExchangeWebAuthCodeMock.mock.calls[0]).not.toContain('refresh_token')
    expect(openAIValidateRefreshTokenMock).not.toHaveBeenCalled()
    expect(openAIBuildCredentialsMock).not.toHaveBeenCalled()
    expect(openAIBuildExtraInfoMock).not.toHaveBeenCalled()
    expect(applyOAuthCredentialsMock).not.toHaveBeenCalled()
    expect(openAIExchangeWebAuthCodeMock).not.toHaveBeenCalledWith(
      42,
      'web-code',
      'claude-session-id',
      expect.any(String),
      7
    )
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual(updatedWebAccount)
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toMatchObject({ type: 'web' })
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('opens flow log modal instead of directly converting OpenAI Login to OAuth', async () => {
    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-convert-oauth"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('convert-to-oauth')
    expect(wrapper.get('[data-testid="openai-login-flow-account-id"]').text()).toBe('42')
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toEqual({ proxy_id: 7 })
    expect(convertToOAuthMock).not.toHaveBeenCalled()
    expect(reauthorizeLoginMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="openai-login-flow-complete"]').trigger('click')
    await flushPromises()

    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual({ id: 42, name: 'OpenAI OAuth', type: 'oauth' })
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('aligns OpenAI Login re-auth with the create-account authorization page and keeps convert-to-OAuth', async () => {
    const wrapper = mountModal()
    await flushPromises()

    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-platform')).toBe('openai')
    expect(flow.attributes('data-show-manual-option')).toBe('true')
    expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('false')
    expect(flow.attributes('data-show-codex-session-import-option')).toBe('true')
    expect(flow.attributes('data-show-agent-identity-option')).toBe('false')
    expect(flow.attributes('data-show-codex-pat-option')).toBe('false')
    expect(flow.attributes('data-show-email-otp-oauth-option')).toBe('true')
    expect(flow.attributes('data-email-otp-oauth-auth-label')).toBe('admin.accounts.openaiLogin.emailOtp')
    expect(wrapper.find('[data-testid="reauth-openai-login-mailbox-select"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="reauth-openai-login-submit"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="reauth-openai-login-convert-oauth"]').exists()).toBe(true)

    const emailOtpSlotHtml = wrapper.get('[data-testid="oauth-flow"]').html()
    expect(emailOtpSlotHtml.indexOf('reauth-openai-login-email-input')).toBeLessThan(
      emailOtpSlotHtml.indexOf('reauth-openai-oauth-proxy-selector')
    )
    expect(wrapper.get('[data-testid="reauth-openai-oauth-proxy-selector"]').attributes('data-null-label')).toBe('admin.accounts.openaiLogin.useAccountProxy')

    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('reauthorize')
    expect(payload).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(payload).not.toHaveProperty('proxy_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
    expect(reauthorizeLoginMock).not.toHaveBeenCalled()
    expect(refreshLoginMock).not.toHaveBeenCalled()
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect(clearErrorMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="openai-login-flow-complete"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual({ id: 42, name: 'OpenAI OAuth', type: 'oauth' })
  })

  it('uses selected temporary proxy for OpenAI Login email OTP reauth without proxy_id', async () => {
    const wrapper = mountModal(undefined, {
      proxies: [{ id: 9, name: 'Login Proxy', protocol: 'http', host: 'proxy.local', port: 8080, enabled: true }]
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="reauth-openai-oauth-proxy-selector"]').attributes('data-null-label')).toBe('admin.accounts.openaiLogin.useAccountProxy')
    await wrapper.get('[data-testid="reauth-select-oauth-proxy"]').trigger('click')
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toEqual({
      email: 'login@example.com',
      mail_provider_id: 1,
      mailbox_id: 10,
      oauth_proxy_id: 9,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(payload).not.toHaveProperty('proxy_id')
  })

  it('restores and persists the last OpenAI email OTP OAuth proxy for reauth', async () => {
    localStorage.setItem('openai-email-otp-oauth-proxy-id', '9')
    const wrapper = mountModal(undefined, {
      proxies: [{ id: 9, name: 'Login Proxy', protocol: 'http', host: 'proxy.local', port: 8080, enabled: true }]
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="reauth-openai-oauth-proxy-selector"]').attributes('data-model-value')).toBe('9')

    await wrapper.get('[data-testid="reauth-clear-oauth-proxy"]').trigger('click')
    await flushPromises()
    expect(localStorage.getItem('openai-email-otp-oauth-proxy-id')).toBeNull()

    await wrapper.get('[data-testid="reauth-select-oauth-proxy"]').trigger('click')
    await flushPromises()
    expect(localStorage.getItem('openai-email-otp-oauth-proxy-id')).toBe('9')
  })

  it('restores account-name email instead of keeping mailbox-filled email when switching provider', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    listMailboxesMock.mockImplementation(async (providerId: number) => providerId === 1
      ? [{ id: 10, provider_id: 1, email: 'mailbox-one@example.com', mailbox: 'one', status: 'active', bound_account_id: 42, created_at: '', updated_at: '' }]
      : [{ id: 20, provider_id: 2, email: 'mailbox-two@example.com', mailbox: 'two', status: 'active', bound_account_id: null, created_at: '', updated_at: '' }]
    )
    const account = { ...makeOpenAILoginAccount(), name: 'account@example.com', credentials: { mail_provider_id: 1, mailbox_id: 10 } }
    const wrapper = mountModal(account)
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('1')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('mailbox')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-mailbox-option-10"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('mailbox-one@example.com')

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('2')
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('account@example.com')
  })

  it('keeps manually typed OpenAI Login email when switching mail provider', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('1')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('manual@example.com')
    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('2')
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('manual@example.com')
  })

  it('keeps OpenAI Login email when switching mail provider and reauthorizes with the selected provider mailbox', async () => {
    listMailProvidersMock.mockResolvedValue([
      { id: 1, name: 'Inbucket', enabled: true, type: 'inbucket', is_default: true, config: {}, created_at: '', updated_at: '' },
      { id: 2, name: 'Mailpit', enabled: true, type: 'mailpit', is_default: false, config: {}, created_at: '', updated_at: '' }
    ])
    listMailboxesMock.mockImplementation(async (providerId: number) => {
      if (providerId === 2) {
        return [
          { id: 20, provider_id: 2, email: 'two@example.com', mailbox: 'two', status: 'active', bound_account_id: null, created_at: '', updated_at: '' }
        ]
      }
      return [
        { id: 10, provider_id: 1, email: 'login@example.com', mailbox: 'login', status: 'active', bound_account_id: 42, created_at: '', updated_at: '' }
      ]
    })

    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('1')
    await flushPromises()
    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('login@example.com')

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('2')
    await flushPromises()

    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('login@example.com')
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('two')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-mailbox-option-20"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toEqual({
      email: 'two@example.com',
      mail_provider_id: 2,
      mailbox_id: 20,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(payload).not.toHaveProperty('proxy_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
  })

  it('reauthorizes OpenAI Web accounts with the canonical type', async () => {
    clearErrorMock.mockResolvedValue({ id: 42, name: 'OpenAI Web', type: 'web' })
    const wrapper = mountModal()
    await flushPromises()

    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-show-manual-option')).toBe('true')
    expect(flow.attributes('data-show-codex-session-import-option')).toBe('true')
    expect(flow.attributes('data-show-email-otp-oauth-option')).toBe('true')

    await wrapper.get('[data-testid="emit-import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
    expect(importCodexSessionMock.mock.calls[0]?.[0]).toMatchObject({
      account_id: 42,
      type: 'web',
      content: 'codex-session-json',
      name: 'OpenAI Login',
      proxy_id: 7,
      update_existing: true
    })
    expect(clearErrorMock).not.toHaveBeenCalled()
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual(expect.objectContaining({
      id: 42,
      name: 'OpenAI Login',
      type: 'web',
      status: 'active',
      error_message: ''
    }))
  })

  it('reauthorizes with a custom email without selecting mailbox', async () => {
    const wrapper = mountModal()
    await flushPromises()

    const emailInput = wrapper.get('[data-testid="reauth-openai-login-email-input"]')
    await emailInput.setValue('custom@example.com')

    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('reauthorize')
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toEqual({
      email: 'custom@example.com',
      mail_provider_id: 1,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(payload).not.toHaveProperty('proxy_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
    expect(reauthorizeLoginMock).not.toHaveBeenCalled()
    expect(refreshLoginMock).not.toHaveBeenCalled()
  })

  it('fills email input from selected mailbox and includes mailbox_id in payload', async () => {
    listMailboxesMock.mockResolvedValue([
      { id: 10, provider_id: 1, email: 'login@example.com', mailbox: 'login', status: 'active', created_at: '', updated_at: '' },
      { id: 11, provider_id: 1, email: 'selected@example.com', mailbox: 'selected', status: 'active', created_at: '', updated_at: '' }
    ])

    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('1')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('selected')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-mailbox-option-11"]').trigger('click')
    await flushPromises()

    const emailInput = wrapper.get('[data-testid="reauth-openai-login-email-input"]')
    expect((emailInput.element as HTMLInputElement).value).toBe('selected@example.com')

    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('reauthorize')
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toEqual({
      email: 'selected@example.com',
      mail_provider_id: 1,
      mailbox_id: 11,
      client_id: OPENAI_WEB_PLATFORM_CLIENT_ID
    })
    expect(payload).not.toHaveProperty('proxy_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
    expect(reauthorizeLoginMock).not.toHaveBeenCalled()
    expect(refreshLoginMock).not.toHaveBeenCalled()
  })

  it('passes create-page OpenAI OAuth auth methods into the re-auth flow', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    expect(wrapper.get('[data-testid="base-dialog"]').attributes('data-width')).toBe('wide')
    const flow = wrapper.get('[data-testid="oauth-flow"]')
    expect(flow.attributes('data-platform')).toBe('openai')
    expect(flow.attributes('data-show-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-mobile-refresh-token-option')).toBe('true')
    expect(flow.attributes('data-show-codex-session-import-option')).toBe('true')
    expect(flow.attributes('data-show-agent-identity-option')).toBe('true')
    expect(flow.attributes('data-show-codex-pat-option')).toBe('true')
    expect(flow.attributes('data-show-email-otp-oauth-option')).toBe('true')
    expect(flow.attributes('data-show-cookie-option')).toBe('false')
    expect(flow.attributes('data-allow-multiple')).toBe('false')
  })

  it.each([
    ['emit-validate-refresh-token', 'new-access', 'new-refresh'],
    ['emit-validate-mobile-refresh-token', 'new-access', 'mobile-refresh'],
    ['emit-exchange-code', 'code-access', 'code-refresh']
  ])('Excel shadow %s submits fresh authentication without its routing credentials', async (action, accessToken, refreshToken) => {
    const parentCredentials = { model_mapping: { parent: 'parent-model' }, header_overrides: { 'X-Parent': 'parent' }, access_token: 'parent-old' }
    const originalParentRouting = structuredClone(parentCredentials)
    const shadow = { ...makeOpenAIOAuthAccount(), id: 143, parent_account_id: 43, upstream_protocol: 'excel', credentials: {
      model_mapping: { shadow: 'shadow-model' }, header_overrides: { 'X-Shadow': 'shadow' }, access_token: 'shadow-old', refresh_token: 'shadow-old-refresh'
    } }
    const originalShadowCredentials = structuredClone(shadow.credentials)
    applyOAuthCredentialsMock.mockImplementation(async (_id, payload) => {
      Object.assign(parentCredentials, payload.credentials)
      return shadow
    })
    const wrapper = mountModal(shadow)
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.excelSharedResourceHint')
    if (action === 'emit-exchange-code') {
      openAIOAuthState.sessionId.value = 'shadow-auth-session'
      openAIOAuthState.oauthState.value = 'shadow-auth-state'
      ;(wrapper.getComponent(OAuthAuthorizationFlowStub).vm as any).setManualCallback('shadow-code', 'shadow-auth-state')
    }
    await wrapper.get(`[data-testid="${action}"]`).trigger('click')
    await flushPromises()
    expect(applyOAuthCredentialsMock).toHaveBeenCalledTimes(1)
    const [id, payload] = applyOAuthCredentialsMock.mock.calls[0]
    expect(id).toBe(143)
    expect(payload.type).toBe('oauth')
    expect(payload.credentials).toMatchObject({ access_token: accessToken, refresh_token: refreshToken })
    expect(payload.credentials).not.toHaveProperty('model_mapping')
    expect(payload.credentials).not.toHaveProperty('header_overrides')
    expect(parentCredentials.model_mapping).toEqual(originalParentRouting.model_mapping)
    expect(parentCredentials.header_overrides).toEqual(originalParentRouting.header_overrides)
    expect(shadow.credentials).toEqual(originalShadowCredentials)
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual(shadow)
    wrapper.unmount()
  })

  it('reauthorizes an existing OpenAI OAuth account with refresh token input', async () => {
    applyOAuthCredentialsMock.mockResolvedValue({ id: 43, name: 'OpenAI OAuth', type: 'oauth' })
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    await wrapper.get('[data-testid="emit-validate-refresh-token"]').trigger('click')
    await flushPromises()

    expect(openAIValidateRefreshTokenMock).toHaveBeenCalledWith('new-refresh', 8, undefined)
    expect(applyOAuthCredentialsMock).toHaveBeenCalledWith(43, {
      type: 'oauth',
      credentials: expect.objectContaining({
        email: 'oauth@example.com',
        access_token: 'new-access',
        refresh_token: 'new-refresh',
        expires_at: 123
      }),
      extra: { email: 'oauth@example.com' }
    })
    expect(clearErrorMock).not.toHaveBeenCalled()
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual({ id: 43, name: 'OpenAI OAuth', type: 'oauth' })
  })

  it('reauthorizes an existing OpenAI OAuth account with mobile refresh token input', async () => {
    applyOAuthCredentialsMock.mockResolvedValue({ id: 43, name: 'OpenAI OAuth', type: 'oauth' })
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    await wrapper.get('[data-testid="emit-validate-mobile-refresh-token"]').trigger('click')
    await flushPromises()

    expect(openAIValidateRefreshTokenMock).toHaveBeenCalledWith('mobile-refresh', 8, 'app_LlGpXReQgckcGGUo2JrYvtJK')
    expect(applyOAuthCredentialsMock).toHaveBeenCalledWith(43, {
      type: 'oauth',
      credentials: expect.objectContaining({
        client_id: 'app_LlGpXReQgckcGGUo2JrYvtJK',
        refresh_token: 'mobile-refresh'
      }),
      extra: { email: 'oauth@example.com' }
    })
    expect(updateAccountMock).not.toHaveBeenCalled()
  })

  it.each([
    ['Codex', makeOpenAIOAuthAccount()],
    ['Platform', makeOpenAIWebAccount({ client_id: OPENAI_WEB_PLATFORM_CLIENT_ID })],
    ['ChatGPT Web', makeOpenAIWebAccount({ client_id: OPENAI_WEB_CHATGPT_CLIENT_ID })],
    ['Excel', makeOpenAIWebAccount({ client_id: OPENAI_WEB_EXCEL_CLIENT_ID })]
  ])('reauthorizes %s with saved password presence and manual TOTP', async (_target, fixture) => {
    const account = { ...fixture, credentials_status: { has_password: true, has_totp_secret: true } }
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    expect(wrapper.get('[data-testid="reauth-openai-submit"]').text()).toBe('admin.accounts.openaiLogin.passwordTotp.reauthButton')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe(fixture.credentials.email)
    expect((wrapper.get('[data-testid="openai-totp-secret"]').element as HTMLInputElement).value).toBe('')
    const password = wrapper.get('[data-testid="openai-password-input"]')
    expect((password.element as HTMLInputElement).value).toBe('')
    expect(password.attributes('placeholder')).toContain('saved')
    await wrapper.get('[data-testid="openai-totp-mode"]').setValue('manual')
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()
    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({ login_method: 'password_totp', totp_mode: 'manual' })
    if (fixture.credentials.client_id) expect(payload.client_id).toBe(fixture.credentials.client_id)
    expect(payload.password).toBeUndefined()
    expect(payload.totp_secret).toBeUndefined()
    expect(wrapper.find('[data-testid="reauth-openai-login-provider-select"]').exists()).toBe(false)
  })

  it.each([
    [{ email: ' new@example.com ', authorized_email: 'old@example.com', session: { email: 'session@example.com' } }, 'Account', 'new@example.com'],
    [{ session: { email: ' session@example.com ' } }, 'Account', 'session@example.com'],
    [{ authorized_email: 'identity@example.com' }, 'Account', 'identity@example.com'],
    [{}, 'legacy@example.com', 'legacy@example.com'],
    [{}, 'Account', ''],
    [{ id_token: 'eyJhbGciOiJub25lIn0.eyJlbWFpbCI6InRva2VuQGV4YW1wbGUuY29tIn0.', password: 'stored-password', totp_secret: 'stored-secret' }, 'Account', '']
  ])('prefills password login from safe account metadata: %j', async (credentials, name, expected) => {
    const wrapper = mountModal({ ...makeOpenAIOAuthAccount(), credentials, name })
    await flushPromises()
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe(expected)
    expect((wrapper.get('[data-testid="openai-password-input"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('[data-testid="openai-totp-secret"]').element as HTMLInputElement).value).toBe('')
  })

  it('initializes password email on account changes and clears entered secrets', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('edited@example.com')
    await wrapper.get('[data-testid="openai-password-input"]').setValue('entered-password')
    await wrapper.get('[data-testid="openai-totp-secret"]').setValue('entered-secret')
    await wrapper.setProps({ account: makeOpenAIWebAccount({ email: 'second@example.com', password: 'stored-password', totp_secret: 'stored-secret' }) })
    await flushPromises()
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('second@example.com')
    expect((wrapper.get('[data-testid="openai-password-input"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('[data-testid="openai-totp-secret"]').element as HTMLInputElement).value).toBe('')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('second@example.com')
  })

  it('retains edited email while clearing secrets after closing the login flow', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('edited@example.com')
    await wrapper.get('[data-testid="openai-password-input"]').setValue('entered-password')
    await wrapper.get('[data-testid="openai-totp-secret"]').setValue('entered-secret')
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()
    wrapper.findAllComponents(OpenAILoginFlowLogModalStub).find((modal) => modal.props('show'))!.vm.$emit('close')
    await flushPromises()
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('edited@example.com')
    expect((wrapper.get('[data-testid="openai-password-input"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('[data-testid="openai-totp-secret"]').element as HTMLInputElement).value).toBe('')
  })

  it('preserves edited password email when switching authorization methods', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('edited@example.com')
    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('edited@example.com')
    await wrapper.get('[data-testid="openai-password-email"]').setValue('')
    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await wrapper.get('[data-testid="emit-password-method"]').trigger('click')
    expect((wrapper.get('[data-testid="openai-password-email"]').element as HTMLInputElement).value).toBe('')
  })

  it('keeps account proxy out of OpenAI OAuth email OTP reauth payload by default', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('oauth@example.com')
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({
      email: 'oauth@example.com'
    })
    expect(payload).not.toHaveProperty('proxy_id')
    expect(payload).not.toHaveProperty('oauth_proxy_id')
    expect(wrapper.get('[data-testid="reauth-openai-submit"]').text()).toBe('admin.accounts.openaiLogin.reauthButton')
  })

  it('uses selected temporary proxy for OpenAI OAuth email OTP reauth without proxy_id', async () => {
    const wrapper = mountModal(makeOpenAIOAuthAccount(), {
      proxies: [{ id: 9, name: 'OAuth Proxy', protocol: 'http', host: 'proxy.local', port: 8080, enabled: true }]
    })
    await flushPromises()

    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="reauth-openai-oauth-proxy-selector"]').attributes('data-null-label')).toBe('admin.accounts.openaiLogin.useAccountProxy')
    await wrapper.get('[data-testid="reauth-select-oauth-proxy"]').trigger('click')
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('oauth@example.com')
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    const payload = JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())
    expect(payload).toMatchObject({
      email: 'oauth@example.com',
      oauth_proxy_id: 9
    })
    expect(payload).not.toHaveProperty('proxy_id')
  })

  it('opens OpenAI OAuth email OTP reauthorization flow and uses wide dialog', async () => {
    listMailboxesMock.mockResolvedValue([
      { id: 20, provider_id: 1, email: 'oauth-mailbox@example.com', mailbox: 'oauth-mailbox', status: 'active', bound_account_id: null, created_at: '', updated_at: '' },
      { id: 21, provider_id: 1, email: 'other-bound@example.com', mailbox: 'other-bound', status: 'active', bound_account_id: 99, created_at: '', updated_at: '' }
    ])

    const wrapper = mountModal(makeOpenAIOAuthAccount())
    await flushPromises()

    expect(wrapper.get('[data-testid="base-dialog"]').attributes('data-width')).toBe('wide')
    expect(wrapper.get('[data-testid="oauth-flow"]').attributes('data-show-email-otp-oauth-option')).toBe('true')

    await wrapper.get('[data-testid="emit-email-otp-method"]').trigger('click')
    await flushPromises()

    expect(wrapper.findComponent({ name: 'OAuthAuthorizationFlow' }).exists()).toBe(true)
    expect(wrapper.get('[data-testid="reauth-openai-login-provider-select"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="reauth-openai-login-email-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reauth-openai-web-oauth-client-select"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('other-bound@example.com')
    expect((wrapper.get('[data-testid="reauth-openai-login-email-input"]').element as HTMLInputElement).value).toBe('oauth@example.com')

    await wrapper.get('[data-testid="reauth-openai-login-provider-select"]').setValue('1')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-email-input"]').setValue('oauth-mailbox')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-login-mailbox-option-20"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="reauth-openai-submit"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="openai-login-flow-log-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="openai-login-flow-mode"]').text()).toBe('reauthorize-oauth')
    expect(wrapper.get('[data-testid="openai-login-flow-account-id"]').text()).toBe('43')
    expect(JSON.parse(wrapper.get('[data-testid="openai-login-flow-payload"]').text())).toEqual({
      email: 'oauth-mailbox@example.com',
      mail_provider_id: 1,
      mailbox_id: 20
    })
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect(clearErrorMock).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="openai-login-flow-complete"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('reauthorized')?.[0]?.[0]).toEqual({ id: 43, name: 'OpenAI OAuth', type: 'oauth' })
    expect(wrapper.emitted('close')).toBeTruthy()
  })
})
