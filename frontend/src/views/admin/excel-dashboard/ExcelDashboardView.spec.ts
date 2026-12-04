import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import routerSource from '@/router/index.ts?raw'
import ExcelDashboardView from './ExcelDashboardView.vue'
import RequestError from './RequestError.vue'
import RequestDetailPanel from './RequestDetailPanel.vue'
import componentSource from './ExcelDashboardView.vue?raw'
import type { BodyAttachment, BodyMetadata, RequestDetail, RequestSummary } from './api'

const { get, saveAs, copyToClipboard } = vi.hoisted(() => ({ get: vi.fn(), saveAs: vi.fn(), copyToClipboard: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get } }))
vi.mock('file-saver', () => ({ saveAs }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard }) }))
vi.mock('./live', () => ({
  watchLiveRequests: ({ signal }: { signal: AbortSignal }) => new Promise<void>((resolve) => {
    signal.addEventListener('abort', () => resolve(), { once: true })
  }),
  watchLiveRequest: vi.fn()
}))

const base = '/admin/excel-dashboard'
const client = '{ "n": 9007199254740993, "n": 2 }\n'
const firstResponse = ': keep-alive\r\n\r\nevent: response.delta\r\ndata: {"piece":"a"}\r\n\r\n'
const binary = new Uint8Array([0, 255, 3])
const finalResponse = '{"result":"repaired"}\n'
const missing: BodyMetadata = { state: 'not_sent', size: 0, stored_size: 0 }

function body(value: string, contentType = 'application/json', state: BodyMetadata['state'] = 'complete'): BodyMetadata {
  const size = new TextEncoder().encode(value).length
  return { state, content_type: contentType, size, stored_size: size }
}

const summary: RequestSummary = {
  id: 'record-42', request_id: 'request-42', method: 'POST', path: '/v1/responses',
  account_id: 42, account_name: 'Excel', attribution: 'excel',
  started_at: '2026-01-02T03:04:05Z', finished_at: '2026-01-02T03:04:06Z',
  status: 200, attempt_count: 2, has_error: true, error_count: 2,
  model: 'gpt-test', stream: false, upstream_status: 200, capture_state: 'diagnostic',
  client_request_size: 0, upstream_request_size: 1024, upstream_response_size: null, client_response_size: 2048,
  diagnostic_stages: ['schema_validate', 'repair_send']
}

const detail: RequestDetail = {
  ...summary,
  client_request: body(client),
  client_response: body(finalResponse),
  attempts: [
    { number: 1, kind: 'initial', request: missing, response: { ...body(firstResponse, 'text/event-stream', 'interrupted'), size: firstResponse.length + 1 } },
    { number: 2, kind: 'repair', request: body('{"fixed":true}'), response: { state: 'complete', content_type: 'image/png', size: 3, stored_size: 3 } }
  ],
  tools: [
    { attempt: 1, protocol: 'json_raw', prompt: 'first prompt\n  original spacing', tool_choice: 'auto', parallel: false, catalog: [{ name: 'weather' }], bindings: { city: 'location' } },
    { attempt: 1, name: 'weather', call_id: 'call-1', raw: '{  "city" : 42 }', arguments: { location: 42 }, schema: { type: 'object' } },
    { attempt: 2, protocol: 'json', prompt: 'repair prompt' }
  ],
  errors: [
    { attempt: 1, category: 'response_parse', stage: 'schema_validate', call_id: 'call-1', tool_name: 'weather', path: '/location', message: 'location invalid', chain: ['location invalid', 'underlying parser error'], expected: 'string', actual: 42, offset: 0 },
    { attempt: 1, category: 'response_parse', stage: 'schema_validate', call_id: 'call-1', path: '/units', message: 'units invalid', input: '{"units":false}', expected: ['metric', 'imperial'], actual: false, schema: { type: 'string' } }
  ]
}

function textResponse(value: string) {
  return { data: Uint8Array.from(new TextEncoder().encode(value)).buffer, headers: {} }
}

function displayResponse(text: string, attachments: BodyAttachment[] = []) {
  return { data: { text, attachments } }
}

const imageAttachment: BodyAttachment = {
  id: 'image-1', path: '/input/0/image_url', filename: 'screenshot.png', media_type: 'image/png', size: 8, status: 'ready'
}
const imageBytes = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])
const imageResponse = { data: imageBytes.buffer, headers: { 'content-type': 'image/png' } }
const bodyPath = `${base}/${summary.id}/body`

function mockObjectUrls() {
  const create = vi.fn().mockReturnValue('blob:excel-dashboard-image')
  const revoke = vi.fn()
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = create
    static revokeObjectURL = revoke
  })
  return { create, revoke }
}

const hiddenColumnsKey = 'excel-dashboard-hidden-columns'
const leadingColumnKeys = ['request_id', 'model', 'stream', 'capture_state', 'status', 'upstream_status', 'duration']
const optionalColumnKeys = [
  'client_request_size', 'upstream_request_size', 'upstream_response_size', 'client_response_size',
  'diagnostic_stages', 'path', 'account_name', 'attempt_count', 'error_count'
]
const defaultColumnKeys = [...leadingColumnKeys, 'error_summary']
const fullColumnKeys = [...leadingColumnKeys, ...optionalColumnKeys, 'error_summary']

function render(locale = 'en', attachTo?: HTMLElement, teleportStub = true) {
  const i18n = createI18n({ legacy: false, locale, messages: { en, zh } })
  return mount(ExcelDashboardView, {
    attachTo,
    global: { plugins: [i18n], stubs: { AppLayout: { template: '<div data-testid="global-layout"><header /><aside /><slot /></div>' }, Teleport: teleportStub } }
  })
}

function columnKeys(wrapper: VueWrapper): string[] {
  return wrapper.findAll('thead th').map((column) => column.attributes('data-column-key'))
}

function cells(wrapper: VueWrapper) {
  return wrapper.get('tbody tr[data-row-id]').findAll('td')
}

async function toggleColumn(wrapper: VueWrapper, key: string) {
  if (!wrapper.find('[role="menu"]').exists()) {
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
  }
  await wrapper.get(`[data-testid="excel-dashboard-column-toggle-${key}"]`).trigger('click')
}

function listResponse(items: RequestSummary[]) {
  return { data: { items, total: items.length, page: 1, page_size: 20, total_pages: 1 } }
}

function mockColumnMenuGeometry(width: number, fontSize: number, left: number, top = 180, height = 640) {
  vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(width)
  vi.spyOn(window, 'innerHeight', 'get').mockReturnValue(height)
  document.documentElement.classList.add('dark')
  document.documentElement.style.fontSize = `${fontSize}px`
  let triggerRect = new DOMRect(left, top, Math.min(100, width / 2), 44)
  const getRect = HTMLElement.prototype.getBoundingClientRect
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function () {
    return this.dataset.testid === 'excel-dashboard-column-settings' ? triggerRect : getRect.call(this)
  })
  const scrollHeight = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollHeight')!.get!
  vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockImplementation(function () {
    return this.getAttribute('role') === 'menu' ? fontSize * 40 : scrollHeight.call(this)
  })
  return (rect: DOMRect) => { triggerRect = rect }
}

function menuBounds(menu: HTMLElement, fontSize: number) {
  const width = Math.min(Number.parseFloat(menu.style.width) || 14 * fontSize, Number.parseFloat(menu.style.maxWidth))
  const height = Number.parseFloat(menu.style.maxHeight)
  const left = Number.parseFloat(menu.style.left)
  const top = Number.parseFloat(menu.style.top) - (menu.style.transform === 'translateY(-100%)' ? height : 0)
  return { left, top, right: left + width, bottom: top + height, width, height }
}

function button(wrapper: VueWrapper, label: string) {
  const element = wrapper.findAll('button').find((item) => item.text() === label)
  if (!element) throw new Error(`Missing button ${label}`)
  return element
}

async function click(wrapper: VueWrapper, label: string) {
  await button(wrapper, label).trigger('click')
  await flushPromises()
}

async function detailPage(wrapper: VueWrapper, page: 'final' | 'raw' | 'diagnostics') {
  await wrapper.get(`[data-testid="excel-detail-tab-${page}"]`).trigger('click')
  await flushPromises()
}

function rawPanel(wrapper: VueWrapper) {
  return wrapper.get('[role="tabpanel"][id$="-raw"]')
}

function diagnosticCalls(wrapper: VueWrapper) {
  return wrapper.findAll('[data-testid="excel-diagnostic-call"]')
}

function fileBytes(blob: Blob): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(new Uint8Array(reader.result as ArrayBuffer))
    reader.onerror = () => reject(reader.error)
    reader.readAsArrayBuffer(blob)
  })
}

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.documentElement.classList.remove('dark')
  document.documentElement.style.fontSize = ''
  document.body.innerHTML = ''
})

beforeEach(() => {
  localStorage.clear()
  get.mockReset()
  saveAs.mockReset()
  copyToClipboard.mockReset()
  get.mockImplementation(async (url: string) => {
    if (url === base) return { data: { items: [summary], total: 45, page: 1, page_size: 20, total_pages: 3 } }
    if (url === `${base}/${summary.id}`) return { data: detail }
    if (url.endsWith('/body/client_request/display')) return displayResponse(client)
    if (url.endsWith('/body/client_response')) return textResponse(finalResponse)
    throw new Error(`Unexpected request ${url}`)
  })
})

describe('Excel request observability', () => {
  it('uses an independent full-width page with viewport height and the existing administrator route', async () => {
    const wrapper = render()
    await flushPromises()
    expect(wrapper.element.tagName).toBe('MAIN')
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['w-full', 'p-4', 'md:p-6', 'lg:p-8', 'bg-gray-50', 'dark:bg-dark-950']))
    expect(wrapper.find('[data-testid="global-layout"], aside').exists()).toBe(false)
    expect(wrapper.get('.table-page-layout').classes()).toContain('excel-dashboard-table')
    expect(componentSource).toMatch(/\.excel-dashboard-table\.table-page-layout\s*\{\s*height: auto;/)
    expect(componentSource).toContain('height: calc(100dvh - 4rem)')
    expect(componentSource).toMatch(/:deep\(\.excel-history\.table-wrapper\)\s*\{[^}]*overflow: auto/)
    const route = routerSource.slice(routerSource.indexOf("path: '/admin/excel-dashboard'"))
    expect(route.slice(0, route.indexOf('\n  },'))).toMatch(/requiresAuth: true,[\s\S]*requiresAdmin: true/)
  })

  it('keeps time above a compact request ID in the fixed first column and opens details from any cell', async () => {
    const fullId = 'request-abcdefghijklmnopqrstuvwxyz-0123456789-full-value'
    get.mockResolvedValueOnce(listResponse([{ ...summary, request_id: fullId }]))
    const wrapper = render()
    await flushPromises()
    expect(columnKeys(wrapper)).toEqual(defaultColumnKeys)
    const first = cells(wrapper)[0]
    const idButton = first.get('button[title]')
    expect(first.get('time').attributes('datetime')).toBe(summary.started_at)
    expect(first.element.querySelector('div')?.firstElementChild?.tagName).toBe('TIME')
    expect(idButton.text()).toBe(fullId)
    expect(idButton.attributes('title')).toBe(fullId)
    expect(idButton.classes()).toEqual(expect.arrayContaining(['font-mono', 'text-xs', 'truncate', 'min-w-0']))
    expect(idButton.attributes('type')).toBe('button')
    expect(wrapper.get('tbody tr[data-row-id]').classes()).toContain('cursor-pointer')
    await first.get('button[aria-label="Copy request ID"]').trigger('click')
    await flushPromises()
    expect(copyToClipboard).toHaveBeenCalledWith(fullId)
    expect(get).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    await cells(wrapper)[1].trigger('click')
    await flushPromises()
    expect(get).toHaveBeenCalledWith(`${base}/${summary.id}`, expect.anything())
    expect(wrapper.find('[role="dialog"]').exists()).toBe(true)
  })

  it('toggles every optional column, shares the selection between views and restores it after remounting', async () => {
    const wrapper = render()
    await flushPromises()
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    expect(wrapper.find('[data-testid="excel-dashboard-column-toggle-request_id"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="excel-dashboard-column-toggle-started_at"]').exists()).toBe(false)
    expect(wrapper.findAll('[role="menuitemcheckbox"]')).toHaveLength(defaultColumnKeys.length + optionalColumnKeys.length - 1)
    for (const key of optionalColumnKeys) await toggleColumn(wrapper, key)
    expect(columnKeys(wrapper)).toEqual(fullColumnKeys)
    for (const key of defaultColumnKeys.slice(1)) await toggleColumn(wrapper, key)
    expect(columnKeys(wrapper)).toEqual(['request_id', ...optionalColumnKeys])
    expect(JSON.parse(localStorage.getItem(hiddenColumnsKey)!)).toEqual(defaultColumnKeys.slice(1))
    await click(wrapper, 'Errors · Latest 300')
    expect(columnKeys(wrapper)).toEqual(['request_id', ...optionalColumnKeys])
    wrapper.unmount()
    const restored = render()
    await flushPromises()
    expect(columnKeys(restored)).toEqual(['request_id', ...optionalColumnKeys])
  })

  it('cleans unknown and fixed column keys from storage without using another page settings', async () => {
    localStorage.setItem('usage-hidden-columns', JSON.stringify(['status']))
    localStorage.setItem(hiddenColumnsKey, JSON.stringify(['request_id', 'started_at', 'removed_column', 'model', 'model']))
    const wrapper = render()
    await flushPromises()
    expect(columnKeys(wrapper)).toEqual(fullColumnKeys.filter((key) => key !== 'model'))
    expect(JSON.parse(localStorage.getItem(hiddenColumnsKey)!)).toEqual(['model'])
    expect(JSON.parse(localStorage.getItem('usage-hidden-columns')!)).toEqual(['status'])
  })

  it.each(['{', '{}', 'null', '"model"', '["model", 7]'])('falls back to default columns for corrupt storage %s', async (stored) => {
    localStorage.setItem(hiddenColumnsKey, stored)
    const wrapper = render()
    await flushPromises()
    expect(columnKeys(wrapper)).toEqual(defaultColumnKeys)
  })

  it('restores valid saved columns when storage remains readable but rejects cleanup writes', async () => {
    localStorage.setItem(hiddenColumnsKey, JSON.stringify(['model', 'request_id', 'removed_column']))
    vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('Storage full') })
    const wrapper = render()
    await flushPromises()
    expect(columnKeys(wrapper)).toEqual(fullColumnKeys.filter((key) => key !== 'model'))
    await toggleColumn(wrapper, 'stream')
    expect(columnKeys(wrapper)).toEqual(fullColumnKeys.filter((key) => !['model', 'stream'].includes(key)))
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
  })

  it('uses defaults when storage is unavailable and keeps column controls working', async () => {
    vi.spyOn(localStorage, 'getItem').mockImplementation(() => { throw new Error('Storage blocked') })
    vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('Storage blocked') })
    const wrapper = render()
    await flushPromises()
    expect(columnKeys(wrapper)).toEqual(defaultColumnKeys)
    await toggleColumn(wrapper, 'path')
    expect(columnKeys(wrapper)).toContain('path')
  })

  it.each([320, 375, 390, 414, 430, 768].flatMap((width) =>
    [16, 20].flatMap((fontSize) => ['left', 'middle', 'right'].map((position) => ({ width, fontSize, position })))
  ))('keeps the Chinese dark column menu inside a $width px viewport with $fontSize px text and a $position trigger', async ({ width, fontSize, position }) => {
    const left = position === 'left' ? 32 : position === 'middle' ? (width - 100) / 2 : width - 120
    mockColumnMenuGeometry(width, fontSize, left)
    const wrapper = render('zh', document.body)
    await flushPromises()
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    await flushPromises()
    const menu = wrapper.get<HTMLElement>('[role="menu"]')
    const bounds = menuBounds(menu.element, fontSize)
    expect(menu.classes()).toEqual(expect.arrayContaining(['fixed', 'overflow-y-auto', 'overscroll-contain']))
    expect(bounds.left).toBeGreaterThanOrEqual(8)
    expect(bounds.right).toBeLessThanOrEqual(width - 8)
    expect(bounds.top).toBeGreaterThanOrEqual(8)
    expect(bounds.bottom).toBeLessThanOrEqual(632)
    expect(bounds.width).toBe(Math.min(fontSize * 14, width - 16))
    expect(menu.element.scrollHeight).toBeGreaterThan(bounds.height)
    expect(menu.classes()).not.toContain('truncate')
    const last = menu.findAll('[role="menuitemcheckbox"]').at(-1)!
    expect(last.text()).toBe('错误')
    await menu.trigger('keydown', { key: 'End' })
    expect(document.activeElement).toBe(last.element)
    await last.trigger('click')
    expect(wrapper.get('[data-testid="excel-dashboard-column-toggle-error_summary"]').attributes('aria-checked')).toBe('false')
    expect(JSON.parse(localStorage.getItem(hiddenColumnsKey)!)).toContain('error_summary')
    await wrapper.get('[role="menu"]').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[role="menu"]').exists()).toBe(false)
  })

  it('flips the column menu above a low trigger and repositions on horizontal or vertical scrolling and resize', async () => {
    const moveTrigger = mockColumnMenuGeometry(375, 20, 32, 500, 640)
    const wrapper = render('zh', document.body)
    await flushPromises()
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    await flushPromises()
    const menu = wrapper.get<HTMLElement>('[role="menu"]')
    expect(menuBounds(menu.element, 20).bottom).toBeLessThanOrEqual(496)
    moveTrigger(new DOMRect(255, 120, 100, 44))
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    let bounds = menuBounds(wrapper.get<HTMLElement>('[role="menu"]').element, 20)
    expect(bounds.right).toBe(355)
    expect(bounds.top).toBeGreaterThanOrEqual(168)
    moveTrigger(new DOMRect(-80, -60, 100, 44))
    window.dispatchEvent(new Event('resize'))
    await flushPromises()
    bounds = menuBounds(wrapper.get<HTMLElement>('[role="menu"]').element, 20)
    expect(bounds.left).toBe(8)
    expect(bounds.top).toBe(8)
    expect(bounds.bottom).toBeLessThanOrEqual(632)
    expect(wrapper.get('[data-testid="excel-dashboard-column-settings"]').attributes('aria-expanded')).toBe('true')
  })

  it('clamps the menu to the visual viewport when zooming or the on-screen keyboard changes the available area', async () => {
    mockColumnMenuGeometry(430, 20, 300, 420, 800)
    const viewport = Object.assign(new EventTarget(), { width: 220, height: 280, offsetLeft: 96, offsetTop: 200, scale: 2 })
    vi.stubGlobal('visualViewport', viewport)
    const add = vi.spyOn(viewport, 'addEventListener')
    const remove = vi.spyOn(viewport, 'removeEventListener')
    const wrapper = render('zh', document.body)
    await flushPromises()
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    await flushPromises()
    const menu = wrapper.get<HTMLElement>('[role="menu"]')
    let bounds = menuBounds(menu.element, 20)
    expect(bounds.left).toBeGreaterThanOrEqual(104)
    expect(bounds.right).toBeLessThanOrEqual(308)
    expect(bounds.top).toBeGreaterThanOrEqual(208)
    expect(bounds.bottom).toBeLessThanOrEqual(472)
    viewport.width = 180
    viewport.height = 180
    viewport.offsetLeft = 120
    viewport.offsetTop = 300
    viewport.dispatchEvent(new Event('resize'))
    viewport.dispatchEvent(new Event('scroll'))
    await flushPromises()
    bounds = menuBounds(wrapper.get<HTMLElement>('[role="menu"]').element, 20)
    expect(bounds.left).toBeGreaterThanOrEqual(128)
    expect(bounds.right).toBeLessThanOrEqual(292)
    expect(bounds.top).toBeGreaterThanOrEqual(308)
    expect(bounds.bottom).toBeLessThanOrEqual(472)
    const listeners = [...add.mock.calls]
    wrapper.unmount()
    for (const listener of listeners) expect(remove.mock.calls).toContainEqual(listener)
  })

  it('keeps the teleported menu interactive and scrolls to the last option without treating it as an outside click', async () => {
    mockColumnMenuGeometry(320, 20, 32, 500)
    const wrapper = render('zh', document.body, false)
    await flushPromises()
    const trigger = wrapper.get('[data-testid="excel-dashboard-column-settings"]')
    await trigger.trigger('click')
    await flushPromises()
    expect(wrapper.find('[role="menu"]').exists()).toBe(false)
    const menu = new DOMWrapper(document.querySelector<HTMLElement>('[role="menu"]')!)
    expect(menu.element.parentElement).toBe(document.body)
    const last = menu.findAll<HTMLButtonElement>('[role="menuitemcheckbox"]').at(-1)!
    last.element.scrollIntoView = vi.fn()
    await menu.trigger('keydown', { key: 'End' })
    expect(document.activeElement).toBe(last.element)
    expect(last.element.scrollIntoView).toHaveBeenCalledWith({ block: 'nearest' })
    await last.trigger('click')
    expect(last.attributes('aria-checked')).toBe('false')
    expect(document.querySelector('[role="menu"]')).not.toBeNull()
    await last.trigger('keydown', { key: 'Escape' })
    expect(document.querySelector('[role="menu"]')).toBeNull()
    expect(document.activeElement).toBe(trigger.element)
    await trigger.trigger('keydown', { key: 'ArrowDown' })
    await flushPromises()
    expect(document.activeElement?.getAttribute('role')).toBe('menuitemcheckbox')
    wrapper.get<HTMLInputElement>('input[type="search"]').element.focus()
    await flushPromises()
    expect(document.querySelector('[role="menu"]')).toBeNull()
    await trigger.trigger('click')
    await flushPromises()
    document.body.click()
    await flushPromises()
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it.each(['Enter', ' '])('focuses the first teleported option when the trigger is activated with %s', async (key) => {
    mockColumnMenuGeometry(375, 20, 32)
    const wrapper = render('zh', document.body, false)
    await flushPromises()
    const trigger = wrapper.get<HTMLButtonElement>('[data-testid="excel-dashboard-column-settings"]')
    trigger.element.focus()
    await trigger.trigger('keydown', { key })
    // jsdom does not synthesize the native keyboard click; browsers emit detail 0.
    trigger.element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 0 }))
    await flushPromises()
    const first = new DOMWrapper(document.querySelector<HTMLButtonElement>('[role="menuitemcheckbox"]')!)
    expect(document.activeElement).toBe(first.element)
    expect(first.attributes('aria-checked')).toBe('true')
    await first.trigger('keydown', { key: ' ' })
    first.element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 0 }))
    await flushPromises()
    expect(first.attributes('aria-checked')).toBe('false')
    expect(document.activeElement).toBe(first.element)
    expect(JSON.parse(localStorage.getItem(hiddenColumnsKey)!)).toContain('model')
    await first.trigger('keydown', { key: 'Escape' })
    expect(document.querySelector('[role="menu"]')).toBeNull()
    expect(document.activeElement).toBe(trigger.element)
    trigger.element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }))
    await flushPromises()
    expect(document.activeElement).toBe(trigger.element)
    expect(document.querySelector('[role="menu"]')).not.toBeNull()
    wrapper.get<HTMLInputElement>('input[type="search"]').element.focus()
    await flushPromises()
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it('repositions after root font or trigger layout changes and removes window and element observers', async () => {
    mockColumnMenuGeometry(390, 16, 32)
    const observers: Array<{ callback: ResizeObserverCallback; observe: ReturnType<typeof vi.fn>; unobserve: ReturnType<typeof vi.fn>; disconnect: ReturnType<typeof vi.fn> }> = []
    vi.stubGlobal('ResizeObserver', vi.fn((callback: ResizeObserverCallback) => {
      const observer = { callback, observe: vi.fn(), unobserve: vi.fn(), disconnect: vi.fn() }
      observers.push(observer)
      return observer
    }))
    const add = vi.spyOn(window, 'addEventListener')
    const remove = vi.spyOn(window, 'removeEventListener')
    const requestFrame = vi.spyOn(window, 'requestAnimationFrame')
    const cancelFrame = vi.spyOn(window, 'cancelAnimationFrame')
    const wrapper = render('zh', document.body)
    await flushPromises()
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    await flushPromises()
    const observer = observers.find((item) => item.observe.mock.calls.some(([target]) => target === document.documentElement))!
    expect(observer).toBeDefined()
    expect(menuBounds(wrapper.get<HTMLElement>('[role="menu"]').element, 16).width).toBe(224)
    document.documentElement.style.fontSize = '20px'
    observer.callback([], observer as unknown as ResizeObserver)
    await new Promise<void>((resolve) => window.requestAnimationFrame(() => resolve()))
    await flushPromises()
    expect(menuBounds(wrapper.get<HTMLElement>('[role="menu"]').element, 20).width).toBe(280)
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    expect(observer.unobserve).toHaveBeenCalled()
    await wrapper.get('[data-testid="excel-dashboard-column-settings"]').trigger('click')
    await flushPromises()
    observer.callback([], observer as unknown as ResizeObserver)
    const pendingFrame = requestFrame.mock.results.at(-1)!.value
    const listeners = add.mock.calls.filter(([event]) => event === 'resize' || event === 'scroll')
    wrapper.unmount()
    expect(cancelFrame).toHaveBeenCalledWith(pendingFrame)
    expect(observer.disconnect).toHaveBeenCalledOnce()
    for (const listener of listeners) expect(remove.mock.calls).toContainEqual(listener)
  })

  it('supports keyboard navigation, Escape, outside click, focus leaving and listener cleanup', async () => {
    const add = vi.spyOn(document, 'addEventListener')
    const remove = vi.spyOn(document, 'removeEventListener')
    const wrapper = render('en', document.body)
    await flushPromises()
    const trigger = wrapper.get('[data-testid="excel-dashboard-column-settings"]')
    await trigger.trigger('keydown', { key: 'ArrowDown' })
    const items = wrapper.findAll('[role="menuitemcheckbox"]')
    expect(document.activeElement).toBe(items[0].element)
    expect(trigger.attributes('aria-expanded')).toBe('true')
    await items[0].trigger('keydown', { key: 'ArrowUp' })
    expect(document.activeElement).toBe(items.at(-1)!.element)
    await items.at(-1)!.trigger('keydown', { key: 'ArrowDown' })
    expect(document.activeElement).toBe(items[0].element)
    await items[0].trigger('keydown', { key: 'End' })
    expect(document.activeElement).toBe(items.at(-1)!.element)
    await items.at(-1)!.trigger('keydown', { key: 'Home' })
    expect(document.activeElement).toBe(items[0].element)
    await items[0].trigger('click')
    expect(wrapper.get('[data-testid="excel-dashboard-column-toggle-model"]').attributes('aria-checked')).toBe('false')
    await items[0].trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[role="menu"]').exists()).toBe(false)
    expect(document.activeElement).toBe(trigger.element)
    await trigger.trigger('keydown', { key: 'ArrowUp' })
    expect(document.activeElement).toBe(wrapper.findAll('[role="menuitemcheckbox"]').at(-1)!.element)
    document.body.click()
    await flushPromises()
    expect(wrapper.find('[role="menu"]').exists()).toBe(false)
    await trigger.trigger('click')
    wrapper.get<HTMLInputElement>('input[type="search"]').element.focus()
    await flushPromises()
    expect(wrapper.find('[role="menu"]').exists()).toBe(false)
    const listeners = add.mock.calls.filter(([event]) => event === 'click' || event === 'focusin')
    wrapper.unmount()
    for (const listener of listeners) expect(remove.mock.calls).toContainEqual(listener)
  })

  it('distinguishes missing values, false stream and observed zero bytes while retaining diagnostic semantics', async () => {
    localStorage.setItem(hiddenColumnsKey, '[]')
    get.mockResolvedValueOnce(listResponse([
      summary,
      { ...summary, id: 'old-record', request_id: '', model: undefined, stream: null, capture_state: null, upstream_status: null,
        client_request_size: undefined, upstream_request_size: null, upstream_response_size: undefined, client_response_size: null,
        diagnostic_stages: null, finished_at: '' }
    ]))
    const wrapper = render()
    await flushPromises()
    const rows = wrapper.findAll('tbody tr[data-row-id]')
    const values = rows[0].findAll('td').map((cell) => cell.text())
    expect(values.slice(1)).toEqual(['gpt-test', 'No', 'Error record', '200', '200', '1 s', '0 B', '1 KB', '—', '2 KB', 'schema_validate, repair_send', 'POST/v1/responses', 'Excel', '2', '2', '—'])
    expect(rows[0].findAll('td')[3].get('span').classes()).toContain('text-red-800')
    const oldValues = rows[1].findAll('td').map((cell) => cell.text())
    expect(oldValues[0]).toContain('old-record')
    expect(rows[1].get('button[title]').attributes('title')).toBe('old-record')
    expect(oldValues.slice(1, 4)).toEqual(['—', '—', 'Error record'])
    expect(oldValues.slice(5, 12)).toEqual(Array(7).fill('—'))
    await rows[1].get('button[aria-label="Copy request ID"]').trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith('old-record')
  })

  it('prioritizes business errors over capture status and formats stream and elapsed time', async () => {
    get.mockResolvedValueOnce(listResponse([
      { ...summary, id: 'error-with-normal-capture', capture_state: 'normal', stream: true, has_error: true },
      { ...summary, id: 'capture-only', capture_state: 'incomplete', has_error: false, finished_at: '2026-01-02T03:04:05.125Z' },
      { ...summary, id: 'error-without-capture-state', capture_state: undefined, has_error: true, finished_at: '2026-01-02T03:04:04Z' },
      { ...summary, id: 'unknown', capture_state: undefined, has_error: false },
      { ...summary, id: 'error-with-incomplete-capture', capture_state: 'incomplete', has_error: true }
    ]))
    const wrapper = render('zh')
    await flushPromises()
    const rows = wrapper.findAll('tbody tr[data-row-id]')
    expect(rows.map((row) => row.findAll('td')[3].text())).toEqual(['错误记录', '记录不全', '错误记录', '—', '错误记录'])
    expect(rows[4].findAll('td')[3].get('span').attributes('title')).toBe('记录不全')
    expect(rows.map((row) => row.findAll('td')[2].text())).toEqual(['是', '否', '否', '否', '否'])
    expect(rows.map((row) => row.findAll('td')[6].text())).toEqual(['1 s', '125 ms', '—', '1 s', '1 s'])
  })

  it('keeps the first column and row interactions in mobile cards with the selected columns', async () => {
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      matches: false, media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(),
      addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn()
    }))
    vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(390)
    localStorage.setItem(hiddenColumnsKey, JSON.stringify(['stream', 'capture_state', 'status', 'upstream_status', 'duration', ...optionalColumnKeys]))
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('.table-page-layout').classes()).toContain('mobile-mode')
    expect(wrapper.find('table').exists()).toBe(false)
    expect(wrapper.findAll('[data-field]').map((field) => field.attributes('data-field'))).toEqual(['request_id', 'model', 'error_summary'])
    const first = wrapper.get('[data-field="request_id"]')
    expect(first.get('time').attributes('datetime')).toBe(summary.started_at)
    expect(first.get('button[title]').classes()).toContain('text-xs')
    await first.get('button[aria-label="Copy request ID"]').trigger('click')
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-field="model"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[role="dialog"]').exists()).toBe(true)
  })

  it('lists by window, paginates, searches by exact ID and refreshes the active query', async () => {
    const wrapper = render()
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(base, expect.objectContaining({ params: { view: 'all', page: 1, page_size: 20 } }))
    expect(get).toHaveBeenCalledTimes(1)

    await wrapper.get('button[aria-label="Next"]').trigger('click')
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(base, expect.objectContaining({ params: { view: 'all', page: 2, page_size: 20 } }))

    await click(wrapper, 'Errors · Latest 300')
    expect(button(wrapper, 'Errors · Latest 300').attributes('aria-pressed')).toBe('true')
    expect(get).toHaveBeenLastCalledWith(base, expect.objectContaining({ params: { view: 'errors', page: 1, page_size: 20 } }))

    await wrapper.get('input[type="search"]').setValue(' request-42 ')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const filtered = expect.objectContaining({ params: { view: 'errors', page: 1, page_size: 20, request_id: 'request-42' } })
    expect(get).toHaveBeenLastCalledWith(base, filtered)
    const requests = get.mock.calls.length
    await click(wrapper, 'Refresh')
    expect(get).toHaveBeenCalledTimes(requests + 1)
    expect(get).toHaveBeenLastCalledWith(base, filtered)
  })

  it('opens the final response by default and loads raw bodies only after their page is selected', async () => {
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    expect(wrapper.get('[data-testid="excel-detail-tab-final"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="excel-detail-response-status"]').text()).toBe('Unknown status')
    expect(wrapper.find('[role="tabpanel"][id$="-raw"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="excel-diagnostic-call"]').exists()).toBe(false)
    expect(get.mock.calls.map(([url]) => url)).toEqual([base, `${base}/${summary.id}`, `${base}/${summary.id}/body/client_response`])
    const metadata = wrapper.get('.excel-request-detail-panel aside')
    expect(metadata.text()).toContain('record-42')
    expect(metadata.text()).toContain('POST /v1/responses')
    expect(metadata.findAll('time').map((time) => time.attributes('datetime'))).toEqual([summary.started_at, summary.finished_at])
    await detailPage(wrapper, 'diagnostics')
    expect(get).toHaveBeenCalledTimes(3)
    const configuration = wrapper.findAll('details').find((item) => item.get('summary').text().includes('Tool prompts and configuration'))!
    expect(configuration.attributes('open')).toBeUndefined()
    expect(wrapper.get('[data-testid="excel-diagnostic-payloads"]').classes()).toContain('lg:grid-cols-2')
    const schema = wrapper.findAll('details').find((item) => item.get('summary').text() === 'Validation schema')!
    expect(schema.attributes('open')).toBeUndefined()
    await detailPage(wrapper, 'final')
    expect(get).toHaveBeenCalledTimes(3)
  })

  it('jumps from final response to raw client response and reuses only the small client-response body', async () => {
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await click(wrapper, 'View raw data')
    expect(wrapper.get('[data-testid="excel-detail-tab-raw"]').attributes('aria-selected')).toBe('true')
    expect(rawPanel(wrapper).get('button[aria-pressed="true"]').text()).toBe('Client response')
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(finalResponse)
    expect(get).toHaveBeenCalledTimes(3)
    await click(wrapper, 'Client request')
    expect(get).toHaveBeenCalledTimes(4)
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(client)
    await detailPage(wrapper, 'final')
    await detailPage(wrapper, 'raw')
    expect(rawPanel(wrapper).get('button[aria-pressed="true"]').text()).toBe('Client request')
    expect(get).toHaveBeenCalledTimes(4)
    await detailPage(wrapper, 'final')
    await click(wrapper, 'View raw data')
    expect(rawPanel(wrapper).get('button[aria-pressed="true"]').text()).toBe('Client response')
    expect(get).toHaveBeenCalledTimes(4)
  })

  it.each(['completed', 'incomplete', 'failed'])('shows final status %s from the parsed response', async (status) => {
    const response = JSON.stringify({ object: 'response', status, output: [] })
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: { ...detail, client_response: body(response) } }).mockResolvedValueOnce(textResponse(response))
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    expect(wrapper.get('[data-testid="excel-detail-response-status"]').text()).toBe({ completed: 'Response completed', incomplete: 'Response incomplete', failed: 'Response failed' }[status])
  })

  it('resets navigation and cancels a pending response when changing records', async () => {
    let finishOld: (response: ReturnType<typeof textResponse>) => void = () => undefined
    const pending = new Promise<ReturnType<typeof textResponse>>((resolve) => { finishOld = resolve })
    const next = { ...summary, id: 'record-next', request_id: 'request-next' }
    const nextResponse = JSON.stringify({ object: 'response', status: 'completed', output: [] })
    get.mockImplementation(async (url: string) => {
      if (url === base) return listResponse([summary, next])
      if (url === `${base}/${summary.id}`) return { data: detail }
      if (url === `${base}/${next.id}`) return { data: { ...detail, ...next, tools: [], errors: [], client_response: body(nextResponse) } }
      if (url === `${base}/${summary.id}/body/client_response`) return pending
      if (url === `${base}/${next.id}/body/client_response`) return textResponse(nextResponse)
      throw new Error(`Unexpected request ${url}`)
    })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    const oldSignal = get.mock.calls.find(([url]) => url === `${base}/${summary.id}/body/client_response`)![1].signal as AbortSignal
    await detailPage(wrapper, 'diagnostics')
    await wrapper.get('button[aria-label="Close modal"]').trigger('click')
    await flushPromises()
    expect(oldSignal.aborted).toBe(true)
    await click(wrapper, 'request-next')
    expect(wrapper.get('[data-testid="excel-detail-tab-final"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="excel-detail-response-status"]').text()).toBe('Response completed')
    finishOld(textResponse('{"object":"response","status":"failed","output":[]}'))
    await flushPromises()
    expect(wrapper.get('[data-testid="excel-detail-response-status"]').text()).toBe('Response completed')
    await detailPage(wrapper, 'diagnostics')
    expect(wrapper.text()).toContain('No diagnostics recorded')
  })

  it('cancels client request projection when closing and releases the per-record response cache', async () => {
    let finishRaw: (response: ReturnType<typeof displayResponse>) => void = () => undefined
    const pending = new Promise<ReturnType<typeof displayResponse>>((resolve) => { finishRaw = resolve })
    get.mockImplementation(async (url: string) => {
      if (url === base) return listResponse([summary])
      if (url === `${base}/${summary.id}`) return { data: detail }
      if (url.endsWith('/body/client_response')) return textResponse(finalResponse)
      if (url === `${bodyPath}/client_request/display`) return pending
      throw new Error(`Unexpected request ${url}`)
    })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await click(wrapper, 'View raw data')
    await click(wrapper, 'Client request')
    const rawSignal = get.mock.calls.find(([url]) => url === `${bodyPath}/client_request/display`)![1].signal as AbortSignal
    await wrapper.get('button[aria-label="Close modal"]').trigger('click')
    await flushPromises()
    expect(rawSignal.aborted).toBe(true)
    finishRaw(displayResponse(client))
    await click(wrapper, 'request-42')
    expect(wrapper.get('[data-testid="excel-detail-tab-final"]').attributes('aria-selected')).toBe('true')
    expect(get.mock.calls.filter(([url]) => url.endsWith('/body/client_response'))).toHaveLength(2)
    expect(wrapper.find('[role="tabpanel"][id$="-raw"]').exists()).toBe(false)
  })

  it('keeps metadata accessible above the content on small screens and retains Escape and focus restoration', async () => {
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({ matches: false, media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn() }))
    const wrapper = render('en', document.body)
    await flushPromises()
    const trigger = button(wrapper, 'request-42')
    trigger.element.focus()
    await trigger.trigger('click')
    await flushPromises()
    const panel = wrapper.findComponent(RequestDetailPanel)
    expect(panel.classes()).toEqual(expect.arrayContaining(['w-full', 'min-w-0', 'max-w-full', 'md:flex-row']))
    expect(panel.get('[role="tablist"]').classes()).toContain('grid-cols-3')
    expect(panel.get('aside details').attributes('open')).toBeUndefined()
    expect(panel.get('aside summary').text()).toBe('Request information')
    expect(panel.get('aside details').text()).toContain('POST /v1/responses')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(document.activeElement).toBe(trigger.element)
  })

  it('keeps a completion-event SSE body readable with a neutral state and its exact observed bytes', async () => {
    const completed = `${firstResponse}event: response.completed\ndata: {"type":"response.completed"}\n\n`
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail,
      attempts: [{ number: 1, kind: 'initial', request: missing, response: body(completed, 'text/event-stream', 'ended_after_terminal') }]
    } })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    get.mockResolvedValueOnce(textResponse(completed))
    await detailPage(wrapper, 'raw')
    const section = rawPanel(wrapper)
    const state = section.findAll('span').find((element) => element.text() === 'Ended at completion event')!
    expect(state.classes()).toContain('bg-gray-100')
    expect(state.classes()).not.toContain('bg-amber-50')
    expect(section.text()).not.toContain('Complete')
    expect(section.get('pre').element.textContent).toBe(completed)
    await click(wrapper, 'Download raw bytes')
    expect([...(await fileBytes(saveAs.mock.calls[0][0]))]).toEqual([...new TextEncoder().encode(completed)])
    expect(get).toHaveBeenCalledTimes(4)
  })

  it('shows request and detail errors and allows the list to recover on refresh', async () => {
    get.mockRejectedValueOnce(new Error('List unavailable'))
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('List unavailable')
    await click(wrapper, 'Refresh')
    expect(columnKeys(wrapper)).toEqual(defaultColumnKeys)
    get.mockRejectedValueOnce(new Error('Detail unavailable'))
    await click(wrapper, 'request-42')
    expect(wrapper.get('[role="dialog"] [role="alert"]').text()).toBe('Detail unavailable')
  })

  it('keeps body loading errors visible', async () => {
    const wrapper = render()
    await flushPromises()
    get.mockResolvedValueOnce({ data: detail })
    await click(wrapper, 'request-42')
    get.mockRejectedValueOnce(new Error('Body unavailable'))
    await detailPage(wrapper, 'raw')
    expect(rawPanel(wrapper).get('[role="alert"]').text()).toBe('Body unavailable')
  })

  it('preserves source text, reads only the selected attempt body and downloads exact binary bytes', async () => {
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    const dialog = wrapper.get('[role="dialog"]')
    expect(get.mock.calls.map(([url]) => url)).toEqual([base, `${base}/${summary.id}`, `${base}/${summary.id}/body/client_response`])
    get.mockResolvedValueOnce(textResponse(firstResponse))
    await detailPage(wrapper, 'raw')
    await click(wrapper, 'Client request')
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(client)
    await click(wrapper, 'Format JSON')
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe('{\n  "n": 9007199254740993,\n  "n": 2\n}')
    await click(wrapper, 'Copy')
    expect(copyToClipboard).toHaveBeenCalledWith(client)
    await click(wrapper, 'Raw')
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(client)
    expect(get).toHaveBeenCalledTimes(5)

    await click(wrapper, 'Upstream request')
    expect(rawPanel(wrapper).text()).toContain('Not sent')
    expect(get).toHaveBeenCalledTimes(5)

    get.mockResolvedValueOnce(textResponse(firstResponse))
    await click(wrapper, 'Upstream response')
    expect(get).toHaveBeenLastCalledWith(`${base}/${summary.id}/body/upstream_response`, expect.objectContaining({
      params: { attempt: 1 }, responseType: 'arraybuffer'
    }))
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(firstResponse)
    expect(rawPanel(wrapper).get('pre').classes()).toEqual(expect.arrayContaining(['whitespace-pre-wrap', 'break-all']))
    expect(rawPanel(wrapper).text()).toContain('Interrupted')
    expect(rawPanel(wrapper).text()).toContain(`${firstResponse.length + 1} bytes observed · ${firstResponse.length} bytes readable`)
    expect(rawPanel(wrapper).text()).not.toContain('Format JSON')

    await dialog.get('select').setValue('2')
    await flushPromises()
    expect(rawPanel(wrapper).text()).toContain('Binary body')
    expect(get).toHaveBeenCalledTimes(6)
    get.mockResolvedValueOnce({ data: binary.buffer, headers: { 'content-disposition': 'attachment; filename="upstream_response-2.bin"' } })
    await click(wrapper, 'Download raw bytes')
    expect(get).toHaveBeenLastCalledWith(`${base}/${summary.id}/body/upstream_response`, expect.objectContaining({ params: { attempt: 2 } }))
    expect(saveAs.mock.calls[0][1]).toBe('upstream_response-2.bin')
    expect(await fileBytes(saveAs.mock.calls[0][0])).toEqual(binary)

    await click(wrapper, 'Client response')
    expect(get.mock.calls.filter(([url]) => url === `${base}/${summary.id}/body/client_response`)).toHaveLength(1)
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(finalResponse)
  })

  it.each([
    { locale: 'en', title: 'Images and attachments', bytes: '8 bytes', preview: 'Preview image', closePreview: 'Close preview', invalid: 'Invalid attachment data', noPreview: 'Could not display the image. You can download the attachment.', download: 'Download attachment', raw: 'Download raw bytes', format: 'Format JSON', plain: 'Plain display text', copy: 'Copy displayed text' },
    { locale: 'zh', title: '图片与附件', bytes: '8 字节', preview: '预览图片', closePreview: '关闭预览', invalid: '附件数据无效', noPreview: '无法显示图片，可下载附件查看。', download: '下载附件', raw: '下载原始字节', format: '格式化 JSON', plain: '展示文本', copy: '复制展示文本' }
  ])('loads the request display and fetches individual attachments only on demand in $locale', async (labels) => {
    const external = 'https://example.test/external.png'
    const payload = `{"input":[{"image_url":"data:image/png;base64,iVBORw0KGgo="},{"image_url":"${external}"}]}\n`
    const projected = `{"input":[{"image_url":"[attachment 1; image/png; 8 bytes]"},{"image_url":"${external}"}]}\n`
    const attachments: BodyAttachment[] = [
      imageAttachment,
      { id: 'vector.svg', path: '/input/1/file_data', filename: 'vector.svg', media_type: 'image/svg+xml', size: 6, status: 'ready' },
      { id: 'file/3?download=1', path: '/input/2/file_data', filename: 'page.html', media_type: 'text/html', size: 9, status: 'ready' },
      { id: 'invalid', path: '/input/3/file_data', filename: 'bad.png', media_type: 'image/png', size: 0, status: 'invalid' }
    ]
    const { create, revoke } = mockObjectUrls()
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail, client_request: body(payload), client_response: missing, attempts: []
    } }).mockResolvedValueOnce(displayResponse(projected, attachments))
    const wrapper = render(labels.locale)
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'raw')
    const panel = rawPanel(wrapper)
    expect(get.mock.calls.map(([url]) => url)).toEqual([base, `${base}/${summary.id}`, `${bodyPath}/client_request/display`])
    expect(panel.get('pre').element.textContent).toBe(projected)
    expect(panel.get('h3').text()).toBe(labels.title)
    const [img, svg, html, invalid] = panel.findAll('li')
    expect(img.text()).toContain(imageAttachment.filename)
    expect(img.text()).toContain(imageAttachment.path)
    expect(img.text()).toContain('image/png')
    expect(img.text()).toContain(labels.bytes)
    expect(svg.findAll('button').map((item) => item.text())).toEqual([labels.download])
    expect(html.findAll('button').map((item) => item.text())).toEqual([labels.download])
    expect(invalid.text()).toContain(labels.invalid)
    expect(invalid.find('button').exists()).toBe(false)
    expect(panel.find('img').exists()).toBe(false)
    expect(panel.find('a').exists()).toBe(false)

    await click(wrapper, labels.format)
    expect(button(wrapper, labels.plain).attributes('aria-pressed')).toBe('true')
    await click(wrapper, labels.copy)
    expect(copyToClipboard).toHaveBeenCalledWith(panel.get('pre').element.textContent)
    expect(panel.get('pre').element.textContent).toContain('[attachment 1; image/png; 8 bytes]')
    await click(wrapper, labels.plain)
    expect(panel.get('pre').element.textContent).toBe(projected)
    expect(get).toHaveBeenCalledTimes(3)

    get.mockResolvedValueOnce(imageResponse)
    await click(wrapper, labels.preview)
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/client_request/attachments/image-1`, expect.objectContaining({ params: { attempt: undefined }, responseType: 'arraybuffer' }))
    expect(img.get('img').attributes('src')).toBe('blob:excel-dashboard-image')
    expect(create.mock.calls[0][0].type).toBe('image/png')
    expect(await fileBytes(create.mock.calls[0][0])).toEqual(imageBytes)
    await click(wrapper, labels.closePreview)
    expect(img.find('img').exists()).toBe(false)
    expect(revoke).toHaveBeenCalledWith('blob:excel-dashboard-image')

    get.mockResolvedValueOnce({ ...textResponse('<svg/>'), headers: { 'content-type': 'application/octet-stream' } })
    await click(wrapper, labels.preview)
    expect(img.find('img').exists()).toBe(false)
    expect(img.get('[role="alert"]').text()).toBe(labels.noPreview)

    get.mockRejectedValueOnce({ status: 422, message: 'arbitrary attachment error' })
    await html.get('button').trigger('click')
    await flushPromises()
    expect(html.get('[role="alert"]').text()).not.toContain('arbitrary attachment error')
    const htmlPayload = '<b>hi</b>'
    get.mockResolvedValueOnce(textResponse(htmlPayload))
    await html.get('button').trigger('click')
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/client_request/attachments/file%2F3%3Fdownload%3D1`, expect.objectContaining({ responseType: 'arraybuffer' }))
    expect(saveAs.mock.calls[0][0].type).toBe('application/octet-stream')
    expect(saveAs.mock.calls[0][1]).toBe('page.html')
    expect([...(await fileBytes(saveAs.mock.calls[0][0]))]).toEqual([...new TextEncoder().encode(htmlPayload)])
    expect(create).toHaveBeenCalledTimes(1)

    get.mockResolvedValueOnce(textResponse(payload))
    await click(wrapper, labels.raw)
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/client_request`, expect.objectContaining({ responseType: 'arraybuffer' }))
    expect([...(await fileBytes(saveAs.mock.calls[1][0]))]).toEqual([...new TextEncoder().encode(payload)])
    expect(panel.get('pre').element.textContent).toBe(projected)
  })

  it('cancels stale upstream attachment reads and revokes previews when switching attempt or page and closing', async () => {
    const { create, revoke } = mockObjectUrls()
    const alternate = { ...imageAttachment, filename: 'repair.png' }
    const imageApi = `${bodyPath}/upstream_request/attachments/image-1`
    let finish: (value: { data: ArrayBuffer }) => void = () => undefined
    const pending = new Promise<{ data: ArrayBuffer }>((resolve) => { finish = resolve })
    const oldResponse = displayResponse('{"image_url":"[attachment 1]"}', [imageAttachment])
    const newResponse = displayResponse('{"image_url":"[attachment 1]"}', [alternate])
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail, client_response: missing, attempts: detail.attempts!.map((attempt) => ({ ...attempt, request: body(client), response: missing }))
    } }).mockResolvedValueOnce(oldResponse).mockResolvedValueOnce(imageResponse).mockResolvedValueOnce(newResponse).mockReturnValueOnce(pending)
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'raw')
    await click(wrapper, 'Upstream request')
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/upstream_request/display`, expect.objectContaining({ params: { attempt: 1 } }))
    await click(wrapper, 'Preview image')
    expect(get).toHaveBeenLastCalledWith(imageApi, expect.objectContaining({ params: { attempt: 1 }, responseType: 'arraybuffer' }))
    const firstSignal = get.mock.lastCall![1].signal as AbortSignal
    expect(rawPanel(wrapper).get('img').attributes('alt')).toBe(imageAttachment.filename)

    await rawPanel(wrapper).get('select').setValue('2')
    await flushPromises()
    expect(firstSignal.aborted).toBe(true)
    expect(revoke).toHaveBeenCalledTimes(1)
    expect(rawPanel(wrapper).find('img').exists()).toBe(false)
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/upstream_request/display`, expect.objectContaining({ params: { attempt: 2 } }))
    await click(wrapper, 'Preview image')
    expect(get).toHaveBeenLastCalledWith(imageApi, expect.objectContaining({ params: { attempt: 2 }, responseType: 'arraybuffer' }))
    const secondSignal = get.mock.lastCall![1].signal as AbortSignal
    await detailPage(wrapper, 'diagnostics')
    expect(secondSignal.aborted).toBe(true)
    finish(imageResponse)
    await flushPromises()
    expect(create).toHaveBeenCalledTimes(1)
    await detailPage(wrapper, 'raw')
    expect(get).toHaveBeenCalledTimes(6)
    expect(rawPanel(wrapper).find('img').exists()).toBe(false)
    expect(rawPanel(wrapper).text()).toContain(alternate.filename)

    get.mockResolvedValueOnce(imageResponse)
    await click(wrapper, 'Preview image')
    await detailPage(wrapper, 'final')
    expect(revoke).toHaveBeenCalledTimes(2)
    await detailPage(wrapper, 'raw')
    get.mockResolvedValueOnce(imageResponse)
    await click(wrapper, 'Preview image')
    await wrapper.get('button[aria-label="Close modal"]').trigger('click')
    await flushPromises()
    expect(revoke).toHaveBeenCalledTimes(3)
  })

  it.each([
    { status: 422, notice: 'Body preview is unavailable. You can download the raw bytes.' },
    { status: 413, notice: 'The body exceeds the preview size limit. You can download the raw bytes.' },
    { status: 0, notice: 'Body preview is unavailable. You can download the raw bytes.' }
  ])('keeps raw download explicit when projection is unavailable ($status)', async ({ status, notice }) => {
    const clientRequest = body(client, 'application/json', status ? 'complete' : 'short_write')
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: { ...detail, client_request: clientRequest, client_response: missing, attempts: [] } })
    if (status) get.mockRejectedValueOnce({ status, message: 'arbitrary backend error' })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'raw')
    expect(rawPanel(wrapper).get('[role="status"]').text()).toBe(notice)
    expect(rawPanel(wrapper).find('pre').exists()).toBe(false)
    expect(get.mock.calls.map(([url]) => url)).toEqual([base, `${base}/${summary.id}`, ...(status ? [`${bodyPath}/client_request/display`] : [])])
    get.mockResolvedValueOnce(textResponse(client))
    await click(wrapper, 'Download raw bytes')
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/client_request`, expect.objectContaining({ responseType: 'arraybuffer' }))
    expect([...(await fileBytes(saveAs.mock.calls[0][0]))]).toEqual([...new TextEncoder().encode(client)])
  })

  it('loads a large compressed historical JSON request on demand through the display API and retains the raw byte count', async () => {
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail, client_request: { state: 'complete', content_encoding: 'gzip', size: 2 ** 21, stored_size: 2 ** 21 }, client_response: missing, attempts: []
    } })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'raw')
    expect(get).toHaveBeenCalledTimes(2)
    expect(rawPanel(wrapper).text()).toContain('2,097,152 bytes')
    expect(rawPanel(wrapper).text()).toContain('gzip')
    get.mockResolvedValueOnce(displayResponse(client))
    await click(wrapper, 'Load body preview')
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/client_request/display`, expect.objectContaining({ params: { attempt: undefined } }))
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(client)
    await click(wrapper, 'Copy displayed text')
    expect(copyToClipboard).toHaveBeenCalledWith(client)
    expect(get).toHaveBeenCalledTimes(3)
  })

  it.each([
    { contentType: 'text/plain', text: '  original upload text\n' },
    { contentType: 'application/octet-stream', text: null }
  ])('keeps the existing $contentType upstream upload path', async ({ contentType, text }) => {
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail, client_response: missing, attempts: [{ number: 1, kind: 'upload', request: body(text ?? 'raw', contentType), response: missing }]
    } })
    if (text) get.mockResolvedValueOnce(textResponse(text))
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'raw')
    await click(wrapper, 'Upstream request')
    if (text) {
      expect(rawPanel(wrapper).get('pre').element.textContent).toBe(text)
      await click(wrapper, 'Copy')
      expect(copyToClipboard).toHaveBeenCalledWith(text)
      expect(get).toHaveBeenCalledTimes(3)
    } else {
      expect(rawPanel(wrapper).text()).toContain('Binary body')
      expect(get).toHaveBeenCalledTimes(2)
      get.mockResolvedValueOnce({ data: binary.buffer, headers: {} })
      await click(wrapper, 'Download raw bytes')
      expect(await fileBytes(saveAs.mock.calls[0][0])).toEqual(binary)
    }
    expect(get).toHaveBeenLastCalledWith(`${bodyPath}/upstream_request`, expect.objectContaining({ params: { attempt: 1 }, responseType: 'arraybuffer' }))
  })

  it.each([
    { category: 'upstream', locale: 'en', label: 'Error 1' },
    { category: 'response_parse', locale: 'en', label: 'Error 1' },
    { category: 'upstream', locale: 'zh', label: '错误 1' },
    { category: 'response_parse', locale: 'zh', label: '错误 1' }
  ])('shows explicitly classified $category evidence as a business error in $locale', async ({ category, locale, label }) => {
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail, tools: null,
      errors: [{ attempt: 1, category, stage: 'response_read', message: 'upstream response failed', chain: ['original failure'], input: 'source bytes' }]
    } })
    const wrapper = render(locale)
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')
    const evidence = wrapper.findComponent(RequestError)
    expect(evidence.get('summary span').text()).toBe(label)
    expect(evidence.classes()).toContain('border-red-200')
    expect(evidence.get('summary').classes()).toContain('text-red-900')
    expect(evidence.text()).toContain('upstream response failed')
    expect(evidence.text()).toContain('source bytes')
    expect(evidence.get('ol').text()).toContain('original failure')
  })

  it.each([undefined, '', 'capture', 'future_category', null])('keeps category %s neutral and capture completeness separate from business errors', async (category) => {
    const incomplete = { ...summary, has_error: false, error_count: 0, capture_state: 'incomplete' as const }
    get.mockResolvedValueOnce(listResponse([incomplete])).mockResolvedValueOnce({ data: {
      ...detail, ...incomplete, tools: null,
      errors: [{ attempt: 0, ...(category === undefined ? {} : { category }), stage: 'client_request_capture', message: 'capture unavailable', chain: ['capture source'], input: 'original input', actual: false, offset: 0 }]
    } })
    const wrapper = render('zh')
    await flushPromises()
    expect(cells(wrapper)[3].text()).toBe('记录不全')
    await toggleColumn(wrapper, 'error_count')
    expect(wrapper.get('[data-testid="excel-dashboard-column-toggle-error_count"]').text()).toBe('错误数量')
    expect(wrapper.get('th[data-column-key="error_count"]').text()).toBe('错误数量')
    expect(cells(wrapper)[columnKeys(wrapper).indexOf('error_count')].text()).toBe('0')
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')
    const dialog = wrapper.get('[role="dialog"]')
    const evidence = wrapper.findComponent(RequestError)
    expect(dialog.text()).toContain('逐项诊断')
    expect(evidence.get('summary span').text()).toBe('诊断 1')
    expect(evidence.classes()).toContain('border-gray-200')
    expect(evidence.classes()).not.toContain('border-red-200')
    expect(evidence.get('summary').classes()).toContain('text-gray-900')
    expect(evidence.get('summary').classes()).not.toContain('text-red-900')
    expect(evidence.text()).toContain('capture unavailable')
    expect(evidence.text()).toContain('original input')
    expect(evidence.text()).toContain('false')
    expect(evidence.get('ol').text()).toContain('capture source')
  })

  it.each([
    {
      kind: 'skipped extension with invalid JSON', stage: 'stream_event_type', label: 'Diagnostic 1',
      message: 'unsupported Excel SSE event type (event: "response.future_event", type: "")'
    },
    {
      kind: 'unsupported event with long names', stage: 'stream_assembly', category: 'response_parse', label: 'Error 1',
      message: `unsupported Excel SSE event type (event: "response.future_tool.${'a'.repeat(70)}", type: "response.other_event.${'b'.repeat(70)}")`
    },
    {
      kind: 'mismatched event', stage: 'stream_assembly', category: 'response_parse', label: 'Error 1',
      message: 'Excel SSE event type mismatch (event: "response.failed", type: "response.completed")'
    },
    {
      kind: 'legacy diagnostic', stage: 'stream_assembly', label: 'Diagnostic 1',
      message: 'unsupported Excel SSE event type'
    }
  ])('shows the recorded SSE reason for $kind without loading the raw body', async ({ stage, category, label, message }) => {
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail,
      client_response: { ...missing, state: 'unavailable' },
      errors: [{ attempt: 1, stage, category, message, chain: [message] }]
    } })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')

    const evidence = wrapper.getComponent(RequestError)
    expect(evidence.element.closest('[data-testid="excel-diagnostic-call"]')).toBeNull()
    const heading = evidence.get('header')
    expect(heading.get('span:first-child').text()).toBe(label)
    expect(heading.get('code').text()).toBe(stage)
    expect(heading.text()).toContain(`${stage}\n${message}`)
    expect(heading.classes()).toContain('[overflow-wrap:anywhere]')
    const reason = heading.get('span:last-child')
    expect(reason.text()).toBe(message)
    expect(reason.classes()).toContain('block')
    expect(evidence.find('dl, ol').exists()).toBe(false)
    expect(get).toHaveBeenCalledTimes(2)
  })

  it('retains tool call names, IDs and arguments when unclassified diagnostics share a call with business errors', async () => {
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail,
      errors: [
        ...detail.errors!,
        { attempt: 1, stage: 'capture_note', call_id: 'call-1', tool_name: 'weather', message: 'raw source retained', input: 'source fragment' }
      ]
    } })
    const wrapper = render()
    await flushPromises()
    await toggleColumn(wrapper, 'error_count')
    expect(wrapper.get('th[data-column-key="error_count"]').text()).toBe('Error count')
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')
    const call = diagnosticCalls(wrapper).find((item) => item.get('summary').text().includes('call-1'))!
    expect(call.get('summary').text()).toContain('weather')
    expect(call.get('summary').text()).toContain('call-1')
    expect(call.text()).toContain('Restored arguments')
    expect(call.text()).toContain('{\n  "location": 42\n}')
    const evidence = call.findAll('details').filter((item) => item.find('summary span').exists())
    expect(evidence).toHaveLength(3)
    expect(evidence.map((item) => item.get('summary span').text())).toEqual(['Error 1', 'Error 2', 'Diagnostic 3'])
    expect(evidence[0].classes()).toContain('border-red-200')
    expect(evidence[1].classes()).toContain('border-red-200')
    expect(evidence[2].classes()).toContain('border-gray-200')
    expect(evidence[2].text()).toContain('raw source retained')
    expect(evidence[2].text()).toContain('source fragment')
  })

  it.each([
    { locale: 'zh', requestLabel: '上游请求', countLabel: '上游请求数', uploadLabel: '1 · 附件上传', initialLabel: '2 · 首次发送', responseLabel: '上游响应' },
    { locale: 'en', requestLabel: 'Upstream request', countLabel: 'Upstream requests', uploadLabel: '1 · Attachment upload', initialLabel: '2 · Initial send', responseLabel: 'Upstream response' }
  ])('labels an attachment upload followed by the initial response request without implying a retry in $locale', async ({ locale, requestLabel, countLabel, uploadLabel, initialLabel, responseLabel }) => {
    const callId = 'call_read_archived_456789'
    const read = { attempt: 2, name: 'Read', call_id: callId, raw: '{"path":"report.txt"}', arguments: { path: 'report.txt' } }
    const captured = { ...summary, has_error: false, error_count: 0, attempt_count: 2 }
    const uploadResponse = '{"id":"attachment-1"}'
    const response = 'event: response.completed\ndata: {"type":"response.completed"}\n\n'
    get.mockResolvedValueOnce(listResponse([captured])).mockResolvedValueOnce({ data: {
      ...detail, ...captured,
      attempts: [
        { number: 1, kind: 'upload', method: 'POST', url: 'https://upstream.example/attachments', status: 200, request: body('file bytes', 'text/plain'), response: body(uploadResponse) },
        { number: 2, kind: 'initial', method: 'POST', url: 'https://upstream.example/responses', status: 200, request: body('{"model":"gpt-test"}'), response: body(response, 'text/event-stream', 'ended_after_terminal') }
      ],
      tools: [read, { ...read }],
      errors: [{ attempt: 1, stage: 'attachment_upload', message: 'archived upload trace' }]
    } })
    const wrapper = render(locale)
    await flushPromises()
    await toggleColumn(wrapper, 'attempt_count')
    expect(wrapper.get('th[data-column-key="attempt_count"]').text()).toBe(countLabel)
    expect(cells(wrapper)[columnKeys(wrapper).indexOf('attempt_count')].text()).toBe('2')
    await click(wrapper, 'request-42')
    const dialog = wrapper.get('[role="dialog"]')
    get.mockResolvedValueOnce(textResponse(response))
    await detailPage(wrapper, 'raw')
    expect(rawPanel(wrapper).get('label').text()).toBe(requestLabel)
    expect(dialog.findAll('option').map((option) => option.text())).toEqual([uploadLabel, initialLabel])
    expect(rawPanel(wrapper).get<HTMLSelectElement>('select').element.value).toBe('2')
    expect(rawPanel(wrapper).get(`button[aria-pressed="true"]`).text()).toBe(responseLabel)
    expect(get).toHaveBeenLastCalledWith(`${base}/${summary.id}/body/upstream_response`, expect.objectContaining({ params: { attempt: 2 } }))
    get.mockResolvedValueOnce(textResponse(uploadResponse))
    await dialog.get('select').setValue('1')
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(`${base}/${summary.id}/body/upstream_response`, expect.objectContaining({ params: { attempt: 1 } }))
    expect(rawPanel(wrapper).text()).toContain('https://upstream.example/attachments')
    get.mockResolvedValueOnce(textResponse(response))
    await dialog.get('select').setValue('2')
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(`${base}/${summary.id}/body/upstream_response`, expect.objectContaining({ params: { attempt: 2 } }))
    expect(rawPanel(wrapper).text()).toContain('https://upstream.example/responses')
    await detailPage(wrapper, 'diagnostics')
    expect(dialog.findAll('h4').map((heading) => heading.text())).toEqual([uploadLabel, initialLabel])
    expect(diagnosticCalls(wrapper)).toHaveLength(1)
    await detailPage(wrapper, 'raw')
    expect(rawPanel(wrapper).get<HTMLSelectElement>('select').element.value).toBe('2')
  })

  it('uses the original request numbers for retry, repair and diagnostics with missing request metadata', async () => {
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail,
      attempts: [
        { number: 2, kind: 'initial', request: missing, response: missing },
        { number: 3, kind: 'retry', request: missing, response: missing },
        { number: 5, kind: 'repair', request: missing, response: missing },
        { number: 7, kind: 'future_kind', request: missing, response: missing }
      ],
      tools: [],
      errors: [
        { attempt: 0, message: 'before upstream' },
        { attempt: 2, message: 'initial trace' },
        { attempt: 3, message: 'retry trace' },
        { attempt: 5, message: 'repair trace' },
        { attempt: 7, message: 'unknown kind trace' },
        { attempt: 9, message: 'legacy trace without metadata' }
      ]
    } })
    const wrapper = render('zh')
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'raw')
    const dialog = wrapper.get('[role="dialog"]')
    expect(dialog.findAll('option').map((option) => [option.attributes('value'), option.text()])).toEqual([
      ['2', '2 · 首次发送'], ['3', '3 · 重试'], ['5', '5 · 协议修复'], ['7', '7 · future_kind']
    ])
    await detailPage(wrapper, 'diagnostics')
    expect(dialog.findAll('h4').map((heading) => heading.text())).toEqual([
      '发送上游前', '2 · 首次发送', '3 · 重试', '5 · 协议修复', '7 · future_kind', '上游请求 9'
    ])
    expect(dialog.text()).toContain('legacy trace without metadata')
  })

  it('shows one Read call for archived snapshots while retaining changed evidence and transport-named diagnostics', async () => {
    const callId = 'call_2b9c92c7e4b84e70b5e401d88e4b203d'
    const first = { attempt: 1, name: 'Read', call_id: callId, raw: '{ "path": "/tmp/report.txt" }' }
    const parsed = { attempt: 1, name: 'Read', call_id: callId, arguments: { path: '/tmp/report.txt' }, schema: { type: 'object', required: ['path'] } }
    const tools = [detail.tools![0], first, { ...first }, parsed, { ...parsed }]
    const recordedTools = JSON.stringify(tools)
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail, tools,
      errors: [
        { attempt: 1, category: 'response_parse', stage: 'tool_parse', tool_name: 'run_officejs', call_id: callId, message: 'read response invalid' },
        { attempt: 1, stage: 'capture_note', tool_name: 'Read', call_id: callId, message: 'archived diagnostic retained' }
      ]
    } })
    const wrapper = render('zh')
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')
    const dialog = wrapper.get('[role="dialog"]')
    const calls = diagnosticCalls(wrapper)
    expect(calls).toHaveLength(1)
    const call = calls[0]
    expect(call.get('summary').text()).toContain(callId)
    expect(call.findAll('pre').filter((item) => item.element.textContent === first.raw)).toHaveLength(1)
    expect(call.findAll('pre').filter((item) => item.element.textContent === JSON.stringify(parsed.arguments, null, 2))).toHaveLength(1)
    expect(call.findAll('pre').filter((item) => item.element.textContent === JSON.stringify(parsed.schema, null, 2))).toHaveLength(1)
    expect(call.text()).toContain('read response invalid')
    expect(call.text()).toContain('archived diagnostic retained')
    expect(call.findAll('details').filter((item) => item.find('summary span').exists()).map((item) => item.get('summary span').text())).toEqual(['错误 1', '诊断 2'])
    expect(dialog.findAll('details').filter((item) => item.get('summary').text().startsWith('工具提示词与配置'))).toHaveLength(1)
    expect(JSON.stringify(tools)).toBe(recordedTools)
  })

  it('keeps different attempts, call IDs, tool identities and ID-less evidence as separate calls', async () => {
    const configuration = detail.tools![0]
    const read = { attempt: 1, name: 'Read', call_id: 'call-shared', raw: 'attempt one raw' }
    const unnamed = { attempt: 1, name: 'Read', raw: 'independent evidence' }
    get.mockResolvedValueOnce(listResponse([summary])).mockResolvedValueOnce({ data: {
      ...detail,
      tools: [
        configuration, { ...configuration }, read, { ...read },
        { ...read, call_id: 'call-other', raw: 'another call raw' },
        { ...read, name: 'Write', raw: 'conflicting tool raw' },
        unnamed, { ...unnamed },
        { ...read, call_id: '', raw: 'blank ID one' }, { ...read, call_id: '', raw: 'blank ID two' },
        { ...read, attempt: 2, raw: 'attempt two raw' }
      ],
      errors: [
        { attempt: 1, tool_name: 'Read', call_id: 'call-shared', message: 'read specific diagnostic' },
        { attempt: 1, tool_name: 'Write', call_id: 'call-shared', message: 'write specific diagnostic' },
        { attempt: 1, tool_name: 'run_officejs', call_id: 'call-shared', message: 'ambiguous transport diagnostic' },
        { attempt: 1, call_id: 'call-shared', message: 'ambiguous unnamed diagnostic' },
        { attempt: 1, tool_name: 'Other', call_id: 'call-other', message: 'conflicting name diagnostic' },
        { attempt: 2, tool_name: 'run_officejs', call_id: 'call-shared', message: 'retry diagnostic' },
        { attempt: 1, tool_name: 'Read', message: 'missing ID diagnostic' }
      ]
    } })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')
    const dialog = wrapper.get('[role="dialog"]')
    const calls = diagnosticCalls(wrapper)
    expect(calls).toHaveLength(8)
    const firstRead = calls.find((item) => item.text().includes('attempt one raw'))!
    expect(firstRead.text()).toContain('read specific diagnostic')
    expect(firstRead.text()).not.toContain('retry diagnostic')
    expect(firstRead.text()).not.toContain('write specific diagnostic')
    const write = calls.find((item) => item.get('summary').text().includes('Write'))!
    expect(write.text()).toContain('write specific diagnostic')
    const retry = calls.find((item) => item.text().includes('attempt two raw'))!
    expect(retry.text()).toContain('retry diagnostic')
    expect(retry.text()).not.toContain('read specific diagnostic')
    expect(calls.filter((item) => item.text().includes('independent evidence'))).toHaveLength(2)
    expect(calls.filter((item) => item.text().includes('blank ID '))).toHaveLength(2)
    for (const message of ['ambiguous transport diagnostic', 'ambiguous unnamed diagnostic', 'conflicting name diagnostic', 'missing ID diagnostic']) {
      expect(dialog.text()).toContain(message)
      expect(calls.every((item) => !item.text().includes(message))).toBe(true)
    }
    expect(dialog.findAll('details').filter((item) => item.get('summary').text().startsWith('Tool prompts and configuration'))).toHaveLength(2)
  })

  it('shows both attempts and preserves the evidence for every failed field after a repaired 200', async () => {
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    await detailPage(wrapper, 'diagnostics')
    const dialog = wrapper.get('[role="dialog"]')
    const first = dialog.findAll('details').find((item) => item.get('summary').text().includes('json_raw'))!
    expect(first.text()).toContain('JSON RAW field bindings')
    expect(first.text()).toContain('Effective tool catalog')
    expect(first.text()).toContain('Off')
    expect(first.findAll('pre').some((item) => item.element.textContent === 'first prompt\n  original spacing')).toBe(true)

    const call = dialog.findAll('details').find((item) => item.get('summary').text().includes('call-1'))!
    expect(call.text()).toContain('Native payload')
    expect(call.text()).toContain('{  "city" : 42 }')
    expect(call.text()).toContain('Restored arguments')
    expect(call.text()).toContain('Validation schema')
    const errors = call.findAll('details').filter((item) => item.find('summary span').exists())
    expect(errors).toHaveLength(2)
    expect(errors[0].text()).toContain('/location')
    expect(errors[0].text().match(/location invalid/g)).toHaveLength(1)
    expect(errors[0].get('ol').findAll('li').map((item) => item.text())).toEqual(['underlying parser error'])
    expect(errors[1].text()).toContain('/units')
    expect(errors[1].text()).toContain('Actual value')
    expect(errors[1].findAll('pre').some((item) => item.element.textContent === 'false')).toBe(true)
    expect(dialog.text()).toContain('repair prompt')
  })

  it('cancels an outdated request projection and lets large response previews load on demand', async () => {
    let finishFirst: (response: ReturnType<typeof displayResponse>) => void = () => undefined
    const pending = new Promise<ReturnType<typeof displayResponse>>((resolve) => { finishFirst = resolve })
    get.mockImplementation(async (url: string) => {
      if (url === base) return { data: { items: [summary], total: 1, total_pages: 1 } }
      if (url === `${base}/${summary.id}`) return { data: { ...detail, client_response: { ...detail.client_response, size: 2 ** 21, stored_size: 2 ** 21 } } }
      if (url === `${bodyPath}/client_request/display`) return pending
      if (url.endsWith('/upstream_response')) return textResponse(firstResponse)
      if (url.endsWith('/client_response')) return textResponse(finalResponse)
      throw new Error(`Unexpected request ${url}`)
    })
    const wrapper = render()
    await flushPromises()
    await click(wrapper, 'request-42')
    expect(get).toHaveBeenCalledTimes(2)
    await detailPage(wrapper, 'raw')
    await click(wrapper, 'Client request')
    const signal = get.mock.calls.find(([url]) => url === `${bodyPath}/client_request/display`)![1].signal as AbortSignal
    await click(wrapper, 'Client response')
    expect(signal.aborted).toBe(true)
    expect(get).toHaveBeenCalledTimes(4)
    const loadPreview = rawPanel(wrapper).findAll('button').find((item) => item.text() === 'Load body preview')!
    await loadPreview.trigger('click')
    await flushPromises()
    finishFirst(displayResponse(client, [imageAttachment]))
    await flushPromises()
    expect(rawPanel(wrapper).get('pre').element.textContent).toBe(finalResponse)
    expect(rawPanel(wrapper).find('ul').exists()).toBe(false)
  })
})
