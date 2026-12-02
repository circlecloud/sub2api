import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import DataTable from '../DataTable.vue'
import type { Column } from '../types'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

const originalMatchMedia = window.matchMedia

const stubDesktopMatchMedia = () => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: true,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn()
    }))
  })
}

const stubMobileMatchMedia = () => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn()
    }))
  })
}

const columns: Column[] = [
  { key: 'status', label: 'Status', sortable: true },
  { key: 'id', label: 'ID', sortable: true }
]

const mountDataTable = (props: Partial<InstanceType<typeof DataTable>['$props']> = {}) => mount(DataTable, {
  props: {
    columns,
    data: [
      { id: 2, status: 'inactive' },
      { id: 1, status: 'active' }
    ],
    serverSideSort: true,
    ...props
  },
  global: {
    stubs: {
      Icon: true
    }
  }
})

describe('DataTable', () => {
  beforeEach(() => {
    stubDesktopMatchMedia()
    localStorage.clear()
  })

  afterEach(() => {
    document.body.innerHTML = ''
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      value: originalMatchMedia
    })
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('keeps only actions fixed on the right by default', async () => {
    const wrapper = mountDataTable({
      columns: [{ key: 'name', label: 'Name' }, { key: 'status', label: 'Status' }, { key: 'actions', label: 'Actions' }],
      stickyFirstColumn: false
    })
    await flushPromises()
    const headers = wrapper.findAll('th')
    expect(headers[1]!.classes()).not.toContain('sticky-col-right')
    expect(headers[2]!.classes()).toContain('sticky-col-right')
    expect((headers[2]!.element as HTMLElement).style.right).toBe('')
    await wrapper.setProps({ stickyActionsColumn: false })
    expect(headers[2]!.classes()).not.toContain('sticky-col-right')
    wrapper.unmount()
  })

  it('pins configured right columns using measured widths for both headers and body cells', async () => {
    const widths: Record<string, number> = { quota: 120, status: 96, actions: 180.5 }
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return new DOMRect(0, 0, widths[this.dataset.columnKey ?? ''] ?? 0, 40)
    })
    const observers: Array<{ callback: ResizeObserverCallback; observed: Set<Element> }> = []
    vi.stubGlobal('ResizeObserver', class {
      observed = new Set<Element>()
      constructor(public callback: ResizeObserverCallback) { observers.push(this) }
      observe(element: Element) { this.observed.add(element) }
      unobserve(element: Element) { this.observed.delete(element) }
      disconnect() { this.observed.clear() }
    })
    const wrapper = mountDataTable({
      columns: [
        { key: 'name', label: 'Name' }, { key: 'quota', label: 'Quota' },
        { key: 'status', label: 'Status', sortable: true }, { key: 'actions', label: 'Actions' }
      ],
      stickyFirstColumn: false,
      expandableActions: false,
      stickyRightColumns: ['actions', 'quota', 'status']
    })
    await flushPromises()
    const assertOffsets = (expected: string[]) => {
      expect(wrapper.findAll('th').slice(1).map(cell => (cell.element as HTMLElement).style.right)).toEqual(expected)
      expect(wrapper.findAll('tbody tr')[0]!.findAll('td').slice(1).map(cell => (cell.element as HTMLElement).style.right)).toEqual(expected)
    }
    assertOffsets(['276.5px', '180.5px', '0px'])
    expect(wrapper.get('th[data-column-key="quota"]').classes()).toContain('sticky-col-right-edge')
    expect(wrapper.get('th[data-column-key="actions"]').classes()).not.toContain('sticky-col-right-edge')
    const observer = observers.find(item => item.observed.has(wrapper.get('.table-wrapper').element))!
    expect(observer.observed.has(wrapper.get('th[data-column-key="actions"]').element)).toBe(true)
    expect(observer.observed.has(wrapper.get('th[data-column-key="status"]').element)).toBe(true)

    widths.actions = 260
    observer.callback([], observer as unknown as ResizeObserver)
    await wrapper.vm.$nextTick()
    assertOffsets(['356px', '260px', '0px'])
    await wrapper.get('th[data-column-key="status"]').trigger('click')
    expect(wrapper.emitted('sort')?.at(-1)).toEqual(['status', 'asc'])
    await wrapper.setProps({ loading: true })
    await flushPromises()
    assertOffsets(['356px', '260px', '0px'])
    expect(wrapper.findAll('tbody tr')).toHaveLength(5)
    wrapper.unmount()
    expect(observer.observed.size).toBe(0)
  })

  it('updates offsets and observed headers as visible columns and right pinning change', async () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return new DOMRect(0, 0, this.dataset.columnKey === 'actions' ? 210 : 80, 40)
    })
    const observers: Array<{ observed: Set<Element> }> = []
    vi.stubGlobal('ResizeObserver', class {
      observed = new Set<Element>()
      constructor() { observers.push(this) }
      observe(element: Element) { this.observed.add(element) }
      unobserve(element: Element) { this.observed.delete(element) }
      disconnect() { this.observed.clear() }
    })
    const name = { key: 'name', label: 'Name' }
    const status = { key: 'status', label: 'Status' }
    const actions = { key: 'actions', label: 'Actions' }
    const wrapper = mountDataTable({ columns: [name, status, actions], stickyRightColumns: ['status', 'actions'], expandableActions: false })
    await flushPromises()
    const oldActionHeader = wrapper.get('th[data-column-key="actions"]').element
    const observer = observers.find(item => item.observed.has(oldActionHeader))!
    expect((wrapper.get('th[data-column-key="status"]').element as HTMLElement).style.right).toBe('210px')
    await wrapper.setProps({ columns: [name, status] })
    await flushPromises()
    expect(observer.observed.has(oldActionHeader)).toBe(false)
    expect((wrapper.get('th[data-column-key="status"]').element as HTMLElement).style.right).toBe('0px')
    await wrapper.setProps({ columns: [name, status, actions], stickyRightColumns: [] })
    await flushPromises()
    const statusHeader = wrapper.get('th[data-column-key="status"]')
    expect(statusHeader.classes()).not.toContain('sticky-col-right')
    expect((statusHeader.element as HTMLElement).style.right).toBe('')
    expect(observer.observed.size).toBe(1)
    wrapper.unmount()
  })

  it('refreshes measured right offsets through the existing window resize fallback', async () => {
    vi.stubGlobal('ResizeObserver', undefined)
    let actionWidth = 190
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return new DOMRect(0, 0, this.dataset.columnKey === 'actions' ? actionWidth : 80, 40)
    })
    const wrapper = mountDataTable({
      columns: [{ key: 'name', label: 'Name' }, { key: 'status', label: 'Status' }, { key: 'actions', label: 'Actions' }],
      stickyRightColumns: ['status', 'actions'], expandableActions: false
    })
    await flushPromises()
    const status = wrapper.get('th[data-column-key="status"]').element as HTMLElement
    expect(status.style.right).toBe('190px')
    actionWidth = 240
    window.dispatchEvent(new Event('resize'))
    await wrapper.vm.$nextTick()
    expect(status.style.right).toBe('240px')
    wrapper.unmount()
  })

  it('keeps the mobile card layout when right columns are configured', async () => {
    stubMobileMatchMedia()
    const wrapper = mountDataTable({
      columns: [{ key: 'name', label: 'Name' }, { key: 'status', label: 'Status' }, { key: 'actions', label: 'Actions' }],
      stickyRightColumns: ['status', 'actions']
    })
    await flushPromises()
    expect(wrapper.find('table').exists()).toBe(false)
    expect(wrapper.text()).toContain('active')
    expect(wrapper.find('.sticky-col-right').exists()).toBe(false)
    wrapper.unmount()
  })

  it('remeasures action buttons when row content changes without changing row count', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name' },
          { key: 'actions', label: 'Actions' }
        ],
        data: [{ id: 1, name: 'First', actions: ['edit', 'delete', 'more'] }],
        serverSideSort: true,
        rowKey: 'id'
      },
      slots: {
        'cell-actions': ({ row }: any) => `<div>${row.actions.map((action: string) => `<button>${action}</button>`).join('')}</div>`
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })
    await flushPromises()
    await wrapper.vm.$nextTick()

    const tableWrapper = wrapper.get('.table-wrapper').element as HTMLElement
    const querySpy = vi.spyOn(tableWrapper, 'querySelector')

    await wrapper.setProps({
      data: [{ id: 1, name: 'First updated', actions: ['edit', 'delete', 'more', 'refresh'] }]
    })
    await flushPromises()
    await wrapper.vm.$nextTick()

    expect(querySpy).toHaveBeenCalledWith('tbody tr:first-child td:last-child')
  })

  it('appends ordinary header clicks to the sort state when multiSort is enabled', async () => {
    const wrapper = mountDataTable({ multiSort: true })
    const [statusHeader, idHeader] = wrapper.findAll('th')

    await statusHeader.trigger('click')
    await idHeader.trigger('click')

    expect(wrapper.emitted('sort-state-change')?.at(-1)).toEqual([
      [
        { key: 'status', order: 'asc' },
        { key: 'id', order: 'asc' }
      ]
    ])
  })

  it('replaces the default multi-sort when ordinary clicking a non-default field first', async () => {
    const wrapper = mountDataTable({
      multiSort: true,
      defaultSorts: [{ key: 'id', order: 'desc' }]
    })
    const [statusHeader, idHeader] = wrapper.findAll('th')

    await statusHeader.trigger('click')

    expect(wrapper.emitted('sort-state-change')?.at(-1)).toEqual([
      [{ key: 'status', order: 'asc' }]
    ])

    await idHeader.trigger('click')

    expect(wrapper.emitted('sort-state-change')?.at(-1)).toEqual([
      [
        { key: 'status', order: 'asc' },
        { key: 'id', order: 'asc' }
      ]
    ])
  })

  it('keeps ordinary header clicks as single-field sort events when multiSort is disabled', async () => {
    const wrapper = mountDataTable({ multiSort: false })
    const [statusHeader, idHeader] = wrapper.findAll('th')

    await statusHeader.trigger('click')
    await idHeader.trigger('click')

    expect(wrapper.emitted('sort-state-change')).toBeUndefined()
    expect(wrapper.emitted('sort')?.at(-1)).toEqual(['id', 'asc'])
  })

  it('clears and persists a clearable default multi-sort', async () => {
    const sortStorageKey = 'data-table-clearable-sort-test'
    const wrapper = mountDataTable({
      multiSort: true,
      clearableSort: true,
      sortStorageKey,
      defaultSorts: [{ key: 'id', order: 'desc' }]
    })
    const idHeader = wrapper.findAll('th')[1]

    await idHeader.trigger('click')
    await idHeader.trigger('click')
    await idHeader.trigger('click')

    expect(wrapper.emitted('sort-state-change')?.at(-1)).toEqual([[]])
    expect(localStorage.getItem(sortStorageKey)).toBe(JSON.stringify({ sorts: [] }))
  })

  it('renders paired sort arrows and highlights the active direction', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name', sortable: true },
          { key: 'created_at', label: 'Created', sortable: true }
        ],
        data: [
          { id: 1, name: 'Beta', created_at: '2026-01-02T00:00:00Z' },
          { id: 2, name: 'Alpha', created_at: '2026-01-01T00:00:00Z' }
        ],
        defaultSortKey: 'name',
        defaultSortOrder: 'asc'
      },
      slots: {
        'header-name': '<span data-test="custom-name-header">Name</span>'
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    await wrapper.vm.$nextTick()

    const nameHeader = wrapper.findAll('th')[0]
    expect(nameHeader.find('[data-test="custom-name-header"]').exists()).toBe(true)
    expect(nameHeader.attributes('aria-sort')).toBe('ascending')
    expect(nameHeader.findAll('svg')).toHaveLength(2)
    expect(nameHeader.findAll('svg')[0].classes()).toContain('text-primary-600')
    expect(nameHeader.findAll('svg')[1].classes()).toContain('text-gray-300')

    await nameHeader.trigger('click')
    await wrapper.vm.$nextTick()

    expect(nameHeader.attributes('aria-sort')).toBe('descending')
    expect(nameHeader.findAll('svg')[0].classes()).toContain('text-gray-300')
    expect(nameHeader.findAll('svg')[1].classes()).toContain('text-primary-600')
  })

  it('renders every row with no virtual padding spacer for small datasets (virtualization off)', async () => {
    const data = Array.from({ length: 8 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data
      }
    })

    await wrapper.vm.$nextTick()

    // Virtualization is OFF for a small list…
    expect((wrapper.vm as any).shouldVirtualize).toBe(false)
    // …every row is in the DOM…
    expect(wrapper.findAll('tbody tr[data-index]')).toHaveLength(data.length)
    // …and there are no aria-hidden virtual padding spacer rows.
    expect(wrapper.findAll('tbody tr[aria-hidden="true"]')).toHaveLength(0)
  })

  it('switches to windowed rendering once row count exceeds virtualizeThreshold', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        virtualizeThreshold: 3
      }
    })

    await wrapper.vm.$nextTick()

    // Virtualization is ON: the mode-switch decision flipped…
    expect((wrapper.vm as any).shouldVirtualize).toBe(true)
    // …and the virtualizer drives off the full row count.
    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    expect(instance.options.count).toBe(data.length)
  })

  it('keys the virtualizer size cache by row identity, not index (avoids stale heights on sort/filter)', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ id: 100 + i, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 3
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    // getItemKey must resolve to the row's stable key (id), not the positional index.
    expect(instance.options.getItemKey(0)).toBe(100)
    expect(instance.options.getItemKey(5)).toBe(105)
  })

  it('clears stale row and element caches when pagination replaces the row ID set', async () => {
    const firstPage = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, name: `First ${i + 1}` }))
    const secondPage = Array.from({ length: 100 }, (_, i) => ({ id: i + 101, name: `Second ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const firstPageIDs = firstPage.map(row => row.id)
    ;(instance as any).itemSizeCache = new Map(firstPageIDs.map(id => [id, 156]))
    instance.elementsCache.clear()
    for (const id of firstPageIDs) {
      instance.elementsCache.set(id, document.createElement('tr'))
    }
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    const sizeCache = (instance as any).itemSizeCache as Map<number, number>
    expect(sizeCache.size).toBeLessThanOrEqual(secondPage.length)
    expect(instance.elementsCache.size).toBeLessThanOrEqual(secondPage.length)
    expect(firstPageIDs.some(id => sizeCache.has(id))).toBe(false)
    expect(firstPageIDs.some(id => instance.elementsCache.has(id))).toBe(false)
    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('clears stale caches when equal-length pages replace rows without stable keys', async () => {
    const firstPage = Array.from({ length: 12 }, (_, i) => ({ name: `First ${i + 1}` }))
    const secondPage = Array.from({ length: 12 }, (_, i) => ({ name: `Second ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('conservatively clears caches when duplicate row-key multiplicity changes', async () => {
    const firstPage = [
      { id: 1, name: 'First A' },
      { id: 1, name: 'First B' },
      { id: 2, name: 'First C' }
    ]
    const secondPage = [
      { id: 1, name: 'Second A' },
      { id: 2, name: 'Second B' },
      { id: 2, name: 'Second C' }
    ]
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('preserves cache when rows without stable keys only reorder the same objects', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureSpy = vi.spyOn(instance, 'measure')

    await wrapper.setProps({ data: [...data].reverse() })
    await wrapper.vm.$nextTick()

    expect(measureSpy).not.toHaveBeenCalled()
  })

  it('preserves stable row height cache when the same row IDs are only reordered', async () => {
    const data = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    ;(instance as any).itemSizeCache = new Map(data.map(row => [row.id, 156]))
    const measureSpy = vi.spyOn(instance, 'measure')

    await wrapper.setProps({ data: [...data].reverse() })
    await wrapper.vm.$nextTick()

    const sizeCache = (instance as any).itemSizeCache as Map<number, number>
    expect(measureSpy).not.toHaveBeenCalled()
    expect(sizeCache.size).toBe(100)
  })

  it('emits controlled current-page selection while preserving off-page keys', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [
          { id: 1, name: 'One' },
          { id: 2, name: 'Two' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [99]
      }
    })

    await wrapper.get('[data-test="select-all"]').setValue(true)

    const selectedAll = wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]
    expect(selectedAll).toEqual([99, 1, 2])

    await wrapper.setProps({ selectedKeys: selectedAll as number[] })
    const rowCheckboxes = wrapper.findAll<HTMLInputElement>('[data-test="select-row"]')
    expect(rowCheckboxes.every((checkbox) => checkbox.element.checked)).toBe(true)

    await rowCheckboxes[0].setValue(false)

    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([99, 2])
    expect(wrapper.emitted('selectionChange')?.at(-1)?.[0]).toEqual([99, 2])
  })

  it('keeps the single usage field shrinkable in a 320px mobile card', () => {
    stubMobileMatchMedia()
    const viewport = document.createElement('div')
    viewport.style.width = '320px'
    document.body.appendChild(viewport)
    const wrapper = mount(DataTable, {
      attachTo: viewport,
      props: {
        columns: [{ key: 'usage', label: 'Usage' }],
        data: [{ id: 1, usage: 'snapshot' }],
        rowKey: 'id'
      },
      slots: {
        'cell-usage': '<div data-test="usage-cell">snapshot</div>'
      }
    })

    expect(viewport.style.width).toBe('320px')
    expect(wrapper.findAll('[data-field="usage"]')).toHaveLength(1)
    expect(wrapper.find('[data-field="ollama_cloud_usage"]').exists()).toBe(false)
    const field = wrapper.get('[data-field="usage"]')
    expect(field.classes()).toContain('min-w-0')
    expect(field.get('div').classes()).toEqual(expect.arrayContaining(['min-w-0', 'max-w-full']))
    expect(wrapper.findAll('[data-test="usage-cell"]')).toHaveLength(1)

    wrapper.unmount()
    viewport.remove()
  })

  it('offers current-page select all in the mobile card layout', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [
          { id: 1, name: 'One' },
          { id: 2, name: 'Two' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [99]
      }
    })

    await wrapper.get('[data-test="select-all-mobile"]').setValue(true)

    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([99, 1, 2])
  })
})
