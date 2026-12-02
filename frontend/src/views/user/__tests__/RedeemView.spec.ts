import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import RedeemView from '../RedeemView.vue'

const { redeem, getHistory, getPublicSettings, refreshUser, fetchActiveSubscriptions, showError, showWarning, showSuccess } = vi.hoisted(() => ({
  redeem: vi.fn(),
  getHistory: vi.fn(),
  getPublicSettings: vi.fn(),
  refreshUser: vi.fn(),
  fetchActiveSubscriptions: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api', () => ({
  redeemAPI: { redeem, getHistory },
  authAPI: { getPublicSettings },
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ user: { balance: 10, concurrency: 2 }, refreshUser }),
}))
vi.mock('@/stores/subscriptions', () => ({
  useSubscriptionStore: () => ({ fetchActiveSubscriptions }),
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showWarning, showSuccess }),
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => messages[key] ?? key }) }
})

async function submitCode() {
  const wrapper = mount(RedeemView, {
    global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, Icon: true } },
  })
  await flushPromises()
  await wrapper.get('input#code').setValue(' REDEEM-CODE ')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  return wrapper
}

describe('RedeemView refresh after redemption', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    getPublicSettings.mockResolvedValue({ contact_info: '' })
    redeem.mockResolvedValue({ type: 'balance', value: 20, message: 'Code applied' })
    getHistory.mockResolvedValue({ items: [], total: 0 })
    refreshUser.mockResolvedValue({ balance: 30, concurrency: 2 })
    fetchActiveSubscriptions.mockResolvedValue([])
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each(['balance', 'concurrency', 'subscription'])(
    'keeps a successful %s redemption when profile refresh fails', async (type) => {
      redeem.mockResolvedValue({ type, value: 20, message: 'Code applied' })
      refreshUser.mockRejectedValue({ status: 503, message: 'Service unavailable' })
      getHistory.mockResolvedValueOnce({ items: [], total: 0 }).mockResolvedValueOnce({ total: 1, items: [{
        id: 1, code: 'REDEEM-CODE', type, value: 20, used_at: '2026-03-08T00:00:00Z',
      }] })

      const wrapper = await submitCode()

      expect(redeem).toHaveBeenCalledWith('REDEEM-CODE')
      expect(showError).not.toHaveBeenCalled()
      expect(showWarning).toHaveBeenCalledWith('redeem.userRefreshFailed')
      expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
      expect(wrapper.text()).toContain('Code applied')
      expect(wrapper.text()).not.toContain('redeem.failedToRedeem')
      expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
      expect((wrapper.get('input#code').element as HTMLInputElement).disabled).toBe(false)
      expect(getHistory).toHaveBeenCalledTimes(2)
      expect(wrapper.text()).toContain('REDEEM-C...')
      if (type === 'subscription') {
        expect(fetchActiveSubscriptions).toHaveBeenCalledWith(true)
      } else {
        expect(fetchActiveSubscriptions).not.toHaveBeenCalled()
      }
      wrapper.unmount()
    }
  )

  it('pages on the server, changes size, and resets page and total after redeeming', async () => {
    getHistory.mockResolvedValue({ items: [], total: 101 })
    const wrapper = mount(RedeemView, {
      global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, Icon: true } },
    })
    await flushPromises()
    const button = (text: string) => wrapper.findAll('button').find(b => b.text() === text)!
    expect(getHistory).toHaveBeenLastCalledWith(1, 20)
    expect(button('pagination.previous').attributes('disabled')).toBeDefined()
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(2, 20)
    await button('pagination.previous').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 20)
    expect(wrapper.findAll('select option').map(o => o.text())).toEqual(['20', '50', '100'])
    await wrapper.get('select').setValue('50')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    await wrapper.get('select').setValue('100')
    await flushPromises()
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(2, 100)
    expect(button('pagination.next').attributes('disabled')).toBeDefined()
    getHistory.mockResolvedValue({ items: [], total: 102 })
    await wrapper.get('input#code').setValue('NEW-CODE')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 100)
    expect(wrapper.text()).toContain('102')
    expect(button('pagination.previous').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('restores the loaded size and keeps rows and navigation usable after a size request fails', async () => {
    const item = { id: 1, code: 'OLD-ROWS', type: 'balance', value: 20, used_at: '2026-03-08T00:00:00Z' }
    getHistory.mockResolvedValue({ items: [item], total: 61 })
    const wrapper = mount(RedeemView, {
      global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, Icon: true } },
    })
    await flushPromises()
    const button = (text: string) => wrapper.findAll('button').find(b => b.text() === text)!
    await button('pagination.next').trigger('click')
    await flushPromises()
    let rejectRequest!: (error: Error) => void
    getHistory.mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectRequest = reject }))
    await wrapper.get('select').setValue('50')
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    expect(button('pagination.next').attributes('disabled')).toBeDefined()
    rejectRequest(new Error('Network error'))
    await flushPromises()
    expect(wrapper.get('select').element.value).toBe('20')
    expect(wrapper.text()).toContain('OLD-ROWS')
    expect(wrapper.text()).toContain('61')
    expect(button('pagination.previous').attributes('disabled')).toBeUndefined()
    expect(button('pagination.next').attributes('disabled')).toBeUndefined()
    expect(showError).toHaveBeenCalledWith('redeem.historyLoadFailed')
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(3, 20)
    await wrapper.get('select').setValue('50')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    expect(wrapper.get('select').element.value).toBe('50')
    expect(button('pagination.previous').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it.each(['success', 'failure'])('ignores a stale history %s after a newer size request succeeds', async (outcome) => {
    let resolveOld!: (value: unknown) => void
    let rejectOld!: (error: Error) => void
    getHistory.mockImplementationOnce(() => new Promise((resolve, reject) => {
      resolveOld = resolve
      rejectOld = reject
    }))
    const wrapper = mount(RedeemView, {
      global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, Icon: true } },
    })
    getHistory.mockResolvedValue({ items: [{
      id: 2, code: 'NEW-ROWS', type: 'balance', value: 30, used_at: '2026-03-08T00:00:00Z',
    }], total: 61 })
    // Force overlapping requests to exercise responses arriving out of order.
    await wrapper.get('select').setValue('50')
    await flushPromises()
    const button = (text: string) => wrapper.findAll('button').find(b => b.text() === text)!
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(2, 50)
    if (outcome === 'success') {
      resolveOld({ items: [], total: 0 })
    } else {
      rejectOld(new Error('Stale network error'))
    }
    await flushPromises()
    expect(wrapper.get('select').element.value).toBe('50')
    expect(wrapper.text()).toContain('NEW-ROWS')
    expect(wrapper.text()).toContain('61')
    expect(button('pagination.previous').attributes('disabled')).toBeUndefined()
    expect(button('pagination.next').attributes('disabled')).toBeDefined()
    expect(wrapper.get('select').attributes('disabled')).toBeUndefined()
    expect(showError).not.toHaveBeenCalled()
    await button('pagination.previous').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    wrapper.unmount()
  })

  it('disables both paging buttons for empty history', async () => {
    const wrapper = await submitCode()
    for (const button of wrapper.findAll('button').filter(b => b.text().startsWith('pagination.'))) {
      expect(button.attributes('disabled')).toBeDefined()
    }
    wrapper.unmount()
  })

  it('finishes normally without a warning when profile refresh succeeds', async () => {
    const wrapper = await submitCode()

    expect(refreshUser).toHaveBeenCalledOnce()
    expect(showWarning).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
    wrapper.unmount()
  })

  it('preserves the existing subscription refresh warning after successful redemption', async () => {
    redeem.mockResolvedValue({ type: 'subscription', value: 20, message: 'Code applied' })
    fetchActiveSubscriptions.mockRejectedValue(new Error('Network Error'))
    const wrapper = await submitCode()

    expect(showWarning).toHaveBeenCalledWith('redeem.subscriptionRefreshFailed')
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
    expect(getHistory).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('keeps the code and reports failure when the redemption request itself fails', async () => {
    redeem.mockRejectedValue({ response: { data: { detail: 'Invalid code' } } })
    const wrapper = await submitCode()

    expect(showError).toHaveBeenCalledWith('兑换失败')
    expect(wrapper.text()).toContain('Invalid code')
    expect(wrapper.text()).not.toContain('Code applied')
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe(' REDEEM-CODE ')
    expect(refreshUser).not.toHaveBeenCalled()
    expect(fetchActiveSubscriptions).not.toHaveBeenCalled()
    expect(getHistory).toHaveBeenCalledOnce()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

const messages: Record<string, string> = {
  'redeem.currentBalance': '当前余额',
  'redeem.concurrency': '并发数',
  'redeem.requests': '请求',
  'redeem.redeemCodeLabel': '兑换码',
  'redeem.redeemCodePlaceholder': '请输入兑换码',
  'redeem.redeemCodeHint': '兑换码区分大小写',
  'redeem.redeeming': '兑换中...',
  'redeem.redeemButton': '兑换',
  'redeem.redeemSuccess': '兑换成功！',
  'redeem.redeemFailed': '兑换失败',
  'redeem.added': '已添加',
  'redeem.concurrentRequests': '并发请求',
  'redeem.newBalance': '新余额',
  'redeem.newConcurrency': '新并发数',
  'redeem.aboutCodes': '关于兑换码',
  'redeem.codeRule1': '每个兑换码只能使用一次',
  'redeem.codeRule2': '兑换码可以增加余额、并发数或试用权限',
  'redeem.codeRule3': '如有兑换问题，请联系客服',
  'redeem.codeRule4': '余额和并发数即时更新',
  'redeem.recentActivity': '最近活动',
  'redeem.historyWillAppear': '您的兑换历史将显示在这里',
  'redeem.balanceAddedRedeem': '余额充值（兑换）',
  'redeem.balanceAddedAdmin': '余额充值（管理员）',
  'redeem.balanceDeductedAdmin': '余额扣除（管理员）',
  'redeem.concurrencyAddedRedeem': '并发增加（兑换）',
  'redeem.concurrencyAddedAdmin': '并发增加（管理员）',
  'redeem.concurrencyReducedAdmin': '并发减少（管理员）',
  'redeem.concurrencyAddedSubscription': '并发增加（订阅）',
  'redeem.concurrencyReducedSubscription': '并发减少（订阅）',
  'redeem.adminAdjustment': '管理员调整',
  'redeem.systemAdjustment': '系统调整',
  'redeem.subscriptionAssigned': '订阅已分配',
  'redeem.subscriptionDurationIncrease': '订阅时长增加',
  'redeem.quotaReset': '额度重置',
  'redeem.quotaResetCompensation': '额度重置补偿',
  'redeem.adminQuotaReset': '管理员重置',
  'redeem.quotaResetCompleted': '已重置',
  'redeem.subscriptionDurationDeduction': '订阅时长扣减',
  'redeem.subscriptionLabel': '订阅',
  'redeem.subscriptionDays': '{days} 天',
  'redeem.hours': '小时',
  'redeem.days': '天',
  'redeem.dailyLimit': '日限额',
  'redeem.weeklyLimit': '周限额',
  'redeem.monthlyLimit': '月限额',
  'redeem.group': '分组',
  'redeem.quotaEventTooltip.ariaLabel': '查看额度事件详情',
  'common.unknown': '未知',
}

vi.mock('@/utils/format', () => ({
  formatCurrency: (amount: number) => `$${amount.toFixed(2)}`,
  formatDateTime: () => '2026/05/07 02:39:19',
}))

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

const mountRedeemView = () => mount(RedeemView, {
  global: {
    stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      RedeemQuotaEventTooltip: RedeemQuotaEventTooltipStub,
      Icon: {
        props: ['name'],
        template: '<span class="icon-stub" :data-icon="name" />',
      },
    },
  },
})

describe('RedeemView history labels', () => {
  beforeEach(() => {
    getHistory.mockReset()
    getPublicSettings.mockReset()
    showError.mockReset()
    showWarning.mockReset()
    showSuccess.mockReset()
    refreshUser.mockReset()
    fetchActiveSubscriptions.mockReset()
    getPublicSettings.mockResolvedValue({ contact_info: '' })
  })

  it('renders subscription system concurrency increases with group subtitle and details tooltip', async () => {
    getHistory.mockResolvedValue({ items: [
      {
        id: 1,
        code: 'system-concurrency',
        type: 'system_concurrency',
        value: 7,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        notes: '订阅: 桥洞后宫',
      },
    ], total: 1 })

    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.text()).toContain('并发增加（订阅）')
    expect(wrapper.text()).toContain('订阅: 桥洞后宫')
    expect(wrapper.text()).not.toContain('系统调整订阅: 桥洞后宫')
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="system_concurrency"][data-notes="订阅: 桥洞后宫"]').exists()).toBe(true)
  })

  it('renders subscription duration changes with group subtitle and details tooltip', async () => {
    const quotaResetCompensationNotes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_compensation',
      reason: 'quota_reset',
      plan_name: '七天重置包',
      group_id: 202,
      group_name: '桥洞后宫',
      compensation_days: 5 + 23 / 24,
      previous_expires_at: '2026-05-25T00:00:00Z',
      new_expires_at: '2026-06-01T23:00:00Z',
    })

    getHistory.mockResolvedValue({ items: [
      {
        id: 5,
        code: 'subscription-purchase',
        type: 'subscription',
        value: 30,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        group_id: 202,
        validity_days: 30,
        group: { id: 202, name: '桥洞后宫' },
        notes: '用户购买月卡',
      },
      {
        id: 6,
        code: 'admin-subscription-deduct',
        type: 'subscription',
        value: -7,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        group_id: 202,
        validity_days: -7,
        group: { id: 202, name: '桥洞后宫' },
        notes: '管理员扣减订阅时长',
      },
      {
        id: 7,
        code: 'quota-compensation',
        type: 'subscription',
        value: 5 + 23 / 24,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        group_id: 202,
        validity_days: 0,
        group: { id: 202, name: '桥洞后宫' },
        notes: quotaResetCompensationNotes,
      },
    ], total: 3 })

    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.text()).toContain('订阅时长增加')
    expect(wrapper.text()).toContain('订阅时长扣减')
    expect(wrapper.text()).toContain('分组: 桥洞后宫')
    expect(wrapper.text()).toContain('+30 天')
    expect(wrapper.text()).toContain('-7 天')
    expect(wrapper.text()).toContain('+5 天 23 小时')
    expect(wrapper.text()).not.toContain('30天 - 桥洞后宫')
    expect(wrapper.text()).not.toContain('用户购买月卡')
    expect(wrapper.text()).not.toContain('管理员扣减订阅时长')
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription"][data-notes="用户购买月卡"][data-validity-days="30"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-stub[data-type="subscription"][data-notes="管理员扣减订阅时长"][data-validity-days="-7"][data-group-name="桥洞后宫"]').exists()).toBe(true)
    expect(wrapper.find(`.redeem-quota-tooltip-stub[data-type="subscription"][data-notes='${quotaResetCompensationNotes}'][data-validity-days="0"][data-group-name="桥洞后宫"]`).exists()).toBe(true)
    const rightCells = wrapper.findAll('.text-right')
    expect(rightCells[2].text()).toContain('+5 天 23 小时')
    expect(rightCells[2].text()).toContain('额度重置补偿')
    expect(rightCells[2].text()).not.toContain('quota-co')
  })

  it('does not render a standalone notes line in recent activity', async () => {
    getHistory.mockResolvedValue({ items: [
      {
        id: 4,
        code: 'admin-balance-note',
        type: 'admin_balance',
        value: 5,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        notes: 'manual admin adjustment note',
      },
    ], total: 1 })

    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.text()).toContain('余额充值（管理员）')
    expect(wrapper.text()).not.toContain('manual admin adjustment note')
  })

  it('renders quota reset and subscription deduction history with subtitles and tooltip triggers', async () => {
    const quotaResetNotes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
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
    const adminResetNotes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      reason: 'admin_reset',
      group_id: 202,
      group_name: '桥洞后宫',
      group_weekly_limit_usd: 80,
      reset_quota_usd: 80,
      resets: ['daily', 'weekly'],
    })

    getHistory.mockResolvedValue({ items: [
      {
        id: 2,
        code: 'quota-reset',
        type: 'quota_reset',
        value: 80,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        group_id: 202,
        validity_days: 7,
        group: { id: 202, name: 'fallback group', daily_limit_usd: 20, weekly_limit_usd: 90 },
        notes: quotaResetNotes,
      },
      {
        id: 4,
        code: 'admin-reset',
        type: 'quota_reset',
        value: 80,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        group: { id: 202, name: 'fallback group', weekly_limit_usd: 90 },
        notes: adminResetNotes,
      },
      {
        id: 3,
        code: 'quota-deduct',
        type: 'subscription_deduct',
        value: -7,
        status: 'used',
        used_at: '2026-05-07T02:39:19Z',
        created_at: '2026-05-07T02:39:19Z',
        group: { id: 202, name: 'fallback group' },
        notes: subscriptionDeductNotes,
      },
    ], total: 3 })

    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.text()).toContain('额度重置')
    expect(wrapper.text()).toContain('订阅时长扣减')
    expect(wrapper.text()).toContain('分组: 桥洞后宫')
    expect(wrapper.text()).not.toContain('桥洞后宫 - +$80.000')
    expect(wrapper.text()).not.toContain('周限额')
    expect(wrapper.text()).not.toContain('日限额')
    expect(wrapper.text()).toContain('+$80.000')
    expect(wrapper.text()).not.toContain('已重置 ·')
    expect(wrapper.text()).toContain('-7 天')
    expect(wrapper.text()).not.toContain(quotaResetNotes)
    expect(wrapper.text()).not.toContain(subscriptionDeductNotes)
    expect(wrapper.text()).not.toContain(adminResetNotes)
    expect(wrapper.findAll('.redeem-quota-tooltip-stub')).toHaveLength(3)
    expect(wrapper.find('[data-icon="refresh"]').exists()).toBe(true)
    expect(wrapper.find('[data-icon="clock"]').exists()).toBe(true)
    const rightCells = wrapper.findAll('.text-right')
    expect(rightCells[1].text()).toContain('+$80.000')
    expect(rightCells[1].text()).toContain('管理员重置')
    expect(rightCells[2].text()).toContain('-7 天')
    expect(rightCells[2].text()).toContain('额度重置')
    expect(rightCells[2].text()).not.toContain('订阅时长扣减')
    expect(wrapper.text()).not.toContain('未知')
  })
})
