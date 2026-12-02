import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

import PlanEditDialog from '../PlanEditDialog.vue'
import type { AdminGroup } from '@/types'

const { updatePlan, createPlan, showError, showSuccess, authState } = vi.hoisted(() => ({
  updatePlan: vi.fn(),
  createPlan: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  authState: { isSimpleMode: false },
}))

vi.mock('@/api/admin/payment', () => {
  const adminPaymentAPI = { updatePlan, createPlan }
  return { adminPaymentAPI, default: adminPaymentAPI }
})

vi.mock('@/stores', () => ({ useAuthStore: () => authState }))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'payment.admin.subscriptionCnyPayPreview') return `preview ${params?.amount}`
        if (key === 'payment.admin.subscriptionCnyPayPreviewWithFee') return `fee ${params?.feeRate} ${params?.total}`
        return key
      },
    }),
  }
})

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: Boolean,
    title: String,
    width: String,
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: [String, Number],
    options: {
      type: Array,
      default: () => [],
    },
    placeholder: String,
  },
  emits: ['update:modelValue'],
  setup(_props, { emit }) {
    const onChange = (event: Event) => {
      const value = (event.target as HTMLSelectElement).value
      emit('update:modelValue', value === '' ? null : Number(value))
    }
    return { onChange }
  },
  template: `
    <select
      :value="modelValue ?? ''"
      @change="onChange"
    >
      <option value="">{{ placeholder }}</option>
      <option
        v-for="option in options"
        :key="option.value"
        :value="option.value"
        :data-platform="option.platform"
      >
        {{ option.label }}
      </option>
    </select>
  `,
})

const GroupSelectorStub = defineComponent({
  name: 'GroupSelectorStub',
  props: {
    modelValue: { type: Array, default: () => [] },
    groups: { type: Array, default: () => [] },
    label: String,
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    const onChange = (id: number, event: Event) => {
      const ids = props.modelValue as number[]
      const checked = (event.target as HTMLInputElement).checked
      emit('update:modelValue', checked ? [...ids, id] : ids.filter(value => value !== id))
    }
    return { onChange }
  },
  template: `
    <div>
      <label v-for="group in groups" :key="group.id">
        <input type="checkbox" :value="group.id" :checked="modelValue.includes(group.id)" @change="onChange(group.id, $event)" />
        {{ group.name }}
      </label>
    </div>
  `,
})

const groupFixture = (overrides: Partial<AdminGroup>): AdminGroup => ({
  id: 1,
  name: 'OpenAI',
  description: null,
  platform: 'openai',
  rate_multiplier: 1,
  rpm_limit: 0,
  is_exclusive: false,
  status: 'active',
  subscription_type: 'subscription',
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  allow_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  peak_rate_enabled: false,
  peak_start: '',
  peak_end: '',
  peak_rate_multiplier: 1,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: '2026-07-01T00:00:00Z',
  updated_at: '2026-07-01T00:00:00Z',
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: false,
  sort_order: 0,
  ...overrides,
})

function mountDialog({
  groups = [],
  paymentConfig = null,
}: {
  groups?: AdminGroup[]
  paymentConfig?: Record<string, unknown> | null
} = {}) {
  return mount(PlanEditDialog, {
    props: {
      show: true,
      plan: null,
      groups,
      paymentConfig,
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: SelectStub,
        Icon: true,
        GroupBadge: true,
        GroupSelector: GroupSelectorStub,
      },
    },
  })
}

describe('PlanEditDialog subscription CNY payment preview', () => {
  beforeEach(() => {
    authState.isSimpleMode = false
    updatePlan.mockReset().mockResolvedValue({})
    createPlan.mockReset().mockResolvedValue({})
    showError.mockReset()
    showSuccess.mockReset()
  })

  it('shows CNY channel charge using the configured subscription rate and fee', async () => {
    const wrapper = mountDialog({
      paymentConfig: {
        subscription_usd_to_cny_rate: 7.15,
        recharge_fee_rate: 2.5,
      },
    })

    await wrapper.find('input[type="number"]').setValue('9.99')

    expect(wrapper.text()).toContain('preview')
    expect(wrapper.text()).toContain('¥71.43')
    expect(wrapper.text()).toContain('fee 2.5')
    expect(wrapper.text()).toContain('¥73.22')
  })

  it('hides the preview when the subscription rate is not configured', async () => {
    const wrapper = mountDialog({
      paymentConfig: {
        subscription_usd_to_cny_rate: 0,
        recharge_fee_rate: 2.5,
      },
    })

    await wrapper.find('input[type="number"]').setValue('9.99')

    expect(wrapper.text()).not.toContain('preview')
    expect(wrapper.text()).not.toContain('¥71.43')
  })

  it('allows composite subscription groups for payment plans', () => {
    const wrapper = mountDialog({
      groups: [
        groupFixture({
          id: 10,
          name: 'OpenAI + Claude + Gemini + Grok',
          platform: 'composite',
          rate_multiplier: 1.2,
          subscription_type: 'subscription',
        }),
        groupFixture({
          id: 11,
          name: 'Standard OpenAI',
          platform: 'openai',
          subscription_type: 'standard',
        }),
      ],
    })

    const options = wrapper.findAll('option').map(option => option.text())

    expect(options).toContain('OpenAI + Claude + Gemini + Grok — composite (1.2x)')
    expect(options).not.toContain('Standard OpenAI — openai (1x)')
  })
})

describe('PlanEditDialog', () => {
  beforeEach(() => {
    authState.isSimpleMode = false
    updatePlan.mockReset().mockResolvedValue({})
    createPlan.mockReset().mockResolvedValue({})
    showError.mockReset()
    showSuccess.mockReset()
  })

  it('loads each source group scope and submits standard target selection or explicit empty scope', async () => {
    const wrapper = mountDialog({ groups: [
      groupFixture({ id: 1, extra: { subscription: { usable_group_ids: [10] } } }),
      groupFixture({ id: 2, extra: { subscription: { usable_group_ids: [11] } } }),
      groupFixture({ id: 10, name: 'Target B', subscription_type: 'standard' }),
      groupFixture({ id: 11, name: 'Target C', subscription_type: 'standard' }),
      groupFixture({ id: 12, subscription_type: 'standard', status: 'inactive' }),
    ] })
    const sourceSelect = wrapper.findAllComponents(SelectStub)[0].get('select')
    await sourceSelect.setValue('1')
    const targets = wrapper.findComponent(GroupSelectorStub)
    expect(targets.props('modelValue')).toEqual([10])
    expect((targets.props('groups') as AdminGroup[]).map(group => group.id)).toEqual([1, 10, 11])
    await targets.get('input[value="11"]').setValue(true)
    expect(targets.props('modelValue')).toEqual([10, 11])

    await wrapper.find('input[type="text"]').setValue('Plan')
    await wrapper.find('textarea').setValue('Description')
    await wrapper.find('input[type="number"]').setValue('5')
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(createPlan).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 1, usable_group_ids: [10, 11] }))

    await sourceSelect.setValue('2')
    expect(targets.props('modelValue')).toEqual([11])
    await targets.get('input[value="11"]').setValue(false)
    expect(targets.props('modelValue')).toEqual([])
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(createPlan).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 2, usable_group_ids: [] }))
    expect(wrapper.text()).toContain('payment.admin.usableGroupsEmpty')
    expect(wrapper.text()).toContain('payment.admin.usableGroupsHint')
  })

  it('recomputes platform-compatible targets and reloads each source scope on source selection events', async () => {
    const wrapper = mountDialog({ groups: [
      groupFixture({ id: 1, name: 'OpenAI source', extra: { subscription: { usable_group_ids: [20] } } }),
      groupFixture({ id: 2, name: 'Composite source', platform: 'composite', extra: { subscription: { usable_group_ids: [10, 20] } } }),
      groupFixture({ id: 3, name: 'Claude source', platform: 'anthropic', extra: { subscription: { usable_group_ids: [20] } } }),
      groupFixture({ id: 10, name: 'OpenAI target', subscription_type: 'standard' }),
      groupFixture({ id: 20, name: 'Claude target', platform: 'anthropic', subscription_type: 'standard' }),
      groupFixture({ id: 30, name: 'Gemini target', platform: 'gemini', subscription_type: 'standard' }),
      groupFixture({ id: 40, name: 'Inactive target', subscription_type: 'standard', status: 'inactive' }),
    ] })
    const source = wrapper.findAllComponents(SelectStub)[0].get('select')
    await source.setValue('1')
    const targets = wrapper.findComponent(GroupSelectorStub)
    expect((targets.props('groups') as AdminGroup[]).map(group => group.id)).toEqual([1, 10])
    expect(targets.props('modelValue')).toEqual([])
    expect(wrapper.get('[data-testid="plan-usable-groups"]').text()).toContain('Claude target · payment.planCard.groupUnavailable')
    await wrapper.get('button[aria-label="common.remove"]').trigger('click')
    expect(wrapper.text()).toContain('payment.admin.usableGroupsEmpty')

    await source.setValue('2')
    expect((targets.props('groups') as AdminGroup[]).map(group => group.id)).toEqual([2, 10, 20, 30])
    expect(targets.props('modelValue')).toEqual([10, 20])
    await targets.get('input[value="30"]').setValue(true)
    expect(targets.props('modelValue')).toEqual([10, 20, 30])
    await source.setValue('3')
    expect((targets.props('groups') as AdminGroup[]).map(group => group.id)).toEqual([3, 20])
    expect(targets.props('modelValue')).toEqual([20])
    wrapper.unmount()
  })

  it('selects only the current real source itself and saves self with standard targets', async () => {
    const wrapper = mountDialog({ groups: [
      groupFixture({ id: 1, name: 'First source' }),
      groupFixture({ id: 2, name: 'Second source' }),
      groupFixture({ id: 10, subscription_type: 'standard' }),
    ] })
    expect(wrapper.findComponent(GroupSelectorStub).exists()).toBe(false)
    const source = wrapper.findAllComponents(SelectStub)[0].get('select')
    await source.setValue('1')
    const targets = wrapper.findComponent(GroupSelectorStub)
    expect(targets.find('input[value="0"]').exists()).toBe(false)
    expect(targets.find('input[value="2"]').exists()).toBe(false)
    await targets.get('input[value="1"]').setValue(true)
    await targets.get('input[value="10"]').setValue(true)
    await wrapper.find('input[type="text"]').setValue('Plan')
    await wrapper.find('textarea').setValue('Description')
    await wrapper.find('input[type="number"]').setValue('5')
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(createPlan).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 1, usable_group_ids: [1, 10] }))
    await source.setValue('2')
    expect(targets.find('input[value="1"]').exists()).toBe(false)
    expect(targets.find('input[value="2"]').exists()).toBe(true)
    expect(targets.props('modelValue')).toEqual([])
    await targets.get('input[value="2"]').setValue(true)
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(createPlan).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 2, usable_group_ids: [2] }))
    wrapper.unmount()
  })

  it('loads explicit self as available, omits unchanged scope and preserves ID order on edits', async () => {
    const wrapper = mountDialog({ groups: [
      groupFixture({ id: 1, extra: { subscription: { usable_group_ids: [10, 1] } } }),
      groupFixture({ id: 10, subscription_type: 'standard' }),
      groupFixture({ id: 11, subscription_type: 'standard' }),
    ] })
    const plan = { id: 7, group_id: 1, name: 'Plan', description: 'desc', price: 5, validity_days: 30, validity_unit: 'day', features: [], for_sale: true, reset_enabled: true, sort_order: 0 }
    await wrapper.setProps({ show: false, plan })
    await wrapper.setProps({ show: true })
    const targets = wrapper.findComponent(GroupSelectorStub)
    expect(targets.props('modelValue')).toEqual([10, 1])
    expect(wrapper.text()).not.toContain('payment.planCard.groupUnavailable')
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan.mock.calls[0][1]).not.toHaveProperty('usable_group_ids')
    await targets.get('input[value="11"]').setValue(true)
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan).toHaveBeenLastCalledWith(7, expect.objectContaining({ usable_group_ids: [10, 1, 11] }))
    for (const id of [10, 1, 11]) await targets.get(`input[value="${id}"]`).setValue(false)
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan).toHaveBeenLastCalledWith(7, expect.objectContaining({ usable_group_ids: [] }))
    wrapper.unmount()
  })

  it('preserves hidden Composite self IDs in SimpleMode until explicitly removed', async () => {
    authState.isSimpleMode = true
    const wrapper = mountDialog({ groups: [
      groupFixture({ id: 1, name: 'Composite source', platform: 'composite', extra: { subscription: { usable_group_ids: [1, 10] } } }),
      groupFixture({ id: 10, subscription_type: 'standard' }),
      groupFixture({ id: 20, platform: 'anthropic', subscription_type: 'standard' }),
      groupFixture({ id: 30, platform: 'composite', subscription_type: 'standard' }),
    ] })
    const plan = { id: 7, group_id: 1, name: 'Plan', description: 'desc', price: 5, validity_days: 30, validity_unit: 'day', features: [], for_sale: true, reset_enabled: true, sort_order: 0 }
    await wrapper.setProps({ show: false, plan })
    await wrapper.setProps({ show: true })
    const targets = wrapper.findComponent(GroupSelectorStub)
    expect((targets.props('groups') as AdminGroup[]).map(group => group.id)).toEqual([10, 20])
    expect(targets.props('modelValue')).toEqual([10])
    expect(wrapper.get('[data-testid="plan-usable-groups"]').text()).toContain('Composite source · payment.planCard.groupUnavailable')
    targets.vm.$emit('update:modelValue', [10])
    await wrapper.vm.$nextTick()
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan.mock.calls[0][1]).not.toHaveProperty('usable_group_ids')
    await targets.get('input[value="20"]').setValue(true)
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan).toHaveBeenLastCalledWith(7, expect.objectContaining({ usable_group_ids: [1, 10, 20] }))
    expect(wrapper.text()).toContain('payment.planCard.groupUnavailable')
    await wrapper.get('button[aria-label="common.remove"]').trigger('click')
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan).toHaveBeenLastCalledWith(7, expect.objectContaining({ usable_group_ids: [10, 20] }))
    expect(wrapper.text()).not.toContain('payment.planCard.groupUnavailable')
    wrapper.unmount()
  })

  it('keeps Composite self selectable in normal mode', async () => {
    const wrapper = mountDialog({ groups: [
      groupFixture({ id: 1, name: 'Composite source', platform: 'composite', extra: { subscription: { usable_group_ids: [1] } } }),
      groupFixture({ id: 2, platform: 'composite' }),
      groupFixture({ id: 10, subscription_type: 'standard' }),
    ] })
    await wrapper.findAllComponents(SelectStub)[0].get('select').setValue('1')
    const targets = wrapper.findComponent(GroupSelectorStub)
    expect((targets.props('groups') as AdminGroup[]).map(group => group.id)).toEqual([1, 10])
    expect(targets.props('modelValue')).toEqual([1])
    expect((targets.get('input[value="1"]').element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.text()).not.toContain('payment.planCard.groupUnavailable')
    wrapper.unmount()
  })

  it('preserves unavailable target IDs until explicitly removed and reloads shared scope on reopening', async () => {
    const wrapper = mountDialog({ groups: [groupFixture({ id: 1, extra: { subscription: { usable_group_ids: [999] } } })] })
    const plan = { id: 7, group_id: 1, name: 'Plan', description: 'desc', price: 5, validity_days: 30, validity_unit: 'day', features: [], for_sale: true, reset_enabled: true, sort_order: 0 }
    await wrapper.setProps({ show: false, plan })
    await wrapper.setProps({ show: true })
    expect(wrapper.text()).toContain('payment.planCard.groupUnavailable')
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan.mock.calls[0][1]).not.toHaveProperty('usable_group_ids')
    await wrapper.get('button[aria-label="common.remove"]').trigger('click')
    expect(wrapper.text()).not.toContain('payment.planCard.groupUnavailable')
    expect(wrapper.text()).toContain('payment.admin.usableGroupsEmpty')
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()
    expect(updatePlan).toHaveBeenLastCalledWith(7, expect.objectContaining({ usable_group_ids: [] }))
    await wrapper.setProps({ show: false, groups: [
      groupFixture({ id: 1, extra: { subscription: { usable_group_ids: [10] } } }),
      groupFixture({ id: 10, subscription_type: 'standard' }),
    ] })
    await wrapper.setProps({ show: true })
    expect(wrapper.findComponent(GroupSelectorStub).props('modelValue')).toEqual([10])
  })

  it('loads and submits product_name for existing plans', async () => {
    const wrapper = mount(PlanEditDialog, {
      props: {
        show: false,
        plan: {
          id: 7,
          group_id: 3,
          name: 'Pro 月卡',
          product_name: '旧订单名称',
          description: 'desc',
          price: 99,
          original_price: 199,
          validity_days: 30,
          validity_unit: 'days',
          features: ['feature-a'],
          for_sale: true,
          sort_order: 1,
        } as any,
        groups: [
          {
            id: 3,
            name: 'OpenAI',
            platform: 'openai',
            rate_multiplier: 1,
            subscription_type: 'subscription',
          },
        ] as any,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          GroupBadge: true,
          GroupSelector: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    expect(setupState.planForm.product_name).toBe('旧订单名称')

    setupState.planForm.product_name = '新的订单名称'
    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()

    expect(updatePlan).toHaveBeenCalledWith(7, expect.objectContaining({
      product_name: '新的订单名称',
    }))
  })

  it('submits canonical validity_unit for new monthly plans', async () => {
    const wrapper = mount(PlanEditDialog, {
      props: {
        show: false,
        plan: null,
        groups: [
          {
            id: 3,
            name: 'OpenAI',
            platform: 'openai',
            rate_multiplier: 1,
            subscription_type: 'subscription',
          },
        ] as any,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          GroupBadge: true,
          GroupSelector: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.planForm.name = 'Pro 月卡'
    setupState.planForm.group_id = 3
    setupState.planForm.description = 'desc'
    setupState.planForm.price = 99
    setupState.planForm.validity_days = 1
    setupState.planForm.validity_unit = 'months'

    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()

    expect(createPlan).toHaveBeenCalledWith(expect.objectContaining({
      validity_unit: 'month',
    }))
  })

  it('normalizes legacy validity_unit when editing existing plans', async () => {
    const wrapper = mount(PlanEditDialog, {
      props: {
        show: false,
        plan: {
          id: 8,
          group_id: 3,
          name: 'Legacy 月卡',
          product_name: '',
          description: 'desc',
          price: 99,
          original_price: 199,
          validity_days: 1,
          validity_unit: 'months',
          features: [],
          for_sale: true,
          sort_order: 1,
        } as any,
        groups: [
          {
            id: 3,
            name: 'OpenAI',
            platform: 'openai',
            rate_multiplier: 1,
            subscription_type: 'subscription',
          },
        ] as any,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          GroupBadge: true,
          GroupSelector: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    expect(setupState.planForm.validity_unit).toBe('month')
  })

  it('includes reset_enabled=true in create payload by default', async () => {
    const wrapper = mount(PlanEditDialog, {
      props: {
        show: false,
        plan: null,
        groups: [
          {
            id: 3,
            name: 'OpenAI',
            platform: 'openai',
            rate_multiplier: 1,
            subscription_type: 'subscription',
          },
        ] as any,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          GroupBadge: true,
          GroupSelector: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    const resetSwitch = wrapper.get('[data-test="plan-reset-enabled-switch"]')
    expect(resetSwitch.attributes('role')).toBe('switch')
    expect(resetSwitch.attributes('aria-checked')).toBe('true')

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.planForm.name = 'Pro 月卡'
    setupState.planForm.group_id = 3
    setupState.planForm.description = 'desc'
    setupState.planForm.price = 99
    setupState.planForm.validity_days = 30

    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()

    expect(createPlan).toHaveBeenCalledWith(expect.objectContaining({
      reset_enabled: true,
    }))
  })

  it('includes reset_enabled in edit payload when enabled', async () => {
    const wrapper = mount(PlanEditDialog, {
      props: {
        show: false,
        plan: {
          id: 9,
          group_id: 3,
          name: 'Pro 月卡',
          product_name: '',
          description: 'desc',
          price: 99,
          original_price: 199,
          validity_days: 30,
          validity_unit: 'day',
          features: [],
          for_sale: false,
          reset_enabled: true,
          sort_order: 1,
        } as any,
        groups: [
          {
            id: 3,
            name: 'OpenAI',
            platform: 'openai',
            rate_multiplier: 1,
            subscription_type: 'subscription',
          },
        ] as any,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          GroupBadge: true,
          GroupSelector: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()

    expect(updatePlan).toHaveBeenCalledWith(9, expect.objectContaining({
      reset_enabled: true,
    }))
  })

  it('preserves reset_enabled=false when for_sale is true on existing plans', async () => {
    const wrapper = mount(PlanEditDialog, {
      props: {
        show: false,
        plan: {
          id: 10,
          group_id: 3,
          name: 'Legacy Reset Disabled',
          product_name: '',
          description: 'desc',
          price: 99,
          original_price: 199,
          validity_days: 30,
          validity_unit: 'day',
          features: [],
          for_sale: true,
          reset_enabled: false,
          sort_order: 1,
        } as any,
        groups: [
          {
            id: 3,
            name: 'OpenAI',
            platform: 'openai',
            rate_multiplier: 1,
            subscription_type: 'subscription',
          },
        ] as any,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          GroupBadge: true,
          GroupSelector: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    expect(setupState.planForm.reset_enabled).toBe(false)

    await wrapper.get('#plan-form').trigger('submit.prevent')
    await flushPromises()

    expect(updatePlan).toHaveBeenCalledWith(10, expect.objectContaining({
      for_sale: true,
      reset_enabled: false,
    }))
  })
})
