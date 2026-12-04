import { beforeEach, describe, expect, it, vi } from 'vitest'
import { adminAPI } from '@/api/admin'
import { flushPromises, mount } from '@vue/test-utils'
import ReAuthAccountModal from '../ReAuthAccountModal.vue'
import type { Account } from '@/types'

const { updateAccount, clearError, showSuccess, showError } = vi.hoisted(() => ({
  updateAccount: vi.fn(),
  clearError: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    antigravity: {
      generateAuthUrl: vi.fn().mockResolvedValue({ auth_url: 'https://auth.example', session_id: 'ag-session', state: 'ag-state' }),
      exchangeCode: vi.fn().mockResolvedValue({ access_token: 'ag-access' })
    },
    accounts: {
      update: updateAccount,
      clearError
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

vi.mock('@/composables/useAccountOAuth', () => ({
  useAccountOAuth: () => ({ resetState: vi.fn(), authUrl: { value: '' }, sessionId: { value: '' }, loading: { value: false }, error: { value: '' } })
}))
vi.mock('@/composables/useOpenAIOAuth', () => ({
  useOpenAIOAuth: () => ({ resetState: vi.fn(), authUrl: { value: '' }, sessionId: { value: '' }, loading: { value: false }, error: { value: '' } })
}))
vi.mock('@/composables/useGeminiOAuth', () => ({
  useGeminiOAuth: () => ({ resetState: vi.fn(), authUrl: { value: '' }, sessionId: { value: '' }, loading: { value: false }, error: { value: '' } })
}))

function makeAccount(overrides: Partial<Account>): Account {
  return {
    id: 77,
    name: 'kiro-oauth',
    platform: 'kiro',
    type: 'oauth',
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    status: 'error',
    error_message: 'expired',
    last_used_at: null,
    expires_at: null,
    auto_pause_on_expired: true,
    created_at: '2026-05-09T00:00:00Z',
    updated_at: '2026-05-09T00:00:00Z',
    schedulable: false,
    rate_limited_at: null,
    rate_limit_reset_at: null,
    overload_until: null,
    temp_unschedulable_until: null,
    temp_unschedulable_reason: null,
    session_window_start: null,
    session_window_end: null,
    session_window_status: null,
    credentials: { region: 'us-west-2', refresh_token: 'old-refresh' },
    ...overrides
  }
}

describe('ReAuthAccountModal', () => {
  it('forwards saved SIWC state without closing an incomplete authorization', async () => {
    const account = makeAccount({ platform: 'openai', parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc' } })
    const proxies = [{ id: 9, name: 'Authorization proxy', protocol: 'direct' }] as any
    const wrapper = mount(ReAuthAccountModal, { props: { show: true, account, proxies }, global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, OpenAISiwcAuthorizationPanel: true } } })
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('proxies')).toEqual(proxies)
    expect(wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).props('managed')).toBe(false)
    const result = { ...account, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } }
    wrapper.findComponent({ name: 'OpenAISiwcAuthorizationPanel' }).vm.$emit('updated', result)
    await flushPromises()
    expect(wrapper.emitted('updated')).toEqual([[result]])
    expect(wrapper.emitted('reauthorized')).toBeUndefined()
    expect(wrapper.emitted('close')).toBeUndefined()
    wrapper.unmount()
  })

  beforeEach(() => {
    vi.clearAllMocks()
    updateAccount.mockResolvedValue({})
    clearError.mockResolvedValue({})
  })

  it.each([undefined, 'default', 'ide'] as const)('inherits Antigravity request mode %s during reauthorization', async mode => {
    const account = makeAccount({
      platform: 'antigravity', proxy_id: 7,
      extra: { keep_me: true, ...(mode ? { antigravity_request_mode: mode } : {}) }
    })
    const wrapper = mount(ReAuthAccountModal, {
      props: { show: true, account },
      global: { stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        Icon: true,
        OAuthAuthorizationFlow: {
          template: '<div />',
          data: () => ({ authCode: 'code', oauthState: '' }),
          methods: { reset() { this.authCode = '' } }
        }
      } }
    })
    const setup = (wrapper.vm as any).$.setupState
    await setup.handleGenerateUrl()
    expect(adminAPI.antigravity.generateAuthUrl).toHaveBeenLastCalledWith({
      proxy_id: 7, ...(mode === 'ide' ? { request_mode: 'ide' } : {})
    })
    await setup.handleExchangeCode()
    expect(adminAPI.antigravity.exchangeCode).toHaveBeenLastCalledWith({
      code: 'code', session_id: 'ag-session', state: 'ag-state', proxy_id: 7,
      ...(mode === 'ide' ? { request_mode: 'ide' } : {})
    })
    expect(updateAccount).toHaveBeenCalledWith(77, expect.objectContaining({ type: 'oauth', credentials: expect.objectContaining({ access_token: 'ag-access' }) }))
    expect(updateAccount.mock.calls.at(-1)![1]).not.toHaveProperty('extra')
    expect(account.extra?.keep_me).toBe(true)
    wrapper.unmount()
  })

  it('Kiro 重新授权直接显示统一授权组件并保存 credentials', async () => {
    updateAccount.mockResolvedValue({})
    clearError.mockResolvedValue({})

    const wrapper = mount(ReAuthAccountModal, {
      props: { show: true, account: makeAccount({}) },
      global: {
        stubs: {
          BaseDialog: { template: '<div data-testid="base-dialog" :data-width="width"><slot /><slot name="footer" /></div>', props: ['show', 'title', 'width'] },
          Icon: true,
          OAuthAuthorizationFlow: { template: '<div data-testid="legacy-oauth-flow"></div>' },
          KiroOAuthPanel: {
            template: '<div><button data-testid="kiro-oauth" @click="$emit(\'authorized\', { region: \'us-west-2\', access_token: \'new-access\' })">kiro oauth</button><button data-testid="kiro-refresh-token-auth" @click="$emit(\'authorized\', { region: \'us-west-2\', refresh_token: \'new-refresh\' })">kiro rt</button></div>',
            props: ['credentials'],
            emits: ['authorized', 'update:credentials']
          },
        }
      }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="base-dialog"]').attributes('data-width')).toBe('wide')
    expect(wrapper.find('[data-testid="reauth-kiro-method-selector"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="reauth-kiro-oauth-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="reauth-kiro-token-import-method"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kiro-oauth"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-refresh-token-auth"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-import"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="legacy-oauth-flow"]').exists()).toBe(false)

    await wrapper.get('[data-testid="kiro-refresh-token-auth"]').trigger('click')

    expect(updateAccount).toHaveBeenCalledWith(77, {
      type: 'oauth',
      credentials: { region: 'us-west-2', refresh_token: 'new-refresh' }
    })
    expect(clearError).toHaveBeenCalledWith(77)
    expect(wrapper.emitted('reauthorized')).toBeTruthy()
  })
})
