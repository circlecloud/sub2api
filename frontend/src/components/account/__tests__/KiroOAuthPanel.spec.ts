import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const showError = vi.fn()

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError
  })
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    kiro: {
      startDeviceAuth: vi.fn(),
      pollDeviceAuth: vi.fn(),
      refreshToken: vi.fn(),
      importToken: vi.fn(),
      startIAMSSOLogin: vi.fn(),
      completeIAMSSOLogin: vi.fn()
    }
  }
}))

import KiroOAuthPanel from '../KiroOAuthPanel.vue'
import { adminAPI } from '@/api/admin'

describe('KiroOAuthPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('uses Kiro purple theme for the panel and method selector', () => {
    const wrapper = mount(KiroOAuthPanel, {
      props: { credentials: { region: 'us-east-1' } }
    })

    expect(wrapper.get('[data-testid="kiro-oauth-panel"]').classes()).toEqual(expect.arrayContaining([
      'border-[#b07fff]',
      'bg-[#211d25]'
    ]))
    expect(wrapper.get('[data-testid="kiro-oauth-method-selector"]').classes()).toContain('border-[#b07fff]')
    expect(wrapper.get('[data-testid="kiro-auth-method-device-label"]').classes()).toEqual(expect.arrayContaining([
      'border-[#9f63ff]',
      'bg-[#352f3d]'
    ]))
  })

  it('keeps auto polling UI stable and allows cancelling polling', async () => {
    vi.mocked(adminAPI.kiro.startDeviceAuth).mockResolvedValueOnce({
      session_id: 'session-1',
      user_code: 'ABCD-EFGH',
      verification_uri: 'https://device.example',
      verification_uri_complete: 'https://device.example?user_code=ABCD-EFGH',
      expires_in: 600,
      interval: 1,
      region: 'us-east-1'
    })
    let resolvePoll!: (value: any) => void
    vi.mocked(adminAPI.kiro.pollDeviceAuth).mockReturnValueOnce(new Promise((resolve) => {
      resolvePoll = resolve
    }))

    const wrapper = mount(KiroOAuthPanel, {
      props: {
        credentials: {
          region: 'us-east-1'
        }
      }
    })

    await wrapper.get('[data-testid="kiro-device-auth-start"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.waiting')
    expect(wrapper.get('[data-testid="kiro-cancel-polling"]').text()).toContain('common.cancel')

    await vi.advanceTimersByTimeAsync(1000)
    expect(adminAPI.kiro.pollDeviceAuth).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.waiting')
    expect(wrapper.text()).not.toContain('admin.accounts.oauth.kiro.polling')

    await wrapper.get('[data-testid="kiro-cancel-polling"]').trigger('click')
    resolvePoll({ status: 'pending', interval: 1 })
    await flushPromises()
    await vi.advanceTimersByTimeAsync(3000)

    expect(adminAPI.kiro.pollDeviceAuth).toHaveBeenCalledTimes(1)
  })

  it('stops polling and shows authorized state when device flow is completed', async () => {
    vi.mocked(adminAPI.kiro.startDeviceAuth).mockResolvedValueOnce({
      session_id: 'session-1',
      user_code: 'ABCD-EFGH',
      verification_uri: 'https://device.example',
      verification_uri_complete: 'https://device.example?user_code=ABCD-EFGH',
      expires_in: 600,
      interval: 1,
      region: 'us-east-1'
    })
    vi.mocked(adminAPI.kiro.pollDeviceAuth).mockResolvedValueOnce({
      status: 'completed',
      credentials: {
        access_token: 'at',
        expires_at: 1700000000
      }
    })

    const wrapper = mount(KiroOAuthPanel, {
      props: {
        proxyId: 7,
        credentials: {
          region: 'us-east-1'
        }
      }
    })

    await wrapper.get('[data-testid="kiro-device-auth-start"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.startDeviceAuth).toHaveBeenCalledWith({ region: 'us-east-1', proxy_id: 7 })

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()

    expect(adminAPI.kiro.pollDeviceAuth).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.authorized')
    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      region: 'us-east-1',
      access_token: 'at',
      expires_at: '1700000000'
    })

    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()

    expect(adminAPI.kiro.pollDeviceAuth).toHaveBeenCalledTimes(1)
  })

  it('shows the device-code description only for the device-code method', async () => {
    const wrapper = mount(KiroOAuthPanel, {
      props: { credentials: { region: 'us-east-1' } }
    })

    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.deviceFlowDesc')

    await wrapper.get('[data-testid="kiro-auth-method-refresh-token"]').setValue(true)
    expect(wrapper.text()).not.toContain('admin.accounts.oauth.kiro.deviceFlowDesc')
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.socialRefreshTokenDesc')

    await wrapper.get('[data-testid="kiro-auth-method-iam-sso"]').setValue(true)
    expect(wrapper.text()).not.toContain('admin.accounts.oauth.kiro.deviceFlowDesc')
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.iamSSODesc')
  })

  it('authorizes with IAM SSO browser callback from the method selector', async () => {
    vi.mocked(adminAPI.kiro.startIAMSSOLogin).mockResolvedValueOnce({
      session_id: 'iam-session-1',
      authorize_url: 'https://oidc.us-east-1.amazonaws.com/authorize?state=state-1',
      expires_in: 600,
      region: 'us-east-1'
    })
    vi.mocked(adminAPI.kiro.completeIAMSSOLogin).mockResolvedValueOnce({
      credentials: {
        access_token: 'iam-access',
        refresh_token: 'iam-refresh',
        auth_method: 'idc',
        expires_at: 1700000000,
        client_id: 'iam-client',
        client_secret: 'iam-secret'
      }
    })

    const wrapper = mount(KiroOAuthPanel, {
      props: { proxyId: 7, credentials: { region: 'us-east-1' } }
    })

    expect(wrapper.find('[data-testid="kiro-auth-method-iam-sso"]').exists()).toBe(true)
    await wrapper.get('[data-testid="kiro-auth-method-iam-sso"]').setValue(true)
    await wrapper.get('[data-testid="kiro-iam-sso-start-url-input"]').setValue('https://example.awsapps.com/start')
    await wrapper.get('[data-testid="kiro-iam-sso-start"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.startIAMSSOLogin).toHaveBeenCalledWith({
      region: 'us-east-1',
      start_url: 'https://example.awsapps.com/start',
      proxy_id: 7
    })
    expect(wrapper.get('[data-testid="kiro-iam-sso-authorize-url"]').attributes('href')).toBe('https://oidc.us-east-1.amazonaws.com/authorize?state=state-1')

    await wrapper.get('[data-testid="kiro-iam-sso-callback-input"]').setValue('http://127.0.0.1/oauth/callback?code=auth-code&state=state-1')
    await wrapper.get('[data-testid="kiro-iam-sso-complete"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.completeIAMSSOLogin).toHaveBeenCalledWith({
      session_id: 'iam-session-1',
      callback_url: 'http://127.0.0.1/oauth/callback?code=auth-code&state=state-1'
    })
    expect(wrapper.emitted('authorized')?.at(-1)?.[0]).toMatchObject({
      access_token: 'iam-access',
      refresh_token: 'iam-refresh',
      auth_method: 'idc',
      expires_at: '1700000000'
    })
  })

  it('renders token import panel inside the RefreshToken auth method', async () => {
    const wrapper = mount(KiroOAuthPanel, {
      props: { credentials: { region: 'us-east-1' } }
    })

    await wrapper.get('[data-testid="kiro-auth-method-refresh-token"]').setValue(true)
    await flushPromises()

    expect(wrapper.find('[data-testid="kiro-token-import-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-token-json-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-token-import-submit"]').exists()).toBe(true)
  })

  it('emits authorized credentials when embedded token import succeeds', async () => {
    const wrapper = mount(KiroOAuthPanel, {
      props: { credentials: { region: 'us-east-1' } },
      global: {
        stubs: {
          KiroTokenImportPanel: {
            name: 'KiroTokenImportPanel',
            emits: ['update:credentials', 'imported'],
            template: `<button data-testid="embedded-import" @click="$emit('imported', { access_token: 'imported-access', refresh_token: 'imported-refresh' })">import</button>`
          }
        }
      }
    })

    await wrapper.get('[data-testid="kiro-auth-method-refresh-token"]').setValue(true)
    await wrapper.get('[data-testid="embedded-import"]').trigger('click')

    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      region: 'us-east-1',
      access_token: 'imported-access',
      refresh_token: 'imported-refresh'
    })
    expect(wrapper.emitted('authorized')?.at(-1)?.[0]).toMatchObject({
      access_token: 'imported-access',
      refresh_token: 'imported-refresh'
    })
  })

  it('authorizes by refreshing a social Refresh Token from the method selector', async () => {
    vi.mocked(adminAPI.kiro.refreshToken).mockResolvedValueOnce({
      credentials: {
        access_token: 'social-access',
        refresh_token: 'social-refresh-new',
        expires_at: 1700000000,
        auth_method: 'social',
        region: 'us-west-2',
        api_region: 'eu-west-1',
        profile_arn: 'arn:profile'
      }
    })

    const wrapper = mount(KiroOAuthPanel, {
      props: {
        proxyId: 7,
        credentials: {
          region: 'us-west-2',
          api_region: 'eu-west-1',
          profile_arn: 'arn:profile'
        }
      }
    })

    expect(wrapper.find('[data-testid="kiro-auth-method-device"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-auth-method-refresh-token"]').exists()).toBe(true)

    await wrapper.get('[data-testid="kiro-auth-method-refresh-token"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-testid="kiro-token-import-mode"]').setValue('refresh_token')
    await flushPromises()
    expect(wrapper.get('[data-testid="kiro-refresh-region-input"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-refresh-api-region-input"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-refresh-auth-region-input"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-refresh-profile-arn-input"]').exists()).toBe(true)

    await wrapper.get('[data-testid="kiro-refresh-token-input"]').setValue('social-refresh-old')
    await wrapper.get('[data-testid="kiro-token-import-submit"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.refreshToken).toHaveBeenCalledWith({
      auth_method: 'social',
      refresh_token: 'social-refresh-old',
      proxy_id: 7,
      region: 'us-west-2',
      api_region: 'eu-west-1',
      profile_arn: 'arn:profile'
    })
    expect(wrapper.emitted('update:credentials')?.at(-1)?.[0]).toMatchObject({
      access_token: 'social-access',
      refresh_token: 'social-refresh-new',
      expires_at: '1700000000',
      auth_method: 'social'
    })
    expect(wrapper.emitted('authorized')?.at(-1)?.[0]).toMatchObject({
      access_token: 'social-access',
      refresh_token: 'social-refresh-new',
      auth_method: 'social'
    })
  })
})
