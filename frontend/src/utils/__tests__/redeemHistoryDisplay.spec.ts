import { describe, expect, it } from 'vitest'

import { getRedeemHistoryDisplay, getRedeemHistoryTypeOptions } from '../redeemHistoryDisplay'

const messages: Record<string, string> = {
  'admin.redeem.invitation': '邀请码',
  'admin.redeem.types.balance': '余额',
  'admin.redeem.types.concurrency': '并发数',
  'admin.redeem.types.subscription': '订阅',
  'admin.redeem.types.invitation': '邀请码',
  'admin.redeem.types.system_concurrency': '并发数（系统）',
  'admin.users.allTypes': '全部类型',
  'admin.users.typeBalance': '余额（兑换码）',
  'admin.users.typeAffiliateBalance': '余额（返利转入）',
  'admin.users.typeAdminBalance': '余额（管理员调整）',
  'admin.users.typeConcurrency': '并发（兑换码）',
  'admin.users.typeAdminConcurrency': '并发（管理员调整）',
  'admin.users.typeSubscription': '订阅',
  'admin.users.typeQuotaReset': '额度重置',
  'admin.users.typeSubscriptionDeduct': '订阅时长扣减',
  'redeem.adminAdjustment': '管理员调整',
  'redeem.adminQuotaReset': '管理员重置',
  'redeem.balanceAddedAdmin': '余额充值（管理员）',
  'redeem.balanceAddedAffiliate': '余额充值（返利转入）',
  'redeem.balanceAddedRedeem': '余额充值（兑换）',
  'redeem.balanceDeductedAdmin': '余额扣除（管理员）',
  'redeem.concurrencyAddedAdmin': '并发增加（管理员）',
  'redeem.concurrencyAddedRedeem': '并发增加（兑换）',
  'redeem.concurrencyAddedSubscription': '并发增加（订阅）',
  'redeem.concurrencyReducedAdmin': '并发减少（管理员）',
  'redeem.concurrencyReducedSubscription': '并发减少（订阅）',
  'redeem.days': '天',
  'redeem.group': '分组',
  'redeem.hours': '小时',
  'redeem.quotaReset': '额度重置',
  'redeem.quotaResetCompensation': '额度重置补偿',
  'redeem.requests': '请求',
  'redeem.subscriptionDurationDeduction': '订阅时长扣减',
  'redeem.subscriptionDurationIncrease': '订阅时长增加',
  'redeem.subscriptionLabel': '订阅',
  'redeem.systemAdjustment': '系统调整',
  'common.unknown': '未知',
}

const t = (key: string) => messages[key] ?? key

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

const adminDurationDeductNotes = JSON.stringify({
  schema: 'subscription_duration_adjustment/v1',
  event: 'admin_adjustment',
  source: 'admin',
  group_id: 10,
  adjusted_days: -3,
  previous_expires_at: '2026-06-14T16:25:38Z',
  new_expires_at: '2026-06-11T16:25:38Z',
  occurred_at: '2026-05-15T16:25:38Z',
})

describe('redeemHistoryDisplay', () => {
  it('formats quota reset audit rows without exposing raw JSON notes', () => {
    const display = getRedeemHistoryDisplay({
      type: 'quota_reset',
      value: 80,
      status: 'used',
      notes: quotaResetNotes,
      group: { name: 'fallback group' },
    }, t)

    expect(display.title).toBe('额度重置')
    expect(display.valueText).toBe('+$80.000')
    expect(display.subtitle).toBe('分组: 桥洞后宫')
    expect(display.rightLabel).toBe('管理员重置')
    expect(display.showRawNotes).toBe(false)
    expect(display.tooltip).toMatchObject({ type: 'quota_reset', groupName: '桥洞后宫' })
  })

  it('formats quota reset subscription deduction rows', () => {
    const display = getRedeemHistoryDisplay({
      type: 'subscription_deduct',
      value: -7,
      status: 'used',
      notes: subscriptionDeductNotes,
    }, t)

    expect(display.title).toBe('订阅时长扣减')
    expect(display.valueText).toBe('-7 天')
    expect(display.subtitle).toBe('分组: 桥洞后宫')
    expect(display.rightLabel).toBe('额度重置')
    expect(display.showRawNotes).toBe(false)
  })

  it('formats quota reset compensation subscription rows', () => {
    const display = getRedeemHistoryDisplay({
      type: 'subscription',
      value: 5 + 23 / 24,
      status: 'used',
      validity_days: 0,
      notes: subscriptionCompensationNotes,
      group: { name: 'fallback group' },
    }, t)

    expect(display.title).toBe('额度重置补偿')
    expect(display.typeLabel).toBe('额度重置补偿')
    expect(display.valueText).toBe('+5 天 23 小时')
    expect(display.subtitle).toBe('分组: 桥洞后宫')
    expect(display.rightLabel).toBe('额度重置补偿')
    expect(display.showRawNotes).toBe(false)
  })

  it('formats subscription concurrency adjustments from notes', () => {
    const display = getRedeemHistoryDisplay({
      type: 'system_concurrency',
      value: 2,
      status: 'used',
      notes: '订阅: 桥洞后宫',
    }, t)

    expect(display.title).toBe('并发增加（订阅）')
    expect(display.valueText).toBe('+2 请求')
    expect(display.subtitle).toBe('订阅: 桥洞后宫')
    expect(display.groupName).toBe('桥洞后宫')
    expect(display.tooltip).toMatchObject({ type: 'system_concurrency', groupName: '桥洞后宫' })
    expect(display.showRawNotes).toBe(false)
  })

  it('keeps plain admin notes visible', () => {
    const display = getRedeemHistoryDisplay({
      type: 'admin_balance',
      value: 5,
      status: 'used',
      notes: '手动补偿',
    }, t)

    expect(display.title).toBe('余额充值（管理员）')
    expect(display.valueText).toBe('+$5.00')
    expect(display.rightLabel).toBe('管理员调整')
    expect(display.showRawNotes).toBe(true)
    expect(display.rawNotes).toBe('手动补偿')
  })

  it('formats structured admin subscription duration adjustments without exposing audit notes', () => {
    const display = getRedeemHistoryDisplay({
      type: 'subscription_deduct',
      value: -3,
      status: 'used',
      notes: adminDurationDeductNotes,
      group: { name: '桥洞后宫' },
    }, t)

    expect(display.title).toBe('订阅时长扣减')
    expect(display.valueText).toBe('-3 天')
    expect(display.subtitle).toBe('分组: 桥洞后宫')
    expect(display.rightLabel).toBe('管理员调整')
    expect(display.tooltip).toMatchObject({ type: 'subscription_deduct', groupName: '桥洞后宫' })
    expect(display.showRawNotes).toBe(false)
  })

  it('keeps used invitation codes labeled as invitation in admin list', () => {
    const display = getRedeemHistoryDisplay({
      type: 'invitation',
      value: 0,
      status: 'used',
    }, t, { mode: 'admin-redeem-list' })

    expect(display.title).toBe('邀请码')
    expect(display.typeLabel).toBe('邀请码')
    expect(display.valueText).toBe('-')
  })

  it('keeps unused admin redeem codes in management wording', () => {
    const display = getRedeemHistoryDisplay({
      type: 'balance',
      value: 10,
      status: 'unused',
    }, t, { mode: 'admin-redeem-list' })

    expect(display.typeLabel).toBe('余额')
    expect(display.valueText).toBe('$10.00')
    expect(display.tooltip).toBeNull()
  })

  it('builds shared filter options for admin history lists', () => {
    const options = getRedeemHistoryTypeOptions(t, {
      includeAll: true,
      includeAffiliateBalance: true,
      includeAdminAdjustments: true,
      includeSystemConcurrency: true,
      includeQuotaEvents: true,
    })

    expect(options.map((option) => option.value)).toEqual([
      '',
      'balance',
      'affiliate_balance',
      'admin_balance',
      'concurrency',
      'admin_concurrency',
      'system_concurrency',
      'subscription',
      'quota_reset',
      'subscription_deduct',
    ])
  })
})
