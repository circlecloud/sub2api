import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'

enableAutoUnmount(afterEach)
afterEach(() => vi.useRealTimers())

import ModelTagInput from '../ModelTagInput.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (_key: string, fallback?: string) => fallback || _key,
    }),
  }
})

function mountInput(models: string[] = []) {
  return mount(ModelTagInput, {
    props: {
      models,
      platform: 'anthropic',
      suggestedModels: ['claude-alpha', 'claude-beta'],
    },
    global: {
      stubs: {
        Icon: { template: '<span />' },
      },
    },
  })
}

describe('ModelTagInput suggestions', () => {
  it('closes suggestions on Escape without committing pending text', async () => {
    const wrapper = mountInput()
    const input = wrapper.get('input')
    await input.trigger('focus')
    await input.setValue('claude')
    expect(wrapper.find('[data-testid="model-suggestions"]').exists()).toBe(true)
    await input.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-testid="model-suggestions"]').exists()).toBe(false)
    expect(wrapper.emitted('update:models')).toBeUndefined()
    expect(input.element.value).toBe('claude')
  })

  it('commits pending input on blur and closes suggestions after the delay', async () => {
    vi.useFakeTimers()
    const wrapper = mountInput(['claude-alpha'])
    const input = wrapper.get('input')
    await input.trigger('focus')
    await input.setValue('claude-beta')
    await input.trigger('blur')
    expect(wrapper.emitted('update:models')).toEqual([[['claude-alpha', 'claude-beta']]])
    expect(wrapper.find('[data-testid="model-suggestions"]').exists()).toBe(true)
    await vi.advanceTimersByTimeAsync(100)
    expect(wrapper.find('[data-testid="model-suggestions"]').exists()).toBe(false)
  })

  it('opens suggested models on input focus and adds a clicked suggestion', async () => {
    const wrapper = mountInput(['claude-alpha'])

    await wrapper.get('input').trigger('focus')

    expect(wrapper.find('[data-testid="model-suggestion-claude-alpha"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="model-suggestion-claude-beta"]').text()).toContain('claude-beta')

    await wrapper.get('[data-testid="model-suggestion-claude-beta"]').trigger('mousedown')

    expect(wrapper.emitted('open:suggestions')).toBeTruthy()
    expect(wrapper.emitted('update:models')?.[0]).toEqual([['claude-alpha', 'claude-beta']])
  })
})
