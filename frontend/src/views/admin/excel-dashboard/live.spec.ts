import { afterEach, describe, expect, it, vi } from 'vitest'
import { watchLiveRequest, watchLiveRequests } from './live'

const encoder = new TextEncoder()
const headers = { 'Content-Type': 'text/event-stream; charset=utf-8' }

function responseStream() {
  let writer!: ReadableStreamDefaultController<Uint8Array>
  const cancel = vi.fn()
  const response = new Response(new ReadableStream<Uint8Array>({ start(controller) { writer = controller }, cancel }), { headers })
  return { response, writer, cancel }
}

afterEach(() => {
  localStorage.clear()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('Excel Dashboard SSE transport', () => {
  it('reads multiline frames across byte and CRLF boundaries and sends auth in the request header', async () => {
    const { response, writer, cancel } = responseStream()
    const fetchStream = vi.fn().mockResolvedValue(response)
    vi.stubGlobal('fetch', fetchStream)
    localStorage.setItem('auth_token', 'synthetic-token')
    const controller = new AbortController()
    const onSnapshot = vi.fn()
    const onEnd = vi.fn()
    const onConnection = vi.fn()
    const listening = watchLiveRequest('selected record', { signal: controller.signal, locale: 'zh-CN', onSnapshot, onEnd, onConnection })
    const source = '\uFEFF:keepalive\r\n\r\nevent: record\r\nid: 10\r\n' +
      'data: {"summary":{"id":"selected record"},\r\ndata: "text":"你好","content_type":"text/plain","truncated":false}\r\n\r\n' +
      'event: record\rdata: {"summary":{"id":"other"},"text":"ignore"}\r\r' +
      'event: end\ndata: {"id":"selected record","saved":true}\n\n'
    for (const byte of encoder.encode(source)) writer.enqueue(Uint8Array.of(byte))
    await listening

    expect(onSnapshot.mock.calls).toEqual([[{ summary: { id: 'selected record' }, text: '你好', content_type: 'text/plain', truncated: false }]])
    expect(onConnection.mock.calls).toEqual([['connected']])
    expect(onEnd.mock.calls).toEqual([[true]])
    expect(cancel).toHaveBeenCalledOnce()
    expect(response.body?.locked).toBe(false)
    expect(fetchStream).toHaveBeenCalledOnce()
    expect(fetchStream).toHaveBeenCalledWith('/api/v1/admin/excel-dashboard/selected%20record/live', expect.objectContaining({
      signal: controller.signal,
      headers: { Authorization: 'Bearer synthetic-token', Accept: 'text/event-stream', 'Accept-Language': 'zh-CN', 'X-Admin-UI-Request': '1' }
    }))
  })

  it('reconnects to a complete snapshot and cancels the reader immediately on abort', async () => {
    vi.useFakeTimers()
    const first = responseStream()
    const resumed = responseStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(first.response).mockResolvedValueOnce(resumed.response)
    vi.stubGlobal('fetch', fetchStream)
    const controller = new AbortController()
    const onSnapshot = vi.fn()
    const onConnection = vi.fn()
    const listening = watchLiveRequests({ signal: controller.signal, locale: 'en', onSnapshot, onConnection })
    first.writer.enqueue(encoder.encode('event: requests\ndata: {"items":[],"total":0}\n\n'))
    first.writer.close()
    await vi.advanceTimersByTimeAsync(999)
    expect(onConnection.mock.calls.flat()).toEqual(['connected', 'reconnecting'])
    expect(fetchStream).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    resumed.writer.enqueue(encoder.encode('event: requests\ndata: {"items":[{"id":"new"}],"total":1}\n\n'))
    await vi.advanceTimersByTimeAsync(0)
    expect(onSnapshot.mock.calls.flat()).toEqual([{ items: [], total: 0 }, { items: [{ id: 'new' }], total: 1 }])
    expect(onConnection).toHaveBeenLastCalledWith('connected')

    controller.abort()
    await listening
    expect(resumed.cancel).toHaveBeenCalledOnce()
    expect(resumed.response.body?.locked).toBe(false)
    await vi.advanceTimersByTimeAsync(60000)
    expect(fetchStream).toHaveBeenCalledTimes(2)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('drops an interrupted partial frame and cancels the scheduled retry on abort', async () => {
    vi.useFakeTimers()
    const { response, writer } = responseStream()
    const fetchStream = vi.fn().mockResolvedValue(response)
    vi.stubGlobal('fetch', fetchStream)
    const controller = new AbortController()
    const onSnapshot = vi.fn()
    const onConnection = vi.fn()
    const listening = watchLiveRequests({ signal: controller.signal, locale: 'en', onSnapshot, onConnection })
    writer.enqueue(encoder.encode('event: requests\ndata: {"items":[],"total":0}\n'))
    writer.close()
    await vi.advanceTimersByTimeAsync(0)
    expect(onConnection.mock.calls).toEqual([['reconnecting']])
    expect(onSnapshot).not.toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(1)
    controller.abort()
    await listening
    expect(vi.getTimerCount()).toBe(0)
    await vi.advanceTimersByTimeAsync(60000)
    expect(fetchStream).toHaveBeenCalledTimes(1)
  })

  it.each([401, 403])('stops without reconnecting on HTTP %i', async (status) => {
    vi.useFakeTimers()
    const fetchStream = vi.fn().mockResolvedValue(new Response(null, { status }))
    vi.stubGlobal('fetch', fetchStream)
    const onConnection = vi.fn()
    await watchLiveRequests({ signal: new AbortController().signal, locale: 'en', onSnapshot: vi.fn(), onConnection })
    expect(onConnection.mock.calls).toEqual([['forbidden']])
    await vi.advanceTimersByTimeAsync(60000)
    expect(fetchStream).toHaveBeenCalledTimes(1)
  })

  it('limits automatic reconnections when the server repeatedly closes after its first frame', async () => {
    vi.useFakeTimers()
    const fetchStream = vi.fn(async () => new Response('event: requests\ndata: {"items":[],"total":0}\n\n', { headers }))
    vi.stubGlobal('fetch', fetchStream)
    const onConnection = vi.fn()
    const listening = watchLiveRequests({ signal: new AbortController().signal, locale: 'en', onSnapshot: vi.fn(), onConnection })
    await vi.advanceTimersByTimeAsync(30000)
    await listening
    expect(fetchStream).toHaveBeenCalledTimes(6)
    expect(onConnection).toHaveBeenLastCalledWith('failed')
  })
})
