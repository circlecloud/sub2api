import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import postcss from 'postcss'
import tailwindcss from 'tailwindcss'
import loadConfig from 'tailwindcss/loadConfig'
import selectSource from '../Select.vue?raw'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'

import Select from '../Select.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

const originalInnerWidthDescriptor = Object.getOwnPropertyDescriptor(window, 'innerWidth')
const originalInnerHeightDescriptor = Object.getOwnPropertyDescriptor(window, 'innerHeight')
let originalOffsetWidthDescriptor: PropertyDescriptor | undefined
let originalOffsetHeightDescriptor: PropertyDescriptor | undefined
const mountedWrappers: VueWrapper[] = []

const restoreWindowDescriptor = (property: 'innerWidth' | 'innerHeight', descriptor?: PropertyDescriptor) => {
  if (descriptor) {
    Object.defineProperty(window, property, descriptor)
    return
  }
  delete (window as any)[property]
}

const restoreHTMLElementDescriptor = (property: 'offsetWidth' | 'offsetHeight', descriptor?: PropertyDescriptor) => {
  if (descriptor) {
    Object.defineProperty(HTMLElement.prototype, property, descriptor)
    return
  }
  delete (HTMLElement.prototype as any)[property]
}

const setViewport = (width: number, height: number) => {
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: width })
  Object.defineProperty(window, 'innerHeight', { configurable: true, value: height })
}

const rect = (overrides: Partial<DOMRect> = {}): DOMRect => {
  const left = overrides.left ?? overrides.x ?? 320
  const top = overrides.top ?? overrides.y ?? 120
  const width = overrides.width ?? 180
  const height = overrides.height ?? 40
  return {
    x: left,
    y: top,
    width,
    height,
    top,
    right: left + width,
    bottom: top + height,
    left,
    toJSON: () => ({}),
    ...overrides
  } as DOMRect
}

const installLayoutMocks = ({
  containerRect,
  triggerRect,
  dropdownWidth,
  dropdownHeight = 240
}: {
  containerRect: Partial<DOMRect>
  triggerRect: Partial<DOMRect>
  dropdownWidth: number
  dropdownHeight?: number
}) => {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function () {
    const element = this as HTMLElement
    if (element.tagName === 'BUTTON') {
      return rect(triggerRect)
    }
    if (element.classList.contains('relative')) {
      return rect(containerRect)
    }
    return rect({ left: 0, top: 0, width: 0, height: 0 })
  })

  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
    configurable: true,
    get() {
      const element = this as HTMLElement
      if (element.classList?.contains('select-dropdown-portal')) {
        return dropdownWidth
      }
      return 0
    }
  })

  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get() {
      const element = this as HTMLElement
      if (element.classList?.contains('select-dropdown-portal')) {
        return dropdownHeight
      }
      return 0
    }
  })
}

const mountSelect = () => {
  const wrapper = mount(Select, {
    attachTo: document.body,
    props: {
      modelValue: null,
      options: [
        { value: 'a', label: 'Option A' },
        { value: 'b', label: 'Option B' }
      ]
    },
    global: {
      stubs: {
        Icon: true,
        Transition: true
      }
    }
  })
  mountedWrappers.push(wrapper)
  return wrapper
}

beforeEach(() => {
  originalOffsetWidthDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth')
  originalOffsetHeightDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
  setViewport(1024, 768)
})

afterEach(() => {
  for (const wrapper of mountedWrappers.splice(0)) {
    wrapper.unmount()
  }
  document.body.innerHTML = ''
  vi.useRealTimers()
  vi.restoreAllMocks()
  restoreHTMLElementDescriptor('offsetWidth', originalOffsetWidthDescriptor)
  restoreHTMLElementDescriptor('offsetHeight', originalOffsetHeightDescriptor)
  restoreWindowDescriptor('innerWidth', originalInnerWidthDescriptor)
  restoreWindowDescriptor('innerHeight', originalInnerHeightDescriptor)
})

describe('Select narrow dropdown layout', () => {
  let compiledStyles: string

  beforeAll(async () => {
    // Vitest stubs CSS imports, including ?raw; read the production stylesheet directly.
    const appStyles = readFileSync(resolve(__dirname, '../../../style.css'), 'utf8')
    const componentStyles = [...selectSource.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)]
      .map((match) => match[1]).join('\n')
    const config = loadConfig(resolve(__dirname, '../../../../tailwind.config.js'))
    const result = await postcss([
      tailwindcss({
        ...config,
        content: [{ raw: selectSource, extension: 'vue' }],
        // Preserve the global select-* utilities included by the compiled-rule filter.
        safelist: [...(config.safelist ?? []), 'select-none', 'select-text', 'select-all']
      })
    ]).process(`${appStyles}\n${componentStyles}`, { from: undefined })
    // Isolate the actual compiled Select rules: jsdom cannot parse all global CSS.
    const rules: string[] = []
    result.root.walkRules((rule) => {
      if (rule.parent?.type === 'root' && /^\.(select-|scrollbar-hide|flex-shrink-0)/.test(rule.selector)) {
        rules.push(rule.toString())
      }
    })
    compiledStyles = rules.join('\n')
  })

  it.each([false, true])('keeps search and options within a 160px menu (wrap=%s)', async (wrapOptionLabels) => {
    const style = document.createElement('style')
    style.textContent = compiledStyles
    document.body.append(style)
    installLayoutMocks({ containerRect: { width: 160 }, triggerRect: { width: 160 }, dropdownWidth: 160 })
    const wrapper = mountSelect()
    await wrapper.setProps({
      dropdownMatchTrigger: true,
      wrapOptionLabels,
      modelValue: 0,
      options: Array.from({ length: 11 }, (_, value) => ({ value, label: `LongUnbrokenAccountLabel${value}` }))
    })
    await wrapper.get('button').trigger('click')
    await nextTick()
    const dropdown = document.body.querySelector<HTMLElement>('[role="listbox"]')!
    const search = dropdown.querySelector<HTMLElement>('.select-search')!
    const input = search.querySelector('input')!
    const list = dropdown.querySelector<HTMLElement>('.select-options')!
    const option = list.querySelector<HTMLElement>('[role="option"]')!
    expect(dropdown.style.width).toBe('160px')
    for (const element of [search, input, list, option]) {
      const css = getComputedStyle(element)
      expect(css.boxSizing).toBe('border-box')
      expect(css.minWidth).toBe('0px')
      expect(css.width).toBe('100%')
    }
    expect(getComputedStyle(search).paddingLeft).toBe(getComputedStyle(option).paddingLeft)
    expect(getComputedStyle(search).paddingRight).toBe(getComputedStyle(option).paddingRight)
    expect(getComputedStyle(input).padding).toBe('0px')
    expect(getComputedStyle(list).overflowY).toBe('auto')
    const declarations = (selector: string) => {
      const values: Record<string, string> = {}
      postcss.parse(compiledStyles).walkRules(selector, (rule) => {
        rule.walkDecls((declaration) => { values[declaration.prop] = declaration.value })
      })
      return values
    }
    expect(declarations('.scrollbar-hide')).toMatchObject({
      'scrollbar-width': 'none',
      '-ms-overflow-style': 'none'
    })
    expect(declarations('.scrollbar-hide::-webkit-scrollbar')).toMatchObject({ display: 'none' })
    expect(getComputedStyle(list).position).toBe('relative')
    expect(list.classList.contains('scrollbar-hide')).toBe(true)
    expect(dropdown.classList.contains('scrollbar-hide')).toBe(false)
    expect(getComputedStyle(option.querySelector('icon-stub')!).flexShrink).toBe('0')
    const label = getComputedStyle(option.querySelector('.select-option-label')!)
    expect(label.minWidth).toBe('0px')
    expect(label.whiteSpace).toBe(wrapOptionLabels ? 'normal' : 'nowrap')

    input.value = 'AccountLabel1'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(list.querySelectorAll('[role="option"]')).toHaveLength(2)
    expect(dropdown.style.width).toBe('160px')
  })
})

describe('Select', () => {
  it('opts into wrapped options at trigger width and preserves selection behavior', async () => {
    installLayoutMocks({ containerRect: { width: 160 }, triggerRect: { width: 160 }, dropdownWidth: 160 })
    const wrapper = mountSelect()
    expect(wrapper.props('wrapOptionLabels')).toBe(false)
    await wrapper.setProps({
      dropdownMatchTrigger: true,
      wrapOptionLabels: true,
      options: [{ value: 'long', label: 'A long option label that wraps across multiple lines' }]
    })
    await wrapper.get('button').trigger('click')
    await nextTick()
    const dropdown = document.body.querySelector<HTMLElement>('[role="listbox"]')!
    expect(dropdown.style.width).toBe('160px')
    expect(dropdown.style.minWidth).toBe('160px')
    expect(dropdown.classList.contains('select-wrap-option-labels')).toBe(true)
    dropdown.querySelector<HTMLElement>('[role="option"]')!.click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')).toEqual([['long']])
    expect(document.body.querySelector('[role="listbox"]')).toBeNull()
  })

  it.each([false, 'auto'] as const)('scrolls keyboard focus through the actual options viewport (%s)', async (searchable) => {
    const wrapper = mountSelect()
    await wrapper.setProps({
      searchable,
      dropdownMatchTrigger: true,
      options: Array.from({ length: 11 }, (_, value) => ({ value, label: `Option ${value}` }))
    })
    await wrapper.get('button').trigger('click')
    await nextTick()
    const dropdown = document.body.querySelector<HTMLElement>('[role="listbox"]')!
    const list = dropdown.querySelector<HTMLElement>('.select-options')!
    Object.defineProperty(list, 'offsetHeight', { configurable: true, value: 80 })
    Array.from(list.children).forEach((option, index) => {
      Object.defineProperty(option, 'offsetTop', { configurable: true, value: index * 40 })
      Object.defineProperty(option, 'offsetHeight', { configurable: true, value: 40 })
    })
    const keyboardTarget = dropdown.querySelector('input') ?? dropdown
    for (let index = 0; index < 3; index++) {
      keyboardTarget.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
      await nextTick()
    }
    expect(list.scrollTop).toBe(80)
    expect(list.children[3].classList.contains('select-option-focused')).toBe(true)
    for (let index = 0; index < 3; index++) {
      keyboardTarget.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }))
      await nextTick()
    }
    expect(list.scrollTop).toBe(0)
    const wheel = new WheelEvent('wheel', { deltaY: 40, bubbles: true, cancelable: true })
    list.dispatchEvent(wheel)
    expect(wheel.defaultPrevented).toBe(false)
    const touch = new Event('touchmove', { bubbles: true, cancelable: true })
    list.dispatchEvent(touch)
    expect(touch.defaultPrevented).toBe(false)
    keyboardTarget.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await nextTick()
    expect(wrapper.emitted('update:modelValue')).toEqual([[0]])
  })

  it.each([
    { count: 10, searchable: 'auto' as const, remote: false, visible: false },
    { count: 11, searchable: 'auto' as const, remote: false, visible: true },
    { count: 0, searchable: true, remote: false, visible: true },
    { count: 11, searchable: false, remote: false, visible: false },
    { count: 0, searchable: 'auto' as const, remote: true, visible: true },
    { count: 0, searchable: false, remote: true, visible: true }
  ])('search visibility: $count options, searchable=$searchable, remote=$remote', async ({ count, searchable, remote, visible }) => {
    const wrapper = mountSelect()
    await wrapper.setProps({
      options: Array.from({ length: count }, (_, index) => ({ value: index, label: `Option ${index}` })),
      searchable,
      remote
    })
    await wrapper.get('button').trigger('click')
    await nextTick()

    expect(document.body.querySelector('.select-search-input') !== null).toBe(visible)
  })

  it('updates automatic search visibility when options cross the threshold', async () => {
    const wrapper = mountSelect()
    const options = Array.from({ length: 11 }, (_, index) => ({ value: index, label: `Option ${index}` }))
    await wrapper.setProps({ options: options.slice(0, 10) })
    await wrapper.get('button').trigger('click')
    expect(document.body.querySelector('.select-search-input')).toBeNull()

    await wrapper.setProps({ options })
    expect(document.body.querySelector('.select-search-input')).not.toBeNull()

    await wrapper.setProps({ options: options.slice(0, 10) })
    expect(document.body.querySelector('.select-search-input')).toBeNull()
  })

  it('positions the teleported dropdown at the trigger left edge instead of the container edge', async () => {
    installLayoutMocks({
      containerRect: { left: 0, top: 100, width: 640, height: 80 },
      triggerRect: { left: 320, top: 120, width: 180, height: 40 },
      dropdownWidth: 180
    })
    const wrapper = mountSelect()

    await wrapper.get('button').trigger('click')
    await nextTick()
    await nextTick()

    const dropdown = document.body.querySelector('.select-dropdown-portal') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.style.position).toBe('fixed')
    expect(dropdown?.style.left).toBe('320px')
    expect(dropdown?.style.minWidth).toBe('200px')
    expect(dropdown?.style.maxWidth).toBe('696px')
  })

  it('closes when another control inside a click-stopping dialog is clicked', async () => {
    installLayoutMocks({
      containerRect: { left: 320, top: 120, width: 180, height: 40 },
      triggerRect: { left: 320, top: 120, width: 180, height: 40 },
      dropdownWidth: 180
    })
    const wrapper = mount({
      components: { Select },
      data: () => ({ value: null as string | null }),
      template: `
        <div class="dialog-content" @click.stop>
          <Select v-model="value" :options="[
            { value: 'a', label: 'Option A' },
            { value: 'b', label: 'Option B' }
          ]" />
          <button type="button" class="sibling-action">Other action</button>
        </div>
      `
    }, {
      attachTo: document.body,
      global: {
        stubs: {
          Icon: true
        }
      }
    })
    mountedWrappers.push(wrapper)

    await wrapper.get('.select-trigger').trigger('click')
    await nextTick()
    await nextTick()
    expect(document.body.querySelector('.select-dropdown-portal')).not.toBeNull()

    await wrapper.get('.sibling-action').trigger('click')
    await nextTick()

    expect(wrapper.get('.select-trigger').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('.select-trigger').classes()).not.toContain('select-trigger-open')
  })

  it('preserves the upstream 200px minimum width when space is available', async () => {
    setViewport(1024, 768)
    installLayoutMocks({
      containerRect: { left: 20, top: 20, width: 80, height: 40 },
      triggerRect: { left: 20, top: 20, width: 80, height: 40 },
      dropdownWidth: 200
    })
    const wrapper = mountSelect()

    await wrapper.get('button').trigger('click')
    await nextTick()
    await nextTick()

    const dropdown = document.body.querySelector('.select-dropdown-portal') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.style.left).toBe('20px')
    expect(dropdown?.style.minWidth).toBe('200px')
    expect(dropdown?.style.maxWidth).toBe('996px')
  })

  it('shrinks the upstream minimum width to fit near the right viewport edge', async () => {
    setViewport(320, 768)
    installLayoutMocks({
      containerRect: { left: 220, top: 20, width: 80, height: 40 },
      triggerRect: { left: 220, top: 20, width: 80, height: 40 },
      dropdownWidth: 200
    })
    const wrapper = mountSelect()

    await wrapper.get('button').trigger('click')
    await nextTick()
    await nextTick()

    const dropdown = document.body.querySelector('.select-dropdown-portal') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.style.left).toBe('220px')
    expect(dropdown?.style.minWidth).toBe('92px')
    expect(dropdown?.style.maxWidth).toBe('92px')
  })

  it('clamps a trigger left of the viewport to the upstream safe padding', async () => {
    setViewport(320, 768)
    installLayoutMocks({
      containerRect: { left: -20, top: 20, width: 80, height: 40 },
      triggerRect: { left: -20, top: 20, width: 80, height: 40 },
      dropdownWidth: 200
    })
    const wrapper = mountSelect()

    await wrapper.get('button').trigger('click')
    await nextTick()
    await nextTick()

    const dropdown = document.body.querySelector('.select-dropdown-portal') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.style.left).toBe('8px')
    expect(dropdown?.style.minWidth).toBe('200px')
    expect(dropdown?.style.maxWidth).toBe('304px')
  })

  it('clamps an offscreen-right trigger to the upstream viewport boundary', async () => {
    setViewport(320, 768)
    installLayoutMocks({
      containerRect: { left: 400, top: 20, width: 80, height: 40 },
      triggerRect: { left: 400, top: 20, width: 80, height: 40 },
      dropdownWidth: 200
    })
    const wrapper = mountSelect()

    await wrapper.get('button').trigger('click')
    await nextTick()
    await nextTick()

    const dropdown = document.body.querySelector('.select-dropdown-portal') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.style.left).toBe('312px')
    expect(dropdown?.style.minWidth).toBe('0px')
    expect(dropdown?.style.maxWidth).toBe('0px')
  })

  it('can match the dropdown width to the trigger instead of expanding to content', async () => {
    installLayoutMocks({
      containerRect: { left: 48, top: 120, width: 160, height: 40 },
      triggerRect: { left: 48, top: 120, width: 160, height: 40 },
      dropdownWidth: 320
    })
    const wrapper = mount(Select, {
      attachTo: document.body,
      props: {
        modelValue: null,
        dropdownMatchTrigger: true,
        options: [
          { value: 'all', label: 'All virtual groups with a long label' },
          { value: 'general', label: 'General' }
        ]
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })
    mountedWrappers.push(wrapper)

    await wrapper.get('button').trigger('click')
    await nextTick()
    await nextTick()

    const dropdown = document.body.querySelector('.select-dropdown-portal') as HTMLElement | null
    expect(dropdown).not.toBeNull()
    expect(dropdown?.style.width).toBe('160px')
    expect(dropdown?.style.minWidth).toBe('160px')
    expect(dropdown?.style.maxWidth).toBe('160px')
  })
})

describe('Select remote search', () => {
  const mountRemoteSelect = (props: Record<string, unknown> = {}) => {
    const wrapper = mount(Select, {
      props: {
        modelValue: null,
        remote: true,
        options: [
          { value: 'alpha', label: 'Alpha account' },
          { value: 'beta', label: 'Beta account' },
        ],
        ...props,
      },
    })
    mountedWrappers.push(wrapper)
    return wrapper
  }

  const openDropdown = async () => {
    const dropdown = document.body.querySelector<HTMLElement>('.select-dropdown-portal')
    expect(dropdown).not.toBeNull()
    return dropdown as HTMLElement
  }

  const typeSearchQuery = async (query: string) => {
    const dropdown = await openDropdown()
    const input = dropdown.querySelector<HTMLInputElement>('.select-search-input')
    expect(input).not.toBeNull()
    input!.value = query
    input!.dispatchEvent(new Event('input'))
    await nextTick()
  }

  it('emits debounced search events and skips local filtering in remote mode', async () => {
    vi.useFakeTimers()
    const wrapper = mountRemoteSelect()
    await wrapper.get('button').trigger('click')
    await nextTick()

    await typeSearchQuery('zzz')

    // 防抖窗口内不触发。
    expect(wrapper.emitted('search')).toBeUndefined()
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('search')).toEqual([['zzz']])
    // 远程模式不做本地过滤：无命中的 query 下选项仍完整展示（由父组件更新 options）。
    const dropdown = await openDropdown()
    const labels = [...dropdown.querySelectorAll('.select-option-label')].map((el) => el.textContent)
    expect(labels).toContain('Alpha account')
    expect(labels).toContain('Beta account')
  })

  it('does not emit search when the dropdown closes and the query resets', async () => {
    vi.useFakeTimers()
    const wrapper = mountRemoteSelect()
    await wrapper.get('button').trigger('click')
    await nextTick()

    await typeSearchQuery('hidden')

    // 关闭下拉：排队中的防抖定时器应被取消，也不应因 query 重置而尾随 emit。
    await wrapper.get('button').trigger('click')
    await nextTick()
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('search')).toBeUndefined()
  })

  it('shows the loading text instead of empty text while loading with no options', async () => {
    const wrapper = mountRemoteSelect({ options: [], loading: true })
    await wrapper.get('button').trigger('click')
    await nextTick()

    const dropdown = await openDropdown()
    expect(dropdown.querySelector('.select-empty')?.textContent).toContain('common.loading')
  })

  it('keeps local filtering and emits nothing when remote is not set', async () => {
    vi.useFakeTimers()
    const wrapper = mount(Select, {
      props: {
        modelValue: null,
        searchable: true,
        options: [
          { value: 'alpha', label: 'Alpha account' },
          { value: 'beta', label: 'Beta account' },
        ],
      },
    })
    mountedWrappers.push(wrapper)
    await wrapper.get('button').trigger('click')
    await nextTick()

    await typeSearchQuery('alpha')
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('search')).toBeUndefined()
    const dropdown = await openDropdown()
    const labels = [...dropdown.querySelectorAll('.select-option-label')].map((el) => el.textContent)
    expect(labels).toEqual(['Alpha account'])
  })
})
