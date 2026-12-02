import { ADMIN_UI_REQUEST_HEADER } from '@/api/adminUIRequest'
import { buildApiUrl } from '@/api/url'
import type { RequestSummary } from './api'

const endpoint = '/admin/excel-dashboard'
const reconnectDelays = [1000, 2000, 4000, 8000, 15000]
const stableConnectionMs = 30000

export type LiveConnection = 'connecting' | 'connected' | 'reconnecting' | 'forbidden' | 'unavailable' | 'failed'

export interface LiveRequestsSnapshot {
  items: RequestSummary[]
  total: number
}

export interface LiveRequestSnapshot {
  summary: RequestSummary
  content_type: string
  text: string
  truncated: boolean
}

type FrameHandler = (event: string, data: string) => boolean | void

type ConnectionOptions = {
  signal: AbortSignal
  locale: string
  onConnection: (state: LiveConnection) => void
}

export function watchLiveRequests(options: ConnectionOptions & {
  onSnapshot: (snapshot: LiveRequestsSnapshot) => void
}): Promise<void> {
  return watchStream(`${endpoint}/live`, options, (event, data) => {
    if (event !== 'requests') return
    const snapshot: LiveRequestsSnapshot = JSON.parse(data)
    if (!Array.isArray(snapshot.items) || !Number.isSafeInteger(snapshot.total) || snapshot.total < snapshot.items.length) {
      throw new Error('Invalid live list snapshot')
    }
    options.onSnapshot(snapshot)
    return false
  })
}

export function watchLiveRequest(id: string, options: ConnectionOptions & {
  onSnapshot: (snapshot: LiveRequestSnapshot) => void
  onEnd: (saved: boolean) => void
}): Promise<void> {
  return watchStream(`${endpoint}/${encodeURIComponent(id)}/live`, options, (event, data) => {
    if (event === 'record') {
      const snapshot: LiveRequestSnapshot = JSON.parse(data)
      if (snapshot.summary?.id !== id || typeof snapshot.text !== 'string') return
      options.onSnapshot(snapshot)
      return false
    }
    if (event === 'end') {
      const result: { id: string; saved: boolean } = JSON.parse(data)
      if (result.id !== id || typeof result.saved !== 'boolean') return
      options.onEnd(result.saved)
      return true
    }
  })
}

async function watchStream(path: string, { signal, locale, onConnection }: ConnectionOptions, onFrame: FrameHandler) {
  let retry = 0
  while (!signal.aborted) {
    let connectedAt: number | undefined
    try {
      const headers: Record<string, string> = {
        Accept: 'text/event-stream',
        'Accept-Language': locale,
        [ADMIN_UI_REQUEST_HEADER]: '1'
      }
      const token = localStorage.getItem('auth_token')
      if (token) headers.Authorization = `Bearer ${token}`
      const response = await fetch(buildApiUrl(path), { headers, credentials: 'include', cache: 'no-store', signal })
      if (signal.aborted || !response.ok || !response.body || !/^text\/event-stream\s*(?:;|$)/i.test(response.headers.get('content-type') ?? '')) {
        void response.body?.cancel().catch(() => {})
        if (signal.aborted) return
        if (response.status === 401 || response.status === 403) {
          onConnection('forbidden')
          return
        }
        if (response.status === 404) {
          onConnection('unavailable')
          return
        }
        if (response.status < 500 && response.status !== 408 && response.status !== 429) {
          onConnection('failed')
          return
        }
      } else {
        const ended = await readFrames(response.body, signal, (event, data) => {
          const done = onFrame(event, data)
          if (done === false && connectedAt === undefined && !signal.aborted) {
            connectedAt = Date.now()
            onConnection('connected')
          }
          return done
        })
        if (ended) return
      }
    } catch {
      // A transport error or an invalid frame is recoverable with a fresh snapshot.
    }
    if (signal.aborted) return
    if (connectedAt !== undefined && Date.now() - connectedAt >= stableConnectionMs) retry = 0
    if (retry >= reconnectDelays.length) {
      onConnection('failed')
      return
    }
    onConnection('reconnecting')
    await waitToReconnect(reconnectDelays[retry++], signal)
  }
}

function waitToReconnect(delay: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.resolve()
  return new Promise((resolve) => {
    const timer = setTimeout(resume, delay)
    signal.addEventListener('abort', resume, { once: true })
    function resume() {
      clearTimeout(timer)
      signal.removeEventListener('abort', resume)
      resolve()
    }
  })
}

async function readFrames(body: ReadableStream<Uint8Array>, signal: AbortSignal, onFrame: FrameHandler): Promise<boolean> {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  const cancel = () => { void reader.cancel().catch(() => {}) }
  signal.addEventListener('abort', cancel, { once: true })
  let pendingLine = ''
  let skipLineFeed = false
  let event = ''
  let data: string[] = []

  function consumeLine(line: string): boolean {
    if (line === '') {
      const done = data.length > 0 && onFrame(event || 'message', data.join('\n')) === true
      event = ''
      data = []
      return done
    }
    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    const value = colon === -1 ? '' : line.slice(colon + 1).replace(/^ /, '')
    if (field === 'event') event = value
    if (field === 'data') data.push(value)
    return false
  }

  try {
    while (!signal.aborted) {
      const chunk = await reader.read()
      if (chunk.done || signal.aborted) break
      let text = decoder.decode(chunk.value, { stream: true })
      if (!text) continue
      if (skipLineFeed && text.startsWith('\n')) text = text.slice(1)
      skipLineFeed = text.endsWith('\r')
      let offset = 0
      for (const match of text.matchAll(/\r\n|\r|\n/g)) {
        if (signal.aborted) return false
        if (consumeLine(pendingLine + text.slice(offset, match.index))) return true
        pendingLine = ''
        offset = match.index! + match[0].length
      }
      pendingLine += text.slice(offset)
    }
    return false
  } finally {
    signal.removeEventListener('abort', cancel)
    cancel()
    reader.releaseLock()
  }
}
