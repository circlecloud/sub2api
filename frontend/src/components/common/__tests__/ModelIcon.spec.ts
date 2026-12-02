import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import ModelIcon from '../ModelIcon.vue'

describe('ModelIcon', () => {
  it.each(['gpt-4o', 'GPT-4.1', 'gpt-image-1', 'o1', 'o3-mini', 'o4-mini'])(
    'lets %s paths inherit the surrounding text color',
    (model) => {
      const wrapper = mount(ModelIcon, { props: { model } })
      const icon = wrapper.get('svg')
      const paths = icon.findAll('path')

      expect(icon.attributes('fill')).toBe('currentColor')
      expect(paths.length).toBeGreaterThan(0)
      for (const path of paths) {
        expect(path.attributes('fill')).toBe('currentColor')
        expect(path.attributes('d')).toBeTruthy()
      }
      expect(wrapper.find('.model-icon-fallback').exists()).toBe(false)
      wrapper.unmount()
    }
  )

  it.each([
    ['claude-sonnet-4-5', '#D97706'],
    ['gemini-2.5-pro', '#4285F4'],
    ['deepseek-chat', '#4D6BFE'],
    ['qwen3', '#615EFF'],
    ['grok-3', '#000000'],
    ['kimi-k2', '#16191E'],
    ['command-r', '#39594D']
  ])('keeps the fixed brand color for %s', (model, color) => {
    const wrapper = mount(ModelIcon, { props: { model } })
    const paths = wrapper.findAll('path')

    expect(paths.length).toBeGreaterThan(0)
    for (const path of paths) {
      expect(path.attributes('fill')).toBe(color)
    }
    wrapper.unmount()
  })

  it('keeps the SVG view box and supports default and custom sizes', async () => {
    const wrapper = mount(ModelIcon, { props: { model: 'gpt-4o' } })
    const icon = wrapper.get('svg')

    expect(icon.attributes('viewBox')).toBe('0 0 24 24')
    expect(icon.attributes('width')).toBe('18px')
    expect(icon.attributes('height')).toBe('18px')
    await wrapper.setProps({ size: '14px' })
    expect(icon.attributes('width')).toBe('14px')
    expect(icon.attributes('height')).toBe('14px')
    wrapper.unmount()
  })

  it('renders an uppercase initial and the requested size for unknown models', () => {
    const wrapper = mount(ModelIcon, { props: { model: 'unknown-model', size: '24px' } })
    const fallback = wrapper.get<HTMLElement>('.model-icon-fallback')

    expect(wrapper.find('svg').exists()).toBe(false)
    expect(fallback.text()).toBe('U')
    expect(fallback.element.style.width).toBe('24px')
    expect(fallback.element.style.height).toBe('24px')
    wrapper.unmount()
  })
})
