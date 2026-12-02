import { beforeEach, describe, expect, it, vi } from 'vitest'
import { isOpenAISiwcAccount, isOpenAISiwcShadow, siwcAuthorizationStatus, canCreateSIWCShadow, canUseAccountInference, siwcInferenceHintKey } from '../openaiSiwc'
import { isIntelligenceEligible } from '../openaiIntelligenceDetection'
import { generateOpenAISiwcAuthUrl, exchangeOpenAISiwcCode, importOpenAISiwcRefreshToken, revokeOpenAISiwcAuthorization } from '@/api/admin/accounts'

const post = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', () => ({ apiClient: { post }, buildApiUrl: (path: string) => path }))
beforeEach(() => { post.mockReset(); post.mockResolvedValue({ data: { id: 41 } }) })

const siwcShadow = { platform: 'openai', type: 'oauth', upstream_protocol: 'siwc', parent_account_id: 17, quota_dimension: 'global' } as const

describe('SIWC account boundaries', () => {
  it('identifies SIWC through the protocol and requires the parent relationship for inference', () => {
    expect(isOpenAISiwcShadow(siwcShadow)).toBe(true)
    expect(siwcAuthorizationStatus(siwcShadow)).toBe('pending')
    const credentials = { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' }
    const openai_siwc_eligibility = { version: 1, eligible: true }
    const flowOnly = { platform: 'openai', type: 'oauth', credentials, openai_siwc_eligibility }
    expect(isOpenAISiwcAccount(flowOnly)).toBe(false)
    expect(canUseAccountInference(flowOnly)).toBe(false)
    const hiddenParent = { ...siwcShadow, parent_account_id: undefined, credentials, openai_siwc_eligibility }
    expect(isOpenAISiwcAccount(hiddenParent)).toBe(true)
    expect(isOpenAISiwcShadow(hiddenParent)).toBe(false)
    expect(canUseAccountInference(hiddenParent)).toBe(false)
  })
  it.each(['authorized', 'pending', 'scope_insufficient', 'revoked', 'reauthorization_required', 'new_server_state', '', undefined])('uses the verified %s status independently of the administrator switch', status => {
    for (const schedulable of [true, false]) {
      const account = { ...siwcShadow, schedulable, openai_siwc_eligibility: { version: 1, eligible: true }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: status, access_token: 'synthetic', scope: 'all' } }
      expect(canUseAccountInference(account)).toBe(status === 'authorized')
      expect(isIntelligenceEligible(account)).toBe(status === 'authorized')
      expect(account.schedulable).toBe(schedulable)
      expect(siwcInferenceHintKey(account)).toBe(status === 'authorized' ? 'admin.accounts.siwc.capabilityLimits' : `admin.accounts.siwc.status.${siwcAuthorizationStatus(account)}`)
    }
  })
  it.each([
    [undefined, 'unavailable'],
    [{ version: 2, eligible: true }, 'unavailable'],
    [{ version: 1, eligible: 'true' }, 'unavailable'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' }, 'registrationInvalid'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_IDENTITY_UNVERIFIED' }, 'identityUnverified'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' }, 'scopeInsufficient'],
    [{ version: 1, eligible: false, reason: 'OPENAI_SIWC_REFRESH_TOKEN_REQUIRED' }, 'refreshRequired'],
    [{ version: 1, eligible: false, reason: 'FUTURE_REASON' }, 'unavailable']
  ] as const)('requires a current verified eligibility projection: %j', (projection, reason) => {
    const account = { ...siwcShadow, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized', access_token: 'synthetic', scope: 'openid' }, openai_siwc_eligibility: projection } as any
    expect(canUseAccountInference(account)).toBe(false)
    expect(isIntelligenceEligible(account)).toBe(false)
    expect(siwcInferenceHintKey(account)).toBe(reason === 'scopeInsufficient' ? 'admin.accounts.siwc.scopeInsufficient' : `admin.accounts.siwc.eligibility.${reason}`)
  })

  it('offers SIWC creation to eligible OpenAI OAuth and Web parent accounts', () => {
    const oauth = { platform: 'openai', type: 'oauth' } as const
    expect(canCreateSIWCShadow(oauth)).toBe(true)
    expect(canCreateSIWCShadow({ ...oauth, type: 'web' })).toBe(true)
    expect(canCreateSIWCShadow({ ...oauth, siwc_shadow_id: 42 })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, type: 'apikey' })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, siwc_authorization_manageable: false })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, parent_account_id: 12, upstream_protocol: 'excel' })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, quota_dimension: 'spark' })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, credentials: { oauth_flow: 'siwc' } })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, credentials: { auth_mode: 'personalAccessToken' } })).toBe(false)
    expect(canCreateSIWCShadow({ ...oauth, type: 'web', credentials: { auth_mode: 'agentIdentity' } })).toBe(false)
  })
})

describe('SIWC API contract', () => {
  it('binds generated authorization URLs to an existing account', async () => {
    await generateOpenAISiwcAuthUrl(41, 3)
    expect(post).toHaveBeenCalledWith('/admin/openai/generate-auth-url', { oauth_flow: 'siwc', account_id: 41, proxy_id: 3 })
  })
  it('sends the entire callback unchanged without browser metadata', async () => {
    const callback = 'http://127.0.0.1:1455/auth/callback?code=synthetic%2Bcode&state=synthetic&client_id=issued-client'
    await exchangeOpenAISiwcCode(41, 'session', callback)
    expect(post).toHaveBeenCalledWith('/admin/openai/exchange-code', { oauth_flow: 'siwc', account_id: 41, session_id: 'session', callback_url: callback }, undefined)
  })
  it('imports a refresh token on the selected account', async () => {
    const payload = { oauth_flow: 'siwc' as const, account_id: 41, refresh_token: 'synthetic-rt', client_id: 'issued-client' }
    expect(await importOpenAISiwcRefreshToken(payload)).toEqual({ id: 41 })
    expect(post).toHaveBeenCalledWith('/admin/openai/refresh-token', payload, undefined)
  })
  it('sends first authorization options on link generation and binds the callback to just the session', async () => {
    const options = { parent_account_id: 17 }
    const callback = 'http://127.0.0.1:1455/auth/callback?code=synthetic&state=synthetic'
    const { signal } = new AbortController()
    await generateOpenAISiwcAuthUrl(options)
    await exchangeOpenAISiwcCode(undefined, 'bound-session', callback, signal)
    expect(post).toHaveBeenCalledWith('/admin/openai/generate-auth-url', { oauth_flow: 'siwc', create_shadow: options })
    expect(post).toHaveBeenCalledWith('/admin/openai/exchange-code', { oauth_flow: 'siwc', session_id: 'bound-session', callback_url: callback }, { signal })
  })

  it('imports a first RT with creation options', async () => {
    const payload = { oauth_flow: 'siwc' as const, create_shadow: { parent_account_id: 17, proxy_id: 3 }, refresh_token: 'synthetic-rt', client_id: 'issued-client' }
    const { signal } = new AbortController()
    await importOpenAISiwcRefreshToken(payload, signal)
    expect(post).toHaveBeenCalledWith('/admin/openai/refresh-token', payload, { signal })
  })

  it('revokes only the selected account authorization', async () => {
    await revokeOpenAISiwcAuthorization(41)
    expect(post).toHaveBeenCalledWith('/admin/openai/accounts/41/revoke')
  })
})
