import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import AccountBulkActionsBar from '../AccountBulkActionsBar.vue'
import AccountBulkOperationsPanel from '../AccountBulkOperationsPanel.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => ({
    'admin.accounts.createSparkShadow': '创建 Spark 影子账号',
    'admin.accounts.createExcelShadow': '创建 Excel 影子账号'
  }[key] ?? key) })
}))

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

describe('account bulk dropdown layout', () => {
  it.each([200, 320, 375, 390, 1280])('constrains both bulk entry points at viewport %i', async width => {
    vi.stubGlobal('innerWidth', width)
    vi.stubGlobal('innerHeight', 800)
    const anchorRight = width - 24
    const contentWidths: Record<string, number> = {
      'selected-bulk-operations-dropdown': 300,
      'account-bulk-operations-menu': 340
    }
    const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const contentWidth = contentWidths[this.dataset.test ?? '']
      if (contentWidth !== undefined) {
        // jsdom has no layout engine: simulate content sizing under the viewport cap.
        expect(this.style.width).toBe('max-content')
        expect(this.style.maxWidth).toBe(`${width - 16}px`)
        return { width: Math.min(contentWidth, width - 16) } as DOMRect
      }
      return { top: 80, bottom: 112, right: anchorRight } as DOMRect
    })
    const selected = mount(AccountBulkActionsBar, { props: { selectedIds: [1] }, attachTo: document.body, global: { stubs: { Transition: true } } })
    const filtered = mount(AccountBulkOperationsPanel, { props: { filteredCount: 3 }, attachTo: document.body, global: { stubs: { Transition: true } } })
    try {
      for (const [wrapper, trigger, menu] of [
        [selected, 'selected-bulk-operations-menu', 'selected-bulk-operations-dropdown'],
        [filtered, 'bulk-operations-menu', 'account-bulk-operations-menu']
      ] as const) {
        await wrapper.get(`[data-test="${trigger}"]`).trigger('click')
        await nextTick()
        const dropdown = wrapper.get(`[data-test="${menu}"]`)
        const style = (dropdown.element as HTMLElement).style
        const measuredWidth = Math.min(contentWidths[menu]!, width - 16)
        expect(measure.mock.contexts).toContain(dropdown.element)
        expect(style.width).toBe('max-content')
        expect(style.left).toBe(`${Math.max(8, anchorRight - measuredWidth)}px`)
        expect(style.maxWidth).toBe(`${width - 16}px`)
        expect(Number.parseFloat(style.left)).toBeGreaterThanOrEqual(8)
        expect(Number.parseFloat(style.left) + measuredWidth).toBeLessThanOrEqual(width - 8)
        expect(dropdown.classes()).toEqual(expect.arrayContaining(['fixed', 'overflow-y-auto', 'break-words', '[&_svg]:shrink-0', '[&_span]:min-w-0']))
        for (const item of dropdown.findAll('button')) {
          expect(item.classes()).toEqual(expect.arrayContaining(wrapper === selected
            ? ['flex', 'w-full']
            : ['grid', 'w-full', 'grid-cols-[1rem_minmax(0,1fr)]']))
          expect(item.classes()).not.toContain('whitespace-nowrap')
          expect(item.get('span').classes()).not.toContain('whitespace-nowrap')
        }
        if (wrapper === selected) {
          expect(selected.get('[data-test="bulk-create-spark-shadow"] span').text()).toBe('创建 Spark 影子账号')
          expect(selected.get('[data-test="bulk-create-excel-shadow"] span').text()).toBe('创建 Excel 影子账号')
        }
        document.body.click()
        await nextTick()
        expect(wrapper.find(`[data-test="${menu}"]`).exists()).toBe(false)
        await wrapper.get(`[data-test="${trigger}"]`).trigger('click')
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
        await nextTick()
        expect(wrapper.find(`[data-test="${menu}"]`).exists()).toBe(false)
      }
    } finally { selected.unmount(); filtered.unmount() }
  })
})
