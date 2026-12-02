import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const showError = vi.fn()

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError })
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    kiro: {
      refreshToken: vi.fn(),
      importToken: vi.fn()
    }
  }
}))

import KiroTokenImportPanel from '../KiroTokenImportPanel.vue'
import { adminAPI } from '@/api/admin'

describe('KiroTokenImportPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('默认显示 Token JSON 输入框和导入按钮', () => {
    const wrapper = mount(KiroTokenImportPanel, {
      props: { credentials: {} }
    })

    expect(wrapper.get('[data-testid="kiro-token-import-panel"]').classes()).toEqual(expect.arrayContaining([
      'border-[#b07fff]',
      'bg-[#211d25]'
    ]))
    expect(wrapper.get('[data-testid="kiro-token-import-mode"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-token-json-input"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-token-import-submit"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-refresh-token-input"]').exists()).toBe(false)
  })

  it('supports embedded mode while keeping import controls visible', () => {
    const wrapper = mount(KiroTokenImportPanel, {
      props: { credentials: {}, embedded: true }
    })

    expect(wrapper.get('[data-testid="kiro-token-import-panel"]').classes()).not.toContain('shadow-[0_0_0_1px_rgba(176,127,255,0.15)]')
    expect(wrapper.find('[data-testid="kiro-token-json-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-token-import-submit"]').exists()).toBe(true)
  })

  it('直接输入 social RefreshToken 时调用刷新接口获取账号信息', async () => {
    vi.mocked(adminAPI.kiro.refreshToken).mockResolvedValueOnce({
      credentials: {
        access_token: 'access-social',
        refresh_token: 'refresh-social-new',
        expires_at: 1700000000,
        auth_method: 'social',
        region: 'us-west-2',
        api_region: 'eu-west-1',
        profile_arn: 'arn:profile'
      }
    })

    const wrapper = mount(KiroTokenImportPanel, {
      props: {
        proxyId: 7,
        credentials: {
          region: 'us-west-2',
          api_region: 'eu-west-1',
          profile_arn: 'arn:profile',
          access_token: 'stale-access',
          expires_at: '1700000000',
          machine_id: 'stale-machine'
        }
      }
    })

    await wrapper.get('[data-testid="kiro-token-import-mode"]').setValue('refresh_token')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.regionHint')
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.apiRegionHint')
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.authRegionHint')
    expect(wrapper.text()).toContain('admin.accounts.oauth.kiro.profileArnHint')
    await wrapper.get('[data-testid="kiro-token-refresh-auth-method"]').setValue('social')
    await wrapper.get('[data-testid="kiro-refresh-token-input"]').setValue('refresh-social')
    await wrapper.get('[data-testid="kiro-token-import-submit"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.refreshToken).toHaveBeenCalledWith({
      auth_method: 'social',
      refresh_token: 'refresh-social',
      proxy_id: 7,
      region: 'us-west-2',
      api_region: 'eu-west-1',
      profile_arn: 'arn:profile'
    })
    expect(wrapper.emitted('update:credentials')?.[0]?.[0]).toMatchObject({
      access_token: 'access-social',
      refresh_token: 'refresh-social-new',
      expires_at: '1700000000',
      auth_method: 'social'
    })
    expect(wrapper.emitted('imported')?.[0]?.[0]).toMatchObject({
      access_token: 'access-social',
      refresh_token: 'refresh-social-new',
      auth_method: 'social'
    })
  })

  it('在 RefreshToken 分支粘贴紧凑 social 凭据时走 Token 导入而不是刷新', async () => {
    vi.mocked(adminAPI.kiro.importToken).mockResolvedValueOnce({
      credentials: {
        email: 'user@example.com',
        password: 'secret-pass',
        access_token: 'access-social',
        refresh_token: 'refresh-social',
        auth_method: 'social'
      }
    })

    const wrapper = mount(KiroTokenImportPanel, {
      props: { credentials: { region: 'us-east-1' } }
    })

    await wrapper.get('[data-testid="kiro-token-import-mode"]').setValue('refresh_token')
    await wrapper.get('[data-testid="kiro-token-refresh-auth-method"]').setValue('social')
    await wrapper.get('[data-testid="kiro-refresh-token-input"]').setValue('user@example.com----secret-pass----access-social----refresh-social')
    await wrapper.get('[data-testid="kiro-token-import-submit"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.importToken).toHaveBeenCalledWith({
      token_json: 'user@example.com----secret-pass----access-social----refresh-social'
    })
    expect(adminAPI.kiro.refreshToken).not.toHaveBeenCalled()
    expect(wrapper.emitted('update:credentials')?.[0]?.[0]).toMatchObject({
      email: 'user@example.com',
      access_token: 'access-social',
      refresh_token: 'refresh-social',
      auth_method: 'social'
    })
  })

  it('支持 IdC / Builder ID RefreshToken 导入并提交 client credentials', async () => {
    vi.mocked(adminAPI.kiro.refreshToken).mockResolvedValueOnce({
      credentials: {
        access_token: 'access-idc',
        refresh_token: 'refresh-idc-new',
        auth_method: 'idc',
        client_id: 'client-id-1',
        client_secret: 'client-secret-1'
      }
    })

    const wrapper = mount(KiroTokenImportPanel, {
      props: {
        credentials: {
          region: 'us-east-1'
        }
      }
    })

    await wrapper.get('[data-testid="kiro-token-import-mode"]').setValue('refresh_token')
    await flushPromises()
    await wrapper.get('[data-testid="kiro-token-refresh-auth-method"]').setValue('idc')
    await flushPromises()

    expect(wrapper.get('[data-testid="kiro-refresh-client-id-input"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kiro-refresh-client-secret-input"]').exists()).toBe(true)

    await wrapper.get('[data-testid="kiro-refresh-token-input"]').setValue('refresh-idc')
    await wrapper.get('[data-testid="kiro-refresh-client-id-input"]').setValue('client-id-1')
    await wrapper.get('[data-testid="kiro-refresh-client-secret-input"]').setValue('client-secret-1')
    await wrapper.get('[data-testid="kiro-token-import-submit"]').trigger('click')
    await flushPromises()

    expect(adminAPI.kiro.refreshToken).toHaveBeenCalledWith(expect.objectContaining({
      auth_method: 'idc',
      refresh_token: 'refresh-idc',
      client_id: 'client-id-1',
      client_secret: 'client-secret-1'
    }))
    expect(wrapper.emitted('imported')?.[0]?.[0]).toMatchObject({
      access_token: 'access-idc',
      refresh_token: 'refresh-idc-new',
      auth_method: 'idc'
    })
  })
})
