import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import SettingsImageGeneration from '../SettingsImageGeneration.vue'
import AdobeExperienceCloudIcon from '@/components/common/AdobeExperienceCloudIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import type { OpenAIChatImageObjectStorageSettings } from '@/api/admin/settings'

const { saveFireFly, saveUpscale, saveObjectStorage } = vi.hoisted(() => ({ saveFireFly: vi.fn(), saveUpscale: vi.fn(), saveObjectStorage: vi.fn() }))
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string) => key }) }))
const FireFlyStub = defineComponent({ setup(_, { expose }) { expose({ saveFireFlySettings: saveFireFly }); return () => h('div', 'firefly') } })
const UpscaleStub = defineComponent({ setup(_, { expose }) { expose({ saveSettings: saveUpscale }); return () => h('div', 'upscale') } })
function mountView(attachTo?: HTMLElement) {
  return mount(SettingsImageGeneration, {
    attachTo,
    props: { objectStorage: {} as OpenAIChatImageObjectStorageSettings, proxies: [], groups: [], saveObjectStorage },
    global: { stubs: { SettingsFireFlyExtension: FireFlyStub, SettingsImageUpscale: UpscaleStub, SettingsImageObjectStorage: true } },
  })
}
beforeEach(() => vi.resetAllMocks())

describe('image generation tabs', () => {
  it('pairs each label with its aligned decorative icon', () => {
    const wrapper = mountView()
    const firefly = wrapper.get('[data-testid="image-settings-tab-firefly"]')
    expect(firefly.findComponent(AdobeExperienceCloudIcon).exists()).toBe(true)
    expect(firefly.findComponent(Icon).exists()).toBe(false)
    for (const [tab, icon] of [['objectStorage', 'cloud'], ['upscale', 'arrowsPointingOut']]) {
      expect(wrapper.get(`[data-testid="image-settings-tab-${tab}"]`).getComponent(Icon).props('name')).toBe(icon)
    }
    for (const tab of ['firefly', 'objectStorage', 'upscale']) {
      const button = wrapper.get(`[data-testid="image-settings-tab-${tab}"]`)
      const content = button.get('span')
      expect(content.classes()).toEqual(['inline-flex', 'items-center', 'gap-2'])
      expect(content.element.firstElementChild?.tagName.toLowerCase()).toBe('svg')
      expect(content.get('svg').attributes('aria-hidden')).toBe('true')
      expect(content.get('svg').classes()).toEqual(expect.arrayContaining(['w-4', 'h-4']))
      expect(content.get('svg path').attributes('d')).toBeTruthy()
      expect(content.get('span').text()).toBe(`admin.settings.imageGeneration.${tab}`)
    }
  })

  it('delegates saving exclusively to the selected secondary tab', async () => {
    const wrapper = mountView()
    expect(wrapper.findComponent(UpscaleStub).exists()).toBe(false)
    await wrapper.vm.saveImageSettings()
    expect(saveFireFly).toHaveBeenCalledTimes(1)
    expect(saveObjectStorage).not.toHaveBeenCalled()
    expect(saveUpscale).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="image-settings-tab-objectStorage"]').trigger('click')
    await wrapper.vm.saveImageSettings()
    expect(saveObjectStorage).toHaveBeenCalledTimes(1)
    expect(saveFireFly).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="image-settings-tab-upscale"]').trigger('click')
    await flushPromises()
    await wrapper.vm.saveImageSettings()
    expect(saveUpscale).toHaveBeenCalledTimes(1)
    expect(saveObjectStorage).toHaveBeenCalledTimes(1)
    expect(saveFireFly).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="image-settings-tab-firefly"]').trigger('click')
    expect(wrapper.findComponent(UpscaleStub).exists()).toBe(true)
  })

  it('moves focus with horizontal arrow keys and keeps vertical scrolling available', async () => {
    const wrapper = mountView(document.body)
    try {
      const firefly = wrapper.get('[data-testid="image-settings-tab-firefly"]')
      const upscale = wrapper.get('[data-testid="image-settings-tab-upscale"]')
      await firefly.trigger('keydown', { key: 'ArrowLeft' })
      expect(document.activeElement).toBe(upscale.element)
      expect(upscale.attributes('aria-selected')).toBe('true')
      await upscale.trigger('keydown', { key: 'ArrowRight' })
      expect(document.activeElement).toBe(firefly.element)
      expect(firefly.attributes('aria-selected')).toBe('true')
      for (const key of ['ArrowUp', 'ArrowDown']) {
        const event = new KeyboardEvent('keydown', { key, cancelable: true, bubbles: true })
        firefly.element.dispatchEvent(event)
        expect(event.defaultPrevented).toBe(false)
        expect(firefly.attributes('aria-selected')).toBe('true')
      }
    } finally {
      wrapper.unmount()
    }
  })

  it('supports keyboard selection with matching panel labels and horizontal mobile scrolling', async () => {
    const wrapper = mountView()
    const tabs = wrapper.get('[role="tablist"]')
    expect(wrapper.get('[data-testid="image-settings-tabs"]').classes()).toContain('overflow-x-auto')
    expect(tabs.element.tagName).toBe('NAV')
    expect(tabs.classes()).toEqual(['inline-flex', 'min-w-full', 'gap-1', 'sm:flex'])
    for (const tab of tabs.findAll('[role="tab"]')) {
      expect(tab.classes()).toEqual(expect.arrayContaining(['flex-1', 'whitespace-nowrap', 'rounded-xl']))
      expect(tab.attributes('type')).toBe('button')
      const panel = wrapper.get(`#${tab.attributes('aria-controls')}`)
      expect(panel.attributes('aria-labelledby')).toBe(tab.attributes('id'))
    }
    await wrapper.get('[data-testid="image-settings-tab-firefly"]').trigger('keydown', { key: 'ArrowRight' })
    expect(wrapper.get('[data-testid="image-settings-tab-objectStorage"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('#image-settings-panel-objectStorage').isVisible()).toBe(true)
    await wrapper.get('[data-testid="image-settings-tab-objectStorage"]').trigger('keydown', { key: 'End' })
    expect(wrapper.get('[data-testid="image-settings-tab-upscale"]').attributes('tabindex')).toBe('0')
    await wrapper.get('[data-testid="image-settings-tab-upscale"]').trigger('keydown', { key: 'Home' })
    expect(wrapper.get('[data-testid="image-settings-tab-firefly"]').attributes('aria-selected')).toBe('true')
  })
})
