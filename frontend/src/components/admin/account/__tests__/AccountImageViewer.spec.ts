import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import AccountImageViewer from '../AccountImageViewer.vue'
import type { PreviewMedia } from '@/utils/imagePreview'

vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))
const images: PreviewMedia[] = [
  { url: 'original.png', imageRole: 'original', imagePairId: 'a', dimensions: '1024x1024', byteSize: 102400 },
  { url: 'upscaled.png', imageRole: 'upscaled', imagePairId: 'a', dimensions: '4096x4096', byteSize: 2778726 }
]
const wrappers: ReturnType<typeof mount>[] = []
function viewer(input = images) {
  const wrapper = mount(AccountImageViewer, { attachTo: document.body, props: { images: input }, global: { stubs: { teleport: true } } })
  wrappers.push(wrapper)
  for (const stage of wrapper.findAll('[data-testid="image-viewer-stage"]')) {
    vi.spyOn(stage.element, 'getBoundingClientRect').mockReturnValue({ width: 400, height: 400, left: 0, top: 0 } as DOMRect)
  }
  return wrapper
}
afterEach(() => { wrappers.forEach(wrapper => wrapper.unmount()); wrappers.length = 0; vi.restoreAllMocks() })

describe('AccountImageViewer', () => {
  it('shows format, dimensions and formatted actual file sizes', () => {
    const wrapper = viewer()
    expect(wrapper.text()).toContain('1024x1024')
    expect(wrapper.text()).toContain('4096x4096')
    expect(wrapper.text()).toContain('100 KB')
    expect(wrapper.text()).toContain('2.65 MB')
  })
  it.each([0, 1, 2])('synchronizes wheel zoom in deltaMode %s and clamps scale', async deltaMode => {
    const wrapper = viewer()
    const stage = wrapper.get('[data-testid="image-viewer-stage"]')
    stage.element.dispatchEvent(new WheelEvent('wheel', { deltaY: -10, deltaMode, clientX: 200, clientY: 200, cancelable: true }))
    await wrapper.vm.$nextTick()
    const transforms = wrapper.findAll('img').map(image => image.attributes('style'))
    expect(transforms[0]).toBe(transforms[1])
    expect(wrapper.get('[data-testid="image-zoom"]').text()).not.toBe('100%')
    await stage.trigger('wheel', { deltaY: -1000000 })
    expect(wrapper.get('[data-testid="image-zoom"]').text()).toBe('800%')
    await stage.trigger('wheel', { deltaY: 1000000 })
    expect(wrapper.get('[data-testid="image-zoom"]').text()).toBe('100%')
  })
  it('synchronizes primary-pointer panning and stops on cancel', async () => {
    const wrapper = viewer()
    const stage = wrapper.get('[data-testid="image-viewer-stage"]')
    await stage.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
    await stage.trigger('pointermove', { pointerId: 1, clientX: 240, clientY: 220 })
    const before = wrapper.findAll('img').map(image => image.attributes('style'))
    expect(before[0]).toBe(before[1])
    expect(before[0]).toContain('translate(10%, 5%)')
    await stage.trigger('pointercancel', { pointerId: 1 })
    await stage.trigger('pointermove', { pointerId: 1, clientX: 300, clientY: 300 })
    expect(wrapper.get('img').attributes('style')).toBe(before[0])
  })
  it('ignores secondary pointers and does not close after dragging outside', async () => {
    const wrapper = viewer()
    const stage = wrapper.get('[data-testid="image-viewer-stage"]')
    await stage.trigger('pointerdown', { button: 2, pointerId: 2, clientX: 100, clientY: 100 })
    await stage.trigger('pointermove', { pointerId: 2, clientX: 200, clientY: 200 })
    expect(wrapper.get('img').attributes('style')).toContain('translate(0%, 0%)')
    await stage.trigger('pointerdown', { button: 0, pointerId: 1, clientX: 100, clientY: 100 })
    await wrapper.get('[data-testid="image-viewer"]').trigger('pointerup', { pointerId: 1 })
    expect(wrapper.emitted('close')).toBeUndefined()
    await wrapper.get('[data-testid="image-viewer"]').trigger('pointerdown', { button: 0 })
    await wrapper.get('[data-testid="image-viewer"]').trigger('pointerup')
    expect(wrapper.emitted('close')).toHaveLength(1)
  })
  it('keeps zoom when its matching image arrives and resets with controls', async () => {
    const wrapper = viewer([images[0]!])
    await wrapper.get('[aria-label="admin.accounts.imageZoomIn"]').trigger('click')
    await wrapper.setProps({ images })
    expect(wrapper.get('[data-testid="image-zoom"]').text()).toBe('125%')
    expect(wrapper.findAll('img')).toHaveLength(2)
    await wrapper.findAll('button').find(button => button.text() === 'admin.accounts.imageZoomReset')!.trigger('click')
    expect(wrapper.get('[data-testid="image-zoom"]').text()).toBe('100%')
  })
  it('zooms standalone images and prevents wheel events reaching the background', async () => {
    const wrapper = viewer([{ url: 'single.png' }])
    expect(wrapper.findAll('img')).toHaveLength(1)
    const backgroundWheel = vi.fn()
    document.addEventListener('wheel', backgroundWheel)
    const event = new WheelEvent('wheel', { deltaY: -100, bubbles: true, cancelable: true })
    wrapper.get('[data-testid="image-viewer-stage"]').element.dispatchEvent(event)
    await wrapper.vm.$nextTick()
    expect(event.defaultPrevented).toBe(true)
    expect(backgroundWheel).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="image-zoom"]').text()).not.toBe('100%')
    const marginWheel = new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true })
    wrapper.get('[data-testid="image-viewer"]').element.dispatchEvent(marginWheel)
    expect(marginWheel.defaultPrevented).toBe(true)
    document.removeEventListener('wheel', backgroundWheel)
  })
  it.each(['', 'auto', 'hidden'])('restores prior body overflow %s while retaining parent dialog lock', overflow => {
    document.body.style.overflow = overflow
    document.body.classList.add('modal-open')
    const wrapper = viewer([{ url: 'single.png' }])
    expect(document.body.style.overflow).toBe('hidden')
    wrapper.unmount()
    wrappers.length = 0
    expect(document.body.style.overflow).toBe(overflow)
    expect(document.body.classList.contains('modal-open')).toBe(true)
    document.body.classList.remove('modal-open')
    document.body.style.removeProperty('overflow')
  })
  it('closes on Escape and removes its keyboard listener on unmount', async () => {
    const wrapper = viewer()
    const onClose = vi.fn()
    await wrapper.setProps({ onClose })
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    wrapper.unmount()
    wrappers.length = 0
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})
