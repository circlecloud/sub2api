import { afterEach, describe, expect, it, vi } from 'vitest'
import { cancelIntelligence, observeIntelligence, testIntelligence } from '@/api/admin/accounts'
import { apiClient } from '@/api/client'
import { getIntelligenceBank, importIntelligenceBank, updateIntelligenceBank } from '@/api/admin/settings'
import { ADMIN_UI_REQUEST_HEADER } from '@/api/adminUIRequest'
import { launchIntelligence } from '@/utils/intelligenceActions'
import { beginIntelligenceRun, intelligenceRunForRequest, intelligenceRunForUpstream, recordIntelligenceTerminal } from '@/utils/intelligenceRuntime'
import type { IntelligenceTaskSnapshot, IntelligenceTestEvent, LMDetectorResult } from '@/types'

const encode = new TextEncoder()
const stream = (chunks: Uint8Array[]) => new ReadableStream<Uint8Array>({ start(controller) { for (const chunk of chunks) controller.enqueue(chunk); controller.close() } })
const slots: Array<NonNullable<ReturnType<typeof beginIntelligenceRun>>> = []
const pendingAdmission = () => {
  const slot = beginIntelligenceRun(771, { model: 'estimated-a', request_model: 'alias',   blocked: false, history: [] })!
  slots.push(slot)
  return slot
}
const admittedTask = (): IntelligenceTaskSnapshot => ({ engine: 'lm-detector', account_id: 771, task_id: 'accepted-task', request_model: 'alias', upstream_model: 'server-b', expected_model_id: 'fingerprint-b', version: 1, source: 'manual', mode: 'observe', total: 3, status: 'running', saved: false, samples: [], started_at: '', updated_at: '' })
afterEach(() => {
  slots.splice(0).forEach(slot => slot.finish())
  vi.unstubAllGlobals(); vi.restoreAllMocks(); localStorage.removeItem('auth_token')
})
describe('lm-detector reference bank API', () => {
  it.each(['ModelTrace', 'unsupported-engine', undefined])('rejects unsupported bank engine %s without relabeling the payload', async engine => {
    const bank = { engine, configured: true, available: true, models: ['foreign-model'] }
    vi.spyOn(apiClient, 'get').mockResolvedValue({ data: bank })
    vi.spyOn(apiClient, 'post').mockResolvedValue({ data: bank })
    await expect(getIntelligenceBank()).rejects.toThrow('invalid_intelligence_engine')
    await expect(updateIntelligenceBank()).rejects.toThrow('invalid_intelligence_engine')
    await expect(importIntelligenceBank(new File(['bundle'], 'reference.zip'))).rejects.toThrow('invalid_intelligence_engine')
    expect(bank.engine).toBe(engine)
  })

  it('uploads complete ZIP bundles as multipart data', async () => {
    const bank = { engine: 'lm-detector', configured: true, available: true, models: ['native-model'] }
    const post = vi.spyOn(apiClient, 'post').mockResolvedValue({ data: bank })
    const file = new File(['bundle'], 'reference.zip', { type: 'application/zip' })
    await expect(importIntelligenceBank(file)).resolves.toBe(bank)
    const body = post.mock.calls[0]![1] as FormData
    expect(body.get('file')).toBe(file)
    expect(post).toHaveBeenCalledWith('/admin/openai/intelligence/bank/import', body, { headers: { 'Content-Type': 'multipart/form-data' } })
  })
})

describe('intelligence SSE transport', () => {
  it('passes the selected lm-detector route through the existing task admission endpoint', async () => {
    const value = { ...admittedTask(), engine: 'lm-detector' }
    const fetchMock = vi.fn().mockResolvedValue(new Response(`event: snapshot\ndata: ${JSON.stringify(value)}\n\n`))
    vi.stubGlobal('fetch', fetchMock)
    const slot = pendingAdmission()
    const attach = vi.fn()
    await launchIntelligence(771, 'alias', new AbortController(), () => {}, attach, snapshot => snapshot.engine === 'lm-detector', { slot, upstreamModel: 'selected-route', engine: 'lm-detector' })
    expect(fetchMock.mock.calls[0]![1]).toMatchObject({ method: 'POST', body: '{"request_model":"alias","upstream_model":"selected-route"}' })
    expect(attach).toHaveBeenCalledWith(value)
    recordIntelligenceTerminal({ ...value, engine: 'lm-detector', status: 'completed', version: 2 })
  })
  it('accepts the server-resolved route and moves admission ownership before following its task', async () => {
    const value = admittedTask()
    const fetchMock = vi.fn().mockResolvedValue(new Response(`event: snapshot\ndata: ${JSON.stringify(value)}\n\n`))
    vi.stubGlobal('fetch', fetchMock)
    const slot = pendingAdmission()
    const receive = vi.fn()
    const attach = vi.fn()
    await launchIntelligence(771, 'alias', new AbortController(), receive, attach, () => true, { slot, upstreamModel: 'estimated-a' })
    expect(receive).toHaveBeenCalledWith({ event: 'snapshot', data: value })
    expect(attach).toHaveBeenCalledWith(value)
    expect(intelligenceRunForUpstream(771, 'estimated-a')).toBeUndefined()
    expect(intelligenceRunForUpstream(771, 'server-b')).toMatchObject({ taskId: 'accepted-task', requestModel: 'alias', upstreamModel: 'server-b', pending: false })
    expect(intelligenceRunForRequest(771, 'alias')?.taskId).toBe('accepted-task')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0]![1]).toMatchObject({ method: 'POST', body: '{"request_model":"alias","upstream_model":"estimated-a"}' })
    recordIntelligenceTerminal({ ...value, status: 'completed', version: 2 })
    expect(intelligenceRunForUpstream(771, 'server-b')).toBeUndefined()
  })
  it.each([{ account_id: 772 }, { request_model: 'other-alias' }, { task_id: '' }, { upstream_model: '' }, { version: 0 }, { version: 1.5 }, { status: 'unrecognized' }])('rejects an invalid admission frame %j and keeps the first accepted task isolated', async patch => {
    const value = admittedTask()
    const raw = [{ ...value, ...patch }, value, { ...value, task_id: 'later-task', version: 99 }].map(frame => `event: snapshot\ndata: ${JSON.stringify(frame)}\n\n`).join('')
    const fetchMock = vi.fn().mockResolvedValue(new Response(raw))
    vi.stubGlobal('fetch', fetchMock)
    const slot = pendingAdmission()
    const receive = vi.fn()
    const attach = vi.fn()
    await launchIntelligence(771, 'alias', new AbortController(), receive, attach, () => true, { slot, upstreamModel: 'estimated-a' })
    expect(receive).toHaveBeenCalledTimes(1)
    expect(receive).toHaveBeenCalledWith({ event: 'snapshot', data: value })
    expect(attach).toHaveBeenCalledTimes(1)
    expect(attach).toHaveBeenCalledWith(value)
    expect(intelligenceRunForRequest(771, 'alias')?.taskId).toBe('accepted-task')
    expect(intelligenceRunForUpstream(771, 'estimated-a')).toBeUndefined()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
  it.each(['ModelTrace', 'unsupported-engine', undefined])('filters unsupported snapshot engine %s before a valid task', async engine => {
    const native = { ...admittedTask(), version: 2, status: 'completed' }
    const raw = [{ ...native, engine }, native].map(frame => `event: snapshot\ndata: ${JSON.stringify(frame)}\n\n`).join('')
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(raw)))
    const callback = vi.fn()
    await observeIntelligence(771, native.task_id, new AbortController().signal, callback)
    expect(callback).toHaveBeenCalledTimes(1)
    expect(callback).toHaveBeenCalledWith({ event: 'snapshot', data: native })
  })

  it.each(['ModelTrace', 'unsupported-engine'])('filters %s results without relabeling task metadata', async engine => {
    const frame = { ...admittedTask(), version: 2, status: 'completed', result: { result: { engine, prediction: 'foreign-model' }, saved: false } }
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(`event: snapshot\ndata: ${JSON.stringify(frame)}\n\n`)))
    const callback = vi.fn()
    await observeIntelligence(771, frame.task_id, new AbortController().signal, callback)
    expect(callback).toHaveBeenCalledWith({ event: 'snapshot', data: { ...frame, result: { saved: false, result: undefined } } })
  })

  it('preserves the lm-detector native result in both result and done envelopes', async () => {
    const native: LMDetectorResult = { engine: 'lm-detector', round_id: 'native-round', checked_at: '2026-11-19T00:00:00Z', request_model: 'alias', upstream_model: 'actual-route', execution: { status: 'completed', completed_samples: 2, total_samples: 3, requests: 3 }, analysis: { status: 'partial', calibrated: false, valid_samples: 2, probability: null }, comparison: { status: 'unknown' }, policy: { applied: false, reason: 'insufficient_samples' }, source: { sdk_version: 'native-sdk' } }
    const envelope = { result: native, saved: true, reason: 'partial' }
    const raw = ['result', 'done'].map(event => `event: ${event}\ndata: ${JSON.stringify(envelope)}\n\n`).join('')
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(raw)))
    const events: IntelligenceTestEvent[] = []
    await testIntelligence(771, 'alias', new AbortController().signal, event => events.push(event), 'actual-route')
    expect(events).toEqual([{ event: 'result', data: envelope }, { event: 'done', data: envelope }])
    expect(native.analysis.probability).toBeNull()
    expect(native.analysis.status).toBe('partial')
  })
  it.each([1, 2])('preserves %s-sample estimated probabilities through result, done and completed SSE snapshots', async validSamples => {
    const native: LMDetectorResult = { engine: 'lm-detector', round_id: `estimated-${validSamples}`, checked_at: '2026-11-19T00:00:00Z', request_model: 'alias', upstream_model: 'actual-route', execution: { status: 'completed', completed_samples: validSamples, total_samples: 3, requests: validSamples + 1 }, analysis: { status: 'partial', calibrated: false, valid_samples: validSamples, probability_status: 'partial_estimated', probability: 0.972, candidates: [{ model_id: 'first', rank: 1, score: 2.1, probability: 0.972 }, { model_id: 'second', rank: 2, score: 0.9, probability: 0.028 }, { model_id: 'third', rank: 3, score: 0.1, probability: 0 }] }, comparison: { status: 'unknown' }, policy: { applied: false }, source: { sdk_version: 'native-sdk' } }
    const envelope = { result: native, saved: true }
    const completed: IntelligenceTaskSnapshot = { ...admittedTask(), engine: 'lm-detector', version: 2, status: 'completed', result: envelope, saved: true }
    const raw = ['result', 'done'].map(event => `event: ${event}\ndata: ${JSON.stringify(envelope)}\n\n`).join('')
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(new Response(raw)).mockResolvedValueOnce(new Response(stream(Array.from(encode.encode(`event: snapshot\ndata: ${JSON.stringify(completed)}\n\n`), byte => new Uint8Array([byte]))))))
    const events: IntelligenceTestEvent[] = []
    await testIntelligence(771, 'alias', new AbortController().signal, event => events.push(event))
    expect(events).toEqual([{ event: 'result', data: envelope }, { event: 'done', data: envelope }])
    const snapshots: IntelligenceTestEvent[] = []
    await observeIntelligence(771, completed.task_id, new AbortController().signal, event => snapshots.push(event))
    expect(snapshots).toEqual([{ event: 'snapshot', data: completed }])
    const received = snapshots[0]!.data as IntelligenceTaskSnapshot
    expect((received.result!.result as LMDetectorResult).analysis).toEqual(native.analysis)
    expect((received.result!.result as LMDetectorResult).execution).toEqual(native.execution)
  })
  it('observes full snapshots with GET and ends immediately on a terminal snapshot', async () => {
    const running = { engine: 'lm-detector', task_id: 'task-a', version: 1, status: 'running', samples: [{ index: 1, answer: '完整输出' }] }
    const completed = { ...running, version: 2, status: 'completed' }
    const raw = [running, completed].map(snapshot => `event: snapshot\r\ndata: ${JSON.stringify(snapshot)}\r\n\r\n`).join('')
    const fetchMock = vi.fn().mockResolvedValue(new Response(stream(Array.from(encode.encode(raw), byte => new Uint8Array([byte])))))
    vi.stubGlobal('fetch', fetchMock)
    const events: IntelligenceTestEvent[] = []
    await observeIntelligence(7, 'task/a', new AbortController().signal, event => events.push(event))
    expect(events.map(event => event.data)).toEqual([running, completed])
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('/admin/accounts/7/intelligence/tasks/task%2Fa/events'), expect.objectContaining({ method: 'GET' }))
    expect(fetchMock.mock.calls[0]![1]).not.toHaveProperty('body')
  })
  it.each(['service_stopped', 'lease_lost', 'lease_check_failed', 'sample_timeout'])('preserves %s with an unsaved conclusion in the existing snapshot envelope', async reason => {
    const completed = { engine: 'lm-detector', account_id: 7, task_id: 'task-a', version: 4, source: 'background', request_model: 'original-alias', upstream_model: 'original-upstream', expected_model_id: 'original-fingerprint', status: 'failed', reason, saved: false, result: { saved: false, result: { engine: 'lm-detector', checked_at: '2026-01-01', request_model: 'original-alias', round_id: 'round', upstream_model: 'original-upstream', policy: { applied: false }, source: {}, execution: { completed_samples: 3, total_samples: 3, requests: 3, status: 'completed', reason }, analysis: { status: "scored", calibrated: true,  probability: null, valid_samples: 1 }, comparison: { status: 'match' } } }, samples: [] }
    const fetchMock = vi.fn().mockResolvedValue(new Response(`event: snapshot\ndata: ${JSON.stringify(completed)}\n\n`))
    vi.stubGlobal('fetch', fetchMock)
    const events: IntelligenceTestEvent[] = []
    await observeIntelligence(7, 'task-a', new AbortController().signal, event => events.push(event))
    expect(events).toEqual([{ event: 'snapshot', data: completed }])
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0]![1]).toMatchObject({ method: 'GET' })
  })
  it('exposes observation errors separately and accepts task expiry error envelopes', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(new Response('event: observation_error\ndata: {"reason":"storage_unavailable"}\n\n')).mockResolvedValueOnce(new Response('{"error":"task_not_found"}', { status: 404 })))
    const callback = vi.fn()
    await observeIntelligence(1, 'task-a', new AbortController().signal, callback)
    expect(callback).toHaveBeenCalledWith({ event: 'observation_error', data: { reason: 'storage_unavailable' } })
    await expect(observeIntelligence(1, 'task-a', new AbortController().signal, callback)).rejects.toThrow('task_not_found')
  })
  it('uses a separate authenticated cancellation endpoint', async () => {
    const post = vi.spyOn(apiClient, 'post').mockResolvedValue({ data: { cancelled: true } })
    await cancelIntelligence(7, 'task/a')
    expect(post).toHaveBeenCalledWith('/admin/accounts/7/intelligence/tasks/task%2Fa/cancel')
  })
  it('handles fragmented UTF-8, CRLF, heartbeat, named events and final unterminated frame', async () => {
    localStorage.setItem('auth_token', 'test-token')
    const raw = ': heartbeat\r\n\r\nevent: progress\r\ndata: {"index":1,"total":3,"prompt":"真实问题"}\r\n\r\nevent: sample\ndata: {"index":1,"prompt":"真实问题","answer":"答案","status":"completed","valid":true}\n\nevent: done\ndata: {"saved":true}'
    const bytes = encode.encode(raw)
    const chunks = Array.from(bytes, byte => new Uint8Array([byte]))
    const fetchMock = vi.fn().mockResolvedValue(new Response(stream(chunks), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const events: IntelligenceTestEvent[] = []
    const controller = new AbortController()
    await testIntelligence(7, 'same-name', controller.signal, event => events.push(event))
    expect(events.map(item => item.event)).toEqual(['progress', 'sample', 'done'])
    expect(events[0]!.data).toMatchObject({ prompt: '真实问题' })
    expect(events[1]!.data).toMatchObject({ answer: '答案' })
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('/admin/accounts/7/intelligence/test'), expect.objectContaining({ method: 'POST', signal: controller.signal, body: '{"request_model":"same-name"}', headers: expect.objectContaining({ Authorization: 'Bearer test-token', [ADMIN_UI_REQUEST_HEADER]: '1' }) }))
  })
  it('dispatches independent progress chunks while the response is still open', async () => {
    let source!: ReadableStreamDefaultController<Uint8Array>
    const body = new ReadableStream<Uint8Array>({ start(controller) { source = controller } })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body)))
    const events: IntelligenceTestEvent[] = []
    let resolved = false
    let received!: () => void
    const pending = testIntelligence(1, 'model', new AbortController().signal, event => { events.push(event); received() }).then(() => { resolved = true })
    for (const delta of ['第一块', '第二块']) {
      const chunk = new Promise<void>(resolve => { received = resolve })
      source.enqueue(encode.encode(`event: progress\ndata: ${JSON.stringify({ index: 1, total: 3, prompt: 'p', delta })}\n\n`))
      await chunk
      expect(resolved).toBe(false)
      expect(events.at(-1)?.data).toMatchObject({ delta })
    }
    source.enqueue(encode.encode('event: done\ndata: {"saved":true}\n\n'))
    await pending
    expect(events).toHaveLength(3)
  })
  it('rejects an incomplete stream rather than reporting success', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('event: progress\ndata: {"index":1,"total":3,"prompt":"p"}\n\n')))
    await expect(testIntelligence(1, 'model', new AbortController().signal, vi.fn())).rejects.toThrow('stream_incomplete')
  })
  it('does not expose a non-JSON error body', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('private credentials', { status: 503 })))
    await expect(testIntelligence(1, 'model', new AbortController().signal, vi.fn())).rejects.toThrow('request_failed')
  })
  it('returns a safe reason code on HTTP preflight failure', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({ reason: 'busy', message: 'private detail' }), { status: 409 })))
    await expect(testIntelligence(1, 'model', new AbortController().signal, vi.fn())).rejects.toThrow('busy')
  })
  it('ignores a late fetch response after abort', async () => {
    let resolve!: (response: Response) => void
    vi.stubGlobal('fetch', vi.fn().mockImplementation(() => new Promise<Response>(done => { resolve = done })))
    const controller = new AbortController()
    const event = vi.fn()
    const pending = testIntelligence(1, 'model', controller.signal, event)
    controller.abort()
    resolve(new Response('event: done\ndata: {"saved":true}\n\n'))
    await pending
    expect(event).not.toHaveBeenCalled()
  })
})
