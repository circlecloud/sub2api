import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'

import UserBalanceHistoryModal from '../UserBalanceHistoryModal.vue'

const { getUserBalanceHistory } = vi.hoisted(() => ({
  getUserBalanceHistory: vi.fn(),
}))

const messages: Record<string, string> = {
  'admin.users.balanceHistoryTitle': '用户充值和并发变动记录',
  'admin.users.createdAt': '创建时间',
  'admin.users.currentBalance': '当前余额',
  'admin.users.notes': '备注',
  'admin.users.totalRecharged': '总充值',
  'admin.users.allTypes': '全部类型',
  'admin.users.typeBalance': '余额（兑换码）',
  'admin.users.typeAffiliateBalance': '余额（返利转入）',
  'admin.users.typeAdminBalance': '余额（管理员调整）',
  'admin.users.typeConcurrency': '并发（兑换码）',
  'admin.users.typeAdminConcurrency': '并发（管理员调整）',
  'admin.users.typeSubscription': '订阅',
  'admin.users.typeQuotaReset': '额度重置',
  'admin.users.typeSubscriptionDeduct': '订阅时长扣减',
  'admin.users.noBalanceHistory': '暂无变动记录',
  'admin.users.deposit': '充值',
  'admin.users.withdraw': '退款',
  'pagination.previous': '上一页',
  'pagination.next': '下一页',
  'redeem.balanceAddedRedeem': '余额充值（兑换）',
  'redeem.balanceAddedAffiliate': '余额充值（返利转入）',
  'redeem.balanceAddedAdmin': '余额充值（管理员）',
  'redeem.balanceDeductedAdmin': '余额扣除（管理员）',
  'redeem.concurrencyAddedRedeem': '并发增加（兑换）',
  'redeem.concurrencyAddedAdmin': '并发增加（管理员）',
  'redeem.concurrencyReducedAdmin': '并发减少（管理员）',
  'redeem.concurrencyAddedSubscription': '并发增加（订阅）',
  'redeem.concurrencyReducedSubscription': '并发减少（订阅）',
  'redeem.systemAdjustment': '系统调整',
  'redeem.adminAdjustment': '管理员调整',
  'redeem.subscriptionDurationIncrease': '订阅时长增加',
  'redeem.subscriptionDurationDeduction': '订阅时长扣减',
  'redeem.quotaReset': '额度重置',
  'redeem.quotaResetCompensation': '额度重置补偿',
  'redeem.adminQuotaReset': '管理员重置',
  'redeem.group': '分组',
  'redeem.days': '天',
  'redeem.hours': '小时',
  'redeem.requests': '请求',
  'common.unknown': '未知',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

vi.mock('@/api/admin', () => ({
  adminAPI: {
    users: {
      getUserBalanceHistory,
    },
  },
}))

vi.mock('@/utils/format', () => ({
  formatDateTime: () => '2026/05/07 02:39:19',
}))

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: ['modelValue', 'options'],
  emits: ['update:modelValue', 'change'],
  setup(props, { emit }) {
    return () => h('div', { class: 'select-stub' }, [
      ...(props.options ?? []).map((option: any) => h('span', { class: 'select-option', key: option.value }, option.label)),
      h('button', {
        type: 'button',
        class: 'select-quota-reset',
        onClick: () => {
          emit('update:modelValue', 'quota_reset')
          emit('change')
        },
      }, 'select quota_reset'),
    ])
  },
})

const RedeemQuotaEventTooltipStub = defineComponent({
  name: 'RedeemQuotaEventTooltip',
  props: ['type', 'notes', 'value', 'validityDays', 'groupName'],
  setup(props) {
    return () => h('span', {
      class: 'redeem-quota-tooltip-stub',
      'data-type': props.type,
      'data-notes': props.notes,
      'data-value': props.value,
      'data-validity-days': props.validityDays,
      'data-group-name': props.groupName,
    }, '?')
  },
})

const mountModal = () => mount(UserBalanceHistoryModal, {
  props: {
    show: false,
    user: {
      id: 11,
      email: 'user@example.com',
      username: 'user',
      role: 'user',
      balance: 0,
      concurrency: 1,
      status: 'active',
      created_at: '2026-05-01T00:00:00Z',
      updated_at: '2026-05-01T00:00:00Z',
      notes: '',
      allowed_groups: null,
    } as any,
  },
  global: {
    stubs: {
      BaseDialog: { template: '<div><slot /></div>' },
      Select: SelectStub,
      Icon: {
        props: ['name'],
        template: '<span class="icon-stub" :data-icon="name" />',
      },
      RedeemQuotaEventTooltip: RedeemQuotaEventTooltipStub,
    },
  },
})

describe('UserBalanceHistoryModal quota event display', () => {
  const quotaResetNotes = JSON.stringify({
    schema: 'subscription_quota_event/v1',
    event: 'quota_reset',
    reason: 'admin_reset',
    group_name: '桥洞后宫',
    reset_quota_usd: 80,
    resets: ['daily', 'weekly'],
  })
  const subscriptionDeductNotes = JSON.stringify({
    schema: 'subscription_quota_event/v1',
    event: 'subscription_deduct',
    reason: 'quota_reset',
    group_name: '桥洞后宫',
    deducted_days: 7,
  })
  const subscriptionCompensationNotes = JSON.stringify({
    schema: 'subscription_quota_event/v1',
    event: 'subscription_compensation',
    reason: 'quota_reset',
    group_name: '桥洞后宫',
    compensation_days: 5 + 23 / 24,
  })

  beforeEach(() => {
    getUserBalanceHistory.mockReset().mockResolvedValue({
      items: [
        {
          id: 3,
          code: 'RESET-C',
          type: 'subscription',
          value: 5 + 23 / 24,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          group_id: 202,
          validity_days: 0,
          group: { id: 202, name: 'fallback group' },
          notes: subscriptionCompensationNotes,
        },
        {
          id: 2,
          code: 'RESET-Q',
          type: 'quota_reset',
          value: 80,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          group_id: 202,
          validity_days: 7,
          group: { id: 202, name: 'fallback group' },
          notes: quotaResetNotes,
        },
        {
          id: 1,
          code: 'RESET-D',
          type: 'subscription_deduct',
          value: -7,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          group: { id: 202, name: 'fallback group' },
          notes: subscriptionDeductNotes,
        },
        {
          id: 4,
          code: 'ADMIN-SUB',
          type: 'subscription',
          value: -3,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          group: { id: 202, name: '桥洞后宫' },
          notes: '管理员调整订阅时长',
        },
      ],
      total: 4,
      page: 1,
      page_size: 15,
      pages: 1,
      total_recharged: 0,
    })
  })

  it('renders quota reset related records like user redeem history', async () => {
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.text()).toContain('额度重置补偿')
    expect(wrapper.text()).toContain('额度重置')
    expect(wrapper.text()).toContain('管理员重置')
    expect(wrapper.text()).toContain('订阅时长扣减')
    expect(wrapper.text()).toContain('管理员调整')
    expect(wrapper.text()).toContain('分组: 桥洞后宫')
    expect(wrapper.text()).toContain('+$80.000')
    expect(wrapper.text()).toContain('+5 天 23 小时')
    expect(wrapper.text()).toContain('-7 天')
    expect(wrapper.text()).toContain('-3 天')
    expect(wrapper.text()).not.toContain(quotaResetNotes)
    expect(wrapper.text()).not.toContain(subscriptionDeductNotes)
    expect(wrapper.text()).not.toContain(subscriptionCompensationNotes)
    expect(wrapper.text()).not.toContain('未知')
    expect(wrapper.findAll('.redeem-quota-tooltip-stub')).toHaveLength(4)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="quota_reset"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription_deduct"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription"][data-value="5.958333333333333"]').exists()).toBe(true)

    await wrapper.find('.select-quota-reset').trigger('click')
    await flushPromises()

    expect(getUserBalanceHistory).toHaveBeenLastCalledWith(11, 1, 15, 'quota_reset')
  })
})
