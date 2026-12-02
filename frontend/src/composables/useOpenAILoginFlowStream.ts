import { API_BASE_URL } from '@/api/client'
import { getLocale } from '@/i18n'
import type { OpenAILoginChallenge } from './useOpenAILogin'

export type OpenAILoginFlowEventType = 'log' | 'phase' | 'request' | 'response' | 'result' | 'error' | 'done'

export interface OpenAILoginFlowLogEvent {
  type: OpenAILoginFlowEventType
  at?: string
  level?: string
  phase?: string
  message?: string
  method?: string
  url?: string
  status?: number
  request?: unknown
  response?: unknown
  metadata?: unknown
  workspaces?: OpenAIWorkspaceOption[]
  required_fields?: OpenAILoginChallenge['required_fields']
  session_id?: string
  account_id?: number
  challenge_id?: string
  verification_type?: 'email_otp' | 'totp'
  expires_at?: string
  credentials_status?: Record<string, boolean>
  reason?: string
  [key: string]: unknown
}

export interface OpenAIWorkspaceOption {
  id: string
  name?: string | null
  profile_picture_alt_text?: string | null
  kind?: string | null
  display_name?: string | null
  email?: string | null
}

type MaybePromise<T> = T | Promise<T>

function withAbort<T>(operation: MaybePromise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) return Promise.resolve(operation)
  return new Promise<T>((resolve, reject) => {
    const abort = () => reject(new DOMException('Authorization canceled', 'AbortError'))
    if (signal.aborted) { abort(); return }
    signal.addEventListener('abort', abort, { once: true })
    Promise.resolve(operation).then(resolve, reject).finally(() => signal.removeEventListener('abort', abort))
  })
}

export interface RunOpenAILoginFlowStreamOptions {
  path: string
  payload: Record<string, unknown> | null
  onEvent?: (event: OpenAILoginFlowLogEvent) => void
  onTerminal?: () => void
  onOTPRequired?: (sessionId: string, challenge?: OpenAILoginChallenge) => MaybePromise<void>
  onCredentialsRequired?: (challenge: OpenAILoginChallenge) => MaybePromise<void>
  onWorkspaceRequired?: (sessionId: string, workspaces: OpenAIWorkspaceOption[], challenge?: OpenAILoginChallenge) => MaybePromise<void>
  signal?: AbortSignal
}

interface OpenAILoginFlowStreamError extends Error {
  reason?: string
  metadata?: unknown
  event?: OpenAILoginFlowLogEvent
}

function parseSSEEvent(raw: string): { event: OpenAILoginFlowEventType; data: string } | null {
  const lines = raw.split(/\r?\n/)
  let event: OpenAILoginFlowEventType = 'log'
  const dataLines: string[] = []

  for (const line of lines) {
    if (!line || line.startsWith(':')) continue
    const separator = line.indexOf(':')
    const field = separator === -1 ? line : line.slice(0, separator)
    let value = separator === -1 ? '' : line.slice(separator + 1)
    if (value.startsWith(' ')) value = value.slice(1)

    if (field === 'event') {
      if (value === 'log' || value === 'result' || value === 'error' || value === 'done') {
        event = value
      }
    } else if (field === 'data') {
      dataLines.push(value)
    }
  }

  if (dataLines.length === 0) return null
  return { event, data: dataLines.join('\n') }
}

function isOpenAILoginFlowEventType(value: unknown): value is OpenAILoginFlowEventType {
  return value === 'log' ||
    value === 'phase' ||
    value === 'request' ||
    value === 'response' ||
    value === 'result' ||
    value === 'error' ||
    value === 'done'
}

function normalizeEvent(eventType: OpenAILoginFlowEventType, rawData: string): OpenAILoginFlowLogEvent {
  let parsed: unknown
  try {
    parsed = JSON.parse(rawData)
  } catch {
    parsed = { message: rawData }
  }

  if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
    const record = parsed as Record<string, unknown>
    return {
      ...record,
      type: isOpenAILoginFlowEventType(record.type) ? record.type : eventType
    }
  }

  return { type: eventType, message: String(parsed ?? '') }
}

function createStreamError(event: OpenAILoginFlowLogEvent): OpenAILoginFlowStreamError {
  const error = new Error(event.message || event.reason || 'OpenAI Login flow failed') as OpenAILoginFlowStreamError
  if (typeof event.reason === 'string') {
    error.reason = event.reason
  }
  error.metadata = event.metadata
  error.event = event
  return error
}

function createConnectionInterruptedError(): OpenAILoginFlowStreamError {
  return createStreamError({
    type: 'error',
    reason: 'OPENAI_LOGIN_CONNECTION_INTERRUPTED',
    message: getLocale() === 'zh'
      ? '登录连接已中断，请重新发起登录。'
      : 'Login connection interrupted. Please start the login again.'
  })
}

function extractResult<T>(event: OpenAILoginFlowLogEvent): T {
  const { type: _type, ...rest } = event
  return rest as T
}

export async function runOpenAILoginFlowStream<T>({
  path,
  payload,
  onEvent,
  onTerminal,
  onOTPRequired,
  onCredentialsRequired,
  onWorkspaceRequired,
  signal
}: RunOpenAILoginFlowStreamOptions): Promise<T> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Accept: 'text/event-stream',
    'Accept-Language': getLocale()
  }
  const token = localStorage.getItem('auth_token')
  if (token) {
    headers.Authorization = `Bearer ${token}`
  }

  const response = await fetch(`${API_BASE_URL}${path}`, {
    method: 'POST',
    headers,
    body: JSON.stringify(payload ?? {}),
    signal
  })

  if (!response.ok) {
    const text = await response.text().catch(() => '')
    throw new Error(text || response.statusText || `Request failed with status ${response.status}`)
  }

  if (!response.body) {
    throw new Error('ReadableStream is not supported by this response')
  }

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let result: T | undefined
  let receivedDone = false
  let terminalNotified = false
  const notifyTerminal = () => {
    if (terminalNotified) return
    terminalNotified = true
    onTerminal?.()
  }
  const queueInteraction = (operation: MaybePromise<void>) => {
    // The server owns session completion. UI callbacks must not block the
    // reader or keep a completed/expired session alive; submit errors stay in UI.
    void Promise.resolve(operation).catch(() => {})
  }

  const consumeEvent = async (raw: string) => {
    const parsed = parseSSEEvent(raw)
    if (!parsed) return

    const event = normalizeEvent(parsed.event, parsed.data)
    if (event.type === 'result' || event.type === 'done' || parsed.event === 'error') notifyTerminal()
    if (event.type === 'done') receivedDone = true
    if (event.type === 'result') {
      result = extractResult<T>(event)
      return
    }

    if (parsed.event === 'error') {
      throw createStreamError(event)
    }

    const metadata = event.metadata as Partial<OpenAILoginChallenge> | undefined
    const challenge = { ...metadata, ...Object.fromEntries(Object.entries({
      session_id: event.session_id,
      challenge_id: event.challenge_id,
      verification_type: event.verification_type,
      expires_at: event.expires_at,
      required_fields: event.required_fields,
      credentials_status: event.credentials_status
    }).filter(([, value]) => value !== undefined)) } as OpenAILoginChallenge
    if (event.phase === 'credentials_required' && challenge?.session_id) {
      queueInteraction(onCredentialsRequired?.(challenge))
    }
    if ((event.phase === 'otp_required' || event.phase === 'totp_required' || event.phase === 'verification_required') && challenge?.session_id) {
      if (challenge.challenge_id) queueInteraction(onOTPRequired?.(challenge.session_id, challenge))
      else queueInteraction(onOTPRequired?.(challenge.session_id))
    }

    if (event.phase === 'workspace_required' && onWorkspaceRequired) {
      const sessionId = challenge?.session_id
      const workspaces = Array.isArray(event.workspaces) ? event.workspaces as unknown as OpenAIWorkspaceOption[] : []
      if (sessionId) {
        queueInteraction(challenge.challenge_id ? onWorkspaceRequired(sessionId, workspaces, challenge) : onWorkspaceRequired(sessionId, workspaces))
      }
    }

    onEvent?.(event)
  }

  try {
    while (!receivedDone) {
      const { done, value } = await withAbort(reader.read(), signal).catch((error: unknown) => {
        if (signal?.aborted || (error instanceof Error && error.name === 'AbortError')) throw error
        throw createConnectionInterruptedError()
      })
      if (done) break
      buffer += decoder.decode(value, { stream: true })

      let separatorIndex: number
      while ((separatorIndex = buffer.search(/\r?\n\r?\n/)) !== -1) {
        const rawEvent = buffer.slice(0, separatorIndex)
        const match = buffer.slice(separatorIndex).match(/^\r?\n\r?\n/)
        buffer = buffer.slice(separatorIndex + (match?.[0].length ?? 2))
        await consumeEvent(rawEvent)
      }
    }

    buffer += decoder.decode()
    if (buffer.trim()) {
      await consumeEvent(buffer)
    }
  } finally {
    notifyTerminal()
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }

  if (!receivedDone) throw createConnectionInterruptedError()

  if (result === undefined) {
    throw new Error('OpenAI Login flow finished without a result event')
  }

  return result
}
