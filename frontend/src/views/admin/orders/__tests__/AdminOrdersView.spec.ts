import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick } from 'vue'
import { formatOrderDateTime } from '@/components/payment/orderUtils'
import AdminOrdersView from '../AdminOrdersView.vue'
import type { PaymentOrder } from '@/types/payment'

const { getOrders, getOrder, refundOrder, showSuccess, showError, showWarning } = vi.hoisted(() => ({
  getOrders: vi.fn(),
  getOrder: vi.fn(),
  refundOrder: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

vi.mock('@/api/admin/payment', () => {
  const adminPaymentAPI = {
    getOrders,
    refundOrder,
    cancelOrder: vi.fn(),
    retryRecharge: vi.fn(),
    getOrder,
  }
  return {
    adminPaymentAPI,
    default: adminPaymentAPI,
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
    showWarning,
  }),
}))

vi.mock('@/utils/apiError', () => ({
  extractI18nErrorMessage: () => 'request failed',
}))

function buildOrder(overrides: Partial<PaymentOrder> = {}): PaymentOrder {
  return {
    id: 42,
    user_id: 7,
    amount: 88,
    pay_amount: 88,
    fee_rate: 0,
    payment_type: 'miaopay',
    out_trade_no: 'sub2_refund_order_42',
    status: 'COMPLETED',
    order_type: 'balance',
    created_at: '2026-04-23T08:00:00Z',
    expires_at: '2099-01-01T00:30:00Z',
    refund_amount: 0,
    ...overrides,
  }
}

const AppLayoutStub = { template: '<div><slot /></div>' }
const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: {
      type: [String, Number, Boolean, Object, Array],
      default: undefined,
    },
    options: {
      type: Array,
      default: () => [],
    },
  },
  template: '<div />',
})
const PaginationStub = { template: '<div />' }
const BaseDialogStub = { props: ['show', 'title', 'width'], template: '<div><slot /></div>' }
const IconStub = { template: '<span />' }
const OrderStatusBadgeStub = { template: '<span />' }

const OrderTableStub = defineComponent({
  props: {
    orders: {
      type: Array,
      default: () => [],
    },
  },
  setup(props, { slots }) {
    return () => h('div', props.orders.map((row: PaymentOrder) => slots.actions?.({ row })))
  },
})

const AdminRefundDialogStub = defineComponent({
  props: {
    show: Boolean,
    order: Object,
    submitting: Boolean,
    warning: String,
    requireForce: Boolean,
  },
  emits: ['confirm', 'cancel'],
  setup(props, { emit }) {
    return () => h('div', [
      h('div', { 'data-testid': 'refund-warning' }, props.warning ?? ''),
      h('div', { 'data-testid': 'refund-require-force' }, String(Boolean(props.requireForce))),
      h('button', {
        'data-testid': 'confirm-refund',
        onClick: () => emit('confirm', { amount: 88, reason: 'manual refund', code: '654321', deduct_balance: true, force: false }),
      }),
    ])
  },
})

describe('AdminOrdersView refund flow', () => {
  beforeEach(() => {
    getOrders.mockReset()
    getOrder.mockReset()
    refundOrder.mockReset()
    showSuccess.mockReset()
    showError.mockReset()
    showWarning.mockReset()
    getOrders.mockResolvedValue({ data: { items: [buildOrder()], total: 1 } })
    getOrder.mockResolvedValue({ data: { order: buildOrder(), audit_logs: [] } })
  })

  it('formats subscription timestamps inside audit log details', async () => {
    const order = buildOrder({ id: 51, order_type: 'subscription' })
    const expiresAt = '2026-05-22T01:01:34Z'
    getOrders.mockResolvedValueOnce({ data: { items: [order], total: 1 } })
    getOrder.mockResolvedValueOnce({
      data: {
        order,
        audit_logs: [{
          id: 1,
          action: 'ORDER_PAID',
          detail: JSON.stringify({ subscription_expires_at_after: expiresAt }),
          operator: 'admin@example.com',
          created_at: '2026-05-15T01:00:00Z',
        }],
      },
    })

    const wrapper = mount(AdminOrdersView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Pagination: PaginationStub,
          BaseDialog: BaseDialogStub,
          Icon: IconStub,
          OrderStatusBadge: OrderStatusBadgeStub,
          OrderTable: OrderTableStub,
          AdminRefundDialog: AdminRefundDialogStub,
        },
      },
    })

    await flushPromises()
    const detailTrigger = wrapper.findAll('button').find((button) => button.text().includes('common.view'))
    expect(detailTrigger).toBeTruthy()
    await detailTrigger!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain(formatOrderDateTime(expiresAt))
    expect(wrapper.text()).not.toContain(expiresAt)
  })

  it('exposes the full admin order status filter set', async () => {
    const wrapper = mount(AdminOrdersView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Pagination: PaginationStub,
          BaseDialog: BaseDialogStub,
          Icon: IconStub,
          OrderStatusBadge: OrderStatusBadgeStub,
          OrderTable: OrderTableStub,
          AdminRefundDialog: AdminRefundDialogStub,
        },
      },
    })

    await flushPromises()

    const statusOptions = wrapper.findAllComponents(SelectStub)[0]?.props('options') as Array<{ value: string }>
    expect(statusOptions.map(option => option.value)).toEqual(expect.arrayContaining([
      '',
      'PENDING',
      'PAID',
      'COMPLETED',
      'RECHARGING',
      'EXPIRED',
      'CANCELLED',
      'FAILED',
      'REFUNDING',
      'PARTIALLY_REFUNDED',
      'REFUNDED',
      'REFUND_REQUESTED',
      'REFUND_FAILED',
    ]))
  })

  it('keeps the refund dialog open and surfaces warning when backend returns success=false', async () => {
    refundOrder.mockResolvedValue({ data: { success: false, warning: 'need force confirmation', require_force: true } })

    const wrapper = mount(AdminOrdersView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Pagination: PaginationStub,
          BaseDialog: BaseDialogStub,
          Icon: IconStub,
          OrderStatusBadge: OrderStatusBadgeStub,
          OrderTable: OrderTableStub,
          AdminRefundDialog: AdminRefundDialogStub,
        },
      },
    })

    await flushPromises()
    const refundTrigger = wrapper.findAll('button').find((button) => button.text().includes('payment.admin.refund'))
    expect(refundTrigger).toBeTruthy()
    await refundTrigger!.trigger('click')
    await wrapper.get('[data-testid="confirm-refund"]').trigger('click')
    await flushPromises()
    await nextTick()

    expect(refundOrder).toHaveBeenCalledWith(42, {
      amount: 88,
      reason: 'manual refund',
      code: '654321',
      deduct_balance: true,
      force: false,
    })
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showWarning).toHaveBeenCalledWith('need force confirmation')
    const refundDialog = wrapper.getComponent(AdminRefundDialogStub)
    expect(refundDialog.props('warning')).toBe('need force confirmation')
    expect(refundDialog.props('requireForce')).toBe(true)
  })
})
