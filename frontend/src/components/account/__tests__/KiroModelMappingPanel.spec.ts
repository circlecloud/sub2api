import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'admin.accounts.kiro.mappingLoaded') return `loaded ${params?.count}`
        return key
      }
    })
  }
})

const showSuccess = vi.fn()
const showError = vi.fn()

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError
  })
}))

vi.mock('@/api/admin/accounts', () => ({
  getKiroDefaultModelMapping: vi.fn()
}))

import KiroModelMappingPanel from '../KiroModelMappingPanel.vue'
import { getKiroDefaultModelMapping } from '@/api/admin/accounts'

describe('KiroModelMappingPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('loads default model mapping and hands it to the parent for splitting', async () => {
    vi.mocked(getKiroDefaultModelMapping).mockResolvedValueOnce({
      'claude-opus-4-6': 'claude-opus-4.6',
      'claude-sonnet-4.6': 'claude-sonnet-4.6'
    })

    const wrapper = mount(KiroModelMappingPanel, {
      props: { mappings: [] }
    })

    await wrapper.get('[data-testid="kiro-load-default-mapping"]').trigger('click')
    await vi.dynamicImportSettled()

    expect(wrapper.emitted('load-default')?.at(-1)?.[0]).toEqual({
      'claude-opus-4-6': 'claude-opus-4.6',
      'claude-sonnet-4.6': 'claude-sonnet-4.6'
    })
    expect(wrapper.emitted('update:mappings')).toBeUndefined()
    expect(showSuccess).toHaveBeenCalledWith('loaded 2')
  })

  it('renders only the mapping rows passed in and emits mapping entries on edit', async () => {
    const wrapper = mount(KiroModelMappingPanel, {
      props: { mappings: [{ from: 'old', to: 'target' }] }
    })

    expect(wrapper.findAll('input')).toHaveLength(2)

    await wrapper.get('[data-testid="kiro-add-mapping"]').trigger('click')
    const inputs = wrapper.findAll('input')
    await inputs.at(-2)!.setValue('claude-haiku-4-5-20251001')
    await inputs.at(-1)!.setValue('claude-haiku-4.5')

    expect(wrapper.emitted('update:mappings')?.at(-1)?.[0]).toEqual([
      { from: 'old', to: 'target' },
      { from: 'claude-haiku-4-5-20251001', to: 'claude-haiku-4.5' }
    ])
  })

  it('keeps a draft row stable while parent v-model echoes emitted mappings', async () => {
    const Harness = defineComponent({
      components: { KiroModelMappingPanel },
      setup() {
        const mappings = ref([{ from: 'old', to: 'target' }])
        return { mappings }
      },
      template: '<KiroModelMappingPanel v-model:mappings="mappings" />'
    })

    const wrapper = mount(Harness)

    await wrapper.get('[data-testid="kiro-add-mapping"]').trigger('click')
    await wrapper.findAll('input').at(-2)!.setValue('claude-haiku-4-5-20251001')

    let inputs = wrapper.findAll('input')
    expect(inputs).toHaveLength(4)
    expect((inputs.at(-2)!.element as HTMLInputElement).value).toBe('claude-haiku-4-5-20251001')

    await inputs.at(-1)!.setValue('claude-haiku-4.5')

    inputs = wrapper.findAll('input')
    expect(inputs).toHaveLength(4)
    expect((wrapper.vm as any).mappings).toEqual([
      { from: 'old', to: 'target' },
      { from: 'claude-haiku-4-5-20251001', to: 'claude-haiku-4.5' }
    ])
  })

  it('rebuilds rows when the parent replaces mappings externally', async () => {
    const wrapper = mount(KiroModelMappingPanel, {
      props: { mappings: [{ from: 'old', to: 'target' }] }
    })

    await wrapper.setProps({ mappings: [{ from: 'a', to: 'b' }, { from: 'c', to: 'd' }] })

    const values = wrapper.findAll('input').map((input) => (input.element as HTMLInputElement).value)
    expect(values).toEqual(['a', 'b', 'c', 'd'])
    expect(wrapper.emitted('update:mappings')).toBeUndefined()
  })
})
