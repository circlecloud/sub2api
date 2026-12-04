import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { ref } from 'vue'
import AccountTableFilters from '../AccountTableFilters.vue'
import Select from '@/components/common/Select.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import AccountGroupFilterPopover from '../AccountGroupFilterPopover.vue'
import AccountLastUsedFilterPopover from '../AccountLastUsedFilterPopover.vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type { AdminGroup } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: ref('zh'),
      t: (key: string, params?: { count: number }) => params ? `${key} (${params.count})` : key
    })
  }
})

const defaultFilters = () => ({
  platform: '', type: '', status: '', openai_plan_type: '', shadow_type: '', privacy_mode: '', has_refresh_token: '', group: '',
  search: 'existing search', lite: '1', sort_by: 'priority', sort_order: 'asc'
})

function mountFilters(filters: Record<string, unknown> = defaultFilters()) {
  return mount(AccountTableFilters, {
    attachTo: document.body,
    props: {
      searchQuery: 'existing search', filters,
      groups: [{ id: 42, name: 'A very long group name' } as AdminGroup]
    },
    global: { stubs: { Teleport: true } }
  })
}

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('AccountTableFilters', () => {
  it('shows every filter directly in the wrapping row before and after external resets', async () => {
    const filters = {
      ...defaultFilters(), type: 'oauth', openai_plan_type: 'pro', shadow_type: 'excel', privacy_mode: '__unset__', has_refresh_token: 'no',
      group: '1,3', group_exclude: '5', group_match: 'exact',
      last_used_filter: 'range', last_used_start_date: '2026-04-01', last_used_end_date: '2026-04-30'
    }
    const wrapper = mountFilters(filters)
    const assertFlatControls = () => {
      const controls = [
        wrapper.getComponent(SearchInput),
        ...wrapper.findAllComponents(Select),
        wrapper.getComponent(AccountGroupFilterPopover),
        wrapper.getComponent(AccountLastUsedFilterPopover)
      ]
      expect(controls).toHaveLength(10)
      for (const control of controls) {
        expect(control.isVisible()).toBe(true)
        expect(control.element.parentElement).toBe(wrapper.get('.grid').element)
      }
      expect(wrapper.find('button[aria-controls]').exists()).toBe(false)
    }
    assertFlatControls()
    expect(wrapper.getComponent(AccountGroupFilterPopover).props('filters')).toEqual(filters)
    expect(wrapper.getComponent(AccountLastUsedFilterPopover).props('filters')).toEqual(filters)
    await wrapper.setProps({ filters: defaultFilters() })
    assertFlatControls()
    expect(wrapper.findAllComponents(Select).map(select => select.props('modelValue'))).toEqual(Array(7).fill(''))
    expect(wrapper.emitted('update:filters')).toBeUndefined()
    expect(wrapper.emitted('change')).toBeUndefined()
  })

  it('preserves every option and emits a merged filter snapshot plus change for every selection', async () => {
    const filters = { ...defaultFilters(), platform: 'openai', type: 'oauth', status: 'active', privacy_mode: '__unset__', group: '42' }
    const wrapper = mountFilters(filters)
    const expectedOptions = [
      ['platform', 0, ['', ...CONCRETE_PLATFORM_OPTIONS.map(option => option.value)]],
      ['type', 1, ['', 'oauth', 'setup-token', 'apikey', 'bedrock', 'web', 'firefly']],
      ['openai_plan_type', 2, ['', 'free', 'k12', 'team', 'self_serve_business_prolite', 'self_serve_business_pro', 'plus', 'prolite', 'pro', 'abnormal']],
      ['shadow_type', 3, ['', 'none', 'all', 'spark', 'excel', 'siwc']],
      ['status', 4, ['', 'active', 'inactive', 'error', 'rate_limited', 'temp_unschedulable', 'unschedulable']],
      ['privacy_mode', 5, ['', '__unset__', 'training_off', 'training_set_cf_blocked', 'training_set_failed']],
      ['has_refresh_token', 6, ['', 'yes', 'no']]
    ] as const
    let changes = 0
    for (const [key, index, values] of expectedOptions) {
      const select = wrapper.findAllComponents(Select)[index]
      expect(select.props('options').map(option => option.value)).toEqual(values)
      expect(select.props('modelValue')).toBe(filters[key])
      expect(select.get('button').attributes('aria-label')).not.toBe('Select option')
      for (const [optionIndex, value] of values.entries()) {
        await select.get('button').trigger('click')
        await select.findAll('[role="option"]')[optionIndex].trigger('click')
        changes += 1
        expect(wrapper.emitted('update:filters')?.at(-1)).toEqual([{ ...filters, [key]: value }])
        expect(wrapper.emitted('change')).toHaveLength(changes)
        expect(wrapper.props('filters')).toEqual(filters)
      }
    }
    expect(wrapper.getComponent(AccountGroupFilterPopover).props('groups')[0].name).toBe('A very long group name')
    wrapper.unmount()
  })

  it('preserves immediate search updates and the debounced search change event', async () => {
    vi.useFakeTimers()
    const wrapper = mountFilters()
    const search = wrapper.getComponent(SearchInput)
    expect(search.props('modelValue')).toBe('existing search')
    expect(search.props('placeholder')).toBe('admin.accounts.searchAccounts')
    await search.get('input').setValue('new search')
    expect(wrapper.emitted('update:searchQuery')).toEqual([['new search']])
    expect(wrapper.emitted('change')).toBeUndefined()
    await vi.advanceTimersByTimeAsync(300)
    expect(wrapper.emitted('change')).toEqual([[]])
    expect(wrapper.emitted('update:filters')).toBeUndefined()
    wrapper.unmount()
  })

  it('uses the wrapping toolbar spacing and widths with shrinkable controls', () => {
    const wrapper = mountFilters()
    expect(wrapper.get('.grid').classes()).toEqual(expect.arrayContaining(['grid', 'min-w-0', 'w-full', 'grid-cols-2', 'gap-3', 'sm:flex', 'sm:w-auto', 'sm:flex-wrap', 'sm:items-center']))
    expect(wrapper.getComponent(SearchInput).classes()).toEqual(expect.arrayContaining(['col-span-2', 'min-w-0', 'w-full', 'sm:w-52']))
    for (const select of wrapper.findAllComponents(Select)) {
      const isPrivacyFilter = select.find('button[aria-label="admin.accounts.allPrivacyModes"]').exists()
      expect(select.classes()).toEqual(expect.arrayContaining(['min-w-0', 'w-full', isPrivacyFilter ? 'sm:w-48' : 'sm:w-40']))
    }
    for (const component of [AccountGroupFilterPopover, AccountLastUsedFilterPopover]) {
      expect(wrapper.getComponent(component).classes()).toEqual(expect.arrayContaining(['col-span-2', 'min-w-0']))
    }
  })
})

describe('AccountTableFilters bulk workflow integration', () => {
  const groups = [
    { id: 1, name: 'Group 1' },
    { id: 3, name: 'Group 3' },
    { id: 5, name: 'Group 5' }
  ] as AdminGroup[]

  const baseFilters = {
    platform: 'openai',
    type: 'oauth',
    status: 'active',
    openai_plan_type: 'pro',
    privacy_mode: '__unset__',
    has_refresh_token: 'yes',
    group: '',
    group_exclude: '',
    group_match: '',
    last_used_filter: 'range',
    last_used_start_date: '2026-04-01',
    last_used_end_date: '2026-04-30'
  }

  const SelectStub = {
    name: 'Select',
    props: {
      modelValue: null,
      options: null,
      dropdownMatchTrigger: Boolean,
      wrapOptionLabels: Boolean
    },
    emits: ['update:modelValue', 'change'],
    template: '<select data-test="select-stub"></select>'
  }

  const DateRangePickerStub = {
    name: 'DateRangePicker',
    template: '<div data-test="date-range-picker-stub"></div>'
  }

  const AccountGroupFilterPopoverStub = {
    name: 'AccountGroupFilterPopover',
    props: ['filters', 'groups'],
    emits: ['update:filters', 'change'],
    template: `
      <button
        data-test="group-popover-stub"
        type="button"
        @click="$emit('update:filters', { group: '1,3', group_exclude: '5', group_match: 'exact' })"
      >group popover</button>
    `
  }

  const AccountLastUsedFilterPopoverStub = {
    name: 'AccountLastUsedFilterPopover',
    props: ['filters'],
    emits: ['update:filters', 'change'],
    template: `
      <button
        data-test="last-used-popover-stub"
        type="button"
        @click="$emit('update:filters', { last_used_filter: 'range', last_used_start_date: '2026-04-24', last_used_end_date: '2026-04-30' })"
      >last used popover</button>
    `
  }

  const mountFilters = () => mount(AccountTableFilters, {
    props: {
      searchQuery: '',
      filters: { ...baseFilters },
      groups
    },
    global: {
      stubs: {
        Select: SelectStub,
        DateRangePicker: DateRangePickerStub,
        AccountGroupFilterPopover: AccountGroupFilterPopoverStub,
        AccountLastUsedFilterPopover: AccountLastUsedFilterPopoverStub
      }
    }
  })

  it('offers all shadow categories with bilingual labels and preserves filters on reset', async () => {
    const wrapper = mountFilters()
    const select = wrapper.findAllComponents(SelectStub).find(component =>
      component.props('options').some((option: { value: string }) => option.value === 'spark'))!
    expect(select.props('options').map((option: { value: string }) => option.value)).toEqual(['', 'none', 'all', 'spark', 'excel', 'siwc'])
    expect(Object.values(zh.admin.accounts.shadowFilter)).toEqual(['全部账号', '普通账号', '所有影子账号', 'Spark 影子账号', 'Excel 影子账号', 'SIWC 影子账号'])
    expect(Object.values(en.admin.accounts.shadowFilter)).toEqual(['All accounts', 'Regular accounts', 'All shadow accounts', 'Spark shadow accounts', 'Excel shadow accounts', 'SIWC shadow accounts'])
    for (const shadow_type of ['none', 'all', 'spark', 'excel', 'siwc', '']) {
      await select.vm.$emit('update:modelValue', shadow_type)
      await select.vm.$emit('change')
      expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({ ...baseFilters, shadow_type })
    }
    expect(wrapper.emitted('change')).toHaveLength(6)
    wrapper.unmount()
  })

  it('renders group and last-used popovers instead of plain group/last-used selects and direct date picker', () => {
    const wrapper = mountFilters()

    expect(wrapper.findComponent(AccountGroupFilterPopover).exists()).toBe(true)
    expect(wrapper.findComponent(AccountLastUsedFilterPopover).exists()).toBe(true)
    expect(wrapper.findAllComponents(SelectStub)).toHaveLength(7)
    for (const select of wrapper.findAllComponents(SelectStub)) {
      expect(select.props('dropdownMatchTrigger')).toBe(true)
      expect(select.props('wrapOptionLabels')).toBe(true)
    }
    expect(wrapper.find('[data-test="date-range-picker-stub"]').exists()).toBe(false)
  })

  it('uses the complete concrete platform catalog without the removed Sora option', () => {
    const wrapper = mountFilters()
    const platformSelect = wrapper.findAllComponents(SelectStub)[0]

    expect(platformSelect.props('options')).toEqual([
      { value: '', label: 'admin.accounts.allPlatforms' },
      ...CONCRETE_PLATFORM_OPTIONS
    ])
    expect(platformSelect.props('options')).toContainEqual({ value: 'kiro', label: 'Kiro' })
    expect(platformSelect.props('options').some((option: { value: string }) => option.value === 'sora')).toBe(false)
  })

  it('includes FireFly and canonical Web account type filters without legacy OpenAI Login', () => {
    const wrapper = mountFilters()
    const typeSelect = wrapper.findAllComponents(SelectStub)[1]
    const options = typeSelect.props('options')

    expect(options).toEqual([
      { value: '', label: 'admin.accounts.allTypes' },
      { value: 'oauth', label: 'admin.accounts.oauthType' },
      { value: 'setup-token', label: 'admin.accounts.setupToken' },
      { value: 'apikey', label: 'admin.accounts.apiKey' },
      { value: 'bedrock', label: 'AWS Bedrock' },
      { value: 'web', label: 'Web' },
      { value: 'firefly', label: 'FireFly' }
    ])
    expect(options.at(-1)).toEqual({ value: 'firefly', label: 'FireFly' })
    expect(options).not.toContainEqual({ value: 'openai-login', label: 'OpenAI Login' })
  })

  it('emits the FireFly account type filter while preserving other filter fields', async () => {
    const wrapper = mountFilters()
    const typeSelect = wrapper.findAllComponents(SelectStub)[1]

    await typeSelect.vm.$emit('update:modelValue', 'firefly')

    expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({
      ...baseFilters,
      type: 'firefly'
    })
  })

  it('uses global OpenAI plan labels in strict order with abnormal last', () => {
    const wrapper = mountFilters()
    const planSelect = wrapper.findAllComponents(SelectStub)[2]

    expect(planSelect.props('modelValue')).toBe('pro')
    expect(planSelect.props('options')).toEqual([
      { value: '', label: 'admin.accounts.allOpenAIPlanTypes' },
      { value: 'free', label: 'Free' },
      { value: 'k12', label: 'K12' },
      { value: 'team', label: 'Team' },
      { value: 'self_serve_business_prolite', label: 'Team ProLite' },
      { value: 'self_serve_business_pro', label: 'Team Pro' },
      { value: 'plus', label: 'Plus' },
      { value: 'prolite', label: 'ProLite' },
      { value: 'pro', label: 'Pro' },
      { value: 'abnormal', label: 'admin.accounts.subscriptionAbnormal' }
    ])
  })

  it.each(['self_serve_business_prolite', 'self_serve_business_pro'])(
    'passes the raw business plan filter %s to the backend and emits change',
    async (planType) => {
      const wrapper = mountFilters()
      const planSelect = wrapper.findAllComponents(SelectStub)[2]

      await planSelect.vm.$emit('update:modelValue', planType)
      await planSelect.vm.$emit('change')

      expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({
        ...baseFilters,
        openai_plan_type: planType
      })
      expect(wrapper.emitted('change')).toHaveLength(1)
    }
  )

  it('uses i18n labels for privacy select options', () => {
    const wrapper = mountFilters()
    const privacySelect = wrapper.findAllComponents(SelectStub)[5]

    expect(privacySelect.props('options')).toEqual([
      { value: '', label: 'admin.accounts.allPrivacyModes' },
      { value: '__unset__', label: 'admin.accounts.privacyFilterUnset' },
      { value: 'training_off', label: 'admin.accounts.privacyFilterTrainingOff' },
      { value: 'training_set_cf_blocked', label: 'admin.accounts.privacyFilterCfBlocked' },
      { value: 'training_set_failed', label: 'admin.accounts.privacyFilterFailed' }
    ])
  })

  it('uses i18n labels for refresh token select options', () => {
    const wrapper = mountFilters()
    const refreshTokenSelect = wrapper.findAllComponents(SelectStub)[6]

    expect(refreshTokenSelect.props('modelValue')).toBe('yes')
    expect(refreshTokenSelect.props('options')).toEqual([
      { value: '', label: 'admin.accounts.allRefreshTokenStates' },
      { value: 'yes', label: 'admin.accounts.hasRefreshToken' },
      { value: 'no', label: 'admin.accounts.noRefreshToken' }
    ])
  })

  it('defines separate locale labels for privacy filters and tooltip badges', () => {
    expect(zh.admin.accounts).toMatchObject({
      allPrivacyModes: '全部隐私模式',
      privacyFilterUnset: '未设置',
      privacyFilterTrainingOff: '关闭成功',
      privacyFilterCfBlocked: 'CF拦截',
      privacyFilterFailed: '关闭失败',
      privacyTrainingOff: '已关闭训练数据共享',
      privacyCfBlocked: '被 Cloudflare 拦截，训练可能仍开启',
      privacyFailed: '关闭训练数据共享失败',
      allOpenAIPlanTypes: '全部订阅',
      allRefreshTokenStates: '全部刷新令牌',
      hasRefreshToken: '有刷新令牌',
      noRefreshToken: '无刷新令牌'
    })

    expect(en.admin.accounts).toMatchObject({
      allPrivacyModes: 'All Privacy Modes',
      privacyFilterUnset: 'Unset',
      privacyFilterTrainingOff: 'Disabled',
      privacyFilterCfBlocked: 'CF Blocked',
      privacyFilterFailed: 'Failed',
      privacyTrainingOff: 'Training data sharing disabled',
      privacyCfBlocked: 'Blocked by Cloudflare, training may still be on',
      privacyFailed: 'Failed to disable training',
      allOpenAIPlanTypes: 'All Subscriptions',
      allRefreshTokenStates: 'All Refresh Tokens',
      hasRefreshToken: 'Has Refresh Token',
      noRefreshToken: 'No Refresh Token'
    })
  })

  it('updates every OpenAI plan filter while preserving the backend filter snapshot', async () => {
    const wrapper = mountFilters()
    const planSelect = wrapper.findAllComponents(SelectStub)[2]

    const values = ['', 'free', 'k12', 'team', 'self_serve_business_prolite', 'self_serve_business_pro', 'plus', 'prolite', 'pro', 'abnormal']
    expect(planSelect.props('modelValue')).toBe('pro')
    expect(planSelect.props('options').map((option: { value: string }) => option.value)).toEqual(values)
    for (const value of values) {
      await planSelect.vm.$emit('update:modelValue', value)
      await planSelect.vm.$emit('change', value)
      expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({
        ...baseFilters,
        openai_plan_type: value
      })
    }
    expect(wrapper.emitted('update:filters')).toHaveLength(values.length)
    expect(wrapper.emitted('change')).toHaveLength(values.length)
    expect(wrapper.props('filters')).toEqual(baseFilters)
  })

  it('updates refresh token filter while preserving other filter fields', async () => {
    const wrapper = mountFilters()
    const refreshTokenSelect = wrapper.findAllComponents(SelectStub)[6]

    await refreshTokenSelect.vm.$emit('update:modelValue', 'no')

    expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({
      ...baseFilters,
      has_refresh_token: 'no'
    })
  })

  it('passes group filter patches through while preserving other filter fields', async () => {
    const wrapper = mountFilters()

    await wrapper.get('[data-test="group-popover-stub"]').trigger('click')

    expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({
      ...baseFilters,
      group: '1,3',
      group_exclude: '5',
      group_match: 'exact'
    })
  })

  it('passes last-used filter patches through while preserving other filter fields', async () => {
    const wrapper = mountFilters()

    await wrapper.get('[data-test="last-used-popover-stub"]').trigger('click')

    expect(wrapper.emitted('update:filters')?.at(-1)?.[0]).toEqual({
      ...baseFilters,
      last_used_filter: 'range',
      last_used_start_date: '2026-04-24',
      last_used_end_date: '2026-04-30'
    })
  })

  it('does not render the account reset button inside the filters row', () => {
    const wrapper = mountFilters()

    expect(wrapper.find('[data-test="account-filter-reset"]').exists()).toBe(false)
  })

  it('does not emit a queued search after pending search is reset', async () => {
    vi.useFakeTimers()
    const wrapper = mountFilters()

    await wrapper.getComponent(SearchInput).get('input').setValue('id:42')
    expect(wrapper.emitted('update:searchQuery')).toEqual([['id:42']])
    ;(wrapper.vm as any).resetPendingSearch()
    await wrapper.vm.$nextTick()
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('change')).toBeUndefined()
  })
})
