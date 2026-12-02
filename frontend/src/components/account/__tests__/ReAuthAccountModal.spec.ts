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
