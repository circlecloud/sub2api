import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'

enableAutoUnmount(afterEach)

const originalScrollXDescriptor = Object.getOwnPropertyDescriptor(window, 'scrollX')
const originalScrollYDescriptor = Object.getOwnPropertyDescriptor(window, 'scrollY')
const originalInnerWidthDescriptor = Object.getOwnPropertyDescriptor(window, 'innerWidth')
const originalInnerHeightDescriptor = Object.getOwnPropertyDescriptor(window, 'innerHeight')

function restoreWindowDescriptor(property: 'scrollX' | 'scrollY' | 'innerWidth' | 'innerHeight', descriptor?: PropertyDescriptor) {
  if (descriptor) {
    Object.defineProperty(window, property, descriptor)
    return
  }
  delete (window as any)[property]
}

function rect(overrides: Partial<DOMRect> = {}): DOMRect {
  const left = overrides.left ?? overrides.x ?? 80
  const top = overrides.top ?? overrides.y ?? 150
  const width = overrides.width ?? 60
  const height = overrides.height ?? 16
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
    ...overrides,
  } as DOMRect
}

function getTooltipElement(): HTMLDivElement {
  const tooltip = document.body.querySelector('[role="tooltip"]')
  if (!(tooltip instanceof HTMLDivElement)) {
    throw new Error('tooltip element not found')
  }
  return tooltip
}

describe('HelpTooltip', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
    restoreWindowDescriptor('scrollX', originalScrollXDescriptor)
    restoreWindowDescriptor('scrollY', originalScrollYDescriptor)
    restoreWindowDescriptor('innerWidth', originalInnerWidthDescriptor)
    restoreWindowDescriptor('innerHeight', originalInnerHeightDescriptor)
  })

  it('tracks visual viewport resize and pan, and removes both listeners on unmount', async () => {
    const viewport = Object.assign(new EventTarget(), {
      offsetLeft: 50, offsetTop: 100, width: 240, height: 300,
    })
    vi.stubGlobal('visualViewport', viewport)
    const addListener = vi.spyOn(viewport, 'addEventListener')
    const removeListener = vi.spyOn(viewport, 'removeEventListener')
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'Long diagnostic details', trigger: 'both', constrainToViewport: true },
    })
    const trigger = wrapper.get('.group')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(rect({ left: 60, top: 150, width: 20, height: 20 }))
    const tooltip = getTooltipElement()
    Object.defineProperties(tooltip, {
      offsetWidth: { configurable: true, get: () => Number.parseFloat(tooltip.style.maxWidth) },
      offsetHeight: { configurable: true, value: 900 },
      clientHeight: { configurable: true, value: 900 },
      scrollHeight: { configurable: true, value: 900 },
    })
    await trigger.trigger('click')
    await nextTick()
    expect(tooltip.style.maxWidth).toBe('224px')
    expect(tooltip.style.left).toBe('170px')
    expect(tooltip.style.top).toBe('178px')
    expect(tooltip.style.maxHeight).toBe('214px')
    expect(tooltip.style.overflowY).toBe('auto')

    viewport.offsetLeft = 80
    viewport.offsetTop = 120
    viewport.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(tooltip.style.left).toBe('200px')
    expect(tooltip.style.maxHeight).toBe('234px')

    viewport.width = 200
    viewport.height = 220
    viewport.dispatchEvent(new Event('resize'))
    await nextTick()
    expect(tooltip.style.maxWidth).toBe('184px')
    expect(tooltip.style.left).toBe('180px')
    expect(tooltip.style.maxHeight).toBe('154px')

    const resizeListener = addListener.mock.calls.find(([event]) => event === 'resize')![1]
    const scrollListener = addListener.mock.calls.find(([event]) => event === 'scroll')![1]
    wrapper.unmount()
    expect(removeListener).toHaveBeenCalledWith('resize', resizeListener)
    expect(removeListener).toHaveBeenCalledWith('scroll', scrollListener)
  })

  it('keeps the existing hover interaction by default', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'hover details',
      },
    })

    const trigger = wrapper.get('.group')
    const tooltip = getTooltipElement()

    expect(tooltip.style.display).toBe('none')
    expect(tooltip.hasAttribute('tabindex')).toBe(false)
    expect(wrapper.emitted('visibility-change')).toBeUndefined()

    await trigger.trigger('mouseenter')
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')
    expect(wrapper.emitted('visibility-change')).toEqual([[true]])
    await trigger.trigger('mouseenter')
    expect(wrapper.emitted('visibility-change')).toEqual([[true]])

    await trigger.trigger('mouseleave')
    await nextTick()
    expect(tooltip.style.display).toBe('none')
    expect(wrapper.emitted('visibility-change')).toEqual([[true], [false]])
  })

  it('keeps a hover tooltip open while the pointer moves between the trigger and the tooltip', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'copyable details',
      },
    })

    const trigger = wrapper.get('.group')
    const tooltip = getTooltipElement()

    await trigger.trigger('mouseenter')
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')

    await trigger.trigger('mouseleave', { relatedTarget: tooltip })
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')

    tooltip.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: trigger.element }))
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')

    tooltip.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: null }))
    await nextTick()
    expect(tooltip.style.display).toBe('none')
  })

  const mountBoth = () => mount(HelpTooltip, {
    attachTo: document.body,
    props: { trigger: 'both', content: 'Help details' },
    slots: {
      trigger: '<template #trigger="{ toggle }"><button @click.stop="toggle">Help</button></template>',
    },
  })

  it('keeps focused both-trigger help open after mouseleave and closes on blur', async () => {
    const wrapper = mountBoth()
    const button = wrapper.get('button').element as HTMLButtonElement
    const tooltip = getTooltipElement()
    button.focus()
    await nextTick()
    await wrapper.trigger('mouseenter')
    await wrapper.trigger('mouseleave')
    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.getAttribute('role')).toBe('tooltip')
    expect(tooltip.hasAttribute('tabindex')).toBe(false)
    button.blur()
    await nextTick()
    expect(tooltip.style.display).toBe('none')
    wrapper.unmount()
  })

  it('keeps pinned both-trigger help open after mouseleave and closes on outside click', async () => {
    const wrapper = mountBoth()
    const tooltip = getTooltipElement()
    await wrapper.trigger('mouseenter')
    await wrapper.get('button').trigger('click')
    expect(document.activeElement).not.toBe(wrapper.get('button').element)
    await wrapper.trigger('mouseleave')
    expect(tooltip.style.display).not.toBe('none')
    document.body.click()
    await nextTick()
    expect(tooltip.style.display).toBe('none')
    wrapper.unmount()
  })

  it('closes unpinned both-trigger help after pure hover leaves', async () => {
    const wrapper = mountBoth()
    const tooltip = getTooltipElement()
    await wrapper.trigger('mouseenter')
    expect(tooltip.style.display).not.toBe('none')
    await wrapper.trigger('mouseleave')
    expect(tooltip.style.display).toBe('none')
    wrapper.unmount()
  })

  it('keeps touch, focus and click behavior for existing both triggers', async () => {
    const wrapper = mount(HelpTooltip, { attachTo: document.body, props: { trigger: 'both' } })
    await wrapper.trigger('touchstart')
    await wrapper.trigger('focusin')
    expect(getTooltipElement().style.display).not.toBe('none')
    await wrapper.trigger('focusout')
    await wrapper.trigger('click')
    expect(getTooltipElement().style.display).not.toBe('none')
    wrapper.unmount()
  })

  const mountInteractive = () => mount(HelpTooltip, {
    attachTo: document.body,
    props: { trigger: 'both', interactive: true },
    slots: {
      trigger: '<template #trigger="{ expanded, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" :aria-expanded="expanded" :aria-controls="tooltipId" @click.stop="toggle">Summary</button></template>',
      default: '<template #default="{ close }"><button @click="close">View details</button></template>',
    },
  })

  it.each(['pointerdown', 'touchstart'])('opens a pinned touch popover after %s and dismisses on second tap or outside click', async event => {
    const wrapper = mountInteractive()
    const button = wrapper.get('button')
    const panel = document.querySelector<HTMLDivElement>('[role="dialog"]')!
    await button.trigger(event, { pointerType: 'touch' })
    await button.trigger('focusin')
    await wrapper.trigger('mouseenter')
    expect(panel.style.display).toBe('none')
    await button.trigger('click')
    expect(panel.style.display).not.toBe('none')
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(panel.getAttribute('aria-labelledby')).toBe(button.attributes('id'))
    await wrapper.trigger('mouseleave')
    expect(panel.style.display).not.toBe('none')
    await button.trigger('click')
    expect(panel.style.display).toBe('none')
    await button.trigger('focusin')
    await wrapper.trigger('mouseenter')
    expect(panel.style.display).toBe('none')
    await button.trigger('click')
    expect(panel.style.display).not.toBe('none')
    document.body.click()
    await nextTick()
    expect(panel.style.display).toBe('none')
    await wrapper.trigger('pointerenter', { pointerType: 'mouse' })
    await wrapper.trigger('mouseenter')
    expect(panel.style.display).not.toBe('none')
    wrapper.unmount()
  })

  it('lets keyboard focus enter the action panel and returns focus on Escape and action dismissal', async () => {
    const wrapper = mountInteractive()
    const button = wrapper.get('button')
    const panel = document.querySelector<HTMLDivElement>('[role="dialog"]')!
    const action = panel.querySelector('button')!
    button.element.focus()
    await nextTick()
    expect(panel.style.display).not.toBe('none')
    await button.trigger('keydown', { key: 'Tab' })
    expect(document.activeElement).toBe(action)
    expect(panel.style.display).not.toBe('none')
    action.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true }))
    await nextTick()
    expect(document.activeElement).toBe(button.element)
    await button.trigger('keydown', { key: 'Tab' })
    action.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(document.activeElement).toBe(button.element)
    expect(panel.style.display).toBe('none')
    await button.trigger('click')
    action.focus()
    action.click()
    await nextTick()
    expect(document.activeElement).toBe(button.element)
    expect(panel.style.display).toBe('none')
    wrapper.unmount()
  })

  it('keeps interactive plain text open through the full pointer and default focus-transfer sequence', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { trigger: 'both', interactive: true },
      slots: {
        trigger: '<template #trigger="{ expanded, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" :aria-expanded="expanded" :aria-controls="tooltipId" @click.stop="toggle">Reason</button></template>',
        default: '<span data-testid="plain-reason">Plain diagnostic text</span>',
      },
    })
    const button = wrapper.get('button').element as HTMLButtonElement
    button.focus()
    await nextTick()
    const panel = document.querySelector<HTMLDivElement>('[role="dialog"]')!
    const content = panel.querySelector<HTMLElement>('[data-testid="plain-reason"]')!
    const focusouts: Array<EventTarget | null> = []
    button.addEventListener('focusout', event => focusouts.push(event.relatedTarget))
    content.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0 }))
    content.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    // jsdom does not perform mousedown's native focus transfer. Match Chromium:
    // focus the containing focusable panel, or blur to the body if it cannot focus.
    if (panel.hasAttribute('tabindex')) panel.focus()
    else button.blur()
    await nextTick()
    expect(panel.style.display).not.toBe('none')
    expect(document.activeElement).toBe(panel)
    expect(focusouts).toEqual([panel])
    expect(panel.getAttribute('tabindex')).toBe('-1')
    content.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, button: 0 }))
    content.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, button: 0 }))
    content.click()
    await nextTick()
    expect(panel.style.display).not.toBe('none')
    panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(panel.style.display).toBe('none')
    expect(document.activeElement).toBe(button)
    button.click()
    await nextTick()
    panel.focus()
    const outside = document.createElement('button')
    document.body.append(outside)
    outside.focus()
    outside.click()
    await nextTick()
    expect(panel.style.display).toBe('none')
    expect(document.activeElement).toBe(outside)
    outside.remove()
    wrapper.unmount()
  })

  it('keeps a dismissed desktop panel closed across focus restoration and layout enter events', async () => {
    const wrapper = mountInteractive()
    const button = wrapper.get('button')
    const panel = document.querySelector<HTMLDivElement>('[role="dialog"]')!
    await wrapper.trigger('pointerenter', { pointerType: 'mouse' })
    await wrapper.trigger('mouseenter')
    button.element.focus()
    await nextTick()
    const action = panel.querySelector('button')!
    action.focus()
    action.click()
    await nextTick()
    expect(document.activeElement).toBe(button.element)
    await wrapper.trigger('pointerenter', { pointerType: 'mouse' })
    await wrapper.trigger('mouseenter')
    await button.trigger('focusin')
    await nextTick()
    expect(panel.style.display).toBe('none')
    expect(button.attributes('aria-expanded')).toBe('false')
    await wrapper.trigger('pointermove', { pointerType: 'mouse' })
    expect(panel.style.display).not.toBe('none')
    wrapper.unmount()
  })

  it('allows hovering across the gap into the interactive panel', async () => {
    vi.useFakeTimers()
    const wrapper = mountInteractive()
    const panel = document.querySelector<HTMLDivElement>('[role="dialog"]')!
    await wrapper.trigger('mouseenter')
    await wrapper.trigger('mouseleave')
    panel.dispatchEvent(new MouseEvent('mouseenter'))
    vi.advanceTimersByTime(200)
    await nextTick()
    expect(panel.style.display).not.toBe('none')
    panel.dispatchEvent(new MouseEvent('mouseleave'))
    vi.advanceTimersByTime(200)
    await nextTick()
    expect(panel.style.display).toBe('none')
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('allows a custom trigger container class without changing default behavior', async () => {
    const defaultWrapper = mount(HelpTooltip, { attachTo: document.body })
    expect(defaultWrapper.get('.group').classes()).toContain('ml-1')
    defaultWrapper.unmount()

    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { triggerClass: 'capacity-trigger' },
    })
    expect(wrapper.get('.group').classes()).toContain('capacity-trigger')
    expect(wrapper.get('.group').classes()).not.toContain('ml-1')
    wrapper.unmount()
  })

  it('preserves line breaks in hover content', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'Member #101\nAddress: proxy.example' },
    })
    const trigger = wrapper.get('.group')

    await trigger.trigger('mouseenter')
    await nextTick()

    const tooltip = getTooltipElement()
    const content = tooltip.querySelector('.whitespace-pre-line')
    expect(content).not.toBeNull()
    expect(content?.textContent).toContain('Member #101\nAddress: proxy.example')
    expect(tooltip.style.display).not.toBe('none')

    await trigger.trigger('mouseleave')
    await nextTick()
    wrapper.unmount()
  })

  it('positions the fixed teleported tooltip from viewport coordinates after scrolling', async () => {
    Object.defineProperty(window, 'scrollX', { configurable: true, value: 40 })
    Object.defineProperty(window, 'scrollY', { configurable: true, value: 250 })

    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'fixed details',
      },
    })

    const trigger = wrapper.get('.group')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(rect({
      left: 80,
      top: 150,
      width: 60,
      height: 16,
    }))

    await trigger.trigger('mouseenter')
    await nextTick()
    await nextTick()

    const tooltip = getTooltipElement()
    expect(tooltip.style.top).toBe('142px')
    expect(tooltip.style.left).toBe('110px')

    wrapper.unmount()
  })

  it('keeps centered tooltip within the mobile viewport near the right edge', async () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 320 })

    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'mobile details',
        widthClass: 'w-80',
      },
    })

    const trigger = wrapper.get('.group')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(rect({
      left: 300,
      top: 150,
      width: 16,
      height: 16,
    }))

    const tooltip = getTooltipElement()
    vi.spyOn(tooltip, 'getBoundingClientRect').mockReturnValue(rect({ left: 0, top: 0, width: 304, height: 80 }))

    await trigger.trigger('mouseenter')
    await nextTick()
    await nextTick()

    expect(tooltip.style.left).toBe('8px')

    wrapper.unmount()
  })

  it('keeps default tooltip placement inside the viewport without limiting content height', async () => {
    const wrapper = mount(HelpTooltip, { attachTo: document.body, props: { content: 'long details' } })
    const trigger = wrapper.get('.group')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(rect({ top: 20 }))
    const tooltip = getTooltipElement()
    vi.spyOn(tooltip, 'getBoundingClientRect').mockReturnValue(rect({ left: 0, top: 0, width: 200, height: 80 }))
    Object.defineProperty(tooltip, 'scrollHeight', { configurable: true, value: 1000 })
    await trigger.trigger('mouseenter'); await nextTick(); await nextTick()
    expect(wrapper.props('constrainToViewport')).toBe(false)
    expect(tooltip.style.top).toBe('44px')
    expect(tooltip.style.transform).toBe('')
    expect(tooltip.style.maxHeight).toBe('')
    expect(tooltip.querySelector('[data-testid="help-tooltip-arrow"]')?.classList).toContain('-top-1')
    wrapper.unmount()
  })

  it.each([
    { left: 0, top: 20, x: 178, y: 44, arrow: '-top-1' },
    { left: 380, top: 560, x: 212, y: 272, arrow: '-bottom-1' },
    { left: -60, top: -50, x: 178, y: 8, arrow: '-top-1' },
    { left: 450, top: 650, x: 212, y: 312, arrow: '-bottom-1' },
  ])('constrains rich content on all viewport edges at $left/$top', async ({ left, top, x, y, arrow }) => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
    const wrapper = mount(HelpTooltip, { attachTo: document.body, props: { constrainToViewport: true, trigger: 'both', widthClass: 'w-[340px]', content: 'long model summary' } })
    const trigger = wrapper.get('.group')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(rect({ left, top, width: 16 }))
    const tooltip = getTooltipElement()
    Object.defineProperty(tooltip, 'offsetWidth', { configurable: true, value: 340 })
    Object.defineProperty(tooltip, 'scrollHeight', { configurable: true, value: 280 })
    await trigger.trigger('focusin'); await nextTick(); await nextTick()
    expect(tooltip.style.left).toBe(`${x}px`)
    expect(tooltip.style.top).toBe(`${y}px`)
    expect(tooltip.style.transform).toBe('translateX(-50%)')
    expect(tooltip.style.display).not.toBe('none')
    expect(x - 170).toBeGreaterThanOrEqual(8)
    expect(x + 170).toBeLessThanOrEqual(382)
    expect(y).toBeGreaterThanOrEqual(8)
    expect(y + 280).toBeLessThanOrEqual(592)
    const tooltipArrow = tooltip.querySelector<HTMLElement>('[data-testid="help-tooltip-arrow"]')!
    expect(tooltipArrow.classList).toContain(arrow)
    expect(tooltipArrow.style.left).toBe(`${left + 8 - x + 170}px`)
    await trigger.trigger('focusout')
    expect(tooltip.style.display).toBe('none')
    wrapper.unmount()
  })

  it('limits tall content to available space and updates on scroll and resize', async () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
    const wrapper = mount(HelpTooltip, { attachTo: document.body, props: { constrainToViewport: true, content: 'tall summary' } })
    const trigger = wrapper.get('.group')
    const anchor = vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(rect({ top: 20, left: 0, width: 16 }))
    const tooltip = getTooltipElement()
    Object.defineProperty(tooltip, 'offsetWidth', { configurable: true, value: 340 })
    Object.defineProperty(tooltip, 'scrollHeight', { configurable: true, value: 1200 })
    await trigger.trigger('mouseenter'); await nextTick(); await nextTick()
    expect(tooltip.style.top).toBe('44px')
    expect(tooltip.style.maxHeight).toBe('548px')
    expect(tooltip.style.overflowY).toBe('auto')
    anchor.mockReturnValue(rect({ top: 560, left: 380, width: 16 }))
    window.dispatchEvent(new Event('scroll')); await nextTick()
    expect(tooltip.style.top).toBe('8px')
    expect(tooltip.style.left).toBe('212px')
    expect(tooltip.style.maxHeight).toBe('544px')
    expect(tooltip.querySelector('[data-testid="help-tooltip-arrow"]')?.classList).toContain('-bottom-1')
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 300 })
    anchor.mockReturnValue(rect({ top: 150, left: 0, width: 16 }))
    window.dispatchEvent(new Event('resize')); await nextTick()
    expect(tooltip.style.top).toBe('8px')
    expect(tooltip.style.maxHeight).toBe('134px')
    expect(tooltip.style.left).toBe('178px')
    wrapper.unmount()
  })

  it('provides light and dark theme classes for the body, arrow, and close button', () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { trigger: 'click', content: 'themed details' },
    })

    const tooltip = getTooltipElement()
    expect(tooltip.classList).toContain('border-gray-200')
    expect(tooltip.classList).toContain('bg-white')
    expect(tooltip.classList).toContain('text-gray-700')
    expect(tooltip.classList).toContain('dark:border-dark-700')
    expect(tooltip.classList).toContain('dark:bg-dark-800')
    expect(tooltip.classList).toContain('dark:text-gray-200')

    const arrow = tooltip.querySelector('[data-testid="help-tooltip-arrow"]')
    expect(arrow?.classList).toContain('border-gray-200')
    expect(arrow?.classList).toContain('bg-white')
    expect(arrow?.classList).toContain('dark:border-dark-700')
    expect(arrow?.classList).toContain('dark:bg-dark-800')

    const closeButton = tooltip.querySelector('button[aria-label="Close"]')
    expect(closeButton?.classList).toContain('text-gray-400')
    expect(closeButton?.classList).toContain('hover:bg-gray-100')
    expect(closeButton?.classList).toContain('hover:text-gray-700')
    expect(closeButton?.classList).toContain('dark:text-gray-400')
    expect(closeButton?.classList).toContain('dark:hover:bg-white/10')
    expect(closeButton?.classList).toContain('dark:hover:text-white')

    wrapper.unmount()
  })

  it('supports click details with interactive content and closes on outside click', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { trigger: 'click' },
      slots: {
        default: '<div class="select-text">click details</div><button type="button" data-testid="copy-details">copy</button>',
      },
    })

    const trigger = wrapper.get('.group')
    const tooltip = getTooltipElement()

    expect(tooltip.style.display).toBe('none')

    await trigger.trigger('click')
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.textContent).toContain('click details')
    expect(tooltip.querySelector('.whitespace-pre-line')).toBeInstanceOf(HTMLDivElement)

    const copyButton = tooltip.querySelector('[data-testid="copy-details"]')
    if (!(copyButton instanceof HTMLButtonElement)) {
      throw new Error('copy button not found')
    }
    copyButton.click()
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')

    const closeButton = tooltip.querySelector('button[aria-label="Close"]')
    if (!(closeButton instanceof HTMLButtonElement)) {
      throw new Error('close button not found')
    }
    closeButton.click()
    await nextTick()
    expect(tooltip.style.display).toBe('none')

    await trigger.trigger('click')
    await nextTick()
    expect(tooltip.style.display).not.toBe('none')

    document.body.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()
    expect(tooltip.style.display).toBe('none')
  })

  it.each([
    { scrollX: 120, scrollY: 0 },
    { scrollX: 0, scrollY: 240 },
    { scrollX: 120, scrollY: 240 },
  ])('uses viewport coordinates when opening with scroll ($scrollX, $scrollY)', async ({ scrollX, scrollY }) => {
    vi.stubGlobal('scrollX', scrollX)
    vi.stubGlobal('scrollY', scrollY)
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'positioned details' },
    })
    const trigger = wrapper.get('.group')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(new DOMRect(80, 160, 24, 24))

    await trigger.trigger('mouseenter')
    await nextTick()

    const tooltip = getTooltipElement()
    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.classList.contains('fixed')).toBe(true)
    expect(tooltip.style.left).toBe('92px')
    expect(tooltip.style.top).toBe('152px')
  })

  it('keeps the tooltip inside a narrow mobile viewport', async () => {
    vi.stubGlobal('innerWidth', 375)
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'edge details' },
    })
    const trigger = wrapper.get('.group')
    const tooltip = getTooltipElement()
    // 图标贴在视口左侧、靠近顶部：居中会向左溢出，上方也放不下
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue(new DOMRect(20, 40, 16, 16))
    vi.spyOn(tooltip, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 256, 80))

    await trigger.trigger('mouseenter')
    await nextTick()

    expect(tooltip.style.left).toBe('8px')
    expect(tooltip.style.top).toBe('64px')
    expect(tooltip.classList).toContain('before:bottom-full')
    const arrow = tooltip.querySelector<HTMLElement>('[data-testid="help-tooltip-arrow"]')!
    expect(arrow.classList).toContain('-top-1')
    expect(arrow.style.left).toBe('20px')
  })

  it.each(['window scroll', 'nested scroll', 'resize'] as const)(
    'recalculates viewport coordinates for an open tooltip on %s',
    async (change) => {
      const container = document.createElement('div')
      document.body.appendChild(container)
      const wrapper = mount(HelpTooltip, {
        attachTo: container,
        props: { content: 'moving details', trigger: 'click' },
      })
      const trigger = wrapper.get('.group')
      const getBoundingClientRect = vi.spyOn(trigger.element, 'getBoundingClientRect')
        .mockReturnValue(new DOMRect(80, 160, 24, 24))

      await trigger.trigger('click')
      await nextTick()

      const tooltip = getTooltipElement()
      expect(tooltip.style.left).toBe('92px')
      expect(tooltip.style.top).toBe('152px')

      vi.stubGlobal('scrollX', 120)
      vi.stubGlobal('scrollY', 240)
      getBoundingClientRect.mockReturnValue(new DOMRect(40, 100, 32, 24))

      if (change === 'nested scroll') {
        container.dispatchEvent(new Event('scroll', { bubbles: false }))
      } else {
        window.dispatchEvent(new Event(change === 'resize' ? 'resize' : 'scroll'))
      }
      await nextTick()

      expect(tooltip.style.display).not.toBe('none')
      expect(getBoundingClientRect).toHaveBeenCalledTimes(2)
      expect(tooltip.style.left).toBe('56px')
      expect(tooltip.style.top).toBe('92px')
    },
  )
})
