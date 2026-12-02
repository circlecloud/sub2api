import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import { GROUP_PLATFORM_OPTIONS } from '@/constants/platforms'
import { formatDateTimeToMinute, formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/utils/format'
import SubscriptionsView from '../SubscriptionsView.vue'

const {
  listSubscriptions,
  bulkSetExpiry,
  bulkRevoke,
  resetQuota,
  setQuotaUsage,
  setExpiry,
  getAllGroups,
  showError,
  showSuccess,
} = vi.hoisted(() => ({
  listSubscriptions: vi.fn(),
  bulkSetExpiry: vi.fn(),
  bulkRevoke: vi.fn(),
  resetQuota: vi.fn(),
  setQuotaUsage: vi.fn(),
  setExpiry: vi.fn(),
  getAllGroups: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    subscriptions: {
      list: listSubscriptions,
      bulkSetExpiry,
      bulkRevoke,
      resetQuota,
      setQuotaUsage,
      setExpiry,
    },
    groups: {
      getAll: getAllGroups,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

const messages: Record<string, string> = {
  'admin.subscriptions.remainingDuration': '剩余 {days} 天 {hours} 小时',
  'admin.subscriptions.remainingHoursMinutes': '剩余 {hours} 小时 {minutes} 分钟',
  'admin.subscriptions.remainingMinutes': '剩余 {minutes} 分钟',
  'admin.subscriptions.status.expired': '已过期',
  'admin.subscriptions.resetInDaysHours': '{days} 天 {hours} 小时后重置',
  'admin.subscriptions.resetInHoursMinutes': '{hours} 小时 {minutes} 分钟后重置',
  'admin.subscriptions.resetInMinutes': '{minutes} 分钟后重置',
  'admin.subscriptions.windowNotActive': '窗口未激活',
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

vi.mock('@/composables/usePersistedPageSize', () => ({
  getPersistedPageSize: () => 20,
}))

const LayoutStub = {
  template: '<div><slot /><slot name="filters" /><slot name="actions" /><slot name="table" /><slot name="pagination" /><slot name="footer" /></div>',
}

const DataTableStub = {
  props: ['data', 'columns'],
  template: '<div><template v-for="row in data"><slot name="cell-expires_at" :value="row.expires_at" :row="row" /><slot name="cell-actions" :row="row" /></template><slot name="empty" v-if="!data || data.length === 0" /></div>',
}

const BaseDialogStub = {
  props: ['show', 'title', 'width'],
  template: '<div v-if="show" data-testid="base-dialog" :data-title="title" :data-width="width"><slot /><slot name="footer" /></div>',
}

const SelectStub = {
  props: ['modelValue', 'options', 'placeholder'],
  emits: ['update:modelValue', 'change'],
  template: '<select :value="modelValue"><slot /></select>',
}

function mountView() {
  return mount(SubscriptionsView, {
    global: {
      stubs: {
        AppLayout: LayoutStub,
        TablePageLayout: LayoutStub,
        DataTable: DataTableStub,
        Pagination: true,
        BaseDialog: BaseDialogStub,
        ConfirmDialog: BaseDialogStub,
        EmptyState: true,
        Select: SelectStub,
        GroupBadge: true,
        GroupOptionItem: true,
        Icon: true,
        RouterLink: true,
      },
    },
  })
}

describe('Admin SubscriptionsView', () => {
  beforeEach(() => {
    listSubscriptions.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    bulkSetExpiry.mockReset().mockResolvedValue({
      expires_at: '2030-02-01T00:00:00Z',
      status: 'active',
      updated_count: 2,
    })
    bulkRevoke.mockReset().mockResolvedValue({ deleted_count: 2 })
    resetQuota.mockReset().mockResolvedValue({ id: 12 })
    setQuotaUsage.mockReset().mockResolvedValue({ id: 12 })
    setExpiry.mockReset().mockResolvedValue({ id: 12 })
    getAllGroups.mockReset().mockResolvedValue([])
    showError.mockReset()
    showSuccess.mockReset()
  })

  it('uses the shared platform catalog and applies platform changes to list requests', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const platformSelect = wrapper.findAllComponents(SelectStub).find(
      (select) => select.props('placeholder') === 'admin.subscriptions.allPlatforms',
    )!
    expect(platformSelect.props('options')).toEqual([
      { value: '', label: 'admin.subscriptions.allPlatforms' },
      ...GROUP_PLATFORM_OPTIONS,
    ])
    expect(listSubscriptions.mock.calls.at(-1)?.[2].platform).toBeUndefined()

    for (const { value } of GROUP_PLATFORM_OPTIONS) {
      setupState.pagination.page = 3
      platformSelect.vm.$emit('update:modelValue', value)
      platformSelect.vm.$emit('change', value)
      await flushPromises()

      expect(setupState.filters.platform).toBe(value)
      expect(listSubscriptions.mock.calls.at(-1)?.slice(0, 3)).toEqual([
        1, 20, expect.objectContaining({ status: 'active', platform: value }),
      ])
    }

    platformSelect.vm.$emit('update:modelValue', '')
    platformSelect.vm.$emit('change', '')
    await flushPromises()
    expect(listSubscriptions.mock.calls.at(-1)?.[2].platform).toBeUndefined()
  })

  it('accepts platform-only bulk scopes and rejects an empty scope', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const targetSeconds = Date.parse('2030-02-01T12:30:00Z') / 1000
    setupState.filters.status = ''
    setupState.filters.platform = 'composite'
    setupState.pagination.total = 2
    expect(setupState.canRunBatchActions).toBe(true)
    setupState.bulkSetExpiryForm.expires_at_str = formatDateTimeLocalInput(targetSeconds)
    await setupState.handleBulkSetExpiry()
    expect(bulkSetExpiry).toHaveBeenCalledWith({
      status: undefined,
      group_id: undefined,
      platform: 'composite',
      user_id: undefined,
      expires_at: targetSeconds,
    })

    setupState.pagination.total = 2
    await setupState.confirmBulkRevoke()
    expect(bulkRevoke).toHaveBeenCalledWith({
      status: undefined,
      group_id: undefined,
      platform: 'composite',
      user_id: undefined,
    })

    setupState.pagination.total = 2
    setupState.filters.platform = ''
    expect(setupState.canRunBatchActions).toBe(false)
    await setupState.handleBulkSetExpiry()
    await setupState.confirmBulkRevoke()
    expect(bulkSetExpiry).toHaveBeenCalledTimes(1)
    expect(bulkRevoke).toHaveBeenCalledTimes(1)
    expect(showError).toHaveBeenLastCalledWith('admin.subscriptions.batchFilterRequired')
  })

  it('renders subscription expiration timestamps to minute precision', async () => {
    const expiresAt = '2030-01-02T11:22:33'
    listSubscriptions.mockResolvedValueOnce({
      items: [{
        id: 11,
        status: 'active',
        expires_at: expiresAt,
        user: { email: 'expires@example.com' },
        group: {},
      }],
      total: 1,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.text()).toContain(formatDateTimeToMinute(expiresAt))
  })

  it('shows minutes for subscription remaining duration within 24 hours', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-05-16T00:00:00Z'))

    try {
      const wrapper = mountView()
      await flushPromises()

      const setupState = (wrapper.vm as any).$?.setupState
      expect(setupState.formatRemainingDuration('2026-05-16T05:30:00Z')).toBe('剩余 5 小时 30 分钟')
    } finally {
      vi.useRealTimers()
    }
  })

  it('formats quota countdowns from authoritative calendar reset times', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-02-15T12:00:00Z'))

    try {
      const wrapper = mountView()
      await flushPromises()

      const setupState = (wrapper.vm as any).$?.setupState
      const subscription = {
        daily_window_start: null,
        weekly_window_start: null,
        monthly_window_start: '2026-02-01T05:00:00Z',
        monthly_reset_time: '2026-03-01T05:00:00Z',
      }

      expect(setupState.formatResetTime(subscription, 'monthly')).toBe('13 天 17 小时后重置')
    } finally {
      vi.useRealTimers()
    }
  })

  it('initializes the adjustment dialog with synchronized expiry and days fields', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const expiresAtSeconds = Date.parse('2030-01-10T00:00:00Z') / 1000
    setupState.handleExtend({
      id: 12,
      status: 'active',
      expires_at: new Date(expiresAtSeconds * 1000).toISOString(),
      user: { email: 'user@example.com' },
    })

    expect(setupState.extendForm.expires_at_str).toBe(formatDateTimeLocalInput(expiresAtSeconds))
    expect(setupState.extendForm.days).toBe(0)
  })

  it('syncs direct expiry edits back into relative day adjustments', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const baseSeconds = Date.parse('2030-01-10T00:00:00Z') / 1000
    setupState.handleExtend({
      id: 12,
      status: 'active',
      expires_at: new Date(baseSeconds * 1000).toISOString(),
      user: { email: 'user@example.com' },
    })

    setupState.extendForm.expires_at_str = formatDateTimeLocalInput(baseSeconds + 36 * 60 * 60)
    setupState.syncAdjustDaysFromExpiry()

    expect(setupState.extendForm.days).toBe(1.5)
  })

  it('syncs relative day adjustments into direct expiry edits', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const baseSeconds = Date.parse('2030-01-10T00:00:00Z') / 1000
    setupState.handleExtend({
      id: 12,
      status: 'active',
      expires_at: new Date(baseSeconds * 1000).toISOString(),
      user: { email: 'user@example.com' },
    })

    setupState.extendForm.days = -2.25
    setupState.syncExpiryFromAdjustDays()

    expect(parseDateTimeLocalInput(setupState.extendForm.expires_at_str)).toBe(baseSeconds - 54 * 60 * 60)
  })

  it('submits the synchronized expiry timestamp for single subscription adjustment', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const baseSeconds = Date.parse('2030-01-10T00:00:00Z') / 1000
    const targetSeconds = baseSeconds + 7 * 24 * 60 * 60
    setupState.handleExtend({
      id: 12,
      status: 'active',
      expires_at: new Date(baseSeconds * 1000).toISOString(),
      user: { email: 'user@example.com' },
    })
    setupState.extendForm.expires_at_str = formatDateTimeLocalInput(targetSeconds)
    setupState.syncAdjustDaysFromExpiry()

    await setupState.handleExtendSubscription()
    await flushPromises()

    expect(setExpiry).toHaveBeenCalledWith(12, { expires_at: targetSeconds })
  })

  it('submits the current filtered subscription scope for bulk expiry changes', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    const targetSeconds = Date.parse('2030-02-01T12:30:00Z') / 1000
    setupState.pagination.total = 4
    setupState.filters.status = 'active'
    setupState.filters.group_id = '7'
    setupState.filters.platform = 'openai'
    setupState.filters.user_id = 9
    setupState.bulkSetExpiryForm.expires_at_str = formatDateTimeLocalInput(targetSeconds)

    await setupState.handleBulkSetExpiry()
    await flushPromises()

    expect(bulkSetExpiry).toHaveBeenCalledWith({
      status: 'active',
      group_id: 7,
      platform: 'openai',
      user_id: 9,
      expires_at: targetSeconds,
    })
  })

  it('submits the current filtered subscription scope for bulk revoke', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.pagination.total = 3
    setupState.filters.status = 'expired'
    setupState.filters.group_id = '11'
    setupState.filters.platform = 'anthropic'
    setupState.filters.user_id = 15

    await setupState.confirmBulkRevoke()
    await flushPromises()

    expect(bulkRevoke).toHaveBeenCalledWith({
      status: 'expired',
      group_id: 11,
      platform: 'anthropic',
      user_id: 15,
    })
  })

  it('sends selected quota reset dimensions', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.handleResetQuota({
      id: 12,
      status: 'active',
      user: { email: 'user@example.com' },
      group: { daily_limit_usd: 1, weekly_limit_usd: 2, monthly_limit_usd: 3 },
    })
    setupState.resetQuotaForm.daily = false
    setupState.resetQuotaForm.weekly = true
    setupState.resetQuotaForm.monthly = false

    await setupState.confirmResetQuota()
    await flushPromises()

    expect(resetQuota).toHaveBeenCalledWith(12, {
      daily: false,
      weekly: true,
      monthly: false,
    })
  })

  it('sets quota usage with values from the modal form', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.handleSetQuotaUsage({
      id: 12,
      status: 'active',
      user: { email: 'usage@example.com' },
      group: {
        name: 'Pro',
        daily_limit_usd: 20,
        weekly_limit_usd: 80,
        monthly_limit_usd: 200,
      },
      daily_usage_usd: 1,
      weekly_usage_usd: 4,
      monthly_usage_usd: 10,
    })

    expect(setupState.showSetQuotaUsageModal).toBe(true)
    expect(setupState.quotaUsageForm.daily_usage_usd).toBe(1)
    expect(setupState.quotaUsageForm.weekly_usage_usd).toBe(4)
    expect(setupState.quotaUsageForm.monthly_usage_usd).toBe(10)

    setupState.quotaUsageForm.daily_usage_usd = 10
    setupState.quotaUsageForm.weekly_usage_usd = 40
    setupState.quotaUsageForm.monthly_usage_usd = 100

    await setupState.handleSetQuotaUsageSubmit()
    await flushPromises()

    expect(setQuotaUsage).toHaveBeenCalledWith(12, {
      daily_usage_usd: 10,
      weekly_usage_usd: 40,
      monthly_usage_usd: 100,
    })
  })

  it('syncs manual quota usage input precision with database decimal scale', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.handleSetQuotaUsage({
      id: 13,
      status: 'active',
      user: { email: 'precise@example.com' },
      group: {
        name: 'Pro',
        daily_limit_usd: 20,
        weekly_limit_usd: 80,
        monthly_limit_usd: 200,
      },
      daily_usage_usd: 1.1234567891,
      weekly_usage_usd: 4.2345678912,
      monthly_usage_usd: 10.3456789123,
    })
    await flushPromises()

    const inputs = wrapper.findAll('#set-quota-usage-form input[type="number"]')
    expect(inputs).toHaveLength(3)
    expect(inputs.map((input) => input.attributes('step'))).toEqual([
      '0.0000000001',
      '0.0000000001',
      '0.0000000001',
    ])
  })

  it('allows setting quota usage for expired subscriptions', async () => {
    listSubscriptions.mockResolvedValueOnce({
      items: [{
        id: 21,
        status: 'expired',
        user: { email: 'expired@example.com' },
        group: {},
        daily_usage_usd: 0,
        weekly_usage_usd: 0,
        monthly_usage_usd: 0,
      }],
      total: 1,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.html()).toContain('data-test="set-quota-usage-action"')
  })

  it('shows reset cards only for dimensions with configured limits', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.handleResetQuota({
      id: 22,
      status: 'active',
      user: { email: 'partial@example.com' },
      daily_usage_usd: 0.5,
      monthly_usage_usd: 10,
      group: { daily_limit_usd: 1, weekly_limit_usd: null, monthly_limit_usd: 30 },
    })
    await flushPromises()

    const keys = setupState.resetQuotaDimensions.map((item: { key: string }) => item.key)
    expect(keys).toEqual(['daily', 'monthly'])
  })

  it('uses a wide dialog for quota reset dimension cards', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.handleResetQuota({
      id: 23,
      status: 'active',
      user: { email: 'wide@example.com' },
      group: { daily_limit_usd: 1, weekly_limit_usd: 3, monthly_limit_usd: 5 },
    })
    await flushPromises()

    const dialogs = wrapper.findAll('[data-testid="base-dialog"]')
    const resetDialog = dialogs.find((dialog) => dialog.attributes('data-title') === 'admin.subscriptions.resetQuotaTitle')
    expect(resetDialog?.attributes('data-width')).toBe('wide')
  })

  it('rejects invalid quota usage values before calling the API', async () => {
    const wrapper = mountView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.handleSetQuotaUsage({
      id: 24,
      status: 'active',
      user: { email: 'invalid@example.com' },
      group: { daily_limit_usd: 1, weekly_limit_usd: 3, monthly_limit_usd: 5 },
      daily_usage_usd: 0,
      weekly_usage_usd: 0,
      monthly_usage_usd: 0,
    })
    setupState.quotaUsageForm.daily_usage_usd = Number.NaN

    await setupState.handleSetQuotaUsageSubmit()
    await flushPromises()

    expect(setQuotaUsage).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.subscriptions.invalidQuotaUsage')
  })

  it('uses neutral set quota usage copy without internal testing rationale', async () => {
    const forbiddenCopy = /测试|test|重置额度|quota reset|兑换码|redeem|最近活动|recent activity/i
    expect(zh.admin.subscriptions.setQuotaUsageDesc).not.toMatch(forbiddenCopy)
    expect(zh.admin.subscriptions.setQuotaUsageHint).not.toMatch(forbiddenCopy)
    expect(en.admin.subscriptions.setQuotaUsageDesc).not.toMatch(forbiddenCopy)
    expect(en.admin.subscriptions.setQuotaUsageHint).not.toMatch(forbiddenCopy)
  })
})
