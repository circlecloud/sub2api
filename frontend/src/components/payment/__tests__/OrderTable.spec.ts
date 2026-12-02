import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'

import OrderTable from '../OrderTable.vue'
import type { PaymentOrder } from '@/types/payment'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

const DataTableStub = defineComponent({
  name: 'DataTableStub',
  props: {
    columns: {
      type: Array,
      default: () => [],
    },
    data: {
      type: Array,
      default: () => [],
    },
  },
  setup(props, { slots }) {
    return () => h('div', [
      h('div', { 'data-testid': 'columns' }, (props.columns as Array<{ key: string; label: string }>).map(column =>
        h('span', { 'data-testid': `column-${column.key}` }, column.label),
      )),
      ...(props.data as PaymentOrder[]).map(row => h('div', { 'data-testid': `row-${row.id}` },
        (props.columns as Array<{ key: keyof PaymentOrder }>).map(column =>
          h('div', { 'data-testid': `cell-${String(column.key)}` }, slots[`cell-${String(column.key)}`]?.({ value: row[column.key], row }) ?? String(row[column.key] ?? '')),
        ),
      )),
    ])
  },
})

const OrderStatusBadgeStub = defineComponent({
  name: 'OrderStatusBadgeStub',
  props: {
    status: {
      type: String,
      required: true,
    },
  },
  template: '<span data-testid="status-badge">{{ status }}</span>',
})

function buildOrder(overrides: Partial<PaymentOrder> = {}): PaymentOrder {
  return {
    id: 1,
    user_id: 10,
    amount: 20,
    pay_amount: 20,
    fee_rate: 0,
    payment_type: 'miaopay',
    out_trade_no: 'sub2_order_1',
    status: 'COMPLETED',
    order_type: 'balance',
    created_at: '2026-05-15T01:01:34Z',
    expires_at: '2026-05-15T01:31:34Z',
    refund_amount: 0,
    ...overrides,
  }
}

describe('OrderTable', () => {
  it('renders order type column with blue balance and purple subscription badges', () => {
    const wrapper = mount(OrderTable, {
      props: {
        orders: [
          buildOrder({ id: 1, order_type: 'balance' }),
          buildOrder({ id: 2, order_type: 'subscription' }),
        ],
        loading: false,
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          OrderStatusBadge: OrderStatusBadgeStub,
        },
      },
    })

    expect(wrapper.get('[data-testid="column-order_type"]').text()).toBe('payment.admin.orderType')

    const badges = wrapper.findAll('[data-testid="order-type-badge"]')
    expect(badges).toHaveLength(2)
    expect(badges[0].text()).toBe('payment.admin.balanceOrder')
    expect(badges[0].classes()).toEqual(expect.arrayContaining(['badge', 'bg-blue-100', 'text-blue-700']))
    expect(badges[1].text()).toBe('payment.admin.subscriptionOrder')
    expect(badges[1].classes()).toEqual(expect.arrayContaining(['badge', 'badge-purple']))
  })
})
