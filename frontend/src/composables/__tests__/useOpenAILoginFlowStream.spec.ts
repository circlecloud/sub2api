import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/client', () => ({
  API_BASE_URL: '/api/v1'
}))

const { getLocale } = vi.hoisted(() => ({ getLocale: vi.fn(() => 'zh') }))
vi.mock('@/i18n', () => ({ getLocale }))

import { runOpenAILoginFlowStream } from '@/composables/useOpenAILoginFlowStream'

function streamFromChunks(chunks: string[]) {
  const encoder = new TextEncoder()
  return new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    }
  })
}

function mockFetchStream(chunks: string[], init: Partial<Response> = {}, completed = true) {
  if (completed && chunks.some((chunk) => chunk.startsWith('event: result')) && !chunks.some((chunk) => chunk.startsWith('event: done'))) {
    chunks = [...chunks, 'event: done\ndata: {}\n\n']
  }
  const response = {
    ok: true,
    status: 200,
    statusText: 'OK',
    body: streamFromChunks(chunks),
    text: vi.fn().mockResolvedValue(''),
    ...init
  } as unknown as Response
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(response))
}

describe('runOpenAILoginFlowStream', () => {
  beforeEach(() => {
    vi.unstubAllGlobals()
    localStorage.clear()
    getLocale.mockReturnValue('zh')
  })

  it('parses chunked log/result/done events and returns result', async () => {
    localStorage.setItem('auth_token', 'test-token')
    mockFetchStream([
      'event: log\ndata: {"at":"2026-05-04T00:00:00Z","level":"info","phase":"otp","message":"waiting"}\n\n',
      'event: result\ndata: {"account":{"id":123,"name":"Login Account"}}\n\n',
      'event: done\ndata: {"at":"2026-05-04T00:00:01Z","message":"done"}\n\n'
    ])
    const onEvent = vi.fn()
    const onTerminal = vi.fn()

    const result = await runOpenAILoginFlowStream<{ account: { id: number; name: string } }>({
      path: '/admin/openai/login/create/stream',
      payload: { email: 'login@example.com' },
      onEvent,
      onTerminal
    })

    expect(fetch).toHaveBeenCalledWith('/api/v1/admin/openai/login/create/stream', expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ email: 'login@example.com' }),
      headers: expect.objectContaining({
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
        Authorization: 'Bearer test-token',
        'Accept-Language': 'zh'
      })
    }))
    expect(onEvent).toHaveBeenCalledTimes(2)
    expect(onEvent).toHaveBeenNthCalledWith(1, expect.objectContaining({ type: 'log', phase: 'otp', message: 'waiting' }))
    expect(onEvent).toHaveBeenNthCalledWith(2, expect.objectContaining({ type: 'done', message: 'done' }))
    expect(result.account.id).toBe(123)
    expect(onTerminal).toHaveBeenCalledOnce()
    expect(onTerminal.mock.invocationCallOrder[0]).toBeLessThan(onEvent.mock.invocationCallOrder[1])
  })

  it('preserves structured log payload types emitted inside log SSE events', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"request","phase":"http","method":"GET","url":"https://auth.openai.com"}\n\n',
      'event: log\ndata: {"type":"response","phase":"http","method":"GET","url":"https://auth.openai.com","status":200}\n\n',
      'event: result\ndata: {"account":{"id":321,"name":"Login Account"}}\n\n'
    ])
    const onEvent = vi.fn()

    const result = await runOpenAILoginFlowStream<{ account: { id: number; name: string } }>({
      path: '/admin/openai/login/create/stream',
      payload: {},
      onEvent
    })

    expect(onEvent).toHaveBeenNthCalledWith(1, expect.objectContaining({ type: 'request', phase: 'http' }))
    expect(onEvent).toHaveBeenNthCalledWith(2, expect.objectContaining({ type: 'response', phase: 'http', status: 200 }))
    expect(result.account.id).toBe(321)
  })

  it('rejects with error event details without appending a duplicate terminal error log', async () => {
    mockFetchStream([
      'event: log\ndata: {"level":"info","message":"start"}\n\n',
      'event: error\ndata: {"message":"failed","reason":"OPENAI_LOGIN_FAILED","metadata":{"step":"otp"}}'
    ])
    const onEvent = vi.fn()
    const onTerminal = vi.fn()

    await expect(runOpenAILoginFlowStream({
      path: '/admin/openai/login/create/stream',
      payload: {},
      onEvent,
      onTerminal
    })).rejects.toMatchObject({
      message: 'failed',
      reason: 'OPENAI_LOGIN_FAILED',
      metadata: { step: 'otp' }
    })

    expect(onTerminal).toHaveBeenCalledOnce()
    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onEvent).toHaveBeenCalledWith(expect.objectContaining({ type: 'log', message: 'start' }))
  })

  it('notifies otp_required when a log event includes a manual OTP session id', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"phase","phase":"otp_required","message":"waiting for manual OTP input","metadata":{"session_id":"sess-otp","mailbox":"login"}}\n\n',
      'event: result\ndata: {"account":{"id":455,"name":"Login"}}\n\n'
    ])
    const onOTPRequired = vi.fn()
    const onEvent = vi.fn()

    const result = await runOpenAILoginFlowStream<{ account: { id: number } }>({
      path: '/admin/openai/login/create/stream',
      payload: {},
      onOTPRequired,
      onEvent
    })

    expect(onOTPRequired).toHaveBeenCalledWith('sess-otp')
    expect(onEvent).toHaveBeenCalledWith(expect.objectContaining({
      type: 'phase',
      phase: 'otp_required',
      metadata: { session_id: 'sess-otp', mailbox: 'login' }
    }))
    expect(result.account.id).toBe(455)
  })

  it('dispatches credential and TOTP challenges with typed identifiers', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"phase","phase":"credentials_required","metadata":{"session_id":"session-a","challenge_id":"credentials-a"},"required_fields":["password"]}\n\n',
      'event: log\ndata: {"type":"phase","phase":"totp_required","metadata":{"session_id":"session-a","challenge_id":"totp-a","verification_type":"totp","expires_at":"2026-10-11T12:00:00Z"}}\n\n',
      'event: result\ndata: {"account":{"id":1}}\n\n'
    ])
    const credentials = vi.fn()
    const otp = vi.fn()
    await runOpenAILoginFlowStream({ path: '/stream', payload: {}, onCredentialsRequired: credentials, onOTPRequired: otp })
    expect(credentials).toHaveBeenCalledWith(expect.objectContaining({ session_id: 'session-a', challenge_id: 'credentials-a', required_fields: ['password'] }))
    expect(otp).toHaveBeenCalledWith('session-a', expect.objectContaining({ challenge_id: 'totp-a', verification_type: 'totp' }))
  })

  it('passes workspace session and challenge identity to interactive consumers', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"phase","phase":"workspace_required","session_id":"workspace-session","challenge_id":"workspace-challenge","workspaces":[{"id":"workspace"}]}\n\n',
      'event: result\ndata: {"account":{"id":1}}\n\n'
    ])
    const workspace = vi.fn()
    await runOpenAILoginFlowStream({ path: '/stream', payload: {}, onWorkspaceRequired: workspace })
    expect(workspace).toHaveBeenCalledWith('workspace-session', [{ id: 'workspace' }], expect.objectContaining({ session_id: 'workspace-session', challenge_id: 'workspace-challenge' }))
  })

  it('preserves workspace classification and alternate names through SSE, including null and missing fields', async () => {
    const workspaces = [
      { id: 'personal-a', kind: 'personal', name: null, profile_picture_alt_text: 'Techno Hochberg' },
      { id: 'org-a', kind: 'organization', name: 'Team A', profile_picture_alt_text: null },
      { id: 'legacy', kind: null },
      { id: 'minimal' }
    ]
    mockFetchStream([
      `event: log\ndata: ${JSON.stringify({ type: 'phase', phase: 'workspace_required', session_id: 'workspace-session', challenge_id: 'workspace-challenge', workspaces })}\n\n`,
      'event: result\ndata: {"account":{"id":1}}\n\n'
    ])
    const workspace = vi.fn()
    const onEvent = vi.fn()
    await runOpenAILoginFlowStream({ path: '/stream', payload: {}, onWorkspaceRequired: workspace, onEvent })
    expect(workspace).toHaveBeenCalledWith('workspace-session', workspaces, expect.objectContaining({ challenge_id: 'workspace-challenge' }))
    expect(onEvent).toHaveBeenCalledWith(expect.objectContaining({ workspaces }))
  })

  it('keeps a live OTP challenge through comment heartbeats and delayed input', async () => {
    let stream!: ReadableStreamDefaultController<Uint8Array>
    const encode = (value: string) => new TextEncoder().encode(value)
    mockFetchStream([], { body: new ReadableStream({ start(controller) { stream = controller } }) })
    let submit!: () => void
    const onOTPRequired = vi.fn(() => new Promise<void>((resolve) => { submit = resolve }))
    const onEvent = vi.fn()
    let settled = false
    const pending = runOpenAILoginFlowStream({ path: '/stream', payload: {}, onOTPRequired, onEvent })
      .then((result) => { settled = true; return result })
    stream.enqueue(encode('event: log\ndata: {"phase":"otp_required","session_id":"session","challenge_id":"otp"}\n\n'))
    await vi.waitFor(() => expect(onOTPRequired).toHaveBeenCalledOnce())
    stream.enqueue(encode(': heartbeat\n\n: heartbeat\r\n\r\n'))
    await new Promise((resolve) => setTimeout(resolve, 10))
    expect(settled).toBe(false)
    expect(onEvent).toHaveBeenCalledOnce()
    expect(onOTPRequired).toHaveBeenCalledOnce()
    submit()
    stream.enqueue(encode('event: result\ndata: {"account":{"id":1}}\n\nevent: done\ndata: {}\n\n'))
    await expect(pending).resolves.toEqual({ account: { id: 1 } })
  })

  it.each(['zh', 'en'])('reports reader failures clearly in %s', async (locale) => {
    getLocale.mockReturnValue(locale)
    let stream!: ReadableStreamDefaultController<Uint8Array>
    mockFetchStream([], { body: new ReadableStream({ start(controller) { stream = controller } }) })
    const otp = vi.fn()
    const pending = runOpenAILoginFlowStream({ path: '/stream', payload: {}, onOTPRequired: otp })
    const assertion = expect(pending).rejects.toMatchObject({
      reason: 'OPENAI_LOGIN_CONNECTION_INTERRUPTED',
      message: locale === 'zh' ? '登录连接已中断，请重新发起登录。' : 'Login connection interrupted. Please start the login again.'
    })
    stream.enqueue(new TextEncoder().encode('event: log\ndata: {"phase":"otp_required","session_id":"session","challenge_id":"otp"}\n\n'))
    await vi.waitFor(() => expect(otp).toHaveBeenCalledOnce())
    stream.error(new TypeError('network error'))
    await assertion
  })

  it.each([false, true])('rejects EOF without done even with result=%s', async (withResult) => {
    mockFetchStream(withResult ? ['event: result\ndata: {"account":{"id":1}}\n\n'] : [], {}, false)
    await expect(runOpenAILoginFlowStream({ path: '/stream', payload: {} })).rejects.toMatchObject({
      reason: 'OPENAI_LOGIN_CONNECTION_INTERRUPTED'
    })
  })

  it('aborts while an interaction callback is waiting', async () => {
    mockFetchStream([], { body: new ReadableStream({ start(controller) {
      controller.enqueue(new TextEncoder().encode('event: log\ndata: {"phase":"credentials_required","metadata":{"session_id":"a","challenge_id":"b"}}\n\n'))
    } }) })
    const controller = new AbortController()
    const pending = runOpenAILoginFlowStream({ path: '/stream', payload: {}, signal: controller.signal, onCredentialsRequired: () => new Promise(() => {}) })
    await new Promise((resolve) => setTimeout(resolve, 0))
    controller.abort()
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('reads terminal errors while a credential interaction is pending', async () => {
    mockFetchStream([
      'event: log\ndata: {"phase":"credentials_required","metadata":{"session_id":"a","challenge_id":"b"}}\n\n',
      'event: error\ndata: {"message":"Session expired","reason":"SESSION_EXPIRED"}\n\n'
    ])
    await expect(runOpenAILoginFlowStream({ path: '/stream', payload: {}, onCredentialsRequired: () => new Promise(() => {}) })).rejects.toMatchObject({ message: 'Session expired' })
  })

  it('notifies workspace_required with structured workspace options', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"phase","phase":"workspace_required","metadata":{"session_id":"sess-1"},"workspaces":[{"id":"ws-1","name":"Personal"},{"id":"ws-2","name":"Team"}]}\n\n',
      'event: result\ndata: {"account":{"id":456,"name":"OAuth"}}\n\n'
    ])
    const onWorkspaceRequired = vi.fn()

    const result = await runOpenAILoginFlowStream<{ account: { id: number } }>({
      path: '/admin/openai/login/create-oauth/stream',
      payload: {},
      onWorkspaceRequired
    })

    expect(onWorkspaceRequired).toHaveBeenCalledWith('sess-1', [
      { id: 'ws-1', name: 'Personal' },
      { id: 'ws-2', name: 'Team' }
    ])
    expect(result.account.id).toBe(456)
  })

  it('accepts a terminal result while a historical workspace handler is pending', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"phase","phase":"workspace_required","metadata":{"session_id":"sess-async"},"workspaces":[{"id":"ws-1","name":"Personal"}]}\n\n',
      'event: result\ndata: {"account":{"id":789,"name":"OAuth"}}\n\n'
    ])
    let resolveWorkspace!: () => void
    const workspaceHandled = new Promise<void>((resolve) => {
      resolveWorkspace = resolve
    })
    let settled = false

    const resultPromise = runOpenAILoginFlowStream<{ account: { id: number } }>({
      path: '/admin/openai/login/create-oauth/stream',
      payload: {},
      onWorkspaceRequired: vi.fn(() => workspaceHandled)
    }).then((result) => {
      settled = true
      return result
    })

    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(settled).toBe(true)

    resolveWorkspace()
    const result = await resultPromise
    expect(result.account.id).toBe(789)
  })

  it('accepts a terminal result while a historical OTP handler is pending', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"phase","phase":"otp_required","metadata":{"session_id":"sess-otp-async"}}\n\n',
      'event: result\ndata: {"account":{"id":790,"name":"Login"}}\n\n'
    ])
    let resolveOTP!: () => void
    const otpHandled = new Promise<void>((resolve) => {
      resolveOTP = resolve
    })
    let settled = false

    const resultPromise = runOpenAILoginFlowStream<{ account: { id: number } }>({
      path: '/admin/openai/login/create/stream',
      payload: {},
      onOTPRequired: vi.fn(() => otpHandled)
    }).then((result) => {
      settled = true
      return result
    })

    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(settled).toBe(true)

    resolveOTP()
    const result = await resultPromise
    expect(result.account.id).toBe(790)
  })

  it('does not treat structured log error events as terminal stream errors', async () => {
    mockFetchStream([
      'event: log\ndata: {"type":"error","level":"error","phase":"session","message":"flow failed"}\n\n',
      'event: error\ndata: {"message":"chatgpt auth session did not include an access token","reason":"OPENAI_LOGIN_ACCESS_TOKEN_MISSING"}'
    ])
    const onEvent = vi.fn()

    await expect(runOpenAILoginFlowStream({
      path: '/admin/openai/login/create/stream',
      payload: {},
      onEvent
    })).rejects.toMatchObject({
      message: 'chatgpt auth session did not include an access token',
      reason: 'OPENAI_LOGIN_ACCESS_TOKEN_MISSING'
    })

    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onEvent).toHaveBeenCalledWith(expect.objectContaining({
      type: 'error',
      phase: 'session',
      message: 'flow failed'
    }))
  })
})
