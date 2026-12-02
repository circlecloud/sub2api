import { describe, expect, it, vi } from 'vitest'
import { shallowMount } from '@vue/test-utils'
import OpenAIOAuthDefaultsFields from '../OpenAIOAuthDefaultsFields.vue'
import type { OpenAIWSMode } from '@/utils/openaiWsMode'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})
vi.mock('@/stores', () => ({ useAppStore: () => ({ showError: vi.fn() }) }))
vi.mock('@/components/account/ModelWhitelistSelector.vue', () => ({
  default: { name: 'ModelWhitelistSelector', props: ['modelMappings', 'availableModels', 'modelValue', 'accountType'], template: '<div />' }
}))

const mountFields = (mode: OpenAIWSMode, showWsMode = true) => shallowMount(OpenAIOAuthDefaultsFields, {
  props: {
    openaiPassthroughEnabled: false,
    openaiResponsesWebSocketV2Mode: mode,
    codexCliOnlyEnabled: false,
    modelRestrictionMode: 'whitelist',
    allowedModels: [],
    modelMappings: [],
    availableModels: [],
    showWsMode
  }
})

describe('OpenAIOAuthDefaultsFields 模型映射透传', () => {
  it('缺少候选时保留已有选择，随后透传后端目录', async () => {
    const wrapper = mountFields('off')
    await wrapper.setProps({ availableModels: undefined, allowedModels: ['saved-model'] })
    const selector = wrapper.findComponent({ name: 'ModelWhitelistSelector' })
    expect(selector.props('availableModels')).toEqual([])
    expect(selector.props('modelValue')).toEqual(['saved-model'])
    await wrapper.setProps({ availableModels: ['backend-model'] })
    expect(selector.props('availableModels')).toEqual(['backend-model'])
    expect(selector.props('modelValue')).toEqual(['saved-model'])
    expect(wrapper.emitted('update:allowedModels')).toBeUndefined()
    wrapper.unmount()
  })

  it('向白名单选择器透传映射并同步后续更新', async () => {
    const wrapper = mountFields('off')
    const selector = wrapper.findComponent({ name: 'ModelWhitelistSelector' })
    expect(selector.props('modelMappings')).toEqual([])

    const modelMappings = [{ from: 'custom-model', to: 'gpt-5.5' }]
    await wrapper.setProps({ modelMappings })
    expect(selector.props('modelMappings')).toEqual(modelMappings)

    await wrapper.setProps({ modelMappings: [] })
    expect(selector.props('modelMappings')).toEqual([])
    wrapper.unmount()
  })
})

describe('OpenAIOAuthDefaultsFields Web catalog', () => {
  it('passes the actual type and builds identity presets from external image IDs', async () => {
    const wrapper = mountFields('off')
    await wrapper.setProps({ accountType: 'web', presetsFromCatalog: true, availableModels: ['image-alias', 'gpt-image-2'] })
    expect(wrapper.findComponent({ name: 'ModelWhitelistSelector' }).props('accountType')).toBe('web')
    await wrapper.setProps({ modelRestrictionMode: 'mapping' })
    const preset = wrapper.findAll('button').find(button => button.text() === '+ image-alias')
    expect(preset).toBeDefined()
    expect(wrapper.findAll('button').some(button => button.text().includes('GPT-5'))).toBe(false)
    await preset!.trigger('click')
    expect(wrapper.emitted('update:modelMappings')?.[0]).toEqual([[{ from: 'image-alias', to: 'image-alias' }]])
    await wrapper.setProps({ availableModels: [] })
    expect(wrapper.findAll('button').some(button => button.text() === '+ image-alias')).toBe(false)
    wrapper.unmount()
  })

  it('keeps Codex presets for Web Agent Identity', async () => {
    const wrapper = mountFields('off')
    await wrapper.setProps({ accountType: 'web', presetsFromCatalog: false, modelRestrictionMode: 'mapping' })
    expect(wrapper.findAll('button').some(button => button.text().includes('GPT-5'))).toBe(true)
    wrapper.unmount()
  })
})

describe('OpenAIOAuthDefaultsFields WS hints', () => {
  it.each([
    ['off', null, true],
    ['ctx_pool', 'wsModeCtxPoolHint', true],
    ['passthrough', 'wsModePassthroughHint', false],
    ['http_bridge', 'wsModeHttpBridgeHint', false]
  ] as const)('renders route and concurrency hints for %s', (mode, routeHint, concurrencyHint) => {
    const wrapper = mountFields(mode)
    for (const hint of ['wsModeCtxPoolHint', 'wsModePassthroughHint', 'wsModeHttpBridgeHint']) {
      expect(wrapper.text().includes(`admin.accounts.openai.${hint}`)).toBe(hint === routeHint)
    }
    expect(wrapper.text().includes('admin.accounts.openai.wsModeConcurrencyHint')).toBe(concurrencyHint)
    wrapper.unmount()
  })

  it('hides both hints when the WS field is hidden', () => {
    const wrapper = mountFields('ctx_pool', false)
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsModeCtxPoolHint')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.wsModeConcurrencyHint')
    wrapper.unmount()
  })
})
