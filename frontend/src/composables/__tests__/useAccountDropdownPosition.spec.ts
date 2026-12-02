import { mount } from '@vue/test-utils'
import { defineComponent, nextTick, ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useAccountDropdownPosition } from '../useAccountDropdownPosition'

const Harness = defineComponent({
  props: { width: { type: Number, default: 192 }, content: Boolean, minWidthFromAnchor: Boolean },
  setup(props) {
    const open = ref(false)
    const anchor = ref<HTMLElement | null>(null)
    const menu = ref<HTMLElement | null>(null)
    const style = useAccountDropdownPosition(open, anchor, props.content ? { mode: 'content', menu, minWidthFromAnchor: props.minWidthFromAnchor } : props.width, 320)
    return { open, anchor, menu, style }
  },
  template: '<div><button ref="anchor" @click="open = !open">Open</button><div v-if="open" ref="menu" :style="style" data-test="menu" /></div>'
})

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

describe('account dropdown viewport positioning', () => {
  it.each([false, true])('applies optional anchor minimum before measuring (enabled=%s)', async enabled => {
    const viewport = Object.assign(new EventTarget(), { width: 390, height: 800, offsetLeft: 0, offsetTop: 0 })
    vi.stubGlobal('visualViewport', viewport)
    const anchorRect = { top: 80, bottom: 112, right: 370, width: 240 }
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.test !== 'menu') return anchorRect as DOMRect
      expect(this.style.minWidth).toBe(enabled ? `${Math.min(anchorRect.width, viewport.width - 16)}px` : '')
      return { width: Math.max(120, parseFloat(this.style.minWidth) || 0) } as DOMRect
    })
    const wrapper = mount(Harness, { props: { content: true, minWidthFromAnchor: enabled } })
    try {
      await wrapper.get('button').trigger('click')
      const style = () => (wrapper.get('[data-test="menu"]').element as HTMLElement).style
      expect(style().left).toBe(enabled ? '130px' : '250px')
      anchorRect.width = 280
      window.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(style().left).toBe(enabled ? '90px' : '250px')
      viewport.width = 180
      viewport.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(style().minWidth).toBe(enabled ? '164px' : '')
      expect(style().maxWidth).toBe('164px')
      expect(parseFloat(style().left) + (enabled ? 164 : 120)).toBeLessThanOrEqual(172)
    } finally { wrapper.unmount() }
  })

  it('measures mounted content, tracks width changes and cleans up observers on close and unmount', async () => {
    vi.stubGlobal('innerHeight', 800)
    const viewport = Object.assign(new EventTarget(), { width: 320, height: 400, offsetLeft: 30, offsetTop: 100 })
    vi.stubGlobal('visualViewport', viewport)
    let contentWidth = 144
    const anchorRect = { top: 420, bottom: 452, right: 310 }
    const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.test === 'menu') {
        expect(this.style.width).toBe('max-content')
        expect(this.style.maxWidth).toBe(`${viewport.width - 16}px`)
        return { width: Math.min(contentWidth, parseFloat(this.style.maxWidth)) } as DOMRect
      }
      return anchorRect as DOMRect
    })
    let notify: () => void = () => {}
    const observe = vi.fn()
    const disconnect = vi.fn()
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { notify = callback }
      observe = observe
      disconnect = disconnect
    })
    const wrapper = mount(Harness, { props: { content: true } })
    try {
      await wrapper.get('button').trigger('click')
      const menuStyle = () => (wrapper.get('[data-test="menu"]').element as HTMLElement).style
      expect(observe).toHaveBeenCalledWith(wrapper.get('[data-test="menu"]').element)
      expect(menuStyle().width).toBe('max-content')
      expect(menuStyle().left).toBe('166px')
      expect(menuStyle().bottom).toBe('388px')
      contentWidth = 220
      notify()
      await nextTick()
      expect(menuStyle().left).toBe('90px')
      const stableStyle = wrapper.vm.style
      notify()
      await nextTick()
      expect(wrapper.vm.style).toBe(stableStyle)
      contentWidth = 600
      viewport.width = 240
      viewport.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(menuStyle().maxWidth).toBe('224px')
      expect(menuStyle().left).toBe('38px')
      viewport.width = 390
      window.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(menuStyle().maxWidth).toBe('374px')
      expect(menuStyle().left).toBe('38px')
      contentWidth = 140
      anchorRect.top = 120; anchorRect.bottom = 152; anchorRect.right = 250
      viewport.offsetLeft = 50
      viewport.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(menuStyle().left).toBe('110px')
      expect(menuStyle().top).toBe('160px')
      anchorRect.right = 200
      window.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(menuStyle().left).toBe('60px')
      const disconnects = disconnect.mock.calls.length
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await nextTick()
      expect(wrapper.find('[data-test="menu"]').exists()).toBe(false)
      expect(disconnect.mock.calls.length).toBeGreaterThan(disconnects)
      await wrapper.get('button').trigger('click')
      expect(observe).toHaveBeenCalledTimes(2)
    } finally { wrapper.unmount() }
    expect(disconnect).toHaveBeenCalled()
    measure.mockClear()
    notify()
    viewport.dispatchEvent(new Event('resize'))
    window.dispatchEvent(new Event('scroll'))
    expect(measure).not.toHaveBeenCalled()
  })

  it.each([-80, 900])('clamps a vertically offscreen anchor at %i', async top => {
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 800)
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ top, bottom: top + 32, right: 300 } as DOMRect)
    const wrapper = mount(Harness)
    try {
      await wrapper.get('button').trigger('click')
      const style = (wrapper.get('[data-test="menu"]').element as HTMLElement).style
      expect(top < 0 ? style.top : style.bottom).toBe('8px')
      expect(style.maxHeight).toBe('320px')
    } finally { wrapper.unmount() }
  })

  it('tracks visual viewport size and offsets, then removes its event listeners', async () => {
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 800)
    const viewport = Object.assign(new EventTarget(), { width: 240, height: 300, offsetLeft: 50, offsetTop: 100 })
    vi.stubGlobal('visualViewport', viewport)
    const add = vi.spyOn(viewport, 'addEventListener')
    const remove = vi.spyOn(viewport, 'removeEventListener')
    const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ top: 120, bottom: 152, right: 100 } as DOMRect)
    const wrapper = mount(Harness, { props: { width: 256 } })
    try {
      await wrapper.get('button').trigger('click')
      const style = () => (wrapper.get('[data-test="menu"]').element as HTMLElement).style
      expect(style().left).toBe('58px')
      expect(style().top).toBe('160px')
      expect(style().width).toBe('224px')
      expect(style().maxWidth).toBe('224px')
      expect(style().maxHeight).toBe('210px')
      viewport.width = 180; viewport.height = 180
      viewport.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(style().width).toBe('164px')
      expect(style().maxHeight).toBe('112px')
      viewport.offsetLeft = 80; viewport.offsetTop = 200
      viewport.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(style().left).toBe('88px')
      expect(style().top).toBe('208px')
      expect(style().maxHeight).toBe('125px')
      measure.mockReturnValue({ top: 900, bottom: 932, right: 300 } as DOMRect)
      viewport.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(style().top).toBe('auto')
      // Bottom is expressed against the layout viewport, not the visible one.
      expect(style().bottom).toBe('428px')
      expect(style().maxHeight).toBe('125px')
    } finally { wrapper.unmount() }
    for (const event of ['resize', 'scroll']) {
      const listener = add.mock.calls.find(([name]) => name === event)?.[1]
      expect(listener).toBeTypeOf('function')
      expect(remove).toHaveBeenCalledWith(event, listener)
    }
    measure.mockClear()
    viewport.dispatchEvent(new Event('resize'))
    viewport.dispatchEvent(new Event('scroll'))
    window.dispatchEvent(new Event('resize'))
    window.dispatchEvent(new Event('scroll'))
    expect(measure).not.toHaveBeenCalled()
  })

  it.each([320, 375, 390, 1280].flatMap(viewport => [192, 256].flatMap(width => [40, viewport - 8].map(right => ({ viewport, width, right })))))('keeps $width px menu within $viewport px at anchor right $right', async ({ viewport, width, right }) => {
    vi.stubGlobal('innerWidth', viewport)
    vi.stubGlobal('innerHeight', 800)
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ top: 80, bottom: 112, right } as DOMRect)
    const wrapper = mount(Harness, { props: { width } })
    try {
      await wrapper.get('button').trigger('click')
      const style = (wrapper.get('[data-test="menu"]').element as HTMLElement).style
      expect(parseFloat(style.left)).toBe(Math.max(8, right - width))
      expect(parseFloat(style.left)).toBeGreaterThanOrEqual(8)
      expect(parseFloat(style.left) + parseFloat(style.width)).toBeLessThanOrEqual(viewport - 8)
      expect(style.width).toBe(`${width}px`)
      expect(style.maxWidth).toBe(`${viewport - 16}px`)
      expect(style.top).toBe('120px')
      expect(style.maxHeight).toBe('320px')
    } finally { wrapper.unmount() }
  })

  it('shrinks in narrow viewports, flips upward, repositions on scroll/resize and closes on Escape', async () => {
    vi.stubGlobal('innerWidth', 240)
    vi.stubGlobal('innerHeight', 400)
    const rect = { top: 340, bottom: 372, right: 230 }
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(() => rect as DOMRect)
    const wrapper = mount(Harness, { props: { width: 256 } })
    try {
      await wrapper.get('button').trigger('click')
      const menuStyle = () => (wrapper.get('[data-test="menu"]').element as HTMLElement).style
      expect(menuStyle().width).toBe('224px')
      expect(menuStyle().left).toBe('8px')
      expect(menuStyle().bottom).toBe('68px')
      expect(menuStyle().maxHeight).toBe('280px')
      rect.top = 20; rect.bottom = 52
      window.dispatchEvent(new Event('scroll'))
      await nextTick()
      expect(menuStyle().top).toBe('60px')
      vi.stubGlobal('innerWidth', 390)
      window.dispatchEvent(new Event('resize'))
      await nextTick()
      expect(menuStyle().width).toBe('256px')
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await nextTick()
      expect(wrapper.find('[data-test="menu"]').exists()).toBe(false)
    } finally { wrapper.unmount() }
  })
})
