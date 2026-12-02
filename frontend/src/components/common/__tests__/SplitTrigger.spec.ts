import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'

import SplitTrigger from '../SplitTrigger.vue'

const mountTrigger = (props: Record<string, unknown>) => mount(SplitTrigger, {
  props,
  global: {
    stubs: {
      Icon: true
    }
  }
})

describe('SplitTrigger', () => {
  it('keeps the current label/meta props and click/meta-click events', async () => {
    const wrapper = mountTrigger({
      label: 'Groups',
      metaLabel: 'Contains',
      triggerTestId: 'split-left',
      metaTestId: 'split-right'
    })

    expect(wrapper.get('[data-test="split-left"]').text()).toContain('Groups')
    expect(wrapper.get('[data-test="split-right"]').text()).toContain('Contains')

    await wrapper.get('[data-test="split-left"]').trigger('click')
    await wrapper.get('[data-test="split-right"]').trigger('click')

    expect(wrapper.emitted('click')).toHaveLength(1)
    expect(wrapper.emitted('meta-click')).toHaveLength(1)
  })

  it('restores the historical left/right props, open/active classes, and left/right events', async () => {
    const wrapper = mountTrigger({
      leftLabel: 'Last Used',
      rightLabel: 'Apr 1 - Apr 30',
      leftOpen: true,
      rightActive: true,
      leftTitle: 'Choose mode',
      rightTitle: 'Choose range'
    })

    const left = wrapper.get('button.split-trigger-left')
    const right = wrapper.get('button.split-trigger-right')

    expect(left.text()).toContain('Last Used')
    expect(left.classes()).toContain('split-trigger-left-open')
    expect(left.attributes('aria-expanded')).toBe('true')
    expect(left.attributes('title')).toBe('Choose mode')
    expect(right.text()).toContain('Apr 1 - Apr 30')
    expect(right.classes()).toContain('split-trigger-right-active')
    expect(right.attributes('title')).toBe('Choose range')

    await left.trigger('click')
    await right.trigger('click')

    expect(wrapper.emitted('left-click')).toHaveLength(1)
    expect(wrapper.emitted('right-click')).toHaveLength(1)
  })

  it('applies disabled states to both historical and current segments', () => {
    const wrapper = mountTrigger({
      label: 'All Groups',
      metaLabel: 'Exact',
      disabled: true,
      metaDisabled: true,
      leftDisabled: true,
      rightDisabled: true,
      triggerTestId: 'split-left',
      metaTestId: 'split-right'
    })

    expect(wrapper.get('[data-test="split-left"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-test="split-right"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('button.split-trigger-left').classes()).toContain('split-trigger-left-disabled')
    expect(wrapper.get('button.split-trigger-right').classes()).toContain('split-trigger-right-disabled')
  })
})
