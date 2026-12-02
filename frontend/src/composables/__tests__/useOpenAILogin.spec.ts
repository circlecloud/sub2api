import { beforeEach, describe, expect, it, vi } from 'vitest'
const { post } = vi.hoisted(() => ({ post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { post } }))
import {
  buildOpenAILoginCreatePayload,
  encodeOpenAILoginCredentials,
  parseOpenAILoginCredentialBatch,
  parseOpenAILoginCredentialLine,
  parseOpenAILoginEmailBatch,
  useOpenAILogin,
  type OpenAILoginCreateSettings
} from '../useOpenAILogin'

describe('password login contract', () => {
  beforeEach(() => post.mockReset().mockResolvedValue({ data: {} }))
  it('encodes the frozen password object while preserving whitespace', () => {
    expect(encodeOpenAILoginCredentials({ email: ' a@example.com ', password: ' pass ', totp_secret: 'ab cd', totp_mode: 'manual' })).toEqual({
      login_method: 'password_totp', email: 'a@example.com', password: { password: ' pass ' }, totp_secret: 'ABCD', totp_mode: 'manual'
    })
    expect(encodeOpenAILoginCredentials({ password: '', totp_secret: '' })).toEqual({ login_method: 'password_totp', totp_mode: 'auto' })
  })
  it('submits only this challenge and propagates cancellation', async () => {
    const login = useOpenAILogin()
    const signal = new AbortController().signal
    const challenge = { session_id: 'one', challenge_id: 'challenge-one', verification_type: 'totp' as const }
    await login.submitOTP('one', '123456', challenge, signal)
    expect(post).toHaveBeenLastCalledWith('/admin/openai/login/sessions/one/submit-otp', { code: '123456', challenge_id: 'challenge-one', verification_type: 'totp' }, { signal })
    await login.submitCredentials(challenge, { password: ' pass ' }, signal)
    expect(post).toHaveBeenLastCalledWith('/admin/openai/login/sessions/one/submit-credentials', { challenge_id: 'challenge-one', password: { password: ' pass ' }, totp_mode: 'auto' }, { signal })
    await login.cancelSession('one')
    expect(post).toHaveBeenLastCalledWith('/admin/openai/login/sessions/one/cancel', {})
  })
})

describe('OpenAI login credential parsing', () => {
  it('shares first-and-last separator parsing without changing password whitespace', () => {
    expect(parseOpenAILoginCredentialLine(' person@example.com ----  pass----word  ---- secret ')).toEqual({
      email: 'person@example.com', password: '  pass----word  ', totp_secret: 'secret', totp_mode: 'auto'
    })
    expect(parseOpenAILoginCredentialLine('person@example.com,pass,secret')).toBeNull()
    expect(parseOpenAILoginCredentialLine('person@example.com, pass,word , secret ', ['----', ','])).toEqual({
      email: 'person@example.com', password: ' pass,word ', totp_secret: 'secret', totp_mode: 'auto'
    })
  })

  it.each([
    'person@example.com',
    'invalid----password----secret',
    'person@example.com--------secret',
    'person@example.com----password---- ',
    'person@example.com----password----secret\nother@example.com----password----secret'
  ])('leaves incomplete or multiline single input untouched', (value) => {
    expect(parseOpenAILoginCredentialLine(value, ['----', ','])).toBeNull()
  })

  it('keeps original CRLF line numbers and produces email-only previews', () => {
    const result = parseOpenAILoginCredentialBatch('\r\n Person+tag@example.com ----  pass----word  ---- jb sw y3dp \r\n \r\nsecond@example.com---- pass ----not-a-base32-secret\r\n')
    expect(result).toEqual({
      rows: [
        { line: 2, email: 'Person+tag@example.com', password: '  pass----word  ', totp_secret: 'jb sw y3dp', totp_mode: 'auto' },
        { line: 4, email: 'second@example.com', password: ' pass ', totp_secret: 'not-a-base32-secret', totp_mode: 'auto' }
      ],
      previews: [{ line: 2, email: 'Person+tag@example.com' }, { line: 4, email: 'second@example.com' }],
      errors: []
    })
    expect(encodeOpenAILoginCredentials(result.rows[0]!)).toMatchObject({ totp_secret: 'JBSWY3DP' })
  })

  it('reports safe field errors and detects duplicate email addresses case-insensitively', () => {
    const result = parseOpenAILoginCredentialBatch([
      '',
      'person@example.com,hidden-password,hidden-secret',
      'invalid-email----hidden-password----hidden-secret',
      'no-password@example.com--------hidden-secret',
      'no-totp@example.com----hidden-password---- ',
      'Person@example.com----hidden-password----hidden-secret',
      'PERSON@example.com----other-password----other-secret'
    ].join('\n'))
    expect(result.errors).toEqual([
      { line: 2, reason: 'format' },
      { line: 3, reason: 'email' },
      { line: 4, reason: 'password' },
      { line: 5, reason: 'totp' },
      { line: 7, reason: 'duplicate' }
    ])
    expect(result.previews).toEqual([{ line: 6, email: 'Person@example.com' }])
    expect(result.rows).toHaveLength(1)
    expect(JSON.stringify({ errors: result.errors, previews: result.previews })).not.toContain('hidden-')
    expect(JSON.stringify({ errors: result.errors, previews: result.previews })).not.toContain('other-password')
  })

  it('does not treat whitespace-only lines as rows or strip a whitespace-only password', () => {
    expect(parseOpenAILoginCredentialBatch(' \n\t\r\n')).toEqual({ rows: [], previews: [], errors: [] })
    expect(parseOpenAILoginCredentialBatch('person@example.com----  ----secret').rows[0]?.password).toBe('  ')
  })
})

describe('OpenAI login email parsing', () => {
  it('trims emails, preserves non-empty line numbers and reports safe format and duplicate errors', () => {
    const result = parseOpenAILoginEmailBatch('\r\n First@example.com \r\n\t\r\nsecond@example.com\rFIRST@example.com\ninvalid\nperson@example.com----hidden-password----hidden-secret')
    expect(result).toEqual({
      rows: [{ line: 2, email: 'First@example.com' }, { line: 4, email: 'second@example.com' }],
      previews: [{ line: 2, email: 'First@example.com' }, { line: 4, email: 'second@example.com' }],
      errors: [{ line: 5, reason: 'duplicate' }, { line: 6, reason: 'email' }, { line: 7, reason: 'email' }]
    })
    expect(JSON.stringify(result)).not.toContain('hidden-')
    expect(parseOpenAILoginEmailBatch(' \n\t\r\n')).toEqual({ rows: [], previews: [], errors: [] })
  })
})

describe('OpenAI login create payload', () => {
  const settings: OpenAILoginCreateSettings = {
    mode: 'create-login', name: ' Custom name ', mail_provider_id: 3, proxy_id: 4,
    oauth_proxy_id: 5, client_id: 'web-client', concurrency: 12, priority: 7, group_ids: [8, 9]
  }

  it('encodes each row using the same Web creation settings and an explicitly supplied mailbox', () => {
    const payload = buildOpenAILoginCreatePayload(settings, {
      email: ' person@example.com ', password: ' pass ', totp_secret: 'jb sw', totp_mode: 'manual'
    }, { mailboxId: 10 })
    expect(payload).toEqual({
      login_method: 'password_totp', email: 'person@example.com', password: { password: ' pass ' },
      totp_secret: 'JBSW', totp_mode: 'manual', mail_provider_id: 3, mailbox_id: 10,
      proxy_id: 4, oauth_proxy_id: 5, client_id: 'web-client', name: 'Custom name',
      concurrency: 12, priority: 7, group_ids: [8, 9]
    })
    expect(payload.group_ids).not.toBe(settings.group_ids)
  })

  it('names OAuth rows by their own email and never copies a fixed mailbox or a Web client', () => {
    const batchSettings = { ...settings, mode: 'create-oauth' as const, name: ' ', mailbox_id: 99 }
    const first = buildOpenAILoginCreatePayload(batchSettings, { email: 'first@example.com', password: 'first' })
    const second = buildOpenAILoginCreatePayload(batchSettings, { email: 'second@example.com', password: 'second' })
    expect(first).toMatchObject({ name: 'first@example.com', email: 'first@example.com', password: { password: 'first' } })
    expect(second).toMatchObject({ name: 'second@example.com', email: 'second@example.com', password: { password: 'second' } })
    expect(first).not.toHaveProperty('mailbox_id')
    expect(second).not.toHaveProperty('mailbox_id')
    expect(first).not.toHaveProperty('client_id')
    expect(second.group_ids).not.toBe(first.group_ids)
  })

  it.each([
    { mode: 'create-login', loginMethod: 'email_otp' },
    { mode: 'create-login', loginMethod: 'password_totp' },
    { mode: 'create-oauth', loginMethod: 'email_otp' },
    { mode: 'create-oauth', loginMethod: 'password_totp' }
  ] as const)('preserves an isolated image size restriction for $mode with $loginMethod', ({ mode, loginMethod }) => {
    const extra = { openai_image_size_tiers: ['1K', '2K'] }
    const payload = buildOpenAILoginCreatePayload({ ...settings, mode, extra }, {
      email: 'person@example.com', password: 'password'
    }, { loginMethod })
    expect(payload.extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
    expect(payload.extra).not.toBe(extra)
    expect(payload.extra?.openai_image_size_tiers).not.toBe(extra.openai_image_size_tiers)
    extra.openai_image_size_tiers.push('4K')
    expect(payload.extra).toEqual({ openai_image_size_tiers: ['1K', '2K'] })
  })

  it('keeps untouched image size settings absent and preserves an explicit unrestricted update', () => {
    expect(buildOpenAILoginCreatePayload(settings, { email: 'person@example.com' })).not.toHaveProperty('extra')
    const payload = buildOpenAILoginCreatePayload({ ...settings, extra: { openai_image_size_tiers: [] } }, {
      email: 'person@example.com'
    })
    expect(payload.extra).toEqual({ openai_image_size_tiers: [] })
  })

  it.each(['create-oauth', 'create-login'] as const)('preserves %s email OTP payloads without password-login fields', (mode) => {
    const payload = buildOpenAILoginCreatePayload({
      mode, concurrency: 10, priority: 1, group_ids: [], proxy_id: null,
      mail_provider_id: null, oauth_proxy_id: null, client_id: 'web-client'
    }, { email: ' person@example.com ', password: 'password', totp_secret: 'secret', totp_mode: 'manual' }, { loginMethod: 'email_otp', ...(mode === 'create-login' ? { mailboxId: 10 } : {}) })
    expect(payload).toEqual({
      email: 'person@example.com', name: 'person@example.com', concurrency: 10, priority: 1, group_ids: [], proxy_id: undefined,
      ...(mode === 'create-login' ? { client_id: 'web-client', mailbox_id: 10 } : {})
    })
    for (const field of ['login_method', 'password', 'totp_secret', 'totp_mode', ...(mode === 'create-oauth' ? ['mailbox_id', 'client_id'] : [])]) {
      expect(payload).not.toHaveProperty(field)
    }
  })
})
