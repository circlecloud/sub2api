import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import AdminRefundDialog from '@/components/admin/payment/AdminRefundDialog.vue'
import type { PaymentOrder } from '@/types/payment'

const { refundOrder, showSuccess, showError } = vi.hoisted(() => ({
  refundOrder: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (key === 'payment.admin.sendRefundCodeCooldown') return `cooldown:${params?.seconds}`
      return key
    },
  }),
}))

vi.mock('@/api/admin/payment', () => ({
  adminPaymentAPI: {
    refundOrder,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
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

function mountDialog(order: PaymentOrder) {
  return mount(AdminRefundDialog, {
    props: {
      show: false,
      order,
      submitting: false,
    },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'width'],
          template: '<div><slot /><slot name="footer" /></div>',
        },
      },
    },
  })
}

describe('AdminRefundDialog', () => {
  beforeEach(() => {
    refundOrder.mockReset()
    refundOrder.mockResolvedValue({ data: { message: 'verification code sent' } })
    showSuccess.mockReset()
    showError.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows a verification code field for Miaopay refunds and emits the code', async () => {
    const wrapper = mountDialog(buildOrder({ payment_type: 'miaopay' }))

    await wrapper.setProps({ show: true })
    await nextTick()

    await wrapper.get('input[type="number"]').setValue('88')
    await wrapper.get('textarea').setValue('manual refund')
    await wrapper.get('#refund-code').setValue('654321')
    await wrapper.get('form').trigger('submit.prevent')

    expect(wrapper.emitted('confirm')).toHaveLength(1)
    expect(wrapper.emitted('confirm')?.[0]?.[0]).toMatchObject({
      amount: 88,
      reason: 'manual refund',
      code: '654321',
      deduct_balance: true,
      force: false,
    })
  })

  it('shows inline success feedback and starts cooldown after sending a refund code', async () => {
    vi.useFakeTimers()
    const wrapper = mountDialog(buildOrder({ payment_type: 'miaopay' }))

    await wrapper.setProps({ show: true })
    await nextTick()

    await wrapper.get('[data-testid="send-refund-code"]').trigger('click')
    await flushPromises()

    expect(refundOrder).toHaveBeenCalledWith(42, { send_code_only: true })
    expect(showSuccess).toHaveBeenCalledWith('verification code sent')
    expect(wrapper.text()).toContain('verification code sent')
    expect(wrapper.get('[data-testid="send-refund-code"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="send-refund-code"]').text()).toContain('cooldown:60')

    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.get('[data-testid="send-refund-code"]').text()).toContain('cooldown:59')
  })

  it('stops allowing resend after three successful code sends for the same order', async () => {
    vi.useFakeTimers()
    const wrapper = mountDialog(buildOrder({ payment_type: 'miaopay' }))

    await wrapper.setProps({ show: true })
    await nextTick()

    for (let i = 0; i < 3; i += 1) {
      await wrapper.get('[data-testid="send-refund-code"]').trigger('click')
      await flushPromises()
      await vi.advanceTimersByTimeAsync(60000)
    }

    expect(refundOrder).toHaveBeenCalledTimes(3)
    expect(wrapper.get('[data-testid="send-refund-code"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('payment.admin.refundCodeSendLimitReached')
  })

  it('hides the verification code field for non-Miaopay refunds', async () => {
    const wrapper = mountDialog(buildOrder({ payment_type: 'alipay' }))

    await wrapper.setProps({ show: true })
    await nextTick()

    expect(wrapper.find('#refund-code').exists()).toBe(false)
    expect(wrapper.find('[data-testid="send-refund-code"]').exists()).toBe(false)
  })
})
