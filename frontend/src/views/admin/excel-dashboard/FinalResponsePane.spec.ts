import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import FinalResponsePane from './FinalResponsePane.vue'
import { getBody, type BodyFile, type BodyMetadata, type RequestDetail } from './api'
import { excelDashboardEn } from './messages'

const { copyToClipboard } = vi.hoisted(() => ({ copyToClipboard: vi.fn() }))
vi.mock('./api', () => ({ getBody: vi.fn() }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard }) }))
const readBody = vi.mocked(getBody)
enableAutoUnmount(afterEach)
beforeEach(() => {
  readBody.mockReset()
  copyToClipboard.mockReset()
})

const missing: BodyMetadata = { state: 'not_sent', size: 0, stored_size: 0 }

function metadata(text: string, contentType = 'application/json'): BodyMetadata {
  const size = new TextEncoder().encode(text).length
  return { state: 'complete', content_type: contentType, size, stored_size: size }
}

function bodyFile(text: string): BodyFile {
  return { bytes: Uint8Array.from(new TextEncoder().encode(text)).buffer, filename: 'client_response.bin' }
}

function detail(body: BodyMetadata, id = 'record-1'): RequestDetail {
  return {
    id, attribution: 'excel', method: 'POST', path: '/v1/responses', status: 200,
    started_at: '2026-12-02T00:00:00Z', finished_at: '2026-12-02T00:00:02Z',
    has_error: false, attempt_count: 0, error_count: 0,
    client_request: missing, client_response: body, attempts: null, tools: null, errors: null
  }
}

function render(request: RequestDetail, loadBodyFile?: typeof getBody, onStatus?: (status: string) => void) {
  const i18n = createI18n({
    legacy: false,
    locale: 'en',
    messages: { en: { admin: { excelDashboard: excelDashboardEn }, common: { loading: 'Loading…' } } }
  })
  return mount(FinalResponsePane, {
    attachTo: document.body, props: { detail: request, loadBodyFile, onStatus }, global: { plugins: [i18n] }
  })
}

async function clickButton(wrapper: VueWrapper, label: string) {
  const button = wrapper.findAll('button').find((candidate) => candidate.text() === label)
  if (!button) throw new Error(`Missing button ${label}`)
  await button.trigger('click')
}

function response(text: string) {
  return JSON.stringify({
    object: 'response', status: 'completed',
    output: [{ type: 'message', role: 'assistant', content: [{ type: 'output_text', text }] }]
  })
}

function deferredBody() {
  let resolve!: (value: BodyFile) => void
  const promise = new Promise<BodyFile>((done) => { resolve = done })
  return { promise, resolve }
}

describe('Final response pane', () => {
  it('shows client response items in protocol order with readable Markdown and collapsible summary and tool cards', async () => {
    const formula = '<img src="https://assets.invalid/tool">'
    const args = `{"n":9007199254740993,"n":2,"formula":${JSON.stringify(formula)}}`
    const text = [
      'Sales **total** 400,000.',
      '',
      '| Region | Amount |',
      '| --- | ---: |',
      '| East | 184,000 |',
      '',
      '![Image description](https://assets.invalid/pixel) [Visible link label](https://assets.invalid/link)',
      '',
      '<img src="https://assets.invalid/html"><iframe src="https://assets.invalid/frame"></iframe>',
      '<style>@import "https://assets.invalid/style";</style>',
      '<script>window.untrustedScriptRan = true</script>'
    ].join('\n')
    const saved = JSON.stringify({
      object: 'response', status: 'completed',
      output: [
        {
          type: 'reasoning', summary: [{ type: 'summary_text', text: 'Checked the worksheet.' }],
          encrypted_content: 'ENCRYPTED_REASONING', content: [{ type: 'reasoning_text', text: 'PRIVATE_REASONING' }]
        },
        { type: 'message', role: 'assistant', content: [{ type: 'output_text', text }] },
        { type: 'function_call', name: 'Read', call_id: 'call-42', arguments: args }
      ]
    })
    readBody.mockResolvedValueOnce(bodyFile(saved))
    const wrapper = render(detail(metadata(saved)))
    await flushPromises()

    expect(readBody).toHaveBeenCalledTimes(1)
    expect(readBody).toHaveBeenCalledWith('record-1', 'client_response', undefined, expect.any(AbortSignal))
    expect(wrapper.emitted('status')).toEqual([['unknown'], ['completed']])
    expect(wrapper.findAll('summary, h2').map((element) => element.text())).toEqual([
      '∿Reasoning summary', 'Reply', expect.stringMatching(/Tool call.*Read.*Call ID call-42/)
    ])
    expect(wrapper.get('strong').text()).toBe('total')
    expect(wrapper.findAll('table tbody td').map((cell) => cell.text())).toEqual(['East', '184,000'])
    expect(wrapper.get('table thead th:last-child').attributes('align')).toBe('right')
    expect(wrapper.text()).toContain('Image description Visible link label')
    expect(wrapper.find('img, iframe, style, script, link, a, [src], [href]').exists()).toBe(false)
    expect(wrapper.text()).not.toMatch(/PRIVATE_REASONING|ENCRYPTED_REASONING/)
    expect(wrapper.get('details pre').text()).toContain('"n": 9007199254740993,\n  "n": 2')
    expect(wrapper.get('details pre').text()).toContain(JSON.stringify(formula))
    for (const card of wrapper.findAll<HTMLDetailsElement>('details')) {
      expect(card.element.open).toBe(true)
      card.get('summary').element.click()
      expect(card.element.open).toBe(false)
      card.get('summary').element.click()
      expect(card.element.open).toBe(true)
    }
  })

  it('opens a shared, focusable viewer from each tool and copies the original client JSON', async () => {
    const first = '{ "type":"function_call","id":"item-a","call_id":"call-a","name":"Read",' +
      '"namespace":"excel","status":"completed","arguments":"{}","extension":9007199254740993,"extension":2 }'
    const second = '{"type":"custom_tool_call","id":"item-b","call_id":"call-b","name":"Write",' +
      '"input":"B2","extension":"<img src=\\"https://assets.invalid/tool\\">"}'
    const saved = `{ "object":"response","status":"completed","output":[${first},${second}],"usage":{"total_tokens":17} }\n`
    readBody.mockResolvedValueOnce(bodyFile(saved))
    const wrapper = render(detail(metadata(saved)))
    const labels = excelDashboardEn.finalResponse
    await flushPromises()

    const entries = wrapper.findAll('details button')
    const viewer = 'section[aria-labelledby]'
    expect(entries.map((button) => button.text())).toEqual([labels.viewJson, labels.viewJson])
    expect(wrapper.find(viewer).exists()).toBe(false)
    await entries[0].trigger('click')
    expect(document.activeElement).toBe(wrapper.get(`${viewer} h2`).element)
    expect(entries[0].attributes('aria-expanded')).toBe('true')
    expect(entries[0].attributes('aria-controls')).toBe(wrapper.get(viewer).attributes('id'))
    const firstJSON = wrapper.get(`${viewer} pre`).text()
    expect(firstJSON).toContain('"namespace": "excel",\n  "status": "completed"')
    expect(firstJSON).toContain('"extension": 9007199254740993,\n  "extension": 2')
    expect(firstJSON).not.toContain('item-b')
    await clickButton(wrapper, labels.copyJson)
    expect(copyToClipboard).toHaveBeenLastCalledWith(first)

    await clickButton(wrapper, labels.responseJson)
    expect(wrapper.get(`${viewer} pre`).text()).toMatch(/item-a[\s\S]*item-b[\s\S]*total_tokens/)
    expect(wrapper.find('img, [src]').exists()).toBe(false)
    await clickButton(wrapper, labels.copyJson)
    expect(copyToClipboard).toHaveBeenLastCalledWith(saved)

    await entries[1].trigger('click')
    expect(wrapper.findAll(viewer)).toHaveLength(1)
    expect(wrapper.get(`${viewer} pre`).text()).toContain('item-b')
    expect(wrapper.get(`${viewer} pre`).text()).not.toContain('item-a')
    await clickButton(wrapper, labels.copyJson)
    expect(copyToClipboard).toHaveBeenLastCalledWith(second)
    await clickButton(wrapper, labels.backToTool)
    expect(wrapper.find(viewer).exists()).toBe(false)
    expect(document.activeElement).toBe(entries[1].element)
    expect(readBody).toHaveBeenCalledTimes(1)

    await entries[0].trigger('click')
    const other = response('Replacement record')
    readBody.mockResolvedValueOnce(bodyFile(other))
    await wrapper.setProps({ detail: detail(metadata(other), 'new-record') })
    await flushPromises()
    expect(wrapper.find(viewer).exists()).toBe(false)
    expect(wrapper.find('details button').exists()).toBe(false)
    expect(wrapper.text()).toContain('Replacement record')
    expect(readBody).toHaveBeenCalledTimes(2)
  })

  it('labels SSE call fragments and allows copying the full captured stream from the loaded body', async () => {
    const start = '{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"Read","arguments":""}}'
    const received = '{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\\"range\\":"}'
    const saved = `: keep-alive\r\n\r\nid: 42\r\ndata: ${start}\r\n\r\ndata: ${received}\r\n\r\ndata: {"type":"unfinished"`
    const meta = metadata(saved, 'text/event-stream')
    readBody.mockResolvedValueOnce(bodyFile(saved))
    const wrapper = render(detail({ ...meta, state: 'interrupted', size: meta.size + 10 }))
    const labels = excelDashboardEn.finalResponse
    await flushPromises()

    await clickButton(wrapper, labels.viewJson)
    const viewer = wrapper.get('section[aria-labelledby]')
    expect(viewer.get('h2').text()).toContain(labels.toolEventsJson)
    expect(viewer.text()).toContain(labels.toolEventsNotice)
    expect(JSON.parse(viewer.get('pre').text())).toEqual([JSON.parse(start), JSON.parse(received)])
    await clickButton(wrapper, labels.eventsJson)
    expect(viewer.text()).toContain(labels.eventsNotice)
    await clickButton(wrapper, labels.rawStream)
    expect(viewer.get('pre').element.textContent).toBe(saved)
    await clickButton(wrapper, labels.copyRaw)
    expect(copyToClipboard).toHaveBeenLastCalledWith(saved)
    expect(readBody).toHaveBeenCalledTimes(1)
  })

  it('keeps raw HTML replies visible as escaped text', async () => {
    const html = '<div>Worksheet found<img src="https://assets.invalid/html"></div>'
    const saved = response(html)
    readBody.mockResolvedValueOnce(bodyFile(saved))
    const wrapper = render(detail(metadata(saved)))
    await flushPromises()
    expect(wrapper.get('article code').text()).toBe(html)
    expect(wrapper.find('img, [src]').exists()).toBe(false)
  })

  it('formats only valid tool JSON and keeps response errors as literal text', async () => {
    const error = '<img src="https://assets.invalid/error">\n**Unparsed error**'
    const saved = JSON.stringify({ object: 'response', status: 'failed', error: { message: error } })
    readBody.mockResolvedValueOnce(bodyFile(saved))
    const wrapper = render(detail(metadata(saved)))
    await flushPromises()
    expect(wrapper.get('h2').text()).toBe('Response error')
    expect(wrapper.get('article p').element.textContent).toBe(error)
    expect(wrapper.find('img, strong').exists()).toBe(false)
    expect(wrapper.emitted('status')?.at(-1)).toEqual(['failed'])

    const args = '{"range": "A2:'
    const tool = JSON.stringify({
      object: 'response', status: 'incomplete',
      output: [{ type: 'function_call', name: 'Read', call_id: 'call-42', arguments: args }]
    })
    readBody.mockResolvedValueOnce(bodyFile(tool))
    await wrapper.setProps({ detail: detail(metadata(tool), 'record-tool') })
    await flushPromises()
    expect(wrapper.get('pre').element.textContent).toBe(args)
    expect(wrapper.emitted('status')?.at(-1)).toEqual(['incomplete'])
  })

  it('loads a body above 1 MiB on demand using the optional shared loader', async () => {
    const saved = response('Loaded on demand').padEnd(1024 * 1024 + 1)
    const load = vi.fn<typeof getBody>().mockResolvedValue(bodyFile(saved))
    const wrapper = render(detail(metadata(saved)), load)
    expect(load).not.toHaveBeenCalled()
    expect(readBody).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain(excelDashboardEn.finalResponse.large)
    await wrapper.findAll('button')[1].trigger('click')
    expect(wrapper.emitted('raw')).toEqual([[]])
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(load).toHaveBeenCalledTimes(1)
    expect(load).toHaveBeenCalledWith('record-1', 'client_response', undefined, expect.any(AbortSignal))
    expect(wrapper.text()).toContain('Loaded on demand')
    expect(wrapper.emitted('status')?.at(-1)).toEqual(['completed'])
  })

  it('aborts the old read on record changes and ignores bytes that arrive afterward', async () => {
    const first = deferredBody()
    const second = deferredBody()
    readBody.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const oldResponse = response('Old record')
    const newResponse = response('New record')
    const wrapper = render(detail(metadata(oldResponse)))
    const firstSignal = readBody.mock.calls[0][3]
    await wrapper.setProps({ detail: detail(metadata(newResponse), 'record-2') })
    expect(firstSignal.aborted).toBe(true)
    second.resolve(bodyFile(newResponse))
    await flushPromises()
    first.resolve(bodyFile(oldResponse))
    await flushPromises()
    expect(wrapper.text()).toContain('New record')
    expect(wrapper.text()).not.toContain('Old record')
    expect(wrapper.emitted('status')).toEqual([['unknown'], ['completed']])
  })

  it('aborts the in-flight read when unmounted', async () => {
    const pending = deferredBody()
    readBody.mockReturnValueOnce(pending.promise)
    const saved = response('Arrived after unmount')
    const onStatus = vi.fn()
    const wrapper = render(detail(metadata(saved)), undefined, onStatus)
    const signal = readBody.mock.calls[0][3]
    wrapper.unmount()
    expect(signal.aborted).toBe(true)
    pending.resolve(bodyFile(saved))
    await flushPromises()
    expect(onStatus.mock.calls).toEqual([['unknown']])
  })

  it('keeps the observed completion status when capture metadata reports an interruption', async () => {
    const completed = { type: 'response.completed', response: JSON.parse(response('Completed before disconnect')) }
    const saved = `event: response.completed\ndata: ${JSON.stringify(completed)}\n\n`
    const captured = metadata(saved, 'text/event-stream')
    readBody.mockResolvedValueOnce(bodyFile(saved))
    const wrapper = render(detail({ ...captured, state: 'interrupted', size: captured.size + 10 }))
    await flushPromises()
    expect(wrapper.text()).toContain(excelDashboardEn.finalResponse.partial)
    expect(wrapper.text()).toContain('Completed before disconnect')
    expect(wrapper.emitted('status')?.at(-1)).toEqual(['completed'])
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('raw')).toEqual([[]])
  })

  it.each([
    [missing, excelDashboardEn.noBodyBytes],
    [metadata(''), excelDashboardEn.emptyBody],
    [metadata('binary', 'image/png'), excelDashboardEn.binaryBody]
  ])('offers raw data without downloading unavailable, empty, or binary captures (%#)', async (captured, message) => {
    const wrapper = render(detail(captured))
    expect(readBody).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain(message)
    expect(wrapper.emitted('status')).toEqual([['unknown']])
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('raw')).toEqual([[]])
  })

  it('reports unsupported content and access errors without inferring status from HTTP 200', async () => {
    const saved = '{"unrecognized":true}'
    readBody.mockResolvedValueOnce(bodyFile(saved)).mockRejectedValueOnce({ status: 403 })
    const wrapper = render(detail(metadata(saved)))
    await flushPromises()
    expect(wrapper.text()).toContain(excelDashboardEn.finalResponse.unstructured)
    expect(wrapper.text()).not.toContain(saved)
    await wrapper.setProps({ detail: detail(metadata(saved), 'forbidden-record') })
    await flushPromises()
    expect(wrapper.text()).toContain(excelDashboardEn.finalResponse.forbidden)
    expect(wrapper.emitted('status')).toEqual([['unknown']])
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('raw')).toEqual([[]])
  })
})
