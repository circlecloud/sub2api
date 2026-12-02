import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Account } from '@/types'
import { isOpenAISiwcAccount, siwcAuthorizationStatus, buildSIWCAccountCopy, canUseAccountInference, siwcInferenceHintKey } from '../openaiSiwc'
import { isIntelligenceEligible } from '../openaiIntelligenceDetection'
import { generateOpenAISiwcAuthUrl, exchangeOpenAISiwcCode, importOpenAISiwcRefreshToken, revokeOpenAISiwcAuthorization } from '@/api/admin/accounts'

const post = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', () => ({ apiClient: { post }, buildApiUrl: (path: string) => path }))
beforeEach(() => { post.mockReset(); post.mockResolvedValue({ data: { id: 41 } }) })

describe('SIWC account boundaries', () => {
  it('uses the explicit flow marker and keeps old Codex accounts unchanged', () => {
    expect(isOpenAISiwcAccount({ platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } })).toBe(true)
    expect(isOpenAISiwcAccount({ platform: 'openai', type: 'oauth', credentials: { client_id: 'issued-client' } })).toBe(false)
    expect(isOpenAISiwcAccount({ platform: 'openai', type: 'web', credentials: { oauth_flow: 'siwc' } })).toBe(false)
    expect(siwcAuthorizationStatus({ platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc', metadata: { verified: true }, access_token: 'synthetic' } })).toBe('pending')
  })
  it.each(['authorized', 'pending', 'scope_insufficient', 'revoked', 'reauthorization_required', 'new_server_state', '', undefined])('uses the verified %s status independently of the administrator switch', status => {
    for (const schedulable of [true, false]) {
      const account = { platform: 'openai', type: 'oauth', schedulable, openai_siwc_eligibility: { version: 1, eligible: true }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: status, access_token: 'synthetic', scope: 'all' } }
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
    const account = { platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized', access_token: 'synthetic', scope: 'openid' }, openai_siwc_eligibility: projection } as any
    expect(canUseAccountInference(account)).toBe(false)
    expect(isIntelligenceEligible(account)).toBe(false)
    expect(siwcInferenceHintKey(account)).toBe(reason === 'scopeInsufficient' ? 'admin.accounts.siwc.scopeInsufficient' : `admin.accounts.siwc.eligibility.${reason}`)
  })

  it.each([null, 1800000123])('preserves the copied account expiration %s and its pause policy', expiresAt => {
    const source = { platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' }, expires_at: expiresAt, auto_pause_on_expired: false } as Account
    expect(buildSIWCAccountCopy(source, 'Copy')).toMatchObject({ expires_at: expiresAt, auto_pause_on_expired: false })
  })

  it('copies only configuration and starts an independent disabled registration', () => {
    const copy = buildSIWCAccountCopy({ id: 41, name: 'Source', notes: 'notes', platform: 'openai', type: 'oauth', schedulable: true, credentials: { oauth_flow: 'siwc', client_id: 'own-registration', refresh_token: 'synthetic', verified_subject: 'subject' }, extra: { id_token: 'synthetic' }, proxy_id: 3, concurrency: 10, priority: 1, group_ids: [4], groups: [] } as Account, 'Copy')
    expect(copy).toMatchObject({ name: 'Copy', schedulable: false, credentials: { oauth_flow: 'siwc' }, proxy_id: 3, group_ids: [4] })
    expect(copy.credentials).toEqual({ oauth_flow: 'siwc' })
    expect(copy).not.toHaveProperty('extra')
    expect(isIntelligenceEligible({ platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } })).toBe(false)
    expect(isIntelligenceEligible({ platform: 'openai', type: 'oauth' })).toBe(true)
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
    expect(post).toHaveBeenCalledWith('/admin/openai/exchange-code', { oauth_flow: 'siwc', account_id: 41, session_id: 'session', callback_url: callback })
  })
  it('imports RT and optional identity evidence on the same account', async () => {
    const payload = { oauth_flow: 'siwc' as const, account_id: 41, refresh_token: 'synthetic-rt', client_id: 'issued-client', id_token: 'synthetic-id-token' }
    expect(await importOpenAISiwcRefreshToken(payload)).toEqual({ id: 41 })
    expect(post).toHaveBeenCalledWith('/admin/openai/refresh-token', payload)
  })
  it('revokes only the selected account authorization', async () => {
    await revokeOpenAISiwcAuthorization(41)
    expect(post).toHaveBeenCalledWith('/admin/openai/accounts/41/revoke')
  })
})
