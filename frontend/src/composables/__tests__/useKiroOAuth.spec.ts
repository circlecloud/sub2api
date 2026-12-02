import { beforeEach, describe, expect, it, vi } from 'vitest'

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

import { useKiroOAuth } from '@/composables/useKiroOAuth'
import { adminAPI } from '@/api/admin'

describe('useKiroOAuth', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('validates token import JSON before calling backend', async () => {
    const oauth = useKiroOAuth()

    await expect(oauth.importTokenJSON('not-json')).resolves.toBeNull()

    expect(adminAPI.kiro.importToken).not.toHaveBeenCalled()
    expect(oauth.error.value).toBe('admin.accounts.oauth.kiro.invalidTokenJSON')
  })

  it('imports compact social account line without JSON prevalidation', async () => {
    vi.mocked(adminAPI.kiro.importToken).mockResolvedValueOnce({
      token_info: {
        auth_method: 'social',
        has_refresh_token: true
      },
      credentials: {
        email: 'user@example.com',
        password: 'pw',
        access_token: 'access-social',
        refresh_token: 'refresh-social',
        auth_method: 'social'
      }
    })
    const oauth = useKiroOAuth()

    const imported = await oauth.importTokenJSON('user@example.com----pw----access-social----refresh-social')

    expect(adminAPI.kiro.importToken).toHaveBeenCalledWith({
      token_json: 'user@example.com----pw----access-social----refresh-social'
    })
    expect(imported?.credentials.auth_method).toBe('social')
    expect(imported?.credentials.access_token).toBe('access-social')
    expect(oauth.error.value).toBe('')
  })

  it('imports token JSON and normalizes returned credentials', async () => {
    vi.mocked(adminAPI.kiro.importToken).mockResolvedValueOnce({
      token_info: {
        token_type: 'Bearer',
        expires_at: 1700000000,
        region: 'us-east-1',
        has_refresh_token: true
      },
      credentials: {
        access_token: 'at',
        refresh_token: 'rt',
        expires_at: 1700000000,
        client_id: 'cid',
        client_secret: 'secret',
        region: 'us-east-1'
      }
    })
    const oauth = useKiroOAuth()

    const imported = await oauth.importTokenJSON('{"access_token":"at","expires_at":1700000000}')

    expect(adminAPI.kiro.importToken).toHaveBeenCalledWith({
      token_json: '{"access_token":"at","expires_at":1700000000}'
    })
    expect(imported?.credentials.expires_at).toBe('1700000000')
    expect(imported?.credentials.access_token).toBe('at')
    expect(imported?.credentials.region).toBe('us-east-1')
  })

  it('canonicalizes Kiro auth method aliases in returned credentials', async () => {
    vi.mocked(adminAPI.kiro.importToken).mockResolvedValueOnce({
      credentials: {
        access_token: 'at',
        refresh_token: 'rt',
        expires_at: 1700000000,
        auth_method: 'builder-id'
      }
    })
    vi.mocked(adminAPI.kiro.refreshToken).mockResolvedValueOnce({
      credentials: {
        access_token: 'at2',
        refresh_token: 'rt2',
        expires_at: 1700001000,
        authMethod: 'github'
      }
    })
    const oauth = useKiroOAuth()

    const imported = await oauth.importTokenJSON('{"access_token":"at","expires_at":1700000000}')
    const refreshed = await oauth.refreshToken({ refresh_token: 'rt2', auth_method: 'github' })

    expect(imported?.credentials.auth_method).toBe('idc')
    expect(refreshed?.credentials.auth_method).toBe('social')
  })

  it('starts and completes IAM SSO browser login while normalizing credentials', async () => {
    vi.mocked(adminAPI.kiro.startIAMSSOLogin).mockResolvedValueOnce({
      session_id: 'iam-session-1',
      authorize_url: 'https://oidc.example/authorize?state=state-1',
      expires_in: 600,
      region: 'us-east-1'
    })
    vi.mocked(adminAPI.kiro.completeIAMSSOLogin).mockResolvedValueOnce({
      credentials: {
        access_token: 'iam-access',
        refresh_token: 'iam-refresh',
        expires_at: 1700000000,
        auth_method: 'idc'
      }
    })
    const oauth = useKiroOAuth()

    const started = await oauth.startIAMSSOLogin({ region: 'us-east-1', start_url: 'https://example.awsapps.com/start' })
    expect(started?.session_id).toBe('iam-session-1')
    expect(oauth.iamSSOSession.value?.authorize_url).toContain('/authorize')

    const completed = await oauth.completeIAMSSOLogin({ session_id: 'iam-session-1', callback_url: 'http://127.0.0.1/oauth/callback?code=code&state=state-1' })
    expect(adminAPI.kiro.completeIAMSSOLogin).toHaveBeenCalledWith({
      session_id: 'iam-session-1',
      callback_url: 'http://127.0.0.1/oauth/callback?code=code&state=state-1'
    })
    expect(completed?.credentials).toMatchObject({
      access_token: 'iam-access',
      refresh_token: 'iam-refresh',
      expires_at: '1700000000',
      auth_method: 'idc'
    })
  })

  it('starts and polls the device flow while exposing session state', async () => {
    vi.mocked(adminAPI.kiro.startDeviceAuth).mockResolvedValueOnce({
      session_id: 'session-1',
      user_code: 'ABCD-EFGH',
      verification_uri: 'https://device.example',
      verification_uri_complete: 'https://device.example?user_code=ABCD-EFGH',
      expires_in: 600,
      interval: 5,
      region: 'us-east-1'
    })
    vi.mocked(adminAPI.kiro.pollDeviceAuth).mockResolvedValueOnce({
      status: 'completed',
      credentials: {
        access_token: 'at',
        expires_at: '1700000000'
      }
    })
    const oauth = useKiroOAuth()

    await expect(oauth.startDeviceAuth('us-east-1')).resolves.toBe(true)
    expect(oauth.session.value?.session_id).toBe('session-1')

    const result = await oauth.pollDeviceAuth()
    expect(result?.status).toBe('completed')
    expect(result?.credentials?.access_token).toBe('at')
    expect(adminAPI.kiro.pollDeviceAuth).toHaveBeenCalledWith({ session_id: 'session-1' })
  })

  it('clears an old device session when starting a new device flow fails', async () => {
    vi.mocked(adminAPI.kiro.startDeviceAuth)
      .mockResolvedValueOnce({
        session_id: 'session-1',
        user_code: 'ABCD-EFGH',
        verification_uri: 'https://device.example',
        verification_uri_complete: 'https://device.example?user_code=ABCD-EFGH',
        expires_in: 600,
        interval: 5,
        region: 'us-east-1'
      })
      .mockRejectedValueOnce(new Error('network down'))
    const oauth = useKiroOAuth()

    await expect(oauth.startDeviceAuth('us-east-1')).resolves.toBe(true)
    expect(oauth.session.value?.session_id).toBe('session-1')

    await expect(oauth.startDeviceAuth('us-east-1')).resolves.toBe(false)

    expect(oauth.session.value).toBeNull()
    expect(oauth.error.value).toBe('network down')
  })
})
