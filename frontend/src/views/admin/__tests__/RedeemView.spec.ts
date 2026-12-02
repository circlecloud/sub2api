import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'

import AdminRedeemView from '../RedeemView.vue'

const {
  listCodes,
  batchUpdate,
  getAllGroups,
  showError,
  showSuccess,
  showInfo,
  clipboardCopy,
} = vi.hoisted(() => ({
  listCodes: vi.fn(),
  batchUpdate: vi.fn(),
  getAllGroups: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  showInfo: vi.fn(),
  clipboardCopy: vi.fn(),
}))

const messages: Record<string, string> = {
  'admin.redeem.searchCodes': '搜索兑换码',
  'admin.redeem.exportCsv': '导出 CSV',
  'admin.redeem.generateCodes': '生成兑换码',
  'admin.redeem.columns.code': '兑换码',
  'admin.redeem.columns.type': '类型',
  'admin.redeem.columns.value': '值',
  'admin.redeem.columns.status': '状态',
  'admin.redeem.columns.usedBy': '使用者',
  'admin.redeem.columns.usedAt': '使用时间',
  'admin.redeem.columns.actions': '操作',
  'admin.redeem.types.balance': '余额',
  'admin.redeem.types.concurrency': '并发数',
  'admin.redeem.types.subscription': '订阅',
  'admin.redeem.types.invitation': '邀请码',
  'admin.redeem.types.quota_reset': '额度重置',
  'admin.redeem.types.subscription_deduct': '订阅扣减',
  'admin.redeem.types.admin_balance': '余额（管理员）',
  'admin.redeem.types.admin_concurrency': '并发数（管理员）',
  'admin.redeem.types.system_concurrency': '并发数（系统）',
  'admin.redeem.quotaResetCompleted': '已重置',
  'redeem.quotaReset': '额度重置',
  'redeem.quotaResetCompensation': '额度重置补偿',
  'redeem.adminQuotaReset': '管理员重置',
  'redeem.subscriptionDurationIncrease': '订阅时长增加',
  'redeem.subscriptionDurationDeduction': '订阅时长扣减',
  'redeem.balanceAddedAdmin': '余额充值（管理员）',
  'redeem.adminAdjustment': '管理员调整',
  'redeem.concurrencyAddedSubscription': '并发增加（订阅）',
  'redeem.group': '分组',
  'redeem.subscriptionLabel': '订阅',
  'redeem.days': '天',
  'redeem.hours': '小时',
  'redeem.requests': '请求',
  'admin.redeem.balance': '余额',
  'admin.redeem.concurrency': '并发数',
  'admin.redeem.subscription': '订阅',
  'admin.redeem.invitation': '邀请码',
  'admin.redeem.quotaReset': '额度重置',
  'admin.redeem.allTypes': '全部类型',
  'admin.redeem.allStatus': '全部状态',
  'admin.redeem.unused': '未使用',
  'admin.redeem.used': '已使用',
  'admin.redeem.status.used': '已使用',
  'admin.redeem.status.expired': '已过期',
  'admin.redeem.days': '天',
  'admin.redeem.hours': '小时',
  'admin.redeem.minutes': '分钟',
  'common.refresh': '刷新',
  'common.delete': '删除',
  'common.cancel': '取消',
  'keys.copyToClipboard': '复制',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const template = messages[key] ?? key
        return Object.entries(params ?? {}).reduce(
          (text, [name, value]) => text.replaceAll(`{${name}}`, String(value)),
          template,
        )
      },
    }),
  }
})

vi.mock('@/api/admin', () => ({
  adminAPI: {
    redeem: {
      list: listCodes,
      generate: vi.fn(),
      delete: vi.fn(),
      batchDelete: vi.fn(),
      batchUpdate,
      exportCodes: vi.fn(),
    },
    groups: {
      getAll: getAllGroups,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showSuccess, showInfo }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: clipboardCopy }),
}))

vi.mock('@/composables/usePersistedPageSize', () => ({
  getPersistedPageSize: () => 20,
}))

vi.mock('@/utils/format', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/utils/format')>(),
  formatDateTime: () => '2026/05/07 02:39:19',
  getBrowserTimeZone: () => 'UTC',
}))

const DataTableStub = defineComponent({
  name: 'DataTable',
  props: ['columns', 'data', 'loading'],
  setup(props, { slots }) {
    return () => h('div', { class: 'data-table-stub' }, [
      ...(props.data ?? []).map((row: any) => h('div', { class: 'table-row', key: row.id }, [
        h('div', { class: 'cell-type' }, slots['cell-type']?.({ value: row.type, row })),
        h('div', { class: 'cell-value' }, slots['cell-value']?.({ value: row.value, row })),
        h('div', { class: 'cell-status' }, slots['cell-status']?.({ value: row.status, row })),
      ])),
    ])
  },
})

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

const mountAdminRedeemView = () => mount(AdminRedeemView, {
  global: {
    stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
      DataTable: DataTableStub,
      Select: SelectStub,
      Pagination: true,
      ConfirmDialog: true,
      GroupBadge: true,
      GroupOptionItem: true,
      Icon: defineComponent({
        name: 'IconStub',
        props: ['name'],
        setup(props) {
          return () => h('span', { class: 'icon-stub', 'data-icon': props.name })
        },
      }),
      RedeemQuotaEventTooltip: defineComponent({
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
      }),
      Teleport: { template: '<div><slot /></div>' },
    },
  },
})

describe('Admin RedeemView quota reset records', () => {
  const quotaResetNotes = JSON.stringify({
    schema: 'subscription_quota_event/v1',
    event: 'quota_reset',
    reason: 'admin_reset',
    plan_name: '月卡',
    group_id: 202,
    group_name: '桥洞后宫',
    group_daily_limit_usd: 10,
    group_weekly_limit_usd: 80,
    reset_quota_usd: 80,
    consumed_days: 7,
    resets: ['daily', 'weekly'],
  })
  const subscriptionDeductNotes = JSON.stringify({
    schema: 'subscription_quota_event/v1',
    event: 'subscription_deduct',
    reason: 'quota_reset',
    plan_name: '月卡',
    group_id: 202,
    group_name: '桥洞后宫',
    deducted_days: 7,
  })
  const subscriptionCompensationNotes = JSON.stringify({
    schema: 'subscription_quota_event/v1',
    event: 'subscription_compensation',
    reason: 'quota_reset',
    plan_name: '七天重置包',
    group_id: 202,
    group_name: '桥洞后宫',
    compensation_days: 5 + 23 / 24,
  })

  beforeEach(() => {
    listCodes.mockReset().mockResolvedValue({
      items: [
        {
          id: 0,
          code: 'quota-compensation',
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
          id: 1,
          code: 'quota-reset',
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
          id: 2,
          code: 'quota-deduct',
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
          id: 3,
          code: 'admin-balance',
          type: 'admin_balance',
          value: 5,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          notes: '手动补偿',
        },
        {
          id: 4,
          code: 'admin-subscription-adjustment',
          type: 'subscription',
          value: -3,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          group_id: 202,
          group: { id: 202, name: '桥洞后宫' },
          notes: '管理员调整订阅时长',
        },
        {
          id: 5,
          code: 'system-concurrency',
          type: 'system_concurrency',
          value: 2,
          status: 'used',
          used_by: 11,
          used_at: '2026-05-07T02:39:19Z',
          created_at: '2026-05-07T02:39:19Z',
          notes: '订阅: 桥洞后宫',
        },
      ],
      total: 6,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    batchUpdate.mockReset().mockResolvedValue({ updated: 2, message: 'ok' })
    getAllGroups.mockReset().mockResolvedValue([])
    showError.mockReset()
    showSuccess.mockReset()
    showInfo.mockReset()
    clipboardCopy.mockReset()
  })

  it('shows quota reset and subscription deduction rows with values, tooltip triggers, and hidden raw JSON notes', async () => {
    const wrapper = mountAdminRedeemView()
    await flushPromises()

    expect(wrapper.text()).toContain('额度重置')
    expect(wrapper.text()).toContain('订阅时长扣减')
    expect(wrapper.text()).toContain('额度重置补偿')
    expect(wrapper.text()).toContain('余额充值（管理员）')
    expect(wrapper.text()).toContain('并发增加（订阅）')
    expect(wrapper.text()).toContain('管理员调整')
    expect(wrapper.text()).toContain('+5 天 23 小时')
    expect(wrapper.text()).toContain('桥洞后宫')
    expect(wrapper.text()).toContain('+$80.000')
    expect(wrapper.text()).not.toContain('已重置 ·')
    expect(wrapper.text()).toContain('-7 天')
    expect(wrapper.text()).toContain('-3 天')
    expect(wrapper.text()).toContain('+$5.00')
    expect(wrapper.text()).toContain('+2 请求')
    expect(wrapper.text()).not.toContain(quotaResetNotes)
    expect(wrapper.text()).not.toContain(subscriptionDeductNotes)
    expect(wrapper.text()).not.toContain(subscriptionCompensationNotes)
    expect(wrapper.findAll('.redeem-quota-tooltip-stub')).toHaveLength(5)
    expect(wrapper.findAll('.redeem-quota-tooltip-stub').map((node) => node.text())).toEqual(['?', '?', '?', '?', '?'])
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="quota_reset"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription_deduct"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="system_concurrency"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('[data-icon="refresh"]').exists()).toBe(true)
    expect(wrapper.find('[data-icon="clock"]').exists()).toBe(true)

    await wrapper.find('.select-quota-reset').trigger('click')
    await flushPromises()

    expect(listCodes).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ type: 'quota_reset' }),
      expect.any(Object),
    )
  })

  it('batch updates selected redeem status, expiry, notes, and group fields', async () => {
    const wrapper = mountAdminRedeemView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.select(1)
    setupState.select(2)
    setupState.batchUpdateForm.update_status = true
    setupState.batchUpdateForm.status = 'disabled'
    setupState.batchUpdateForm.update_expires_at = true
    setupState.batchUpdateForm.expires_mode = 'clear'
    setupState.batchUpdateForm.update_notes = true
    setupState.batchUpdateForm.notes = 'lifecycle batch adjustment'
    setupState.batchUpdateForm.update_group_id = true
    setupState.batchUpdateForm.group_id = 202

    await setupState.handleBatchUpdate()
    await flushPromises()

    expect(batchUpdate).toHaveBeenCalledWith([1, 2], {
      status: 'disabled',
      expires_at: null,
      notes: 'lifecycle batch adjustment',
      group_id: 202,
    })
    expect(setupState.selectedCodeIds.size).toBe(0)
  })
})
