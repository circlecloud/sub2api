import { beforeEach, describe, expect, it, vi } from 'vitest'
import { adminAPI } from '@/api/admin'

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn()
  })
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    antigravity: {
      generateAuthUrl: vi.fn(),
      exchangeCode: vi.fn(),
      refreshAntigravityToken: vi.fn()
    }
  }
}))

import { useAntigravityOAuth } from '@/composables/useAntigravityOAuth'

describe('useAntigravityOAuth request mode', () => {
  const authResponse = { auth_url: 'https://auth.example', session_id: 'session', state: 'state' }

  beforeEach(() => {
    vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReset().mockResolvedValue(authResponse)
    vi.mocked(adminAPI.antigravity.exchangeCode).mockReset().mockResolvedValue({ access_token: 'access' })
    vi.mocked(adminAPI.antigravity.refreshAntigravityToken).mockReset().mockResolvedValue({ access_token: 'access' })
  })

  it.each(['default', 'ide'] as const)('binds %s mode to the authorization session', async mode => {
    const oauth = useAntigravityOAuth()
    await oauth.generateAuthUrl(7, mode)
    await oauth.exchangeAuthCode({ code: ' code ', sessionId: 'session', state: 'state', proxyId: 7 })
    const modePayload = mode === 'ide' ? { request_mode: 'ide' } : {}
    expect(adminAPI.antigravity.generateAuthUrl).toHaveBeenCalledWith({ proxy_id: 7, ...modePayload })
    expect(adminAPI.antigravity.exchangeCode).toHaveBeenCalledWith({
      session_id: 'session', state: 'state', code: 'code', proxy_id: 7, ...modePayload
    })
    expect(oauth.sessionRequestMode.value).toBe(mode)
  })

  it('keeps the newest session when authorization modes change during URL generation', async () => {
    const oauth = useAntigravityOAuth()
    let resolveOld!: (value: typeof authResponse) => void
    vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
    const oldRequest = oauth.generateAuthUrl(null)
    oauth.resetState()
    await oauth.generateAuthUrl(null, 'ide')
    resolveOld({ auth_url: 'old-url', session_id: 'old-session', state: 'old-state' })
    expect(await oldRequest).toBe(false)
    expect(oauth.authUrl.value).toBe(authResponse.auth_url)
    expect(oauth.state.value).toBe('state')
    expect(oauth.sessionRequestMode.value).toBe('ide')
    await oauth.exchangeAuthCode({ code: 'code', sessionId: oauth.sessionId.value, state: oauth.state.value })
    expect(adminAPI.antigravity.exchangeCode).toHaveBeenLastCalledWith({
      code: 'code', session_id: 'session', state: 'state', request_mode: 'ide'
    })
  })

  it('discards a pending session after its form context is reset', async () => {
    const oauth = useAntigravityOAuth()
    let resolve!: (value: typeof authResponse) => void
    vi.mocked(adminAPI.antigravity.generateAuthUrl).mockReturnValueOnce(new Promise(done => { resolve = done }))
    const request = oauth.generateAuthUrl(null, 'ide')
    oauth.resetState()
    resolve(authResponse)
    expect(await request).toBe(false)
    expect(oauth.authUrl.value).toBe('')
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.state.value).toBe('')
    expect(oauth.sessionRequestMode.value).toBe('default')
  })

  it('discards credentials exchanged for a reset authorization session', async () => {
    const oauth = useAntigravityOAuth()
    await oauth.generateAuthUrl(null, 'ide')
    let resolve!: (value: { access_token: string }) => void
    vi.mocked(adminAPI.antigravity.exchangeCode).mockReturnValueOnce(new Promise(done => { resolve = done }))
    const exchange = oauth.exchangeAuthCode({ code: 'code', sessionId: 'session', state: 'state' })
    oauth.resetState()
    resolve({ access_token: 'old-access' })
    expect(await exchange).toBeNull()
  })

  it('passes the selected mode to refresh-token validation', async () => {
    await useAntigravityOAuth().validateRefreshToken(' rt ', 7, 'ide')
    expect(adminAPI.antigravity.refreshAntigravityToken).toHaveBeenCalledWith('rt', 7, 'ide')
  })
})

describe('useAntigravityOAuth.buildCredentials', () => {
  it('falls back to the submitted refresh token when the response omits it', () => {
    const oauth = useAntigravityOAuth()

    const credentials = oauth.buildCredentials(
      {
        access_token: 'access-token',
        expires_at: 1_900_000_000
      },
      'submitted-refresh-token'
    )

    expect(credentials.refresh_token).toBe('submitted-refresh-token')
  })

  it('prefers a new refresh token returned by the response', () => {
    const oauth = useAntigravityOAuth()

    const credentials = oauth.buildCredentials(
      {
        access_token: 'access-token',
        refresh_token: 'rotated-refresh-token',
        expires_at: 1_900_000_000
      },
      'submitted-refresh-token'
    )

    expect(credentials.refresh_token).toBe('rotated-refresh-token')
  })
})

// This builder is shared by OAuth creation, refresh-token import and reauthorization.
describe('Antigravity subscription metadata', () => {
  it.each(['pro', 'ultra', 'free'])('preserves the upstream %s plan when saving credentials', (plan) => {
    const oauth = useAntigravityOAuth()
    const credentials = oauth.buildCredentials({ plan_type: plan })
    expect(credentials.plan_type).toBe(plan)
  })

  it('does not invent a plan when subscription discovery is unavailable', () => {
    const credentials = useAntigravityOAuth().buildCredentials({})
    expect(credentials).not.toHaveProperty('plan_type')
  })
})
