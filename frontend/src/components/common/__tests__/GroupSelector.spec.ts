import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

import GroupSelector from '../GroupSelector.vue'
import { adminAPI } from '@/api/admin'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const authState = { isSimpleMode: false }

vi.mock('@/stores', () => ({ useAuthStore: () => authState }))

beforeEach(() => { authState.isSimpleMode = false })

vi.mock('@/api/admin', () => ({
  adminAPI: {
    virtualGroups: {
      list: vi.fn()
    }
  }
}))

const createTestI18n = (locale: 'zh' | 'en' = 'zh') => createI18n({
  legacy: false,
  locale,
  fallbackLocale: 'en',
  messages: { en, zh }
})

const groupBadgeStub = {
  props: ['name'],
  template: '<span>{{ name }}</span>'
}

const groups = [
  {
    id: 11,
    name: 'OpenAI Group',
    platform: 'openai',
    subscription_type: 'shared',
    rate_multiplier: 1,
    account_count: 3
  },
  {
    id: 22,
    name: 'Anthropic Group',
    platform: 'anthropic',
    subscription_type: 'shared',
    rate_multiplier: 1,
    account_count: 2
  },
  {
    id: 33,
    name: 'Kiro Group',
    platform: 'kiro',
    subscription_type: 'standard',
    rate_multiplier: 1,
    account_count: 1
  },
  {
    id: 44,
    name: 'Gemini Group',
    platform: 'gemini',
    subscription_type: 'standard',
    rate_multiplier: 1,
    account_count: 4
  },
  {
    id: 55,
    name: 'Antigravity Group',
    platform: 'antigravity',
    subscription_type: 'standard',
    rate_multiplier: 1,
    account_count: 5
  }
] as const

const virtualGroups = [
  { id: 'vg_pair', name: 'OpenAI and Anthropic', group_ids: [11, 22, 11, 999], sort_order: 0 },
  { id: 'vg_openai', name: 'OpenAI only', group_ids: [11], sort_order: 1 },
  { id: 'vg_other', name: 'Gemini and Antigravity', group_ids: [44, 55], sort_order: 2 }
]

const mountSelector = (props: Record<string, unknown>, i18n = createTestI18n()) => mount(GroupSelector, {
  props: {
    modelValue: [],
    virtualGroups: [],
    groups: [...groups],
    ...props
  },
  global: {
    plugins: [i18n],
    stubs: {
      GroupBadge: groupBadgeStub
    }
  }
})

const getSelectedCounts = (wrapper: ReturnType<typeof mountSelector>) => ({
  total: wrapper.get('label.input-label > span').text(),
  real: wrapper.get('[data-testid="group-selector-real-section"] > div > span:last-child').text(),
  virtual: wrapper.get('[data-testid="group-selector-virtual-section"] > div > span:last-child').text()
})

describe('GroupSelector', () => {
  beforeEach(() => {
    vi.mocked(adminAPI.virtualGroups.list).mockReset()
    vi.mocked(adminAPI.virtualGroups.list).mockResolvedValue([])
  })

  it.each([
    { count: 10, searchable: 'auto' as const, visible: false },
    { count: 11, searchable: 'auto' as const, visible: true },
    { count: 0, searchable: true, visible: true },
    { count: 11, searchable: false, visible: false }
  ])('search visibility: $count groups, searchable=$searchable', ({ count, searchable, visible }) => {
    const wrapper = mountSelector({
      groups: Array.from({ length: count }, (_, index) => ({ ...groups[0], id: index })),
      searchable
    })

    expect(wrapper.find('input[type="text"]').exists()).toBe(visible)
    wrapper.unmount()
  })

  it('updates automatic search visibility when groups cross the threshold', async () => {
    const options = Array.from({ length: 11 }, (_, index) => ({ ...groups[0], id: index }))
    const wrapper = mountSelector({ groups: options.slice(0, 10) })
    expect(wrapper.find('input[type="text"]').exists()).toBe(false)

    await wrapper.setProps({ groups: options })
    expect(wrapper.find('input[type="text"]').exists()).toBe(true)

    await wrapper.setProps({ groups: options.slice(0, 10) })
    expect(wrapper.find('input[type="text"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('uses one column on narrow screens and two columns from the small breakpoint', () => {
    const wrapper = mountSelector({ virtualGroups, searchable: true })
    const grids = wrapper.findAll('section > div.grid')

    expect(grids).toHaveLength(2)
    for (const grid of grids) {
      expect(grid.classes()).toEqual(expect.arrayContaining(['grid-cols-1', 'sm:grid-cols-2']))
      expect(grid.classes()).not.toContain('grid-cols-2')
    }
    expect(wrapper.classes()).toContain('min-w-0')
    expect(wrapper.get('input[type="text"]').classes()).toContain('min-w-0')
    for (const option of wrapper.findAll('[data-testid="group-selector-option"]')) {
      expect(option.classes()).toContain('min-w-0')
    }
    const badges = wrapper.findAllComponents(groupBadgeStub)
    expect(badges).toHaveLength(groups.length)
    for (const badge of badges) {
      expect(badge.classes()).toEqual(expect.arrayContaining(['min-w-0', 'flex-1']))
    }
    wrapper.unmount()
  })

  it.each([
    { name: 'none', modelValue: [], real: 0, virtual: 0, pairChecked: false, pairPartial: false },
    { name: 'some', modelValue: [11], real: 1, virtual: 1, pairChecked: false, pairPartial: true },
    { name: 'all', modelValue: [11, 22, 33, 44, 55], real: 5, virtual: 3, pairChecked: true, pairPartial: false },
    { name: 'hidden only', modelValue: [999], real: 0, virtual: 0, pairChecked: false, pairPartial: false }
  ])('counts visible selections when $name are selected', ({ modelValue, real, virtual, pairChecked, pairPartial }) => {
    const wrapper = mountSelector({ virtualGroups, modelValue })

    expect(getSelectedCounts(wrapper)).toEqual({
      total: `（已选 ${modelValue.length} 个）`,
      real: `（已选 ${real} 个）`,
      virtual: `（已选 ${virtual} 个）`
    })
    const pair = wrapper.get<HTMLInputElement>('[data-testid="group-selector-virtual-vg_pair"]').element
    expect(pair.checked).toBe(pairChecked)
    expect(pair.indeterminate).toBe(pairPartial)
    expect(wrapper.findAll('[data-testid="group-selector-real-section"] input:checked')).toHaveLength(real)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('renders selected counts through the real i18n runtime after changing language', async () => {
    const i18n = createTestI18n()
    const wrapper = mountSelector({ virtualGroups, modelValue: [11] }, i18n)

    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 1 个）', real: '（已选 1 个）', virtual: '（已选 1 个）'
    })

    i18n.global.locale.value = 'en'
    await flushPromises()

    expect(getSelectedCounts(wrapper)).toEqual({
      total: '(1 selected)', real: '(1 selected)', virtual: '(1 selected)'
    })
    expect(wrapper.text()).not.toContain('{count}')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('updates full and partial virtual selections with deduplicated real group ids', async () => {
    const wrapper = mountSelector({ virtualGroups, modelValue: [11, 33] })
    const pair = wrapper.get<HTMLInputElement>('[data-testid="group-selector-virtual-vg_pair"]')
    const anthropic = wrapper.get<HTMLInputElement>('input[value="22"]')

    expect(pair.element.checked).toBe(false)
    expect(pair.element.indeterminate).toBe(true)

    await pair.setValue(true)
    expect(wrapper.emitted('update:modelValue')).toEqual([[[11, 33, 22]]])
    await wrapper.setProps({ modelValue: [11, 33, 22] })
    expect(pair.element.checked).toBe(true)
    expect(pair.element.indeterminate).toBe(false)
    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 3 个）', real: '（已选 3 个）', virtual: '（已选 2 个）'
    })

    await anthropic.setValue(false)
    expect(wrapper.emitted('update:modelValue')?.[1]).toEqual([[11, 33]])
    await wrapper.setProps({ modelValue: [11, 33] })
    expect(pair.element.checked).toBe(false)
    expect(pair.element.indeterminate).toBe(true)
    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 2 个）', real: '（已选 2 个）', virtual: '（已选 1 个）'
    })

    await anthropic.setValue(true)
    expect(wrapper.emitted('update:modelValue')?.[2]).toEqual([[11, 33, 22]])
    await wrapper.setProps({ modelValue: [11, 33, 22] })
    await pair.setValue(false)
    expect(wrapper.emitted('update:modelValue')?.[3]).toEqual([[33]])
    await wrapper.setProps({ modelValue: [33] })
    expect(pair.element.checked).toBe(false)
    expect(pair.element.indeterminate).toBe(false)
    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 1 个）', real: '（已选 1 个）', virtual: '（已选 0 个）'
    })
    wrapper.unmount()
  })

  it('counts and toggles only search-visible members while retaining hidden selections', async () => {
    const wrapper = mountSelector({ virtualGroups, modelValue: [11, 22, 44], searchable: true })
    const search = wrapper.get('input[type="text"]')

    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 3 个）', real: '（已选 3 个）', virtual: '（已选 2 个）'
    })
    await search.setValue('aNtHrOpIc')
    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 3 个）', real: '（已选 1 个）', virtual: '（已选 1 个）'
    })
    expect(wrapper.findAll('input[type="checkbox"]')).toHaveLength(2)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()

    const pair = wrapper.get<HTMLInputElement>('[data-testid="group-selector-virtual-vg_pair"]')
    expect(pair.element.checked).toBe(true)
    expect(pair.element.indeterminate).toBe(false)
    await pair.setValue(false)
    expect(wrapper.emitted('update:modelValue')).toEqual([[[11, 44]]])
    await wrapper.setProps({ modelValue: [11, 44] })
    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 2 个）', real: '（已选 0 个）', virtual: '（已选 0 个）'
    })

    await wrapper.get('input[value="22"]').setValue(true)
    expect(wrapper.emitted('update:modelValue')?.[1]).toEqual([[11, 44, 22]])
    await wrapper.setProps({ modelValue: [11, 44, 22] })
    await search.setValue('no matching group')
    expect(wrapper.findAll('section')).toHaveLength(0)
    expect(wrapper.text()).toContain('无可用分组')
    expect(wrapper.get('label.input-label > span').text()).toBe('（已选 3 个）')

    await search.setValue('')
    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 3 个）', real: '（已选 3 个）', virtual: '（已选 2 个）'
    })
    expect(wrapper.get<HTMLInputElement>('[data-testid="group-selector-virtual-vg_other"]').element.indeterminate).toBe(true)
    expect(wrapper.emitted('update:modelValue')).toHaveLength(2)
    wrapper.unmount()
  })

  it('counts only compatible real and fully selected virtual groups', () => {
    const wrapper = mountSelector({
      virtualGroups: [...virtualGroups, { id: 'vg_kiro', name: 'Kiro only', group_ids: [33], sort_order: 3 }],
      modelValue: [33, 22],
      platform: 'kiro'
    })

    expect(getSelectedCounts(wrapper)).toEqual({
      total: '（已选 2 个）', real: '（已选 1 个）', virtual: '（已选 1 个）'
    })
    expect(wrapper.find('[data-testid="group-selector-virtual-vg_other"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-selector-virtual-vg_pair"]').exists()).toBe(false)
    expect(wrapper.get<HTMLInputElement>('[data-testid="group-selector-virtual-vg_kiro"]').element.checked).toBe(true)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('loads virtual groups once and expands them to real group ids', async () => {
    vi.mocked(adminAPI.virtualGroups.list).mockResolvedValue([
      {
        id: 'vg_auto',
        name: '自动加载组合',
        description: '自动加载',
        group_ids: [11, 999],
        sort_order: 0
      }
    ])

    const wrapper = mount(GroupSelector, {
      props: {
        modelValue: [],
        groups: [
          {
            id: 11,
            name: 'OpenAI Group',
            platform: 'openai',
            subscription_type: 'standard',
            rate_multiplier: 1,
            account_count: 3
          }
        ],
        platform: 'openai'
      },
      global: {
        plugins: [createTestI18n()],
        stubs: {
          GroupBadge: groupBadgeStub
        }
      }
    })

    await flushPromises()

    expect(adminAPI.virtualGroups.list).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="group-selector-virtual-section"]').text()).toContain('自动加载组合')
    expect(wrapper.get('[data-testid="group-selector-real-section"]').text()).toContain('OpenAI Group')
    expect(new Set(wrapper.findAll('[data-testid="group-selector-option"]').map(option => option.classes().join(' '))).size).toBe(1)

    await wrapper.get('[data-testid="group-selector-virtual-vg_auto"]').setValue(true)

    expect(wrapper.emitted('update:modelValue')).toEqual([[[11]]])
  })

  it('supports custom label and platform-filtered existing groups', async () => {
    const wrapper = mountSelector({
      label: 'admin.settings.openaiWarmPool.startupGroups',
      platform: 'openai'
    })

    expect(wrapper.text()).toContain('admin.settings.openaiWarmPool.startupGroups')
    expect(wrapper.text()).toContain('（已选 0 个）')

    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    expect(checkboxes).toHaveLength(1)

    await checkboxes[0].setValue(true)

    expect(wrapper.emitted('update:modelValue')).toEqual([[[11]]])
  })

  it('shows Kiro and composite groups for Kiro accounts', () => {
    const wrapper = mountSelector({
      platform: 'kiro',
      groups: [...groups, { ...groups[2], id: 66, name: 'Composite Group', platform: 'composite' }]
    })

    expect(wrapper.text()).toContain('Kiro Group')
    expect(wrapper.text()).toContain('Composite Group')
    expect(wrapper.text()).not.toContain('OpenAI Group')
    expect(wrapper.text()).not.toContain('Anthropic Group')
    expect(wrapper.text()).not.toContain('Gemini Group')
    expect(wrapper.text()).not.toContain('Antigravity Group')
  })

  it('still shows only OpenAI groups for OpenAI accounts', () => {
    const wrapper = mountSelector({ platform: 'openai' })

    expect(wrapper.text()).toContain('OpenAI Group')
    expect(wrapper.text()).not.toContain('Kiro Group')
    expect(wrapper.text()).not.toContain('Anthropic Group')
    expect(wrapper.text()).not.toContain('Gemini Group')
    expect(wrapper.text()).not.toContain('Antigravity Group')
  })

  it('preserves mixed antigravity group compatibility', () => {
    const wrapper = mountSelector({ platform: 'antigravity', mixedScheduling: true })

    expect(wrapper.text()).toContain('Antigravity Group')
    expect(wrapper.text()).toContain('Anthropic Group')
    expect(wrapper.text()).toContain('Gemini Group')
    expect(wrapper.text()).not.toContain('Kiro Group')
    expect(wrapper.text()).not.toContain('OpenAI Group')
  })

  it('shows all real groups when platform is not provided', () => {
    const wrapper = mountSelector({})

    expect(wrapper.text()).toContain('Kiro Group')
    expect(wrapper.text()).toContain('OpenAI Group')
    expect(wrapper.text()).toContain('Anthropic Group')
    expect(wrapper.text()).toContain('Gemini Group')
    expect(wrapper.text()).toContain('Antigravity Group')
  })
})

describe('GroupSelector simple-mode binding policy', () => {
  const groups = [
    { id: 1, name: 'Basic', platform: 'anthropic', status: 'active' },
    { id: 2, name: 'Composite', platform: 'composite', status: 'active' }
  ] as any

  const mountSelector = (modelValue: number[] | null = []) => mount(GroupSelector, {
    props: { modelValue, groups, virtualGroups: [] },
    global: { plugins: [createTestI18n()], stubs: { GroupBadge: groupBadgeStub, Icon: true } }
  })

  it('hides composite groups in simple mode and preserves basic groups', () => {
    authState.isSimpleMode = true
    const wrapper = mountSelector()
    expect(wrapper.text()).toContain('Basic')
    expect(wrapper.text()).not.toContain('Composite')
  })

  it('keeps composite groups available in advanced mode', () => {
    const wrapper = mountSelector()
    expect(wrapper.text()).toContain('Composite')
  })

  it('cleans hidden historical composite IDs while preserving visible selections', () => {
    authState.isSimpleMode = true
    const wrapper = mountSelector([1, 2])
    expect(wrapper.emitted('update:modelValue')).toEqual([[[1]]])
  })

  it('accepts null selections in simple mode without emitting a cleanup', () => {
    authState.isSimpleMode = true
    const wrapper = mountSelector(null)
    expect(wrapper.text()).toContain('（已选 0 个）')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.get<HTMLInputElement>('input[type="checkbox"]').element.checked).toBe(false)
  })

  it('expands virtual groups without reintroducing hidden composite IDs in simple mode', async () => {
    authState.isSimpleMode = true
    const wrapper = mountSelector()
    await wrapper.setProps({
      virtualGroups: [
        { id: 'vg_mixed', name: 'Mixed', group_ids: [1, 2, 1, 999], sort_order: 0 },
        { id: 'vg_hidden', name: 'Hidden only', group_ids: [2], sort_order: 1 }
      ]
    })

    expect(wrapper.find('[data-testid="group-selector-virtual-vg_hidden"]').exists()).toBe(false)
    await wrapper.get('[data-testid="group-selector-virtual-vg_mixed"]').setValue(true)
    expect(wrapper.emitted('update:modelValue')).toEqual([[[1]]])
  })
})
