import { describe, expect, it, vi } from 'vitest'

const { showError } = vi.hoisted(() => ({ showError: vi.fn() }))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError })
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => {
      const messages: Record<string, string> = {
        'admin.accounts.oauth.openai.failedToExchangeCode': 'OpenAI 授权码兑换失败',
        'admin.accounts.oauth.openai.errors.OPENAI_OAUTH_PROXY_REQUIRED':
          '未设置代理，当前服务器无法直连 OpenAI，导致 OpenAI OAuth 请求失败。请先选择可访问 OpenAI 的代理后重试；如果授权码已失效，请重新生成授权链接。'
      }
      return messages[key] ?? key
    }
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      generateAuthUrl: vi.fn(),
      exchangeCode: vi.fn(),
      exchangeOpenAIWebOAuthCode: vi.fn(),
      refreshOpenAIToken: vi.fn()
    }
  }
}))

import { OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID, useOpenAIOAuth } from '@/composables/useOpenAIOAuth'
import { adminAPI } from '@/api/admin'

describe('useOpenAIOAuth.buildExtraInfo', () => {
  it('does not duplicate token email into account extra', () => {
    const oauth = useOpenAIOAuth()
    const extra = oauth.buildExtraInfo({
      access_token: 'at',
      expires_at: 1700000000,
      email: 'user@example.com',
      name: 'User',
      privacy_mode: 'training_disabled'
    })

    expect(extra).toEqual({ name: 'User', privacy_mode: 'training_disabled' })
    expect(extra).not.toHaveProperty('email')
  })
})

describe('useOpenAIOAuth.buildCredentials', () => {
  it('should keep client_id when token response contains it', () => {
    const oauth = useOpenAIOAuth()
    const creds = oauth.buildCredentials({
      access_token: 'at',
      refresh_token: 'rt',
      client_id: 'app_test_client',
      expires_at: 1700000000
    })

    expect(creds.client_id).toBe('app_test_client')
    expect(creds.access_token).toBe('at')
    expect(creds.refresh_token).toBe('rt')
  })

  it('should keep legacy behavior when client_id is missing', () => {
    const oauth = useOpenAIOAuth()
    const creds = oauth.buildCredentials({
      access_token: 'at',
      refresh_token: 'rt',
      expires_at: 1700000000
    })

    expect(Object.prototype.hasOwnProperty.call(creds, 'client_id')).toBe(false)
    expect(creds.access_token).toBe('at')
    expect(creds.refresh_token).toBe('rt')
  })

  it('should keep ChatGPT subscription expiration from token response', () => {
    const oauth = useOpenAIOAuth()
    const creds = oauth.buildCredentials({
      access_token: 'at',
      refresh_token: 'rt',
      expires_at: 1700000000,
      plan_type: 'team',
      subscription_expires_at: '2026-07-20T19:22:48+00:00'
    })

    expect(creds.plan_type).toBe('team')
    expect(creds.subscription_expires_at).toBe('2026-07-20T19:22:48+00:00')
  })

  it.each(['self_serve_business_prolite', 'self_serve_business_pro'])(
    'should preserve the raw business plan type %s in account credentials',
    (planType) => {
      const oauth = useOpenAIOAuth()
      const creds = oauth.buildCredentials({
        access_token: 'at',
        expires_at: 1700000000,
        plan_type: planType
      })

      expect(creds.plan_type).toBe(planType)
    }
  )
})

describe('useOpenAIOAuth URL request generations', () => {
  function deferred<T>() {
    let resolve!: (value: T) => void
    let reject!: (reason: unknown) => void
    const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
    return { promise, resolve, reject }
  }

  it.each(['web', 'oauth'] as const)('ignores %s URL responses after reset', async (kind) => {
    const request = deferred<{ auth_url: string; session_id: string }>()
    vi.mocked(adminAPI.accounts.generateAuthUrl).mockReturnValueOnce(request.promise)
    const oauth = useOpenAIOAuth()
    const pending = kind === 'web' ? oauth.generateOpenAIWebAuthUrl() : oauth.generateAuthUrl()
    oauth.resetState()
    request.resolve({ auth_url: 'https://auth.test/?state=old', session_id: 'old' })
    expect(await pending).toBe(false)
    expect([oauth.authUrl.value, oauth.sessionId.value, oauth.oauthState.value, oauth.error.value]).toEqual(['', '', '', ''])
    expect(oauth.loading.value).toBe(false)
  })

  it('suppresses a late error after closing the flow', async () => {
    showError.mockClear()
    const request = deferred<{ auth_url: string; session_id: string }>()
    vi.mocked(adminAPI.accounts.generateAuthUrl).mockReturnValueOnce(request.promise)
    const oauth = useOpenAIOAuth()
    const pending = oauth.generateOpenAIWebAuthUrl()
    oauth.resetState()
    request.reject(new Error('closed request'))
    expect(await pending).toBe(false)
    expect(oauth.error.value).toBe('')
    expect(oauth.loading.value).toBe(false)
    expect(showError).not.toHaveBeenCalled()
  })

  it.each([false, true])('keeps the active request loading when a stale request settles (failure=%s)', async (failure) => {
    const old = deferred<{ auth_url: string; session_id: string }>()
    const current = deferred<{ auth_url: string; session_id: string }>()
    vi.mocked(adminAPI.accounts.generateAuthUrl).mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const oauth = useOpenAIOAuth()
    const first = oauth.generateAuthUrl()
    oauth.resetState()
    const second = oauth.generateOpenAIWebAuthUrl({ clientId: OPENAI_WEB_EXCEL_CLIENT_ID })
    if (failure) old.reject(new Error('old error'))
    else old.resolve({ auth_url: 'https://auth.test/?state=old', session_id: 'old' })
    expect(await first).toBe(false)
    expect(oauth.loading.value).toBe(true)
    expect(oauth.error.value).toBe('')
    current.resolve({ auth_url: 'https://auth.test/?state=new', session_id: 'new' })
    expect(await second).toBe(true)
    expect(oauth.oauthState.value).toBe('new')
    expect(oauth.sessionId.value).toBe('new')
    expect(oauth.loading.value).toBe(false)
  })

  it('keeps the latest URL when an earlier client finishes last', async () => {
    const old = deferred<{ auth_url: string; session_id: string }>()
    vi.mocked(adminAPI.accounts.generateAuthUrl).mockReturnValueOnce(old.promise).mockResolvedValueOnce({
      auth_url: 'https://auth.test/?state=excel', session_id: 'excel'
    })
    const oauth = useOpenAIOAuth()
    const first = oauth.generateOpenAIWebAuthUrl({ clientId: OPENAI_WEB_CHATGPT_CLIENT_ID })
    expect(await oauth.generateOpenAIWebAuthUrl({ clientId: OPENAI_WEB_EXCEL_CLIENT_ID })).toBe(true)
    old.resolve({ auth_url: 'https://auth.test/?state=chatgpt', session_id: 'chatgpt' })
    expect(await first).toBe(false)
    expect(oauth.oauthState.value).toBe('excel')
    expect(oauth.sessionId.value).toBe('excel')
  })
})

describe('useOpenAIOAuth.generateOpenAIWebAuthUrl', () => {
  it.each([OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID])('requests a Web OAuth auth URL with client %s', async (clientId) => {
    vi.mocked(adminAPI.accounts.generateAuthUrl).mockResolvedValueOnce({
      auth_url: 'https://auth.openai.test/oauth?state=web-state',
      session_id: 'web-session'
    })
    const oauth = useOpenAIOAuth()

    const ok = await oauth.generateOpenAIWebAuthUrl({
      proxyId: 7,
      clientId
    })

    expect(ok).toBe(true)
    expect(adminAPI.accounts.generateAuthUrl).toHaveBeenCalledWith(
      '/admin/openai/generate-auth-url',
      expect.objectContaining({
        account_type: 'web',
        mode: 'oauth',
        platform: 'openai',
        proxy_id: 7,
        client_id: clientId
      })
    )
    expect(oauth.authUrl.value).toBe('https://auth.openai.test/oauth?state=web-state')
    expect(oauth.sessionId.value).toBe('web-session')
    expect(oauth.oauthState.value).toBe('web-state')
  })
})

describe('useOpenAIOAuth.exchangeOpenAIWebAuthCode', () => {
  it.each([OPENAI_WEB_CHATGPT_CLIENT_ID, OPENAI_WEB_EXCEL_CLIENT_ID])('exchanges Web auth code with client %s', async (clientId) => {
    vi.mocked(adminAPI.accounts.exchangeOpenAIWebOAuthCode).mockResolvedValueOnce({
      access_token: 'web-access'
    })
    const oauth = useOpenAIOAuth()

    const tokenInfo = await oauth.exchangeOpenAIWebAuthCode(
      42,
      ' code ',
      'session-id',
      ' state ',
      7,
      clientId
    )

    expect(tokenInfo).toEqual({ access_token: 'web-access' })
    expect(adminAPI.accounts.exchangeOpenAIWebOAuthCode).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        session_id: 'session-id',
        code: 'code',
        state: 'state',
        proxy_id: 7,
        client_id: clientId
      })
    )
  })
})

describe('useOpenAIOAuth.exchangeAuthCode', () => {
  it('shows a clear proxy hint when code exchange fails without a proxy', async () => {
    vi.mocked(adminAPI.accounts.exchangeCode).mockRejectedValueOnce({
      status: 502,
      reason: 'OPENAI_OAUTH_PROXY_REQUIRED',
      message: 'OpenAI OAuth token exchange failed: no proxy is configured.'
    })
    const oauth = useOpenAIOAuth()

    const tokenInfo = await oauth.exchangeAuthCode('code', 'session-id', 'state')

    expect(tokenInfo).toBeNull()
    expect(oauth.error.value).toBe(
      '未设置代理，当前服务器无法直连 OpenAI，导致 OpenAI OAuth 请求失败。请先选择可访问 OpenAI 的代理后重试；如果授权码已失效，请重新生成授权链接。'
    )
  })
})
