import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import RedeemQuotaEventTooltip from '../RedeemQuotaEventTooltip.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const messages: Record<string, string> = {
    'redeem.quotaEventTooltip.ariaLabel': '查看详情',
    'redeem.quotaEventTooltip.plan': '套餐',
    'redeem.quotaEventTooltip.group': '分组',
    'redeem.quotaEventTooltip.consumedDays': '消耗订阅',
    'redeem.quotaEventTooltip.resetDimension': '重置维度',
    'redeem.quotaEventTooltip.expiresAt': '到期时间',
    'redeem.quotaEventTooltip.previousExpiresAt': '原到期时间',
    'redeem.quotaEventTooltip.newExpiresAt': '新到期时间',
    'redeem.quotaEventTooltip.compensationDays': '补偿时长',
    'redeem.quotaEventTooltip.occurredAt': '发生时间',
    'redeem.quotaEventTooltip.reason': '原因',
    'redeem.quotaEventTooltip.deductedDays': '扣减天数',
    'redeem.quotaEventTooltip.durationChange': '变更天数',
    'redeem.quotaEventTooltip.relatedReset': '关联重置',
    'redeem.quotaEventTooltip.notes': '备注',
    'redeem.quotaEventTooltip.reasonQuotaReset': '额度重置',
    'redeem.quotaEventTooltip.daily': '每日',
    'redeem.quotaEventTooltip.weekly': '每周',
    'redeem.quotaEventTooltip.monthly': '每月',
    'redeem.subscriptionDays': '{days} 天',
    'redeem.days': '天',
    'redeem.hours': '小时',
  }

  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const value = messages[key] ?? key
        if (!params) return value
        return Object.entries(params).reduce(
          (text, [name, param]) => text.replace(`{${name}}`, String(param)),
          value,
        )
      },
    }),
  }
})

const helpTooltipStub = {
  template: '<div class="help-tooltip"><slot name="trigger"><span>fallback-help</span></slot><div><slot /></div></div>',
}

function mountTooltip(props: Record<string, unknown>) {
  return mount(RedeemQuotaEventTooltip, {
    props,
    global: {
      stubs: {
        HelpTooltip: helpTooltipStub,
      },
    },
  })
}

describe('RedeemQuotaEventTooltip', () => {
  it('renders the help trigger and quota_reset JSON details', () => {
    const notes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      plan_name: 'Pro Plan',
      group_name: 'Claude Group',
      consumed_days: 3,
      resets: ['daily', 'monthly'],
      previous_expires_at: '2026-06-04T00:00:00Z',
      new_expires_at: '2026-06-01T00:00:00Z',
      occurred_at: '2026-05-01T08:30:00Z',
    })

    const wrapper = mountTooltip({ type: 'quota_reset', notes })
    const text = wrapper.text()

    expect(text).not.toContain('?')
    expect(wrapper.find('[aria-label="查看详情"]').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-trigger').exists()).toBe(true)
    expect(wrapper.find('.redeem-quota-tooltip-trigger svg').exists()).toBe(true)
    expect(text).toContain('套餐')
    expect(text).toContain('Pro Plan')
    expect(text).toContain('分组')
    expect(text).toContain('Claude Group')
    expect(text).toContain('消耗订阅')
    expect(text).toContain('3 天')
    expect(text).toContain('重置维度')
    expect(text).toContain('每日')
    expect(text).toContain('每月')
    expect(text).toContain('原到期时间')
    expect(text).toContain('2026-06-04 00:00')
    expect(text).toContain('新到期时间')
    expect(text).toContain('2026-06-01 00:00')
    expect(text).not.toContain('→')
    expect(text).toContain('发生时间')
    expect(text).toContain('2026-05-01 08:30')
  })

  it('renders subscription_deduct JSON details with reason and related reset', () => {
    const notes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_deduct',
      reason: 'quota_reset',
      plan_name: 'Team Plan',
      group_name: 'GPT Group',
      deducted_days: 2,
      new_expires_at: '2026-06-10T00:00:00Z',
      resets: ['weekly'],
      occurred_at: '2026-05-02T09:00:00Z',
    })

    const wrapper = mountTooltip({ type: 'subscription_deduct', notes })
    const text = wrapper.text()

    expect(text).toContain('原因')
    expect(text).toContain('额度重置')
    expect(text).toContain('套餐')
    expect(text).toContain('Team Plan')
    expect(text).toContain('分组')
    expect(text).toContain('GPT Group')
    expect(text).toContain('扣减天数')
    expect(text).toContain('2 天')
    expect(text).toContain('关联重置')
    expect(text).toContain('每周')
    expect(text).toContain('发生时间')
  })

  it('renders subscription duration change details from props and notes', () => {
    const wrapper = mountTooltip({
      type: 'subscription',
      notes: '管理员扣减订阅时长',
      validityDays: -7,
      groupName: 'Claude Group',
    })
    const text = wrapper.text()

    expect(text).toContain('分组')
    expect(text).toContain('Claude Group')
    expect(text).toContain('变更天数')
    expect(text).toContain('-7 天')
    expect(text).toContain('备注')
    expect(text).toContain('管理员扣减订阅时长')
  })

  it('renders fractional subscription duration changes to hour precision', () => {
    const wrapper = mountTooltip({
      type: 'subscription',
      notes: '额度重置日期补偿',
      value: 5 + 23 / 24,
      validityDays: 0,
      groupName: 'Claude Group',
    })

    expect(wrapper.text()).toContain('+5 天 23 小时')
  })

  it('renders the complete admin duration adjustment note as labeled details', () => {
    const notes = JSON.stringify({
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
      source: 'admin',
      group_id: 18,
      adjusted_days: 30,
      previous_expires_at: '2026-10-10T03:14:35.2222008Z',
      new_expires_at: '2026-11-09T03:14:35.2222008Z',
      occurred_at: '2026-10-10T03:14:35.258Z',
    })
    const wrapper = mountTooltip({ type: 'subscription', notes, value: 30, groupName: 'SeeDream' })

    expect(wrapper.findAll('dt').map((row) => row.text())).toEqual([
      '分组', '变更天数', '原到期时间', '新到期时间', '发生时间',
    ])
    expect(wrapper.findAll('dd').map((row) => row.text())).toEqual([
      'SeeDream', '+30 天', '2026-10-10 03:14', '2026-11-09 03:14', '2026-10-10 03:14',
    ])
    expect(wrapper.text()).not.toContain(notes)
    expect(wrapper.text()).not.toContain('subscription_duration_adjustment/v1')
    expect(wrapper.text()).not.toContain('admin_adjustment')
    expect(wrapper.text()).not.toContain('备注')
  })

  it.each([
    { type: 'subscription', adjustedDays: 1.25, expected: '+1 天 6 小时' },
    { type: 'subscription_deduct', adjustedDays: -2.5, expected: '-2 天 12 小时' },
    { type: 'subscription_deduct', adjustedDays: -0.5, expected: '-12 小时' },
    { type: 'subscription', adjustedDays: 0, expected: '0 小时' },
  ])('prefers adjusted_days for $type with $adjustedDays days', ({ type, adjustedDays, expected }) => {
    const notes = JSON.stringify({
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
      adjusted_days: adjustedDays,
    })
    const wrapper = mountTooltip({ type, notes, validityDays: 99, value: 88 })

    expect(wrapper.findAll('dt').map((row) => row.text())).toEqual(['变更天数'])
    expect(wrapper.findAll('dd').map((row) => row.text())).toEqual([expected])
    expect(wrapper.text()).not.toContain(notes)
  })

  it.each([
    { type: 'subscription', validityDays: 3.5, value: 99, expected: '+3 天 12 小时' },
    { type: 'subscription_deduct', validityDays: -2.25, value: 99, expected: '-2 天 6 小时' },
    { type: 'subscription', validityDays: 0, value: 0.25, expected: '+6 小时' },
    { type: 'subscription_deduct', validityDays: 0, value: -0.25, expected: '-6 小时' },
  ])('falls back to duration props for $type with $validityDays validity days', ({ type, validityDays, value, expected }) => {
    const notes = JSON.stringify({
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
    })
    const wrapper = mountTooltip({ type, notes, validityDays, value })

    expect(wrapper.findAll('dd').map((row) => row.text())).toEqual([expected])
    expect(wrapper.text()).not.toContain(notes)
  })

  it.each([
    { name: 'absent', dates: {} },
    {
      name: 'zero',
      dates: {
        previous_expires_at: '0001-01-01T00:00:00Z',
        new_expires_at: '0001-01-01T00:00:00Z',
        occurred_at: '0001-01-01T00:00:00Z',
      },
    },
  ])('omits $name dates from duration adjustment details', ({ dates }) => {
    const notes = JSON.stringify({
      schema: 'subscription_duration_adjustment/v1',
      event: 'admin_adjustment',
      adjusted_days: -2,
      ...dates,
    })
    const wrapper = mountTooltip({ type: 'subscription_deduct', notes, groupName: 'SeeDream' })

    expect(wrapper.findAll('dt').map((row) => row.text())).toEqual(['分组', '变更天数'])
    expect(wrapper.findAll('dd').map((row) => row.text())).toEqual(['SeeDream', '-2 天'])
    expect(wrapper.text()).not.toContain('0001-01-01')
    expect(wrapper.text()).not.toContain(notes)
  })

  it.each([
    { name: 'plain text', notes: 'manual duration adjustment' },
    {
      name: 'unknown schema',
      notes: JSON.stringify({ schema: 'subscription_duration_adjustment/v2', event: 'admin_adjustment' }),
    },
    {
      name: 'unknown event',
      notes: JSON.stringify({ schema: 'subscription_duration_adjustment/v1', event: 'unknown' }),
    },
    { name: 'malformed JSON', notes: '{"schema":"subscription_duration_adjustment/v1",' },
  ])('preserves $name as fallback notes for subscription types', ({ notes }) => {
    for (const type of ['subscription', 'subscription_deduct'] as const) {
      const wrapper = mountTooltip({ type, notes })

      expect(wrapper.findAll('dt').map((row) => row.text())).toEqual(['备注'])
      expect(wrapper.findAll('dd').map((row) => row.text())).toEqual([notes])
    }
  })

  it.each(['subscription', 'subscription_deduct'] as const)('renders HTML notes as text for %s', (type) => {
    const notes = '<img src="invalid" onerror="alert(1)"><script>alert(1)</script>'
    const wrapper = mountTooltip({ type, notes })

    expect(wrapper.find('dd').text()).toBe(notes)
    expect(wrapper.find('dd img').exists()).toBe(false)
    expect(wrapper.find('dd script').exists()).toBe(false)
  })

  it.each([
    { name: 'long text', notes: 'a'.repeat(256) },
    { name: 'unknown JSON', notes: JSON.stringify({ schema: 'unknown/v1', notes: 'a'.repeat(256) }) },
  ])('keeps wrapping constraints on $name notes', ({ notes }) => {
    const wrapper = mountTooltip({ type: 'subscription', notes })
    const value = wrapper.find('dd')

    expect(value.text()).toBe(notes)
    expect(value.classes()).toEqual(expect.arrayContaining(['min-w-0', 'whitespace-normal', 'break-words']))
    expect(value.element.parentElement?.classList.contains('grid-cols-[5.5rem_minmax(0,1fr)]')).toBe(true)
  })

  it('renders subscription compensation JSON details', () => {
    const notes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'subscription_compensation',
      reason: 'quota_reset',
      plan_name: '七天重置包',
      group_name: 'Claude Group',
      compensation_days: 5 + 23 / 24,
      resets: ['weekly'],
      previous_expires_at: '2026-05-25T00:00:00Z',
      new_expires_at: '2026-06-01T23:00:00Z',
      occurred_at: '2026-05-07T02:39:19Z',
    })

    const wrapper = mountTooltip({ type: 'subscription', notes, value: 5 + 23 / 24, validityDays: 0 })
    const text = wrapper.text()

    expect(text).toContain('原因')
    expect(text).toContain('额度重置')
    expect(text).toContain('补偿时长')
    expect(text).toContain('5 天 23 小时')
    expect(text).toContain('原到期时间')
    expect(text).toContain('2026-05-25 00:00')
    expect(text).toContain('新到期时间')
    expect(text).toContain('2026-06-01 23:00')
    expect(text).not.toContain('→')
  })

  it('does not render empty expiry rows for admin reset notes without expiry changes', () => {
    const notes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      reason: 'admin_reset',
      group_name: 'Claude Group',
      reset_quota_usd: 80,
      resets: ['daily', 'weekly'],
      previous_expires_at: '0001-01-01T00:00:00Z',
      new_expires_at: '0001-01-01T00:00:00Z',
      occurred_at: '2026-05-07T02:39:19Z',
    })

    const wrapper = mountTooltip({ type: 'quota_reset', notes })
    const text = wrapper.text()

    expect(text).not.toContain('原到期时间')
    expect(text).not.toContain('新到期时间')
    expect(text).not.toContain('0001-01-01')
  })

  it('renders legacy string notes as notes text', () => {
    const wrapper = mountTooltip({ type: 'quota_reset', notes: 'manual migration note' })

    expect(wrapper.text()).toContain('备注')
    expect(wrapper.text()).toContain('manual migration note')
  })

  it('falls back to prop groupName when JSON has no group_name', () => {
    const notes = JSON.stringify({
      schema: 'subscription_quota_event/v1',
      event: 'quota_reset',
      plan_name: 'Fallback Plan',
      consumed_days: 1,
      resets: ['daily'],
    })

    const wrapper = mountTooltip({
      type: 'quota_reset',
      notes,
      groupName: 'Prop Group',
    })

    expect(wrapper.text()).toContain('分组')
    expect(wrapper.text()).toContain('Prop Group')
  })
})
