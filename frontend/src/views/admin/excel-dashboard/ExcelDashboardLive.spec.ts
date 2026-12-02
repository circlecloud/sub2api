import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import ExcelDashboardView from './ExcelDashboardView.vue'
import panelSource from './DashboardLivePanel.vue?raw'
import viewSource from './ExcelDashboardView.vue?raw'
import type { RequestDetail, RequestSummary } from './api'

const { get, copyToClipboard } = vi.hoisted(() => ({ get: vi.fn(), copyToClipboard: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get } }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard }) }))
enableAutoUnmount(afterEach)

const historyPath = '/admin/excel-dashboard'
const livePath = '/api/v1/admin/excel-dashboard/live'
const missing = { state: 'not_sent' as const, size: 0, stored_size: 0 }
const first: RequestSummary = {
  id: 'live-one', request_id: 'request-one', method: 'POST', path: '/v1/responses', attribution: 'excel',
  started_at: '2026-01-02T03:04:05Z', finished_at: '0001-01-01T00:00:00Z', model: 'gpt-test',
  status: 0, stream: true, attempt_count: 2, upstream_status: 201, has_error: false, error_count: 0, client_response_size: 128
}
const second = { ...first, id: 'live-two', request_id: 'request-two' }
const finished: RequestDetail = {
  ...first, status: 200, finished_at: '2026-01-02T03:04:08Z',
  client_request: missing, client_response: missing, attempts: [], errors: [], tools: []
}
const historyRow = { ...finished, id: 'historical-only', request_id: 'historical-request' }
const historyPage = { data: { items: [historyRow], page: 1, page_size: 20, total: 45, total_pages: 3 } }
const livePanel = '[data-testid="excel-dashboard-live-panel"]'
const columnSettings = '[data-testid="excel-dashboard-column-settings"]'
const hiddenColumnsKey = 'excel-dashboard-hidden-columns'
const leadingColumns = ['request_id', 'model', 'stream', 'capture_state', 'status', 'upstream_status', 'duration']
const extraColumns = [
  'client_request_size', 'upstream_request_size', 'upstream_response_size', 'client_response_size',
  'diagnostic_stages', 'path', 'account_name', 'attempt_count', 'error_count'
]
const defaultColumns = [...leadingColumns, 'error_summary']
const allColumns = [...leadingColumns, ...extraColumns, 'error_summary']

function columnKeys(wrapper: VueWrapper, selector: string) {
  return wrapper.get(selector).findAll('thead th').map((header) => header.attributes('data-column-key'))
}

function expectBothTables(wrapper: VueWrapper, keys: string[]) {
  expect(columnKeys(wrapper, livePanel)).toEqual(keys)
  expect(columnKeys(wrapper, '.excel-history')).toEqual(keys)
}

async function toggleColumn(wrapper: VueWrapper, key: string) {
  await wrapper.get(`[data-testid="excel-dashboard-column-toggle-${key}"]`).trigger('click')
}

async function showResponseSize(wrapper: VueWrapper) {
  await wrapper.get(columnSettings).trigger('click')
  await toggleColumn(wrapper, 'client_response_size')
  await wrapper.get(columnSettings).trigger('click')
}

function openStream() {
  const encoder = new TextEncoder()
  const cancel = vi.fn()
  let writer!: ReadableStreamDefaultController<Uint8Array>
  const response = new Response(new ReadableStream<Uint8Array>({ start(controller) { writer = controller }, cancel }), {
    headers: { 'Content-Type': 'text/event-stream' }
  })
  return {
    response,
    cancel,
    close: () => writer.close(),
    emit: (event: string, data: object) => writer.enqueue(encoder.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`))
  }
}

function render() {
  return mount(ExcelDashboardView, {
    global: {
      plugins: [createI18n({ legacy: false, locale: 'en', messages: { en, zh } })],
      stubs: { Teleport: true }
    }
  })
}

async function choose(wrapper: VueWrapper, label: string) {
  const button = wrapper.findAll('button').find((candidate) => candidate.text() === label)
  if (!button) throw new Error(`Missing button ${label}`)
  await button.trigger('click')
  await flushPromises()
}

function output(...events: object[]) {
  return events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join('')
}

beforeEach(() => {
  localStorage.clear()
  get.mockReset()
  copyToClipboard.mockReset()
  get.mockImplementation(async (url: string) => {
    if (url === historyPath) return historyPage
    if (url === `${historyPath}/${finished.id}`) return { data: finished }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

describe('Excel Dashboard live view', () => {
  it('preserves one live feed while using history controls and opens saved details in the same dialog', async () => {
    vi.useFakeTimers()
    const list = openStream()
    const detail = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response).mockResolvedValueOnce(detail.response)
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    await flushPromises()
    expect(fetchStream).toHaveBeenCalledWith(livePath, expect.anything())
    expect(get.mock.calls.map(([path]) => path)).toEqual([historyPath])
    expect(wrapper.find('[data-testid="openai-excel-capture-card"]').exists()).toBe(false)
    const panel = wrapper.get(livePanel)
    expect(panel.get('h2').text()).toBe('Live requests')
    expect(wrapper.get('[data-testid="excel-dashboard-history-controls"]').findAll('[aria-pressed]')).toHaveLength(2)
    await choose(wrapper, 'Errors · Latest 300')
    await wrapper.get('input[type="search"]').setValue('searched-id')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    await wrapper.get('button[aria-label="Next"]').trigger('click')
    await flushPromises()
    await choose(wrapper, 'Refresh')
    const historyQuery = expect.objectContaining({ params: { view: 'errors', page: 2, page_size: 20, request_id: 'searched-id' } })
    expect(get).toHaveBeenLastCalledWith(historyPath, historyQuery)
    expect(get).toHaveBeenCalledTimes(5)
    expect(wrapper.get(livePanel).element).toBe(panel.element)
    expect(wrapper.get(`[data-row-id="${historyRow.id}"]`).text()).toContain('3 s')

    list.emit('requests', { items: [first, second], total: 103 })
    await flushPromises()
    expect(wrapper.get('[data-testid="excel-dashboard-live-count"]').text()).toBe('Showing 2 of 103 in-progress requests')
    await showResponseSize(wrapper)
    const row = panel.get(`[data-row-id="${first.id}"]`)
    expect(row.get('time').attributes('datetime')).toBe(first.started_at)
    expect(row.text()).toContain('gpt-test')
    expect(row.findAll('td').some((cell) => cell.text() === '201')).toBe(true)
    expect(row.text()).toContain('128 B')
    expect(row.text()).toMatch(/\d+(\.\d+)? s/)
    await row.get('button[aria-label="Copy request ID"]').trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith(first.request_id)
    expect(fetchStream).toHaveBeenCalledTimes(1)

    await row.trigger('click')
    await flushPromises()
    expect(fetchStream).toHaveBeenLastCalledWith(`/api/v1${historyPath}/${first.id}/live`, expect.anything())
    expect(get).toHaveBeenCalledTimes(5)
    detail.emit('record', { summary: first, content_type: 'text/event-stream', text: '', truncated: false })
    await flushPromises()
    expect(wrapper.get('[role="dialog"]').text()).toContain('Waiting for the client response…')
    detail.emit('record', { summary: second, content_type: 'text/plain', text: 'other record must stay hidden', truncated: false })
    detail.emit('record', { summary: first, content_type: 'text/event-stream', truncated: false, text: output(
      { type: 'response.output_text.delta', output_index: 1, delta: 'draft-payload' }
    ) })
    await flushPromises()
    expect(wrapper.get('[role="dialog"]').text()).toContain('draft-payload')
    expect(wrapper.text()).not.toContain('other record must stay hidden')

    const payload = '<img src="/example.png"> live reply'
    detail.emit('record', { summary: first, content_type: 'text/event-stream', truncated: true, text: output(
      { type: 'response.reasoning_summary_text.delta', output_index: 0, delta: 'public summary' },
      { type: 'response.reasoning_text.delta', output_index: 0, delta: 'hidden reasoning' },
      { type: 'response.output_text.delta', output_index: 1, delta: payload },
      { type: 'response.function_call_arguments.delta', output_index: 2, delta: 'earlier tool fragment' },
      { type: 'response.output_item.added', output_index: 2, item: { type: 'function_call', name: 'lookup', call_id: 'call-1', arguments: '' } },
      { type: 'response.function_call_arguments.delta', output_index: 2, call_id: 'call-1', delta: '{"city":"Paris"}' },
      { type: 'response.function_call_arguments.delta', output_index: 3, call_id: 'older-call', delta: 'orphaned tool fragment' }
    ) })
    await flushPromises()
    const dialog = wrapper.get('[role="dialog"]')
    expect(dialog.text()).toContain(payload)
    expect(dialog.text()).toContain('public summary')
    expect(dialog.text()).toContain('lookup')
    expect(dialog.text()).toContain('{"city":"Paris"}')
    expect(dialog.text()).toContain('The live preview keeps only the most recent captured output.')
    expect(dialog.text()).not.toContain('draft-payload')
    expect(dialog.text()).not.toContain('hidden reasoning')
    expect(dialog.text()).not.toContain('earlier tool fragment')
    expect(dialog.text()).not.toContain('orphaned tool fragment')
    expect(dialog.find('img').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(1000)
    expect(get).toHaveBeenCalledTimes(5)

    detail.emit('end', { id: first.id, saved: true })
    await flushPromises()
    expect(detail.cancel).toHaveBeenCalledOnce()
    expect(get).toHaveBeenLastCalledWith(`${historyPath}/${first.id}`, expect.anything())
    expect(wrapper.get('[role="dialog"]').find('[data-testid="excel-detail-tab-final"]').exists()).toBe(true)
    expect(wrapper.findAll('[role="dialog"]')).toHaveLength(1)

    await vi.advanceTimersByTimeAsync(1000)
    expect(get).toHaveBeenCalledTimes(7)
    expect(get).toHaveBeenLastCalledWith(historyPath, historyQuery)
    list.emit('requests', { items: [second], total: 1 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.find(`[data-row-id="${first.id}"]`).exists()).toBe(false)
    expect(wrapper.get(`[data-row-id="${second.id}"]`).exists()).toBe(true)
    expect(get).toHaveBeenCalledTimes(7)
    await wrapper.get('button[aria-label="Close modal"]').trigger('click')
    expect(list.cancel).not.toHaveBeenCalled()
    expect(fetchStream).toHaveBeenCalledTimes(2)
  })

  it('shares column order, visibility and saved preferences without restarting the feed or reloading history', async () => {
    const list = openStream()
    const restoredList = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response).mockResolvedValueOnce(restoredList.response)
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    list.emit('requests', { items: [first], total: 1 })
    await flushPromises()
    expectBothTables(wrapper, defaultColumns)

    await wrapper.get(columnSettings).trigger('click')
    for (const key of extraColumns) await toggleColumn(wrapper, key)
    expectBothTables(wrapper, allColumns)
    expect(localStorage.getItem(hiddenColumnsKey)).toBe('[]')
    for (const key of allColumns.slice(1)) await toggleColumn(wrapper, key)
    expectBothTables(wrapper, ['request_id'])
    expect(JSON.parse(localStorage.getItem(hiddenColumnsKey)!)).toEqual(allColumns.slice(1))
    await toggleColumn(wrapper, 'client_response_size')
    await toggleColumn(wrapper, 'stream')
    const saved = ['request_id', 'stream', 'client_response_size']
    expectBothTables(wrapper, saved)
    expect(wrapper.get(livePanel).text()).toContain('128 B')
    expect(fetchStream).toHaveBeenCalledOnce()
    expect(list.cancel).not.toHaveBeenCalled()
    expect(get).toHaveBeenCalledOnce()

    wrapper.unmount()
    const restored = render()
    restoredList.emit('requests', { items: [first], total: 1 })
    await flushPromises()
    expectBothTables(restored, saved)
    expect(fetchStream).toHaveBeenCalledTimes(2)
  })

  it('formats every field from live snapshots and history, preserving observed zeros and false', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-02T03:04:10Z'))
    localStorage.setItem(hiddenColumnsKey, '[]')
    const list = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response)
    vi.stubGlobal('fetch', fetchStream)
    const active: RequestSummary = {
      ...first, status: 202, upstream_status: 429, stream: false, capture_state: 'diagnostic',
      client_request_size: 0, upstream_request_size: 1024, upstream_response_size: 0, client_response_size: 128,
      diagnostic_stages: ['schema_validate', 'repair_send'], account_name: 'Excel', error_count: 0
    }
    const unknown: RequestSummary = {
      ...first, id: 'unknown', model: null, stream: null, capture_state: null, upstream_status: null,
      client_request_size: null, upstream_request_size: undefined, upstream_response_size: null, client_response_size: null,
      diagnostic_stages: null, account_id: 0, error_count: 0, attempt_count: 0
    }
    get.mockResolvedValueOnce({ data: { ...historyPage.data, items: [{ ...active, id: historyRow.id, finished_at: finished.finished_at }] } })
    const wrapper = render()
    list.emit('requests', { items: [active, unknown], total: 2 })
    await flushPromises()
    const panel = wrapper.get(livePanel)
    const liveRow = panel.get(`[data-row-id="${active.id}"]`)
    const savedRow = wrapper.get(`.excel-history [data-row-id="${historyRow.id}"]`)
    const fullValues = ['gpt-test', 'No', 'With diagnostics', '202', '429', '5 s', '0 B', '1 KB', '0 B', '128 B', 'schema_validate, repair_send', 'POST/v1/responses', 'Excel', '2', '0', '—']
    const values = (row: typeof liveRow) => row.findAll('td').slice(1).map((cell) => cell.text())
    expect(values(liveRow)).toEqual(fullValues)
    expect(values(savedRow)).toEqual(fullValues.map((value, index) => index === 5 ? '3 s' : value))
    expect(liveRow.get('time').text()).toBe(savedRow.get('time').text())
    expect(values(panel.get(`[data-row-id="${unknown.id}"]`))).toEqual([
      '—', '—', '—', '—', '—', '5 s', '—', '—', '—', '—', '—', 'POST/v1/responses', '—', '0', '0', '—'
    ])

    list.emit('requests', { items: [{ ...active, upstream_response_size: 256, client_response_size: 512 }, unknown], total: 2 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(values(liveRow).slice(5, 10)).toEqual(['6 s', '0 B', '1 KB', '256 B', '512 B'])
    expect(values(savedRow).slice(5, 10)).toEqual(['3 s', '0 B', '1 KB', '0 B', '128 B'])
    expect(fetchStream).toHaveBeenCalledOnce()
    expect(list.cancel).not.toHaveBeenCalled()
    expect(get).toHaveBeenCalledOnce()
  })

  it('shows error records, capture-only states and both error sources in the live and historical tables', async () => {
    const list = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response)
    vi.stubGlobal('fetch', fetchStream)
    const localReason = 'Excel SSE event type mismatch (event: "response.failed", type: "response.completed")'
    const upstreamReason = 'upstream returned 429 with body <error>rate limited</error>'
    const cases: RequestSummary[] = [
      { ...first, id: 'stream-error', status: 200, stream: true, has_error: true, error_count: 1,
        capture_state: 'incomplete', diagnostic_stages: ['stream_assembly'], error_summary: [{ source: 'local', message: localReason }] },
      { ...first, id: 'capture-only', status: 200, has_error: false, capture_state: 'incomplete', error_summary: [] },
      { ...first, id: 'upstream-status-only', status: 400, upstream_status: 429, has_error: false, capture_state: 'normal', error_summary: null },
      { ...first, id: 'both-sources', status: 200, has_error: true, error_count: 2, capture_state: 'diagnostic',
        error_summary: [{ source: 'local', message: localReason }, { source: 'upstream', message: upstreamReason }] }
    ]
    const saved = cases.map((row) => ({ ...row, id: `saved-${row.id}`, finished_at: finished.finished_at }))
    get.mockResolvedValueOnce({ data: { ...historyPage.data, items: saved } })
    const wrapper = render()
    list.emit('requests', { items: cases, total: cases.length })
    await flushPromises()
    for (const [table, rows] of [[livePanel, cases], ['.excel-history', saved]] as const) {
      expect(wrapper.get(`${table} th[data-column-key="error_summary"]`).text()).toBe('Error')
      const renderedRows = rows.map(({ id }) => wrapper.get(`${table} [data-row-id="${id}"]`).findAll('td'))
      const statusCells = renderedRows.map((cells) => cells[3])
      expect(statusCells.map((cell) => cell.text())).toEqual(['Error record', 'Incomplete', 'Normal', 'Error record'])
      expect(statusCells[0].get('span').attributes('title')).toBe('Incomplete')
      expect(statusCells[0].get('span').classes()).toContain('text-red-800')
      expect(statusCells[1].get('span').classes()).toContain('text-amber-800')
      const errorCells = renderedRows.map((cells) => cells.at(-1)!)
      expect(errorCells[0].text()).toBe(`Local · ${localReason}`)
      expect(errorCells[1].text()).toBe('—')
      expect(errorCells[2].text()).toBe('—')
      const briefs = errorCells[3].findAll('.request-error-brief')
      expect(briefs.map((brief) => brief.text())).toEqual([`Local · ${localReason}`, `Upstream · ${upstreamReason}`])
      expect(briefs.map((brief) => brief.attributes('title'))).toEqual(briefs.map((brief) => brief.text()))
      expect(briefs.every((brief) => brief.classes().includes('truncate'))).toBe(true)
      expect(errorCells[3].find('error').exists()).toBe(false)
    }
    expect(get).toHaveBeenCalledOnce()
    expect(fetchStream).toHaveBeenCalledOnce()
  })

  it('retains every selected column in the mobile live scroll area and the historical cards', async () => {
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      matches: false, media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(),
      addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn()
    }))
    vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(320)
    localStorage.setItem(hiddenColumnsKey, '[]')
    const list = openStream()
    const detail = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response).mockResolvedValueOnce(detail.response)
    vi.stubGlobal('fetch', fetchStream)
    const requestId = 'request-abcdefghijklmnopqrstuvwxyz-0123456789-full-value'
    const errorReason = { source: 'upstream' as const, message: 'upstream closed the connection before sending a terminal event' }
    get.mockResolvedValueOnce({ data: { ...historyPage.data, items: [{ ...historyRow, error_summary: [errorReason] }] } })
    const wrapper = render()
    list.emit('requests', { items: [{ ...first, request_id: requestId, error_summary: [errorReason] }], total: 1 })
    await flushPromises()
    expect(columnKeys(wrapper, livePanel)).toEqual(allColumns)
    const history = wrapper.get('.excel-history')
    expect(history.find('table').exists()).toBe(false)
    expect(history.findAll('[data-field]').map((field) => field.attributes('data-field'))).toEqual(allColumns)
    expect(history.get('[data-field="error_summary"] .request-error-brief').text()).toBe(`Upstream · ${errorReason.message}`)
    const row = wrapper.get(`${livePanel} [data-row-id="${first.id}"]`)
    expect(row.findAll('td')).toHaveLength(17)
    expect(row.get('.request-error-brief').text()).toBe(`Upstream · ${errorReason.message}`)
    const idButton = row.get(`button[title="${requestId}"]`)
    expect(idButton.attributes('type')).toBe('button')
    expect(idButton.text()).toBe(requestId)
    await row.get('button[aria-label="Copy request ID"]').trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith(requestId)
    expect(fetchStream).toHaveBeenCalledOnce()
    idButton.element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 0 }))
    await flushPromises()
    expect(fetchStream).toHaveBeenLastCalledWith(`/api/v1${historyPath}/${first.id}/live`, expect.anything())
    expect(get).toHaveBeenCalledOnce()
  })

  it('keeps the compact empty state at the top on mobile', async () => {
    vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(320)
    const list = openStream()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(list.response))
    const wrapper = render()
    list.emit('requests', { items: [], total: 0 })
    await flushPromises()
    const panel = wrapper.get(livePanel)
    const layout = wrapper.get('.table-page-layout')
    expect(layout.classes()).toContain('mobile-mode')
    expect(layout.element.firstElementChild).toBe(panel.element.parentElement)
    expect(panel.text()).toContain('0 in progress')
    expect(panel.text()).toContain('Connected')
    expect(panel.findAll('p').filter((paragraph) => paragraph.text() === 'No requests in progress')).toHaveLength(1)
    expect(panel.find('table').exists()).toBe(false)
    expect(wrapper.get('input[type="search"]').exists()).toBe(true)
    expect(viewSource).toMatch(/\.layout-section-fixed:first-child\)\s*\{\s*position: sticky;\s*top: 0;/)
  })

  it('contains many live rows in a separate bounded scroll area above the historical table', async () => {
    const list = openStream()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(list.response))
    const wrapper = render()
    const items = Array.from({ length: 40 }, (_, index) => ({ ...first, id: `live-${index}` }))
    list.emit('requests', { items, total: items.length })
    await flushPromises()
    const panel = wrapper.get(livePanel)
    const scroll = panel.get('[data-testid="excel-dashboard-live-scroll"]')
    const history = wrapper.get('.excel-history.table-wrapper')
    expect(scroll.attributes('tabindex')).toBe('0')
    expect(scroll.findAll('tbody tr')).toHaveLength(40)
    expect(scroll.find('thead').classes()).toContain('sticky')
    expect(history.findAll('tbody tr[data-row-id]')).toHaveLength(1)
    expect(panel.element.parentElement?.nextElementSibling?.querySelector('[data-testid="excel-dashboard-history-controls"]')).not.toBeNull()
    expect(panelSource).toMatch(/\.live-scroll\s*\{[^}]*max-height: min\(8rem, 25dvh\);[^}]*overflow-y: auto;/)
    expect(panelSource).toContain('max-height: min(12rem, 25dvh)')
  })

  it('silently adds an unopened request to history after it leaves the live list', async () => {
    vi.useFakeTimers()
    const list = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response)
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    list.emit('requests', { items: [first], total: 1 })
    await flushPromises()
    const panel = wrapper.get(livePanel)
    const historical = wrapper.get(`[data-row-id="${historyRow.id}"]`)
    await showResponseSize(wrapper)

    list.emit('requests', { items: [{ ...first, client_response_size: 256 }], total: 1 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(panel.text()).toContain('256 B')
    expect(get).toHaveBeenCalledTimes(1)

    let resolveHistory!: (response: typeof historyPage) => void
    get.mockImplementationOnce(() => new Promise((resolve) => { resolveHistory = resolve }))
    list.emit('requests', { items: [], total: 0 })
    await vi.advanceTimersByTimeAsync(999)
    expect(panel.text()).toContain('0 in progress')
    expect(get).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(get).toHaveBeenCalledTimes(2)
    expect(wrapper.get(`[data-row-id="${historyRow.id}"]`).element).toBe(historical.element)
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(fetchStream).toHaveBeenCalledTimes(1)

    resolveHistory({ data: { ...historyPage.data, items: [finished, historyRow], total: 46 } })
    await flushPromises()
    expect(wrapper.get(`.excel-history [data-row-id="${finished.id}"]`).text()).toContain(first.request_id)
    expect(panel.find(`[data-row-id="${first.id}"]`).exists()).toBe(false)
  })

  it('does not refresh history for a capped list or for the first snapshot after reconnecting', async () => {
    vi.useFakeTimers()
    const list = openStream()
    const resumed = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response).mockResolvedValueOnce(resumed.response)
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    list.emit('requests', { items: [first], total: 1 })
    await flushPromises()
    list.emit('requests', { items: [second], total: 103 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(get).toHaveBeenCalledTimes(1)
    list.close()
    await vi.advanceTimersByTimeAsync(1000)
    expect(fetchStream).toHaveBeenCalledTimes(2)
    resumed.emit('requests', { items: [], total: 0 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.get(livePanel).text()).toContain('0 in progress')
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('coalesces observed departures and a detail end while a historical query is in flight', async () => {
    vi.useFakeTimers()
    const list = openStream()
    const detail = openStream()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(list.response).mockResolvedValueOnce(detail.response))
    const wrapper = render()
    list.emit('requests', { items: [first, second], total: 2 })
    await flushPromises()
    let resolveHistory!: (response: typeof historyPage) => void
    get.mockImplementationOnce(() => new Promise((resolve) => { resolveHistory = resolve }))
    await choose(wrapper, 'Refresh')
    const historySignal: AbortSignal = get.mock.calls.at(-1)?.[1].signal
    await choose(wrapper, first.request_id!)
    detail.emit('end', { id: first.id, saved: true })
    list.emit('requests', { items: [second], total: 1 })
    await vi.advanceTimersByTimeAsync(1000)
    list.emit('requests', { items: [], total: 0 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(get).toHaveBeenCalledTimes(3)
    expect(historySignal.aborted).toBe(false)
    resolveHistory(historyPage)
    await vi.advanceTimersByTimeAsync(1000)
    expect(get).toHaveBeenCalledTimes(4)
    expect(get).toHaveBeenLastCalledWith(historyPath, expect.objectContaining({ params: { view: 'all', page: 1, page_size: 20 } }))
  })

  it('ignores a response that arrives after closing the selection and aborts both live streams on unmount', async () => {
    const list = openStream()
    const late = openStream()
    const detail = openStream()
    let resolveLate!: (response: Response) => void
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response)
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { resolveLate = resolve }))
      .mockResolvedValueOnce(detail.response)
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    await flushPromises()
    list.emit('requests', { items: [first, second], total: 2 })
    await flushPromises()
    await choose(wrapper, first.request_id!)
    await wrapper.get('button[aria-label="Close modal"]').trigger('click')
    expect(fetchStream.mock.calls[1][1].signal.aborted).toBe(true)
    await choose(wrapper, second.request_id!)
    resolveLate(late.response)
    detail.emit('record', { summary: second, text: 'current selection', content_type: 'text/plain', truncated: false })
    await flushPromises()
    expect(late.cancel).toHaveBeenCalledOnce()
    expect(wrapper.get('[role="dialog"]').text()).toContain('current selection')
    expect(fetchStream.mock.calls[2][1].signal.aborted).toBe(false)
    wrapper.unmount()
    expect(fetchStream.mock.calls[0][1].signal.aborted).toBe(true)
    expect(fetchStream.mock.calls[2][1].signal.aborted).toBe(true)
    expect(list.cancel).toHaveBeenCalledOnce()
    expect(detail.cancel).toHaveBeenCalledOnce()
  })

  it('shows a terminal permission message when the live list is forbidden', async () => {
    const fetchStream = vi.fn().mockResolvedValue(new Response(null, { status: 403 }))
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('You do not have permission to view live requests.')
    expect(wrapper.text()).not.toContain('Reconnect')
    expect(fetchStream).toHaveBeenCalledOnce()
    expect(get).toHaveBeenCalledTimes(1)
  })

  it.each([true, false])('handles a record that ends before selection with saved=%s', async (saved) => {
    const list = openStream()
    const detail = openStream()
    const fetchStream = vi.fn().mockResolvedValueOnce(list.response).mockResolvedValueOnce(detail.response)
    vi.stubGlobal('fetch', fetchStream)
    const wrapper = render()
    await flushPromises()
    list.emit('requests', { items: [first], total: 1 })
    await flushPromises()
    await choose(wrapper, first.request_id!)
    detail.emit('end', { id: first.id, saved })
    await flushPromises()
    expect(detail.cancel).toHaveBeenCalledOnce()
    if (saved) {
      expect(get).toHaveBeenLastCalledWith(`${historyPath}/${first.id}`, expect.anything())
      expect(wrapper.get('[role="dialog"]').find('[data-testid="excel-detail-tab-final"]').exists()).toBe(true)
    } else {
      expect(get).toHaveBeenCalledTimes(1)
      expect(wrapper.get('[role="dialog"]').text()).toContain('The request ended without a saved record.')
    }
  })
})
