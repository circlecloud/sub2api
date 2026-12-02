import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AdminPaymentPlansView from '../AdminPaymentPlansView.vue'

const {
  getPlans,
  getConfig,
  updatePlan,
  deletePlan,
  getGroups,
  showError,
  showSuccess,
  translate,
} = vi.hoisted(() => ({
  getPlans: vi.fn(),
  getConfig: vi.fn(),
  updatePlan: vi.fn(),
  deletePlan: vi.fn(),
  getGroups: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  translate: vi.fn(),
}))

vi.mock('@/api/admin/payment', () => {
  const adminPaymentAPI = {
    getPlans,
    getConfig,
    updatePlan,
    deletePlan,
  }

  return {
    adminPaymentAPI,
    default: adminPaymentAPI,
  }
})

vi.mock('@/api/admin', () => ({
  default: {
    groups: {
      getAll: getGroups,
    },
  },
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: translate,
    }),
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('@/utils/apiError', () => ({
  extractI18nErrorMessage: () => 'request failed',
}))

const AppLayoutStub = { template: '<div><slot /></div>' }
const ConfirmDialogStub = { template: '<div />' }
const IconStub = { template: '<span />' }
const GroupBadgeStub = { template: '<span />' }
const PlanEditDialogStub = { template: '<div />' }

const DataTableStub = defineComponent({
  props: {
    columns: {
      type: Array,
      default: () => [],
    },
    data: {
      type: Array,
      default: () => [],
    },
    loading: Boolean,
  },
  setup(props, { slots }) {
    return () => h('div', [
      h(
        'div',
        { 'data-testid': 'headers' },
        (props.columns as any[]).map(column => h(
          'span',
          { 'data-testid': `header-${column.key}` },
          column.label,
        )),
      ),
      h('div', (props.data as any[]).map(row => h(
        'div',
        { 'data-testid': `row-${row.id}` },
        (props.columns as any[]).map(column => h(
          'div',
          { 'data-testid': `cell-${column.key}` },
          slots[`cell-${column.key}`]
            ? slots[`cell-${column.key}`]?.({ value: row[column.key], row })
            : String(row[column.key] ?? ''),
        )),
      ))),
    ])
  },
})

function buildPlan(overrides: Record<string, unknown> = {}) {
  return {
    id: 1,
    group_id: 3,
    name: 'Pro 月卡',
    description: 'desc',
    price: 99,
    original_price: 199,
    validity_days: 30,
    validity_unit: 'day',
    features: [],
    for_sale: true,
    reset_enabled: true,
    sort_order: 1,
    ...overrides,
  }
}

function mountView() {
  return mount(AdminPaymentPlansView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        DataTable: DataTableStub,
        ConfirmDialog: ConfirmDialogStub,
        Icon: IconStub,
        GroupBadge: GroupBadgeStub,
        PlanEditDialog: PlanEditDialogStub,
      },
    },
  })
}

describe('AdminPaymentPlansView', () => {
  beforeEach(() => {
    getPlans.mockReset()
    getConfig.mockReset().mockResolvedValue({ data: {} })
    updatePlan.mockReset().mockResolvedValue({})
    deletePlan.mockReset().mockResolvedValue({})
    getGroups.mockReset().mockResolvedValue([
      {
        id: 3,
        name: 'OpenAI',
        platform: 'openai',
        rate_multiplier: 1,
        subscription_type: 'subscription',
      },
    ])
    showError.mockReset()
    showSuccess.mockReset()
    translate.mockReset().mockImplementation((key: string) => key === 'payment.admin.resetEnabled' ? '可重置' : key)
  })

  it('refreshes plans and shared group configuration after saving', async () => {
    getPlans.mockResolvedValue({ data: [buildPlan()] })
    const wrapper = mountView()
    await flushPromises()
    getGroups.mockClear()
    getPlans.mockClear()
    wrapper.findComponent(PlanEditDialogStub).vm.$emit('saved')
    await flushPromises()
    expect(getPlans).toHaveBeenCalledTimes(1)
    expect(getGroups).toHaveBeenCalledTimes(1)
  })

  it('uses CNY prices and original prices while keeping legacy prices in USD', async () => {
    getPlans.mockResolvedValue({
      data: [
        buildPlan({
          id: 1,
          name: 'CNY plan',
          price: 499,
          original_price: 599,
          currency: 'CNY',
        }),
        buildPlan({
          id: 2,
          name: 'Legacy plan',
          price: 10,
          original_price: 0,
          currency: '',
        }),
      ],
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.text()).toContain('¥499.00CNY')
    expect(wrapper.text()).toContain('¥599.00')
    expect(wrapper.text()).toContain('$10.00')
  })

  it('normalizes validity units to existing plural translation keys', async () => {
    getPlans.mockResolvedValue({
      data: [
        buildPlan({ id: 1, validity_days: 1, validity_unit: 'day' }),
        buildPlan({ id: 2, validity_days: 2, validity_unit: 'week' }),
        buildPlan({ id: 3, validity_days: 3, validity_unit: 'month' }),
        buildPlan({ id: 4, validity_days: 4, validity_unit: 'days' }),
        buildPlan({ id: 5, validity_days: 5, validity_unit: 'weeks' }),
        buildPlan({ id: 6, validity_days: 6, validity_unit: 'months' }),
        buildPlan({ id: 7, validity_days: 7, validity_unit: 'unknown' }),
        buildPlan({ id: 8, validity_days: 8, validity_unit: '' }),
      ],
    })

    const wrapper = mountView()
    await flushPromises()

    const validityTexts = wrapper.findAll('[data-testid="cell-validity_days"]').map(cell => cell.text())
    expect(validityTexts).toEqual([
      '1 payment.admin.days',
      '2 payment.admin.weeks',
      '3 payment.admin.months',
      '4 payment.admin.days',
      '5 payment.admin.weeks',
      '6 payment.admin.months',
      '7 payment.admin.days',
      '8 payment.admin.days',
    ])
    expect(translate).not.toHaveBeenCalledWith('payment.admin.day')
    expect(translate).not.toHaveBeenCalledWith('payment.admin.week')
    expect(translate).not.toHaveBeenCalledWith('payment.admin.month')
    expect(translate).not.toHaveBeenCalledWith('payment.admin.unknown')
  })

  it('renders the reset_enabled switch and sends both toggle payloads', async () => {
    getPlans.mockResolvedValue({
      data: [
        buildPlan({ id: 1, reset_enabled: true }),
        buildPlan({ id: 2, name: 'Basic 月卡', reset_enabled: false }),
      ],
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="header-reset_enabled"]').text()).toBe('可重置')

    const resetButtons = wrapper.findAll('[data-testid="cell-reset_enabled"] button')
    expect(resetButtons).toHaveLength(2)
    expect(resetButtons[0].attributes('role')).toBe('switch')
    expect(resetButtons[0].attributes('aria-checked')).toBe('true')
    expect(resetButtons[1].attributes('role')).toBe('switch')
    expect(resetButtons[1].attributes('aria-checked')).toBe('false')

    await resetButtons[0].trigger('click')
    await flushPromises()
    expect(updatePlan).toHaveBeenNthCalledWith(1, 1, { reset_enabled: false })

    await resetButtons[1].trigger('click')
    await flushPromises()
    expect(updatePlan).toHaveBeenNthCalledWith(2, 2, { reset_enabled: true })
  })
})
