import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import AccountImageStage from '../AccountImageStage.vue'
import { createImageViewport } from '@/composables/useImageViewport'

vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))
const wrappers: ReturnType<typeof mount>[] = []
function stage(view = createImageViewport()) {
  const wrapper = mount(AccountImageStage, { attachTo: document.body, props: { src: 'image.png', alt: 'Preview', view } })
  wrappers.push(wrapper)
  const surface = wrapper.get('[data-testid="inline-image-stage"]')
  vi.spyOn(surface.element, 'getBoundingClientRect').mockReturnValue({ width: 400, height: 400, left: 0, top: 0 } as DOMRect)
  const element = surface.element as HTMLElement
  element.setPointerCapture = vi.fn()
  element.hasPointerCapture = vi.fn(() => true)
  element.releasePointerCapture = vi.fn()
  return { wrapper, surface, element, view }
}
afterEach(() => { wrappers.forEach(wrapper => wrapper.unmount()); wrappers.length = 0; vi.restoreAllMocks() })

describe('AccountImageStage', () => {
  it('zooms only its stage without locking body or intercepting surrounding wheel events', async () => {
    document.body.style.overflow = 'auto'
    const { wrapper, surface } = stage()
    const backgroundWheel = vi.fn()
    document.addEventListener('wheel', backgroundWheel)
    try {
      const wheel = new WheelEvent('wheel', { deltaY: -200, clientX: 200, clientY: 200, cancelable: true, bubbles: true })
      surface.element.dispatchEvent(wheel)
      await wrapper.vm.$nextTick()
      expect(wheel.defaultPrevented).toBe(true)
      expect(backgroundWheel).not.toHaveBeenCalled()
      expect(wrapper.get('img').attributes('style')).not.toContain('scale(1)')
      expect(wrapper.get('img').attributes('draggable')).toBe('false')
      const outsideWheel = new WheelEvent('wheel', { deltaY: 200, cancelable: true, bubbles: true })
      wrapper.element.dispatchEvent(outsideWheel)
      expect(outsideWheel.defaultPrevented).toBe(false)
      expect(backgroundWheel).toHaveBeenCalledTimes(1)
      expect(document.body.style.overflow).toBe('auto')
      await wrapper.get('[data-testid="inline-image-reset"]').trigger('click')
      expect(wrapper.get('img').attributes('style')).toContain('translate(0%, 0%) scale(1)')
      expect(wrapper.emitted('open')).toBeUndefined()
    } finally {
      document.removeEventListener('wheel', backgroundWheel)
      document.body.style.removeProperty('overflow')
    }
  })
  it('shares late paired transforms while separate viewports remain independent', async () => {
    const first = stage()
    first.surface.element.dispatchEvent(new WheelEvent('wheel', { deltaY: -200, clientX: 200, clientY: 200 }))
    await first.wrapper.vm.$nextTick()
    const counterpart = stage(first.view)
    const otherPair = stage()
    expect(first.wrapper.get('img').attributes('style')).toBe(counterpart.wrapper.get('img').attributes('style'))
    await counterpart.surface.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
    await counterpart.surface.trigger('pointermove', { pointerId: 1, clientX: 240, clientY: 220 })
    expect(first.wrapper.get('img').attributes('style')).toBe(counterpart.wrapper.get('img').attributes('style'))
    expect(otherPair.wrapper.get('img').attributes('style')).toContain('translate(0%, 0%) scale(1)')
    await counterpart.wrapper.get('[data-testid="inline-image-reset"]').trigger('click')
    expect(first.view).toEqual({ scale: 1, x: 0, y: 0 })
  })
  it('opens after a click but not after a captured drag, including its lost-capture event', async () => {
    const { wrapper, surface, element } = stage()
    await surface.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
    expect(element.setPointerCapture).toHaveBeenCalledWith(1)
    await surface.trigger('pointermove', { pointerId: 1, clientX: 240, clientY: 220 })
    expect(wrapper.get('img').attributes('style')).toContain('translate(10%, 5%)')
    await surface.trigger('pointerup', { pointerId: 1, clientX: 240, clientY: 220 })
    await surface.trigger('lostpointercapture', { pointerId: 1 })
    expect(element.releasePointerCapture).toHaveBeenCalledWith(1)
    await surface.trigger('click')
    expect(wrapper.emitted('open')).toBeUndefined()
    await surface.trigger('pointerdown', { button: 0, pointerId: 2, clientX: 200, clientY: 200 })
    await surface.trigger('pointerup', { pointerId: 2, clientX: 200, clientY: 200 })
    await surface.trigger('lostpointercapture', { pointerId: 2 })
    await surface.trigger('click')
    expect(wrapper.emitted('open')).toHaveLength(1)
  })
  it.each(['pointercancel', 'lostpointercapture'])('stops on %s and ignores other pointers', async event => {
    const { wrapper, surface, view } = stage()
    await surface.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
    await surface.trigger('pointerup', { pointerId: 2 })
    await surface.trigger('pointermove', { pointerId: 2, clientX: 300, clientY: 300 })
    expect(view.x).toBe(0)
    await surface.trigger(event, { pointerId: 1 })
    await surface.trigger('pointermove', { pointerId: 1, clientX: 300, clientY: 300 })
    await surface.trigger('click')
    expect(view.x).toBe(0)
    expect(wrapper.emitted('open')).toBeUndefined()
    await surface.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('open')).toHaveLength(1)
  })
  it('bounds dragging and zoom, resets at minimum zoom, and releases capture on unmount', async () => {
    const { wrapper, surface, element, view } = stage()
    await surface.trigger('wheel', { deltaY: -1000000 })
    expect(view.scale).toBe(8)
    await surface.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
    await surface.trigger('pointermove', { pointerId: 1, clientX: 100000, clientY: -100000 })
    expect(view.x).toBe(4)
    expect(view.y).toBe(-4)
    await surface.trigger('wheel', { deltaY: 1000000 })
    expect(view).toEqual({ scale: 1, x: 0, y: 0 })
    wrapper.unmount()
    wrappers.length = 0
    expect(element.releasePointerCapture).toHaveBeenCalledWith(1)
  })
})
