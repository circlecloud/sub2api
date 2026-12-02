import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import PlatformIcon from '../PlatformIcon.vue'

describe('PlatformIcon', () => {
  it('renders a dedicated Kiro icon instead of the generic fallback', () => {
    const wrapper = mount(PlatformIcon, {
      props: {
        platform: 'kiro'
      }
    })

    expect(wrapper.get('[data-testid="kiro-platform-icon"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="kiro-puppet-body"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="kiro-puppet-eye"]')).toHaveLength(2)
  })

  it('uses light eyes in day mode and dark eyes in dark mode for Kiro contrast', () => {
    const wrapper = mount(PlatformIcon, {
      props: {
        platform: 'kiro'
      }
    })

    const eyes = wrapper.findAll('[data-testid="kiro-puppet-eye"]')
    expect(eyes).toHaveLength(2)
    for (const eye of eyes) {
      expect(eye.classes()).toContain('fill-white')
      expect(eye.classes()).toContain('dark:fill-[#19161D]')
    }
  })
})
