import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import AccountUsageCell from '../AccountUsageCell.vue'
import zhLocale from '@/i18n/locales/zh'
import enLocale from '@/i18n/locales/en'
import UsageProgressBar from '../UsageProgressBar.vue'
import QuotaWindowPrediction from '../QuotaWindowPrediction.vue'
import UsageWindowStats from '../UsageWindowStats.vue'
import { formatDateTime } from '@/utils/format'
import type { Account, AccountUsageInfo, AntigravityQuotaGroup, AntigravityQuotaWindow, UsageProgress, QuotaPredictionSnapshot, QuotaPredictionReset } from '@/types'

const { getUsage, getStats, refreshOpenAIQuota, resetOpenAIQuota } = vi.hoisted(() => ({
  getUsage: vi.fn(),
  getStats: vi.fn(),
  refreshOpenAIQuota: vi.fn(),
  resetOpenAIQuota: vi.fn()
}))

vi.mock('@/api/admin/accounts', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/admin/accounts')>(),
  refreshOpenAIQuota,
  resetOpenAIQuota
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getUsage,
      getStats
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: { value: 'zh' },
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'usage.resetNow') return zhLocale.usage.resetNow
        if (key === 'admin.accounts.usageWindow.statsPendingRefresh') return `${key}:${params?.sampledAt}`
        if (params && Object.prototype.hasOwnProperty.call(params, 'count')) {
          return `${key}:${params.count}`
        }
        return key
      }
    })
  }
})

function makeAccount(overrides: Partial<Account>): Account {
  return {
    id: 1,
    name: 'account',
    platform: 'antigravity',
    type: 'oauth',
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    status: 'active',
    error_message: null,
    last_used_at: null,
    expires_at: null,
    auto_pause_on_expired: true,
    created_at: '2026-03-15T00:00:00Z',
    updated_at: '2026-03-15T00:00:00Z',
    schedulable: true,
    rate_limited_at: null,
    rate_limit_reset_at: null,
    overload_until: null,
    temp_unschedulable_until: null,
    temp_unschedulable_reason: null,
    session_window_start: null,
    session_window_end: null,
    session_window_status: null,
    ...overrides,
  }
}

function makeOllamaUsage(accountId: number, overrides: Partial<NonNullable<Account['ollama_cloud_usage']>> = {}) {
  return {
    account_id: accountId,
    eligible: true,
    configured: true,
    auto_refresh_enabled: true,
    encryption_key_configured: true,
    snapshot: {
      status: 'ok' as const,
      last_attempt_at: '2026-07-23T00:00:00Z',
      next_refresh_at: '2026-07-23T01:00:00Z',
      data: {
        five_hour: { used_percent: 12 },
        seven_day: { used_percent: 34 }
      }
    },
    ...overrides,
  }
}

function makeOpenCodeGoUsage(accountId: number, overrides: Partial<NonNullable<Account['opencode_go_usage']>> = {}) {
  return {
    account_id: accountId,
    eligible: true,
    auto_refresh_enabled: true,
    snapshot: {
      status: 'ok' as const,
      fetched_at: '2026-07-22T12:00:00Z',
      last_attempt_at: '2026-07-22T12:00:00Z',
      next_refresh_at: '2026-07-22T13:00:00Z',
      data: {
        rolling: { percent: 5.6, resets_at: '2026-07-23T03:00:00Z' },
        weekly: { percent: 14.2, resets_at: '2026-07-29T00:00:00Z' },
        monthly: { percent: 33.3, resets_at: '2026-08-01T00:00:00Z' }
      }
    },
    ...overrides,
  }
}

// CN 平台 Ollama Cloud / OpenCode Go 用例共用的子组件 stub：按 data-test 断言渲染与否
const cnUsageCellStubs = {
  OllamaCloudUsageCell: {
    props: ['account'],
    template: '<div data-test="embedded-ollama">ollama</div>'
  },
  OpenCodeGoUsageCell: {
    props: ['account'],
    template: '<div data-test="opencode-go-cell" />'
  },
  CNProviderQuotaCell: {
    template: '<div data-test="cn-quota-cell" />'
  },
  CNProviderBalanceCell: {
    template: '<div data-test="cn-balance-cell" />'
  }
}

function setDesktopViewport(matches: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation(() => ({
      matches,
      media: '(min-width: 768px)',
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
  })
}

function mountUsageCell(
  account: Account,
  manualRefreshToken = 0,
  requestBatchedUsage: ((account: Account, options?: { force?: boolean }) => void) | null = null
) {
  return mount(AccountUsageCell, {
    props: { account, manualRefreshToken, requestBatchedUsage },
    global: {
      stubs: {
        UsageProgressBar: true,
        AccountQuotaInfo: true,
        OpenAIQuotaResetCell: false,
        GrokQuotaProbeCell: true
      }
    }
  })
}

function makeOpenAIUsage(
  fiveHourUtilization = 18,
  fiveHourTokens = 900,
  sevenDayUtilization = 36,
  sevenDayTokens = 900
) {
  return {
    updated_at: '2026-05-09T00:00:00Z',
    five_hour: {
      utilization: fiveHourUtilization,
      window_minutes: 300,
      resets_at: '2099-03-07T12:00:00Z',
      remaining_seconds: 3600,
      window_stats: {
        requests: 9,
        tokens: fiveHourTokens,
        cost: 0.09,
        standard_cost: 0.09,
        user_cost: 0.09
      }
    },
    seven_day: {
      utilization: sevenDayUtilization,
      window_minutes: 10080,
      resets_at: '2099-03-13T12:00:00Z',
      remaining_seconds: 3600,
      window_stats: {
        requests: 9,
        tokens: sevenDayTokens,
        cost: 0.09,
        standard_cost: 0.09,
        user_cost: 0.09
      }
    }
  }
}

function createDeferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

describe('AccountUsageCell', () => {
  it('matches OAuth parent and SIWC usage while distinguishing missing 5h from observed 0%', async () => {
    const extra = {
      codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance: '41' }, fetched_at: 1800000000 },
      codex_reset_credit_snapshot: { available_count: 1, credits: [{ expires_at: '2099-03-08T00:00:00Z' }] },
    }
    const parent = makeAccount({ id: 9, platform: 'openai', type: 'oauth', extra })
    const source = { id: parent.id, name: parent.name, status: parent.status, type: 'oauth' as const, extra,
      can_read_stats: true, can_query_quota: true, can_reset_quota: true, can_set_credits: true,
      can_read_referral: true, can_send_referral: true }
    const account = makeAccount({ id: 6400, platform: 'openai', type: 'oauth', parent_account_id: parent.id,
      quota_dimension: 'global', upstream_protocol: 'siwc', siwc_usage_readable: true, siwc_usage_refreshable: true, siwc_usage_source: source })
    const observed = makeOpenAIUsage(0)
    const batchedUsage = { ...observed, five_hour: null }
    const requestBatchedUsage = vi.fn()
    const global = { stubs: { Icon: true } }
    const wrapper = mount(AccountUsageCell, { props: { account, requestBatchedUsage, batchedUsage }, global })
    const parentWrapper = mount(AccountUsageCell, { props: { account: parent, requestBatchedUsage, batchedUsage }, global })
    await flushPromises()
    const expectMatchingBars = () => {
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars.map(bar => bar.text())).toEqual(parentWrapper.findAllComponents(UsageProgressBar).map(bar => bar.text()))
      return bars
    }
    const idleBar = expectMatchingBars()[0]!
    expect(idleBar.get('[data-testid="usage-progress-percentage"]').text()).toBe('0%')
    expect(idleBar.get('[data-testid="usage-progress-reset"]').text()).toBe('现在')
    await wrapper.setProps({ batchedUsage: observed })
    await parentWrapper.setProps({ batchedUsage: observed })
    const observedBar = expectMatchingBars()[0]!
    expect(observedBar.get('[data-testid="usage-progress-percentage"]').text()).toBe('0%')
    expect(observedBar.get('[data-testid="usage-progress-reset"]').text()).not.toBe('现在')
    expect(observedBar.text()).toContain('9 req')
    for (const button of ['quota-query', 'quota-reset', 'openai-credits-toggle', 'referral-open']) {
      expect(wrapper.get(`[data-testid="${button}"]`).text()).toBe(parentWrapper.get(`[data-testid="${button}"]`).text())
    }
    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
    refreshOpenAIQuota.mockResolvedValueOnce({ fetched_at: 1800000001, cache_persisted: true })
    await wrapper.get('[data-testid="quota-query"]').trigger('click')
    expect(refreshOpenAIQuota).toHaveBeenCalledWith(parent.id, account.id)
    await flushPromises()
    expect(wrapper.get('[data-testid="quota-query"]').text()).not.toContain(' 0')
    await parentWrapper.setProps({ resetCountStale: true })
    expect(parentWrapper.get('[data-testid="quota-reset"]').attributes('disabled')).toBeDefined()
    expect(parentWrapper.get('[data-testid="quota-query"]').text()).not.toContain(' 1')
    await wrapper.setProps({ account: { ...account, siwc_usage_source: { ...source, can_reset_quota: false, can_set_credits: false, can_send_referral: false } } })
    expect(wrapper.find('[data-testid="quota-reset"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-credits-toggle"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="referral-open"]').exists()).toBe(true)
    await wrapper.setProps({ batchedUsage: { siwc_parent_unavailable: true, updated_at: null, five_hour: null, seven_day: null, seven_day_sonnet: null } })
    expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(0)
    expect(wrapper.find('[data-testid="referral-open"]').exists()).toBe(false)
    wrapper.unmount()
    parentWrapper.unmount()
  })

  it('keeps SIWC 5h unknown when only usage access is granted and its parent is hidden', async () => {
    const account = makeAccount({ id: 6401, platform: 'openai', upstream_protocol: 'siwc',
      siwc_usage_readable: true, siwc_usage_refreshable: false })
    const batchedUsage = { ...makeOpenAIUsage(), five_hour: null }
    const wrapper = mount(AccountUsageCell, {
      props: { account, requestBatchedUsage: vi.fn(), batchedUsage },
      global: { stubs: { OpenAIQuotaResetCell: true } }
    })
    try {
      const [fiveHour, sevenDay] = wrapper.findAllComponents(UsageProgressBar)
      expect(fiveHour!.get('[data-testid="usage-progress-percentage"]').text()).toBe('—')
      expect(fiveHour!.find('[data-testid="usage-progress-reset"]').exists()).toBe(false)
      expect(sevenDay!.get('[data-testid="usage-progress-percentage"]').text()).toBe('36%')
    } finally { wrapper.unmount() }
  })

  it('leaves SIWC usage empty when its parent usage is unavailable', async () => {
    const account = makeAccount({ id: 6400, platform: 'openai', type: 'oauth', parent_account_id: 9, quota_dimension: 'global', upstream_protocol: 'siwc', siwc_usage_readable: false, siwc_usage_refreshable: false })
    const requestBatchedUsage = vi.fn()
    const wrapper = mount(AccountUsageCell, {
      props: { account, requestBatchedUsage, batchedUsage: { seven_day: { utilization: 50 } } as any }
    })
    await flushPromises()
    expect(wrapper.text()).toBe('')
    expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(0)
    expect(wrapper.find('[data-testid="openai-usage-active-query-button"]').exists()).toBe(false)
    expect(requestBatchedUsage).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  let cacheClock = Date.now()
  let nowSpy: ReturnType<typeof vi.spyOn>

  it('shows small nonzero Antigravity quota usage', async () => {
    getUsage.mockResolvedValue({
      antigravity_quota: {
        'claude-sonnet-4-5': { utilization: 0.021136, reset_time: '2026-10-21T01:00:00Z' }
      }
    })
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ id: 6401 }) },
      global: { stubs: { AccountQuotaInfo: true } }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('0.02%')
    wrapper.unmount()
  })

  it('shows Antigravity local usage and separate account/user costs when the upstream query fails', async () => {
    getUsage.mockRejectedValue(new Error('upstream quota unavailable'))
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 6401 }),
        todayStats: { requests: 56, tokens: 5715898, cost: 2.6253228, user_cost: 0.003426 }
      },
      global: { stubs: { AccountQuotaInfo: true } }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('56 req')
    expect(wrapper.find('[title="usage.accountBilled"]').text()).toBe('A $2.63')
    expect(wrapper.find('[title="usage.userBilled"]').text()).toBe('· U $0.00')
    wrapper.unmount()
  })

  it('renders zero local usage without inventing a user cost', async () => {
    getUsage.mockResolvedValue({})
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 6402 }),
        todayStats: { requests: 0, tokens: 0, cost: 0 }
      },
      global: { stubs: { AccountQuotaInfo: true } }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('0 req')
    expect(wrapper.find('[title="usage.accountBilled"]').text()).toBe('A $0.00')
    expect(wrapper.find('[title="usage.userBilled"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    ['anthropic', 'oauth'], ['anthropic', 'setup-token'], ['gemini', 'oauth'], ['gemini', 'apikey']
  ] as const)('refreshes %s %s snapshots without forcing upstream reads and reuses the new cache', async (platform, type) => {
    const account = makeAccount({ id: 98200 + (platform === 'gemini' ? 10 : 0) + (type === 'oauth' ? 1 : 2), platform, type, extra: {} })
    getUsage.mockResolvedValue({ five_hour: { utilization: 21 }, seven_day: { utilization: 31 }, gemini_shared_daily: { utilization: 31 } })
    const wrapper = mount(AccountUsageCell, { props: { account } })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    getUsage.mockResolvedValue({ five_hour: { utilization: 44 }, seven_day: { utilization: 54 }, gemini_shared_daily: { utilization: 54 } })
    const next = { ...account, last_used_at: platform === 'gemini' ? '2026-11-16T10:00:00Z' : null, extra: { passive_usage_7d_utilization: 0.54 } }
    await wrapper.setProps({ account: next })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(2)
    expect(getUsage).toHaveBeenLastCalledWith(...(platform === 'anthropic' ? [account.id, 'passive'] : [account.id]))
    expect(wrapper.text()).toContain('54')
    const unrelated = { ...next, updated_at: 'unrelated', current_concurrency: 3 }
    await wrapper.setProps({ account: unrelated })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(2)
    wrapper.unmount()
    const remount = mount(AccountUsageCell, { props: { account: unrelated } })
    try {
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(2)
      expect(remount.text()).toContain('54')
    } finally { remount.unmount() }
  })

  it('refetches Gemini usage when the account quota tier changes', async () => {
    const account = makeAccount({ id: 98210, platform: 'gemini', type: 'oauth', credentials: { oauth_type: 'google_one', tier_id: 'google_ai_pro' } })
    getUsage.mockResolvedValue({ gemini_shared_daily: { utilization: 31 } })
    const wrapper = mount(AccountUsageCell, { props: { account } })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    expect(getUsage).toHaveBeenLastCalledWith(account.id)
    await wrapper.setProps({ account: { ...account, credentials: { ...account.credentials, tier_id: 'google_ai_ultra' } } })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(2)
    expect(getUsage).toHaveBeenLastCalledWith(account.id)
    wrapper.unmount()
  })

  it.each([false, true])('sends one usage request when a relay Gemini base_url becomes the official one (batch %s)', async (batch) => {
    const requestBatchedUsage = vi.fn()
    const relayAccount = (baseUrl: string) => makeAccount({
      id: 98220,
      platform: 'gemini',
      type: 'apikey',
      credentials: { base_url: baseUrl, tier_id: 'aistudio_free' }
    })
    const wrapper = mount(AccountUsageCell, {
      props: { account: relayAccount('https://relay.example'), ...(batch ? { requestBatchedUsage } : {}) }
    })
    const calls = () => (batch ? requestBatchedUsage.mock.calls.length : getUsage.mock.calls.length)
    await flushPromises()
    const before = calls()
    await wrapper.setProps({ account: relayAccount('https://generativelanguage.googleapis.com') })
    await flushPromises()
    expect(calls() - before).toBe(1)
    if (!batch) expect(getUsage).toHaveBeenLastCalledWith(98220)
    wrapper.unmount()
  })

  it.each([false, true])('sends no usage request when one relay Gemini base_url becomes another (batch %s)', async (batch) => {
    const requestBatchedUsage = vi.fn()
    const relayAccount = (baseUrl: string) => makeAccount({
      id: 98230,
      platform: 'gemini',
      type: 'apikey',
      credentials: { base_url: baseUrl, tier_id: 'aistudio_free' }
    })
    const wrapper = mount(AccountUsageCell, {
      props: { account: relayAccount('https://relay.example'), ...(batch ? { requestBatchedUsage } : {}) }
    })
    const calls = () => (batch ? requestBatchedUsage.mock.calls.length : getUsage.mock.calls.length)
    await flushPromises()
    const before = calls()
    await wrapper.setProps({ account: relayAccount('https://relay2.example') })
    await flushPromises()
    expect(calls()).toBe(before)
    wrapper.unmount()
  })

  it.each(['anthropic', 'gemini'] as const)('asks the desktop batch manager to refresh %s without force', async (platform) => {
    const account = makeAccount({ id: 98301, platform, extra: {} })
    const requestBatchedUsage = vi.fn()
    const wrapper = mount(AccountUsageCell, { props: { account, requestBatchedUsage } })
    await flushPromises()
    requestBatchedUsage.mockClear()
    await wrapper.setProps({ account: { ...account, last_used_at: '2026-11-16T10:00:00Z' } })
    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
    expect(requestBatchedUsage).toHaveBeenCalledWith(expect.objectContaining({ id: account.id }), undefined)
    expect(getUsage).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['anthropic', 'gemini'] as const)('defers mobile %s snapshot refresh until visible', async (platform) => {
    vi.mocked(window.matchMedia).mockReturnValue({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() } as unknown as MediaQueryList)
    let notify: IntersectionObserverCallback = () => {}
    vi.stubGlobal('IntersectionObserver', class {
      constructor(callback: IntersectionObserverCallback) { notify = callback }
      observe() {}
      disconnect() {}
    })
    const account = makeAccount({ id: 98401, platform, extra: {} })
    getUsage.mockResolvedValue({ five_hour: { utilization: 44 }, gemini_shared_daily: { utilization: 44 } })
    const wrapper = mount(AccountUsageCell, { props: { account } })
    try {
      await flushPromises()
      await wrapper.setProps({ account: { ...account, last_used_at: '2026-11-16T10:00:00Z' } })
      expect(getUsage).not.toHaveBeenCalled()
      notify([{ isIntersecting: true }] as IntersectionObserverEntry[], {} as IntersectionObserver)
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(1)
      expect(getUsage).toHaveBeenLastCalledWith(...(platform === 'anthropic' ? [account.id, 'passive'] : [account.id]))
      await wrapper.setProps({ account: { ...account, last_used_at: '2026-11-16T10:01:00Z' } })
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(2)
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
  })

  beforeEach(() => {
    // Expire module-level entries between tests without disabling remount caching.
    cacheClock += 5 * 60 * 1000 + 1
    nowSpy = vi.spyOn(Date, 'now').mockImplementation(() => cacheClock)
    getUsage.mockReset()
    getStats.mockReset()
    refreshOpenAIQuota.mockReset()
    resetOpenAIQuota.mockReset()
    setDesktopViewport(true)
  })

  afterEach(() => {
    nowSpy.mockRestore()
    vi.unstubAllGlobals()
  })

  it.each([
    { platform: 'openai', type: 'web', rows: 1 },
    { platform: 'openai', type: 'oauth', rows: 2 },
    { platform: 'anthropic', type: 'oauth', rows: 3 },
    { platform: 'anthropic', type: 'setup-token', rows: 1 },
    { platform: 'antigravity', type: 'oauth', rows: 5 },
    { platform: 'grok', type: 'oauth', rows: 1 },
    { platform: 'gemini', type: 'oauth', rows: 1 }
  ] as const)('$platform $type 用量窗口骨架保持 44px 标签、64px 轨道与 32px 百分比', async ({ platform, type, rows }) => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 9830, platform, type }),
        requestBatchedUsage: vi.fn(),
        batchedUsageLoading: true,
        todayStatsLoading: true
      },
      global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, GrokQuotaProbeCell: true, ConfirmDialog: true } }
    })
    try {
      await flushPromises()
      const tracks = wrapper.findAll('[class~="h-1.5"][class~="animate-pulse"]')
      expect(tracks).toHaveLength(rows)
      for (const track of tracks) {
        expect(track.classes()).toEqual(['h-1.5', 'w-16', 'animate-pulse', 'rounded-full', 'bg-gray-200', 'dark:bg-gray-700'])
        expect(track.element.parentElement?.className).toBe(platform === 'antigravity' ? 'flex h-5 items-center gap-1' : 'flex items-center gap-1')
        expect(track.element.previousElementSibling?.className).toBe(`${platform === 'antigravity' ? 'h-5' : 'h-3'} w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700`)
        expect(track.element.nextElementSibling?.className).toBe('h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700')
      }
      if (platform === 'openai' && type === 'web') {
        expect(wrapper.find('[class~="h-3"][class~="w-8"]').exists()).toBe(true)
      }
      if (platform === 'antigravity') {
        const skeleton = wrapper.get('[data-testid="antigravity-usage-skeleton"]')
        expect(skeleton.classes()).toEqual(['space-y-1'])
        expect([...skeleton.element.children].map(row => row.getAttribute('data-testid'))).toEqual([
          'antigravity-model-skeleton', 'antigravity-model-skeleton', 'antigravity-stats-skeleton',
          'antigravity-model-skeleton', 'antigravity-model-skeleton', 'antigravity-model-skeleton', 'antigravity-stats-skeleton'
        ])
        const stats = skeleton.findAll('[data-testid="antigravity-stats-skeleton"]')
        expect(stats).toHaveLength(2)
        for (const row of stats) {
          expect(row.get(':scope > div').classes()).toEqual(expect.arrayContaining(['w-[44px]', 'h-[calc(1lh+0.25rem)]', 'animate-pulse']))
          const metrics = row.findAll('[class~="gap-1.5"] > div')
          expect(metrics).toHaveLength(4)
          expect(metrics.every(metric => metric.classes().includes('h-[calc(1lh+0.25rem)]'))).toBe(true)
        }
        expect(skeleton.text()).toBe('')
      }
      expect(getUsage).not.toHaveBeenCalled()
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it('keeps cached Claude quota visible while a replacement batch is loading', async () => {
    const requestBatchedUsage = vi.fn()
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ id: 98101, platform: 'anthropic', type: 'oauth' }), requestBatchedUsage,
        batchedUsage: { five_hour: { utilization: 21 } }, batchedUsageLoading: false },
      global: { stubs: { UsageProgressBar: { props: ['utilization'], template: '<div data-test="quota">{{ utilization }}</div>' }, AccountQuotaInfo: true } }
    })
    await flushPromises()
    const quota = wrapper.get('[data-test="quota"]').element
    await wrapper.setProps({ batchedUsageLoading: true })
    expect(wrapper.get('[data-test="quota"]').text()).toBe('21')
    expect(wrapper.get('[data-test="quota"]').element).toBe(quota)
    expect(wrapper.find('.animate-pulse').exists()).toBe(false)
    expect(wrapper.attributes('aria-busy')).toBe('true')
    await wrapper.setProps({ batchedUsage: { five_hour: { utilization: 44 } }, batchedUsageLoading: false })
    expect(wrapper.get('[data-test="quota"]').text()).toBe('44')
    expect(wrapper.get('[data-test="quota"]').element).toBe(quota)
    wrapper.unmount()
  })

  it.each(['anthropic', 'openai', 'gemini', 'kiro', 'kimi', 'grok', 'deepseek', 'opencode_go'] as const)('toggles ten-day history from the existing %s APIKey usage summary', async (platform) => {
    getUsage.mockResolvedValue({ updated_at: '2026-01-03T00:00:00Z' })
    getStats.mockResolvedValue({ start_date: '2026-01-01', end_date: '2026-01-03', history: [] })
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ platform, type: 'apikey' }),
        todayStats: { requests: 12500, tokens: 1234, cost: 1.23, user_cost: 4.56 }
      },
      global: { stubs: { AccountQuotaInfo: true, CNProviderQuotaCell: true, CNProviderBalanceCell: true } }
    })
    const summary = wrapper.get('[data-testid="apikey-today-usage"]')
    expect(wrapper.findAll('[data-testid="apikey-recent-usage"]')).toHaveLength(1)
    expect(wrapper.text().match(/12.5K req/g)).toHaveLength(1)
    expect(summary.attributes('aria-expanded')).toBe('false')
    expect(summary.element.tagName).toBe('BUTTON')
    expect(getStats).not.toHaveBeenCalled()
    await summary.get('span').trigger('click')
    await flushPromises()
    expect(summary.attributes('aria-expanded')).toBe('true')
    expect(getStats).toHaveBeenCalledWith(1, 11)
    expect(wrapper.findAll('[data-testid="recent-usage-day"]')).toHaveLength(2)
    expect(wrapper.find('time[datetime="2026-01-03"]').exists()).toBe(false)
    await summary.trigger('click')
    expect(summary.attributes('aria-expanded')).toBe('false')
    expect(wrapper.findAll('[data-testid="recent-usage-day"]')).toHaveLength(0)
    wrapper.unmount()
  })

  it('keeps quota actions and links independent from the daily-usage disclosure', async () => {
    const action = vi.fn()
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ platform: 'kimi', type: 'apikey' }) },
      global: { stubs: { CNProviderBalanceCell: true, CNProviderQuotaCell: {
        setup: () => ({ action }),
        template: '<div><button data-test="quota-action" @click="action">Refresh</button><a href="#quota" data-test="quota-link">Quota</a></div>'
      } } }
    })
    await wrapper.get('[data-test="quota-action"]').trigger('click')
    await wrapper.get('[data-test="quota-link"]').trigger('click')
    expect(action).toHaveBeenCalledOnce()
    expect(wrapper.get('[data-testid="apikey-today-usage"]').attributes('aria-expanded')).toBe('false')
    expect(getStats).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('keeps APIKey daily history absent for OAuth accounts', () => {
    const wrapper = mount(AccountUsageCell, { props: { account: makeAccount({ type: 'oauth' }), batchedUsageLoading: true } })
    expect(wrapper.find('[data-testid="apikey-recent-usage"]').exists()).toBe(false)
    wrapper.unmount()
  })

  const fireflySnapshot = (): AccountUsageInfo => ({ updated_at: '2026-09-18T00:00:00Z', firefly_adobe: { total: 100, used: 30, available: 70, used_percent: 30, plan_cap: null, credit_pools: [], available_until: null, resets_at: null, updated_at: null, attempted_at: null, stale: true, needs_reauth: true, error: 'Login expired' }, error: 'Login expired' })

  it('keeps Web parent usage separate from the Excel OAuth quota view', async () => {
    getUsage.mockResolvedValue({ updated_at: '', five_hour: { utilization: 20 }, seven_day: { utilization: 30 } })
    const parent = mountUsageCell(makeAccount({ id: 9100, platform: 'openai', type: 'web' }))
    const shadow = mountUsageCell(makeAccount({ id: 9101, platform: 'openai', type: 'oauth', parent_account_id: 9100, upstream_protocol: 'excel' }))
    await flushPromises()
    expect(parent.find('[data-testid="openai-quota-reset-cell"]').exists()).toBe(true)
    expect(parent.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(0)
    expect(shadow.find('[data-testid="openai-quota-reset-cell"]').exists()).toBe(true)
    expect(shadow.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(2)
    // Verify explicit row refreshes rather than depending on the shared mount cache.
    getUsage.mockClear()
    await parent.setProps({ manualRefreshToken: 1 })
    await shadow.setProps({ manualRefreshToken: 1 })
    await flushPromises()
    expect(getUsage.mock.calls.map(call => call[0])).toEqual([9100, 9101])
    parent.unmount()
    shadow.unmount()
  })

  it('displays Firefly batch error snapshots without a single-account request', async () => {
    const requestBatchedUsage = vi.fn()
    const account = makeAccount({ id: 9001, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    const wrapper = mountUsageCell(account, 0, requestBatchedUsage)
    await flushPromises()
    await wrapper.setProps({ batchedUsage: fireflySnapshot(), batchedUsageError: 'Login expired' })
    expect(wrapper.get('[data-testid="firefly-adobe-usage"]').text()).toContain('70')
    expect(wrapper.text()).toContain('Login expired')
    expect(getUsage).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows safe Firefly HTTP errors and preserves the previous snapshot', async () => {
    const account = makeAccount({ id: 9010, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    const usage = fireflySnapshot()
    delete usage.error
    delete usage.firefly_adobe!.error
    usage.firefly_adobe!.stale = false
    getUsage.mockResolvedValueOnce(usage).mockRejectedValue(new Error('secret cookie upstream body'))
    const wrapper = mountUsageCell(account)
    await flushPromises()
    await wrapper.get('[data-testid="firefly-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="firefly-request-error"]').text()).toContain('refreshFailed')
    expect(wrapper.text()).toContain('available: 70')
    expect(wrapper.text()).toContain('firefly.stale')
    expect(wrapper.text()).not.toContain('secret cookie')
    wrapper.unmount()
  })

  it('shows safe Firefly batch HTTP errors with and without cached credits', async () => {
    const account = makeAccount({ id: 9011, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    const wrapper = mountUsageCell(account, 0, vi.fn())
    await wrapper.setProps({ batchedUsageError: 'secret cookie upstream body' })
    expect(wrapper.get('[data-testid="firefly-request-error"]').exists()).toBe(true)
    await wrapper.setProps({ batchedUsage: fireflySnapshot() })
    expect(wrapper.text()).toContain('available: 70')
    expect(wrapper.text()).not.toContain('secret cookie')
    expect(getUsage).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shares in-flight Firefly requests and discards a response after identity changes', async () => {
    const account = makeAccount({ id: 9003, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    const pending = createDeferred<AccountUsageInfo>()
    getUsage.mockReturnValueOnce(pending.promise).mockResolvedValue({ ...fireflySnapshot(), firefly_adobe: { ...fireflySnapshot().firefly_adobe!, available: 25 } })
    const first = mountUsageCell(account)
    const second = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    await first.setProps({ account: { ...account, updated_at: '2026-09-18T01:00:00Z' } })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(2)
    pending.resolve(fireflySnapshot())
    await flushPromises()
    expect(first.get('[data-testid="firefly-adobe-usage"]').text()).toContain('available: 25')
    expect(second.get('[data-testid="firefly-adobe-usage"]').text()).toContain('available: 70')
    first.unmount()
    second.unmount()
  })

  it('loads Firefly on mobile, keeps a three-minute cache, and refreshes explicitly', async () => {
    setDesktopViewport(false)
    vi.stubGlobal('IntersectionObserver', undefined)
    const account = makeAccount({ id: 9002, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    const usage = fireflySnapshot()
    delete usage.error
    usage.firefly_adobe!.error = undefined
    usage.firefly_adobe!.needs_reauth = false
    getUsage.mockResolvedValue(usage)
    let wrapper = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    wrapper.unmount()
    cacheClock += 179000
    wrapper = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    wrapper.unmount()
    cacheClock += 2000
    wrapper = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(2)
    await wrapper.get('[data-testid="firefly-refresh"]').trigger('click')
    await flushPromises()
    expect(getUsage).toHaveBeenLastCalledWith(9002, 'active', { force: true })
    wrapper.unmount()
  })

  describe('Claude shared quota-window prediction', () => {
    const wrappers: ReturnType<typeof mountUsageCell>[] = []
    const baseTime = Date.parse('2026-09-09T12:34:56Z')
    let accountID = 34000
    const windowSelector = (window: 'five-hour' | 'seven-day') => `[data-testid="claude-${window}-window"]`
    const predictionSelector = (window: 'five-hour' | 'seven-day') => `[data-testid="claude-${window}-prediction"]`

    function claudeHistory(minutes: number, index: number): QuotaPredictionReset {
      const ended = new Date(baseTime - (index + 1) * minutes * 60000).toISOString()
      const start = new Date(Date.parse(ended) - minutes * 60000).toISOString()
      const actual: QuotaPredictionSnapshot = {
        kind: 'actual', window_minutes: minutes, sample_start: start, sample_end: ended,
        used_percent: 100, requests: 70 + index, tokens: 1000, cost: 1, user_cost: 2
      }
      return {
        cycle_id: `${minutes}-${index}`, cycle_start: start, reset_at: ended, ended_at: ended,
        reset_time: ended, end_reason: 'natural', max_used_percent: 100,
        actual_stats: actual, snapshot: actual, stats_updated_at: ended, stats_unavailable: false,
        stats_stale: false, window_minutes: minutes, used_percent: 100
      }
    }

    function claudeProgress(minutes: number, overrides: Partial<UsageProgress> = {}): UsageProgress {
      const end = new Date(Date.now() + 60000).toISOString()
      const start = new Date(Date.parse(end) - minutes * 60000).toISOString()
      return {
        utilization: 20, resets_at: end, remaining_seconds: 60, window_minutes: minutes,
        utilization_sampled_at: new Date(Date.now()).toISOString(),
        window_stats: { requests: 40, tokens: 1000, cost: 2, user_cost: 0.5 },
        prediction: {
          current_start: start, current_end: end,
          current: { kind: 'estimate', window_minutes: minutes, sample_start: start, sample_end: end,
            used_percent: 20, requests: 999999, tokens: 999999, cost: 999999 },
          recent_resets: [claudeHistory(minutes, 0), claudeHistory(minutes, 1)]
        },
        ...overrides
      }
    }

    function claudeUsage(fiveHour = claudeProgress(300), sevenDay = claudeProgress(10080)): AccountUsageInfo {
      return { source: 'passive', updated_at: new Date(Date.now()).toISOString(),
        five_hour: fiveHour, seven_day: sevenDay, seven_day_sonnet: null }
    }

    function mountClaudeUsage(usage = claudeUsage(), realProgress = false) {
      const wrapper = mount(AccountUsageCell, {
        props: { account: makeAccount({ id: ++accountID, platform: 'anthropic' }),
          batchedUsage: usage, requestBatchedUsage: vi.fn() },
        global: { stubs: { UsageProgressBar: !realProgress, AccountQuotaInfo: true,
          ClaudeResetCreditsCell: { template: '<div><slot name="pre-actions" /></div>' } } }
      })
      wrappers.push(wrapper)
      return wrapper
    }

    beforeEach(() => {
      nowSpy.mockRestore()
      vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
      vi.setSystemTime(baseTime)
    })

    afterEach(() => {
      wrappers.splice(0).forEach(wrapper => wrapper.unmount())
      vi.useRealTimers()
    })

    it('Claude共享双窗保留真实统计，7d显示容量估算与实际历史', async () => {
      const five = claudeProgress(300, { utilization: 50 })
      const seven = claudeProgress(10080, { utilization: 100,
        window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 } })
      seven.prediction!.recent_resets[1].snapshot = seven.prediction!.current
      const usage = claudeUsage(five, seven)
      usage.seven_day_sonnet = { utilization: 30, resets_at: seven.resets_at, remaining_seconds: 60 }
      usage.seven_day_fable = { utilization: 40, resets_at: seven.resets_at, remaining_seconds: 60 }
      const wrapper = mountClaudeUsage(usage, true)
      await flushPromises()
      const fiveWindow = wrapper.get(windowSelector('five-hour'))
      const sevenWindow = wrapper.get(windowSelector('seven-day'))
      expect(fiveWindow.findComponent(UsageProgressBar).text()).toContain('40 req')
      expect(sevenWindow.findComponent(UsageProgressBar).text()).toContain('0 req')
      expect(sevenWindow.findComponent(UsageProgressBar).text()).toContain('A $0.00')
      expect(sevenWindow.findComponent(UsageProgressBar).text()).toContain('U $0.00')
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars.slice(2).map(bar => bar.props('windowStats'))).toEqual([undefined, undefined])
      const sevenRow = sevenWindow.get(predictionSelector('seven-day'))
      expect(sevenRow.findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
        '0 req', '0', 'A $0.00', 'U $0.00'
      ])
      expect(sevenRow.attributes('data-source')).toBe('estimate')
      const requestBatch = wrapper.props('requestBatchedUsage') as ReturnType<typeof vi.fn>
      requestBatch.mockClear()
      expect(sevenRow.attributes('aria-expanded')).toBe('false')
      await sevenRow.trigger('click')
      expect(sevenWindow.get('[role="region"]').attributes('id')).toBe(sevenRow.attributes('aria-controls'))
      expect(sevenWindow.findAll('[data-testid="prediction-history-entry"]')).toHaveLength(2)
      expect(sevenWindow.findAll('[data-testid="prediction-history-entry"]')[1].text()).toContain('predictionStatsUnavailable')
      expect(wrapper.text()).not.toContain('999.9k req')
      await wrapper.setProps({ batchedUsage: { ...usage, five_hour: { ...five, utilization: 100 } } })
      expect(fiveWindow.findComponent(UsageProgressBar).text()).toContain('100%')
      expect(fiveWindow.findComponent(UsageProgressBar).text()).toContain('40 req')
      expect(requestBatch).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('Claude7d容量仅使用新鲜成对真实采样，状态估算与无效样本保留统计和历史', async () => {
      const wrapper = mountClaudeUsage()
      await flushPromises()
      const current = predictionSelector('seven-day')
      const invalid: Partial<UsageProgress>[] = [
        { utilization: 80, utilization_sampled_at: undefined },
        { utilization: 100, utilization_sampled_at: undefined },
        { utilization_sampled_at: new Date(baseTime - 300001).toISOString() },
        { utilization_sampled_at: new Date(baseTime + 1).toISOString() },
        { resets_at: new Date(baseTime + 10080 * 60000 - 1000).toISOString(),
          utilization_sampled_at: new Date(baseTime - 2000).toISOString() },
        { resets_at: new Date(baseTime).toISOString() },
        { resets_at: null },
        { window_stats: null },
        { utilization: 0, window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 } }
      ]
      for (const overrides of invalid) {
        const usage = claudeUsage(claudeProgress(300), claudeProgress(10080, overrides))
        usage.source = overrides.utilization === 100 ? 'active' : 'passive'
        await wrapper.setProps({ batchedUsage: usage })
        const sevenWindow = wrapper.get(windowSelector('seven-day'))
        expect(sevenWindow.find(current).exists()).toBe(false)
        if (overrides.utilization === 80 || overrides.window_stats === null) {
          expect(sevenWindow.get('[data-testid="prediction-history-latest"]').text()).toContain('70 req')
          expect(sevenWindow.findComponent(UsageProgressBar).props('windowStats')).toEqual(usage.seven_day!.window_stats)
        }
      }
      const fresh = claudeUsage(claudeProgress(300, { resets_at: new Date(baseTime + 3600000).toISOString() }),
        claudeProgress(10080, { resets_at: new Date(baseTime + 86400000).toISOString() }))
      fresh.source = 'active'
      await wrapper.setProps({ batchedUsage: fresh })
      expect(wrapper.find(current).exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(300000)
      expect(wrapper.find(current).exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(1)
      expect(wrapper.find(current).exists()).toBe(false)
      expect(wrapper.get(windowSelector('seven-day')).get('[data-testid="prediction-history-latest"]').text()).toContain('70 req')
      // Cache reads and a newer response timestamp do not renew the real sample.
      await wrapper.setProps({ batchedUsage: { ...fresh, updated_at: new Date(Date.now()).toISOString() } })
      expect(wrapper.find(current).exists()).toBe(false)
    })

    it('Claude7d估算计时在刷新、账号切换与卸载后正确清理', async () => {
      const wrapper = mountClaudeUsage()
      await flushPromises()
      expect(vi.getTimerCount()).toBe(1)
      await wrapper.get(predictionSelector('seven-day')).trigger('click')
      await wrapper.setProps({ manualRefreshToken: 1 })
      expect(wrapper.findAll('[role="region"]')).toHaveLength(0)
      await wrapper.setProps({ batchedUsage: claudeUsage() })
      const row = wrapper.get(predictionSelector('seven-day'))
      expect(row.attributes('aria-expanded')).toBe('false')
      await row.trigger('click')
      expect(wrapper.findAll('[role="region"]')).toHaveLength(1)
      expect(vi.getTimerCount()).toBe(1)
      const nextAccount = makeAccount({ id: ++accountID, platform: 'anthropic' })
      await wrapper.setProps({ account: nextAccount, batchedUsage: null })
      expect(wrapper.findAll('[role="region"]')).toHaveLength(0)
      expect(wrapper.findAll('[data-testid="prediction-history-latest"]')).toHaveLength(0)
      expect(vi.getTimerCount()).toBe(0)
      await wrapper.setProps({ batchedUsage: claudeUsage() })
      const nextRow = wrapper.get(predictionSelector('seven-day'))
      expect(nextRow.attributes('aria-expanded')).toBe('false')
      expect(nextRow.attributes('aria-controls')).toBe(`quota-prediction-history-${nextAccount.id}-anthropic-7d`)
      expect(vi.getTimerCount()).toBe(1)
      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
    })
  })

  describe('OpenAI OAuth quota-window prediction', () => {
    const rowSelector = '[data-testid="seven-day-prediction"]'
    const latestSelector = '[data-testid="prediction-history-latest"]'
    const historySelector = '[data-testid="seven-day-prediction-history"]'
    const entrySelector = '[data-testid="prediction-history-entry"]'
    const wrappers: ReturnType<typeof mountUsageCell>[] = []
    let accountID = 30000
    const currentStart = '2026-09-03T12:34:56Z'
    const currentEnd = '2026-09-10T12:34:56Z'

    function snapshot(overrides: Partial<QuotaPredictionSnapshot> = {}): QuotaPredictionSnapshot {
      return {
        kind: 'estimate', window_minutes: 10080, sample_start: currentStart,
        sample_end: '2026-09-09T12:34:56Z', used_percent: 60,
        requests: 13600, tokens: 1293333333, cost: 1834.33, user_cost: 178.33,
        ...overrides
      }
    }

    function reset(index = 1, overrides: Partial<QuotaPredictionReset> = {}): QuotaPredictionReset {
      return {
        cycle_id: `cycle-${index}`, reset_time: `2026-09-${String(index).padStart(2, '0')}T12:34:56Z`,
        cycle_start: '2026-08-25T12:34:56Z', reset_at: `2026-09-${String(index).padStart(2, '0')}T12:34:56Z`,
        ended_at: `2026-09-${String(index).padStart(2, '0')}T12:34:56Z`, end_reason: 'natural', max_used_percent: 60,
        actual_stats: null, stats_updated_at: `2026-09-${String(index).padStart(2, '0')}T12:34:56Z`, stats_unavailable: false, stats_stale: false,
        window_minutes: 10080, used_percent: 60,
        snapshot: snapshot({ kind: 'actual', requests: 1000, tokens: 10000000, cost: 100, user_cost: 10 }),
        ...overrides
      }
    }

    function predictionUsage(overrides: Partial<UsageProgress> = {}): AccountUsageInfo {
      return {
        updated_at: '2026-09-09T12:34:56Z',
        five_hour: null,
        seven_day_sonnet: null,
        seven_day: {
          utilization: 3,
          resets_at: currentEnd,
          remaining_seconds: 86400,
          window_stats: { requests: 408, tokens: 38800000, cost: 55.03, user_cost: 5.35 },
          prediction: {
            current_start: currentStart,
            current_end: currentEnd,
            current: snapshot(),
            recent_resets: []
          },
          ...overrides
        }
      }
    }

    function windowPredictionUsage(minutes: number): AccountUsageInfo {
      const usage = predictionUsage({ window_minutes: minutes })
      const start = new Date(Date.parse(currentEnd) - minutes * 60000).toISOString()
      usage.seven_day!.prediction = {
        current_start: start, current_end: currentEnd,
        current: snapshot({ window_minutes: minutes, sample_start: start }), recent_resets: []
      }
      return usage
    }

    function mountPredictionCell(account: Account, managed = false, realProgress = false) {
      return mount(AccountUsageCell, {
        props: { account, requestBatchedUsage: managed ? vi.fn() : null },
        global: {
          stubs: {
            UsageProgressBar: !realProgress,
            AccountQuotaInfo: true,
            GrokQuotaProbeCell: true,
            OpenAIQuotaResetCell: {
              props: ['account'],
              template: '<div data-testid="prediction-quota-reset"><slot name="pre-actions" /></div>'
            }
          }
        }
      })
    }

    async function mountPrediction(usage = predictionUsage(), overrides: Partial<Account> = {}) {
      const wrapper = mountPredictionCell(makeAccount({ id: ++accountID, platform: 'openai', ...overrides }), true)
      wrappers.push(wrapper)
      await wrapper.setProps({ batchedUsage: usage })
      return wrapper
    }

    beforeEach(() => {
      // Restore the outer cache clock before replacing Date, so fake time advances
      // Date.now too and useRealTimers never reinstalls the outer mock.
      nowSpy.mockRestore()
      vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
      vi.setSystemTime('2026-09-09T12:34:56Z')
    })

    afterEach(() => {
      wrappers.splice(0).forEach(wrapper => wrapper.unmount())
      vi.useRealTimers()
    })

    it.each([
      [0, '0 req'],
      [12.6, '13 req'],
      [999, '999 req'],
      [999.9, '1000 req'],
      [1000, '1.0k req'],
      [1009, '1.0k req'],
      [12289, '12.2k req'],
      [12289.9, '12.2k req'],
      [999999, '999.9k req'],
      [1000000, '1.0M req']
    ])('当前与历史请求次数 %s 格式化为 %s', async (requests, expected) => {
      const usage = predictionUsage({ utilization: 100 })
      const actual = snapshot({ kind: 'actual', used_percent: 100, requests })
      usage.seven_day!.window_stats = actual
      usage.seven_day!.prediction!.current = actual
      usage.seven_day!.prediction!.recent_resets = [reset(1, { snapshot: actual })]
      const wrapper = await mountPrediction(usage)
      const row = wrapper.get(rowSelector)
      expect(row.get('[data-testid="prediction-tags"] > span').text()).toBe(expected)
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      await row.trigger('click')
      const entry = wrapper.get(entrySelector)
      expect(entry.get('[data-testid="prediction-tags"] > span').text()).toBe(expected)
      await wrapper.setProps({ batchedUsage: { ...usage, seven_day: { ...usage.seven_day!, utilization: 0, window_stats: null } } })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      const latest = wrapper.get(latestSelector)
      expect(latest.get('[data-testid="prediction-tags"] > span').text()).toBe(expected)
      expect(latest.element.tagName).toBe('DIV')
      expect(latest.attributes('aria-expanded')).toBeUndefined()
      expect(wrapper.find(historySelector).exists()).toBe(false)
    })

    it('满额零统计当前保留估算、历史保留实际值并显示四项', async () => {
      const usage = predictionUsage({ utilization: 100 })
      const zeroActual = snapshot({ kind: 'actual', used_percent: 100, requests: 0, tokens: 0, cost: 0, user_cost: 0 })
      usage.seven_day!.window_stats = zeroActual
      usage.seven_day!.prediction!.current = zeroActual
      usage.seven_day!.prediction!.recent_resets = [1, 2].map(index => reset(index, {
        used_percent: 100, max_used_percent: 100, snapshot: zeroActual
      }))
      const wrapper = await mountPrediction(usage)
      const row = wrapper.get(rowSelector)
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      const expected = ['0 req', '0', 'A $0.00', 'U $0.00']
      for (const arrow of ['▸', '▾', '▸']) {
        expect(row.get('[data-testid="prediction-tags"]').findAll('span').map(tag => tag.text())).toEqual(expected)
        expect(row.attributes('data-source')).toBe('estimate')
        expect(row.element.children).toHaveLength(2)
        expect(row.element.lastElementChild?.textContent).toBe(arrow)
        expect(row.text()).not.toMatch(/prediction(?:Actual|Estimate)Label/)
        if (arrow === '▾') {
          const entries = wrapper.findAll(entrySelector)
          expect(entries).toHaveLength(2)
          for (const entry of entries) {
            expect(entry.get('[data-testid="prediction-tags"]').findAll('span').map(tag => tag.text())).toEqual(expected)
            expect(entry.element.lastElementChild?.tagName).toBe('TIME')
          }
        }
        await row.trigger('click')
      }
    })

    it('20% 用量和同窗口统计直接估算容量，无需 prediction', async () => {
      const wrapper = await mountPrediction(predictionUsage({
        utilization: 20, prediction: undefined,
        window_stats: { requests: 40, tokens: 1000, cost: 2, user_cost: 0.5 }
      }))
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
        '200 req', '5.0K', 'A $10.00', 'U $2.50'
      ])
      expect(wrapper.get(rowSelector).attributes('data-source')).toBe('estimate')
      expect(wrapper.get(rowSelector).attributes('title')).toContain('predictionEstimate')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each([0, -1, Number.NaN, Infinity, undefined, null])('无效百分比 %s 不生成容量', async utilization => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: utilization as number }))
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it.each([
      ['estimate', 100, 0],
      ['estimate', 60, 0],
      ['actual', 99, 0],
      ['actual', 99, 1]
    ] as const)('独立 %s 样本使用率 %s、请求 %s 不覆盖同窗口累计估算', async (kind, used_percent, requests) => {
      const usage = predictionUsage({ utilization: 100 })
      usage.seven_day!.prediction!.current = snapshot({ kind, used_percent, requests, tokens: 0, cost: 0, user_cost: 1 })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
        '408 req', '38.8M', 'A $55.03', 'U $5.35'
      ])
      expect(wrapper.get(rowSelector).attributes('data-source')).toBe('estimate')
    })

    it('历史保留低用量、零统计及不可用周期，日期后保持右侧箭头且展开不请求上游', async () => {
      const usage = predictionUsage({ utilization: 0, window_stats: null })
      usage.seven_day!.prediction!.recent_resets = [0, 55, 100].map((used, index) => ({
        ...reset(index + 1), cycle_start: '2026-08-25T12:34:56Z',
        reset_at: '2026-09-04T12:34:56Z', ended_at: `2026-09-0${index + 1}T00:30:00Z`,
        end_reason: 'external' as const, max_used_percent: used,
        stats_updated_at: '2026-09-09T12:34:56Z', stats_stale: index === 1,
        stats_unavailable: index === 2, actual_stats: null,
        snapshot: index === 2 ? null : snapshot({ kind: 'actual', used_percent: used, requests: 0, tokens: 0, cost: 0, user_cost: 0 })
      }))
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      const latest = wrapper.get(latestSelector)
      expect(latest.element.lastElementChild?.getAttribute('aria-hidden')).toBe('true')
      expect(latest.text()).toContain('predictionStatsUnavailable')
      expect(latest.get('time').attributes('datetime')).toBe('2026-09-03T00:30:00Z')
      expect(wrapper.find(historySelector).exists()).toBe(false)
      await latest.trigger('click')
      const older = wrapper.findAll(entrySelector)
      expect(older).toHaveLength(2)
      const entries = [latest, ...older]
      expect(entries).toHaveLength(3)
      expect(entries[0].text()).toContain('predictionStatsUnavailable')
      expect(entries[0].text()).not.toContain('0 req')
      expect(entries[0].get('time').classes()).toContain('text-emerald-600')
      for (const entry of entries.slice(1)) {
        expect(entry.text()).toContain('0 req')
        expect(entry.get('time').classes()).toContain('text-gray-500')
      }
      expect(wrapper.get('[data-testid="seven-day-prediction-history"]').attributes('title')).toBeUndefined()
      for (const entry of entries) {
        expect(entry.findAll('time')).toHaveLength(1)
        if (entry === latest) {
          expect(entry.get('time').element.nextElementSibling).toBe(entry.element.lastElementChild)
          expect(entry.element.lastElementChild?.getAttribute('aria-hidden')).toBe('true')
        } else {
          expect(entry.element.lastElementChild?.tagName).toBe('TIME')
        }
        expect(entry.attributes('title').split('\n')).toEqual([
          `admin.accounts.usageWindow.predictionCycleStart: ${new Date('2026-08-25T12:34:56Z').toLocaleString()}`,
          `admin.accounts.usageWindow.predictionCycleEnd: ${new Date(entry.get('time').attributes('datetime')).toLocaleString()}`,
          'admin.accounts.usageWindow.predictionCycleType: admin.accounts.usageWindow.predictionEndExternal'
        ])
        expect(entry.findAll('[title]')).toHaveLength(0)
        const ended = new Date(entry.get('time').attributes('datetime'))
        expect(entry.get('time').text()).toBe(`${String(ended.getMonth() + 1).padStart(2, '0')}/${String(ended.getDate()).padStart(2, '0')}`)
      }
      expect(getUsage).not.toHaveBeenCalled()
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
    })

    it.each([
      ['natural', 'predictionEndNatural'], ['manual', 'predictionEndManual'], ['external', 'predictionEndExternal']
    ] as const)('历史仅依据合法边界显示，并说明结束原因 %s', async (reason, title) => {
      const usage = predictionUsage()
      usage.seven_day!.window_stats = null
      usage.seven_day!.prediction!.current = null
      usage.seven_day!.prediction!.recent_resets = [
        reset(1, { end_reason: reason, snapshot: snapshot({ kind: 'estimate' }) }),
        reset(2, { cycle_start: 'invalid' }),
        reset(3, { ended_at: '2026-08-24T00:00:00Z' }),
        reset(4, { reset_at: '2026-08-24T00:00:00Z' })
      ]
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      const entries = wrapper.findAll(latestSelector)
      expect(entries).toHaveLength(1)
      expect(entries[0].element.tagName).toBe('DIV')
      expect(entries[0].attributes('aria-expanded')).toBeUndefined()
      expect(wrapper.find(historySelector).exists()).toBe(false)
      expect(entries[0].attributes('title').split('\n')).toEqual([
        `admin.accounts.usageWindow.predictionCycleStart: ${new Date(reset().cycle_start).toLocaleString()}`,
        `admin.accounts.usageWindow.predictionCycleEnd: ${new Date(reset(1).ended_at).toLocaleString()}`,
        `admin.accounts.usageWindow.predictionCycleType: admin.accounts.usageWindow.${title}`
      ])
      const labels = {
        natural: ['自然重置', 'Natural reset'],
        manual: ['手动重置', 'Manual reset'],
        external: ['外部重置', 'External reset']
      }
      expect(zhLocale.admin.accounts.usageWindow[title]).toBe(labels[reason][0])
      expect(enLocale.admin.accounts.usageWindow[title]).toBe(labels[reason][1])
      expect(['predictionCycleStart', 'predictionCycleEnd', 'predictionCycleType'].map(key =>
        zhLocale.admin.accounts.usageWindow[key as 'predictionCycleStart']
      )).toEqual(['开始时间', '结束时间', '周期类型'])
      expect(['predictionCycleStart', 'predictionCycleEnd', 'predictionCycleType'].map(key =>
        enLocale.admin.accounts.usageWindow[key as 'predictionCycleStart']
      )).toEqual(['Start time', 'End time', 'Cycle type'])
      expect(entries[0].text()).toContain('predictionStatsUnavailable')
      expect(entries[0].text()).not.toContain('13.6k req')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('有当前预测时以原预测行为入口，右侧箭头展开全部乱序历史', async () => {
      const usage = predictionUsage()
      usage.seven_day!.prediction!.recent_resets = [reset(1), reset(3, {
        snapshot: snapshot({ kind: 'actual', requests: 3000 })
      }), reset(2)]
      const wrapper = await mountPrediction(usage)
      const requestBatch = wrapper.props('requestBatchedUsage') as ReturnType<typeof vi.fn>
      requestBatch.mockClear()
      const row = wrapper.get(rowSelector)
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      expect(row.element.tagName).toBe('BUTTON')
      expect(row.attributes('type')).toBe('button')
      expect(row.attributes('aria-expanded')).toBe('false')
      expect(row.attributes('title')).toContain('predictionEstimate')
      expect(wrapper.find(historySelector).exists()).toBe(false)
      for (const arrow of ['▸', '▾', '▸']) {
        expect(row.element.children).toHaveLength(2)
        expect(row.text()).toContain('13.6k req')
        expect(row.text()).not.toMatch(/prediction(?:Actual|Estimate)Label/)
        expect(row.element.lastElementChild?.textContent).toBe(arrow)
        expect(row.element.lastElementChild?.getAttribute('aria-hidden')).toBe('true')
        expect(wrapper.find(latestSelector).exists()).toBe(false)
        if (arrow === '▾') {
          const history = wrapper.get(historySelector)
          expect(history.attributes('id')).toBe(row.attributes('aria-controls'))
          const entries = history.findAll(entrySelector)
          expect(entries.map(entry => entry.get('time').attributes('datetime'))).toEqual([
            reset(3).ended_at, reset(2).ended_at, reset(1).ended_at
          ])
          expect(entries[0].text()).toContain('3.0k req')
          expect(history.text()).not.toContain('13.6k req')
        }
        await row.trigger('click')
      }
      expect(requestBatch).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
    })

    it('用原始数字展示示例四项，位于 7d 后、plus_priority 和查询/重置前且无逐行请求', async () => {
      const usage = predictionUsage({ window_minutes: 10080 })
      usage.plus_priority = { utilization: 20, resets_at: currentEnd, remaining_seconds: 86400 }
      const wrapper = await mountPrediction(usage)
      const row = wrapper.get(rowSelector)
      expect(row.findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
        '13.6k req', '1.3B', 'A $1834.33', 'U $178.33'
      ])
      expect(wrapper.findAll(rowSelector)).toHaveLength(1)
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      expect(wrapper.find(historySelector).exists()).toBe(false)
      expect(row.attributes('data-source')).toBe('estimate')
      expect(row.attributes('title')).toContain('predictionEstimate')
      expect(row.findAll('[data-testid="prediction-tags"] > span')[2].attributes('title')).toContain('predictionAccountCost')
      expect(row.findAll('[data-testid="prediction-tags"] > span')[3].attributes('title')).toContain('predictionUserCost')
      expect(row.attributes('role')).toBeUndefined()
      expect(row.attributes('aria-expanded')).toBeUndefined()
      expect(row.element.previousElementSibling?.getAttribute('label')).toBe('7d')
      expect(row.element.nextElementSibling?.getAttribute('label')).toBe('admin.accounts.usageWindow.chatgptPlusPriority')
      const html = wrapper.html()
      expect(html.indexOf('seven-day-prediction')).toBeLessThan(html.indexOf('openai-usage-active-query-button'))
      expect(html.indexOf('seven-day-prediction')).toBeLessThan(html.indexOf('prediction-quota-reset'))
      expect(row.classes()).toContain('whitespace-nowrap')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('单一估算行与公共窗口统计、百分比和倒计时同时展示，不依赖后端预测', async () => {
      const wrapper = mountPredictionCell(makeAccount({ id: ++accountID, platform: 'openai' }), true, true)
      wrappers.push(wrapper)
      const usage = predictionUsage()
      await wrapper.setProps({ batchedUsage: usage })
      expect(wrapper.findAll(rowSelector)).toHaveLength(1)
      const bar = wrapper.findAllComponents(UsageProgressBar).find(bar => bar.props('label') === '7d')!
      expect(bar.props('windowStats')).toEqual(usage.seven_day!.window_stats)
      expect(bar.text()).toContain('408 req')
      expect(bar.text()).toContain('38.8M')
      expect(bar.text()).toContain('A $55.03')
      expect(bar.text()).toContain('U $5.35')
      expect(bar.text()).toContain('3%')
      expect(bar.text()).toContain('1d')
      expect(bar.findAll('[title="usage.accountBilled"]')).toHaveLength(1)
      expect(bar.findAll('div.gap-1\\.5 > span.rounded').map(badge => badge.text())).toEqual([
        '408 req', '38.8M', 'A $55.03', 'U $5.35'
      ])
      expect(bar.text()).not.toContain('admin.accounts.usageWindow.prediction')
      await wrapper.setProps({ batchedUsage: predictionUsage({ prediction: undefined }) })
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      await wrapper.setProps({ batchedUsage: predictionUsage({ prediction: undefined, window_stats: null }) })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(bar.props('windowStats')).toBeNull()
      expect(bar.text()).not.toContain('408 req')
      expect(bar.text()).not.toContain('A $55.03')
      expect(bar.text()).toContain('3%')
      expect(bar.text()).toContain('1d')
    })

    it.each([10080, 43200])('实际 %s 分钟窗口显示标签与前端容量估算', async minutes => {
      const usage = windowPredictionUsage(minutes)
      usage.five_hour = { utilization: 10, resets_at: currentEnd, remaining_seconds: 86400, window_minutes: 120 }
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find('usage-progress-bar-stub[label="2h"]').exists()).toBe(true)
      expect(wrapper.find(`usage-progress-bar-stub[label="${minutes / 1440}d"]`).exists()).toBe(true)
      expect(wrapper.get(rowSelector).text()).toContain('13.6k req')
      expect(wrapper.get(rowSelector).attributes('data-source')).toBe('estimate')
    })

    it('只有 5h 统计时保持短窗展示范围，不新增容量行', async () => {
      const usage = predictionUsage()
      usage.five_hour = { utilization: 20, resets_at: currentEnd, remaining_seconds: 86400, window_minutes: 300,
        window_stats: { requests: 20, tokens: 100, cost: 1, user_cost: 2 } }
      usage.seven_day = null
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find('usage-progress-bar-stub[label="5h"]').exists()).toBe(true)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it('缺失分钟元数据保留默认标签及既有预测行为', async () => {
      const usage = predictionUsage()
      usage.five_hour = { utilization: 10, resets_at: currentEnd, remaining_seconds: 86400 }
      const wrapper = await mountPrediction(usage)
      expect(wrapper.findAll('usage-progress-bar-stub').map(bar => bar.attributes('label'))).toEqual(['5h', '7d'])
      expect(wrapper.find(rowSelector).exists()).toBe(true)
    })

    it.each([
      { minutes: undefined, label: '7d' },
      { minutes: 0, label: '7d' },
      { minutes: 43200, label: '30d' }
    ])('Excel Free 的 $minutes 分钟元数据对应标签 $label', async ({ minutes, label }) => {
      const wrapper = await mountPrediction(predictionUsage({ window_minutes: minutes }), {
        parent_account_id: 15707,
        upstream_protocol: 'excel',
        credentials: { plan_type: 'free', chatgpt_plan_type: 'free' }
      })
      expect(wrapper.findAll('usage-progress-bar-stub').map(bar => bar.attributes('label'))).toEqual(['5h', label])
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('Excel Free 没有额度窗口时不生成周期标签', async () => {
      const wrapper = await mountPrediction({ updated_at: '', five_hour: null, seven_day: null }, {
        parent_account_id: 15707,
        upstream_protocol: 'excel',
        credentials: { plan_type: 'free', chatgpt_plan_type: 'free' }
      })
      expect(wrapper.findAll('usage-progress-bar-stub')).toHaveLength(0)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each([0, -1, 1.5, Number.NaN, Infinity, Number.MAX_SAFE_INTEGER, null, '43200'])('明确非法分钟 %s 时保留默认标签且不生成预测', async minutes => {
      const usage = predictionUsage({ window_minutes: minutes as number })
      usage.five_hour = { utilization: 10, resets_at: currentEnd, remaining_seconds: 86400, window_minutes: minutes as number }
      const wrapper = await mountPrediction(usage)
      const bars = wrapper.findAll('usage-progress-bar-stub')
      expect(bars.map(bar => bar.attributes('label'))).toEqual(['5h', '7d'])
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it.each([undefined, 0, null, -1])('短窗未知分钟 %s 显示5h，保持有效长窗预测', async minutes => {
      const usage = windowPredictionUsage(43200)
      usage.five_hour = { utilization: 10, resets_at: currentEnd, remaining_seconds: 86400, window_minutes: minutes as number }
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find('usage-progress-bar-stub[label="5h"]').exists()).toBe(true)
      expect(wrapper.find('usage-progress-bar-stub[label="30d"]').exists()).toBe(true)
      expect(wrapper.get(rowSelector).text()).toContain('13.6k req')
      expect(usage.five_hour.window_minutes).toBe(minutes)
    })

    it.each([90, 1440, 43200])('短窗口按实际分钟 %s 显示', async minutes => {
      const usage = predictionUsage()
      usage.five_hour = { utilization: 10, resets_at: currentEnd, remaining_seconds: 86400, window_minutes: minutes }
      const wrapper = await mountPrediction(usage)
      const label = minutes === 90 ? '90m' : `${minutes / 1440}d`
      expect(wrapper.find(`usage-progress-bar-stub[label="${label}"]`).exists()).toBe(true)
    })

    it('Anthropic 不采用 OpenAI 实际窗口标签或预测', async () => {
      const wrapper = await mountPrediction(windowPredictionUsage(43200), { platform: 'anthropic' })
      expect(wrapper.find('usage-progress-bar-stub[label="7d"]').exists()).toBe(true)
      expect(wrapper.find('usage-progress-bar-stub[label="30d"]').exists()).toBe(false)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it('当前估算只使用同窗口累计统计，不使用后端独立样本值', async () => {
      const usage = predictionUsage({ utilization: 60 })
      usage.seven_day!.prediction!.current_start = '2026-09-07T12:34:56Z'
      usage.seven_day!.prediction!.current = snapshot({ requests: 1000, cost: 100, user_cost: 10 })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).text()).toContain('680 req')
      expect(wrapper.get(rowSelector).text()).toContain('A $91.72')
      expect(wrapper.get(rowSelector).text()).toContain('U $8.92')
    })

    it('7d 与 30d 切换采用对应响应统计，拒绝窗口开始前的统计', async () => {
      const wrapper = await mountPrediction(windowPredictionUsage(10080))
      const stale = windowPredictionUsage(43200)
      stale.updated_at = '2026-08-01T12:34:56Z'
      await wrapper.setProps({ batchedUsage: stale })
      expect(wrapper.find('usage-progress-bar-stub[label="30d"]').exists()).toBe(true)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it('部分周期基线仍采用同窗口累计统计估算满额值', async () => {
      const usage = predictionUsage({ utilization: 60 })
      usage.seven_day!.prediction!.current_start = '2026-09-07T12:34:56Z'
      usage.seven_day!.prediction!.current = snapshot({ requests: 1000, cost: 100, user_cost: 10 })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).text()).toContain('680 req')
      expect(wrapper.get(rowSelector).text()).toContain('A $91.72')
      expect(wrapper.get(rowSelector).text()).toContain('U $8.92')
    })

    it('7d 与 30d 切换采用对应响应统计，拒绝窗口开始前的统计', async () => {
      const wrapper = await mountPrediction(windowPredictionUsage(10080))
      const stale = windowPredictionUsage(43200)
      stale.updated_at = '2026-08-01T12:34:56Z'
      await wrapper.setProps({ batchedUsage: stale })
      expect(wrapper.find('usage-progress-bar-stub[label="30d"]').exists()).toBe(true)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      await wrapper.setProps({ batchedUsage: windowPredictionUsage(43200) })
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      await wrapper.setProps({ batchedUsage: windowPredictionUsage(10080) })
      expect(wrapper.find('usage-progress-bar-stub[label="7d"]').exists()).toBe(true)
      expect(wrapper.find(rowSelector).exists()).toBe(true)
    })

    it('30d 截止时间分段计时，不溢出或提前隐藏，精确到期且卸载清理', async () => {
      const usage = windowPredictionUsage(43200)
      vi.setSystemTime(usage.seven_day!.prediction!.current_start)
      const wrapper = await mountPrediction(usage)
      const timerCount = vi.getTimerCount()
      const maxTimeout = 2 ** 31 - 1
      await vi.advanceTimersByTimeAsync(maxTimeout)
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      expect(vi.getTimerCount()).toBe(timerCount)
      await vi.advanceTimersByTimeAsync(30 * 86400000 - maxTimeout - 1)
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(1)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      await wrapper.setProps({ batchedUsage: { ...usage } })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
    })

    it('30d 分段期间窗口元数据刷新清理旧计时，账号切换和卸载不遗留计时', async () => {
      const usage = windowPredictionUsage(43200)
      vi.setSystemTime(usage.seven_day!.prediction!.current_start)
      const wrapper = await mountPrediction(usage)
      await vi.advanceTimersByTimeAsync(2 ** 31 - 1)
      const timerCount = vi.getTimerCount()
      await wrapper.setProps({ account: { ...wrapper.props('account'), extra: { codex_7d_window_minutes: 10080 } } })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(vi.getTimerCount()).toBeLessThan(timerCount)
      await wrapper.setProps({ batchedUsage: windowPredictionUsage(10080) })
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      await wrapper.setProps({ account: makeAccount({ id: ++accountID, platform: 'openai' }), batchedUsage: null })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
    })

    it.each([0, 0.3, 60, Number.NaN, 101])('仅百分比 %s 和后端样本，没有窗口统计不虚构容量', async utilization => {
      const usage = predictionUsage({ utilization, window_stats: null })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it('当前累计统计刷新仍为估算，重置后的历史直接读取后端实际值', async () => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 20,
        window_stats: { requests: 200, tokens: 0, cost: 0 } }))
      expect(wrapper.get(rowSelector).text()).toContain('1.0k req')
      const actual = snapshot({ kind: 'actual', used_percent: 100, requests: 980 })
      await wrapper.setProps({ batchedUsage: predictionUsage({ utilization: 100, window_stats: actual }) })
      expect(wrapper.get(rowSelector).text()).toContain('980 req')
      expect(wrapper.get(rowSelector).attributes('data-source')).toBe('estimate')
      const archived = predictionUsage({ utilization: 0, window_stats: null })
      archived.seven_day!.prediction!.current = null
      archived.seven_day!.prediction!.recent_resets = [reset(1, { snapshot: actual })]
      await wrapper.setProps({ batchedUsage: archived })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(wrapper.get(latestSelector).text()).toContain('980 req')
      expect(wrapper.get(latestSelector).element.tagName).toBe('DIV')
      expect(wrapper.find(historySelector).exists()).toBe(false)
    })

    it.each([0, 0.3, 60, Number.NaN, 101])('缺少累计统计时不采用独立快照生成预测，当前进度 %s', async utilization => {
      const usage = predictionUsage({ utilization, window_stats: null })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it('当前累计统计刷新仍为估算，重置后的历史直接读取后端实际值', async () => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 20,
        window_stats: { requests: 200, tokens: 0, cost: 0 } }))
      expect(wrapper.get(rowSelector).text()).toContain('1.0k req')
      const actual = snapshot({ kind: 'actual', used_percent: 100, requests: 980 })
      await wrapper.setProps({ batchedUsage: predictionUsage({ utilization: 100, window_stats: actual }) })
      expect(wrapper.get(rowSelector).text()).toContain('980 req')
      expect(wrapper.get(rowSelector).attributes('data-source')).toBe('estimate')
      const archived = predictionUsage({ utilization: 0, window_stats: null })
      archived.seven_day!.prediction!.current = null
      archived.seven_day!.prediction!.recent_resets = [reset(1, { used_percent: 100, snapshot: actual })]
      await wrapper.setProps({ batchedUsage: archived })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(wrapper.get(latestSelector).text()).toContain('980 req')
      expect(wrapper.get(latestSelector).get('time').attributes('datetime')).toBe(reset(1).ended_at)
      expect(wrapper.find(historySelector).exists()).toBe(false)
    })

    it('乱序三条历史默认显示最新完整行，展开仅旧两条，收起保留最新且不请求 API', async () => {
      const usage = predictionUsage({ utilization: 0, resets_at: null, window_stats: null })
      usage.seven_day!.prediction!.current = null
      usage.seven_day!.prediction!.recent_resets = [
        reset(1),
        reset(3, { window_minutes: 43200, used_percent: 55, snapshot: snapshot({ kind: 'actual',
          window_minutes: 43200, used_percent: 55, requests: 3000, tokens: 30000000, cost: 300, user_cost: 30 }) }),
        reset(2, { snapshot: snapshot({ kind: 'actual', requests: 2000 }) })
      ]
      const wrapper = await mountPrediction(usage)
      const requestBatch = wrapper.props('requestBatchedUsage') as ReturnType<typeof vi.fn>
      requestBatch.mockClear()
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      const row = wrapper.get(latestSelector)
      const latestTags = ['3.0k req', '30.0M', 'A $300.00', 'U $30.00']
      expect(row.get('[data-testid="prediction-tags"]').findAll('span').map(tag => tag.text())).toEqual(latestTags)
      expect(row.get('time').attributes('datetime')).toBe(reset(3).ended_at)
      expect(row.element.lastElementChild?.textContent).toBe('▸')
      expect(row.get('time').element.nextElementSibling).toBe(row.element.lastElementChild)
      expect(row.text()).not.toContain('predictionHistoryCount')
      expect(row.element.tagName).toBe('BUTTON')
      expect(row.attributes('type')).toBe('button')
      expect(row.attributes('aria-expanded')).toBe('false')
      expect(row.classes()).toEqual('flex flex-nowrap items-center gap-1.5 rounded whitespace-nowrap text-left text-[9px] text-gray-500 dark:text-gray-400'.split(' '))
      expect(wrapper.find(historySelector).exists()).toBe(false)
      expect(wrapper.findAll(entrySelector)).toHaveLength(0)
      expect(wrapper.findAll('[data-testid="prediction-history-status"]')).toHaveLength(1)
      await row.trigger('click')
      expect(row.attributes('aria-expanded')).toBe('true')
      const entries = wrapper.findAll(entrySelector)
      expect(entries).toHaveLength(2)
      expect(entries.map(entry => entry.get('time').attributes('datetime'))).toEqual([reset(2).ended_at, reset(1).ended_at])
      expect(entries[0].text()).toContain('2.0k req')
      expect(wrapper.get(historySelector).text()).not.toContain('3.0k req')
      expect(wrapper.findAll('[data-testid="prediction-history-status"]').filter(status =>
        status.attributes('datetime') === reset(3).ended_at
      )).toHaveLength(1)
      for (const entry of [row, ...entries]) {
        expect(entry.get('time').text()).toMatch(/^\d{2}\/\d{2}$/)
        if (entry === row) {
          expect(entry.get('time').element.nextElementSibling).toBe(entry.element.lastElementChild)
          expect(entry.element.lastElementChild?.textContent).toBe('▾')
          expect(entry.element.lastElementChild?.getAttribute('aria-hidden')).toBe('true')
        } else {
          expect(entry.element.lastElementChild).toBe(entry.get('time').element)
        }
        expect(entry.get('time').classes()).toContain('tabular-nums')
        expect(entry.text()).not.toMatch(/7d|30d|%|2026|\d{2}:\d{2}/)
      }
      expect(zhLocale.admin.accounts.usageWindow.predictionEstimateLabel).toBe('预估')
      expect(zhLocale.admin.accounts.usageWindow.predictionActualLabel).toBe('实际')
      expect(entries[1].text()).toContain('1.0k req')
      expect(entries[1].text()).toContain('A $100.00')
      expect(entries[1].text()).toContain('U $10.00')
      expect(entries[1].text()).not.toContain('predictionEstimateLabel')
      expect(entries[1].get('time').attributes('datetime')).toBe(reset().reset_time)
      expect(wrapper.get(historySelector).attributes('id')).toBe(row.attributes('aria-controls'))
      await row.trigger('click')
      expect(row.attributes('aria-expanded')).toBe('false')
      expect(wrapper.find(historySelector).exists()).toBe(false)
      expect(wrapper.findAll(entrySelector)).toHaveLength(0)
      expect(row.isVisible()).toBe(true)
      expect(row.get('[data-testid="prediction-tags"]').findAll('span').map(tag => tag.text())).toEqual(latestTags)
      expect(row.get('time').attributes('datetime')).toBe(reset(3).ended_at)
      expect(requestBatch).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
    })

    it.each([true, false])('手机端局部滚动展示历史，日期位于最右（当前预测：%s）', async hasCurrent => {
      setDesktopViewport(false)
      const usage = predictionUsage()
      if (!hasCurrent) usage.seven_day!.window_stats = null
      if (!hasCurrent) usage.seven_day!.prediction!.current = null
      usage.seven_day!.prediction!.recent_resets = [reset(1), reset(2)]
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(hasCurrent)
      expect(wrapper.find(latestSelector).exists()).toBe(!hasCurrent)
      const row = wrapper.get(hasCurrent ? rowSelector : latestSelector)
      expect(row.isVisible()).toBe(true)
      expect(row.text()).toContain(hasCurrent ? '13.6k req' : '1.0k req')
      expect(row.element.lastElementChild?.textContent).toBe('▸')
      if (!hasCurrent) expect(row.get('time').element.nextElementSibling).toBe(row.element.lastElementChild)
      await row.trigger('click')
      const history = wrapper.get(historySelector)
      expect(history.findAll(entrySelector)).toHaveLength(hasCurrent ? 2 : 1)
      expect(history.isVisible()).toBe(true)
      expect(history.text()).toContain('1.0k req')
      expect(history.text()).toContain('A $100.00')
      expect(history.get('time').text()).toMatch(/^\d{2}\/\d{2}$/)
      const common = row.element.parentElement!
      expect(history.element.parentElement).toBe(common)
      // jsdom 不做布局；检查局部滚动容器与右侧日期。
      expect([...common.classList]).toEqual(expect.arrayContaining([
        'max-w-[calc(100vw-3rem)]', 'overflow-x-auto', 'md:overflow-visible'
      ]))
      expect([...common.classList]).not.toContain('pl-10')
      expect(history.get('time').classes()).not.toContain('right-full')
      await row.trigger('click')
      expect(wrapper.find('[data-testid="seven-day-prediction-history"]').exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each([0, 1, 2, 3, 4, 10].flatMap(count => [true, false].map(hasCurrent => ({ count, hasCurrent }))))(
      '预测=$hasCurrent、历史=$count 时保持汇总自然行高和三行窗口吸附及主题键盘焦点', async ({ count, hasCurrent }) => {
        const usage = predictionUsage(hasCurrent ? {} : { utilization: 0, window_stats: null })
        usage.seven_day!.prediction!.recent_resets = Array.from({ length: count }, (_, index) => reset(index + 1))
        const wrapper = await mountPrediction(usage)
        expect(wrapper.find(rowSelector).exists()).toBe(hasCurrent)
        expect(wrapper.find(latestSelector).exists()).toBe(!hasCurrent && count > 0)
        if (!hasCurrent && count === 0) {
          expect(wrapper.find(historySelector).exists()).toBe(false)
          expect(wrapper.findAll(entrySelector)).toHaveLength(0)
          return
        }
        const summary = wrapper.get(hasCurrent ? rowSelector : latestSelector)
        const currentTags = summary.get('[data-testid="prediction-tags"]')
        const currentBadge = currentTags.get('span')
        // 汇总与历史保持相同的自然继承行高和徽标 padding。
        expect(summary.classes()).toEqual('flex flex-nowrap items-center gap-1.5 rounded whitespace-nowrap text-left text-[9px] text-gray-500 dark:text-gray-400'.split(' '))
        expect(currentBadge.classes()).toEqual(expect.arrayContaining(['px-1.5', 'py-0.5']))
        for (const element of [summary, currentTags, currentBadge]) {
          expect(element.classes().some(name => /^(leading-|h-|min-h-|py-)/.test(name) && name !== 'py-0.5')).toBe(false)
        }
        if (!hasCurrent) expect(summary.get('time').attributes('datetime')).toBe(reset(count).ended_at)
        expect(wrapper.find(historySelector).exists()).toBe(false)
        await summary.trigger('click')
        if (count === 0 || (!hasCurrent && count === 1)) {
          expect(summary.element.tagName).toBe('DIV')
          expect(summary.attributes('aria-expanded')).toBeUndefined()
          expect(summary.attributes('aria-controls')).toBeUndefined()
          expect(summary.find('[aria-hidden]').exists()).toBe(false)
          if (!hasCurrent) expect(summary.element.lastElementChild?.tagName).toBe('TIME')
          expect(wrapper.find(historySelector).exists()).toBe(false)
          expect(wrapper.findAll(entrySelector)).toHaveLength(0)
          return
        }
        expect(summary.element.tagName).toBe('BUTTON')
        expect(summary.attributes('aria-expanded')).toBe('true')
        expect(summary.element.lastElementChild?.textContent).toBe('▾')
        const history = wrapper.get(historySelector)
        expect(history.attributes('role')).toBe('region')
        expect(history.attributes('tabindex')).toBe('0')
        expect(history.attributes('aria-label')).toBe('admin.accounts.usageWindow.predictionHistory')
        // jsdom 不执行滚动布局；三行继承行高 + 每行徽标上下 padding + 两个间距。
        expect(history.classes()).toEqual(expect.arrayContaining([
          'max-h-[calc(3lh+1.25rem)]', 'space-y-1', 'overflow-y-auto', 'snap-y', 'snap-mandatory',
          'focus:outline-none', 'focus-visible:outline', 'focus-visible:outline-2',
          'focus-visible:-outline-offset-2', 'focus-visible:outline-primary-500'
        ]))
        expect(history.classes().some(name => /^(leading-|h-|min-h-|py-)/.test(name))).toBe(false)
        const entries = history.findAll(entrySelector)
        expect(entries).toHaveLength(hasCurrent ? count : count - 1)
        expect(entries.map(entry => entry.get('time').attributes('datetime'))).toEqual(
          Array.from({ length: hasCurrent ? count : count - 1 }, (_, index) => reset(count - index - (hasCurrent ? 0 : 1)).ended_at)
        )
        entries.forEach(entry => {
          expect(entry.classes()).toEqual(expect.arrayContaining(['snap-start', 'snap-always']))
          const tags = entry.get('[data-testid="prediction-tags"]')
          expect(tags.classes()).toEqual(currentTags.classes())
          tags.findAll('span').forEach(tag => expect(tag.classes()).toEqual(currentBadge.classes()))
          for (const element of [entry, entry.get('time')]) {
            expect(element.classes().some(name => /^(leading-|h-|min-h-)/.test(name))).toBe(false)
          }
          expect(entry.get('time').classes()).toEqual(expect.arrayContaining(['px-1.5', 'py-0.5']))
          expect(entry.element.lastElementChild?.tagName).toBe('TIME')
        })
      }
    )

    it('当前与历史共享自然宽度统计标签及金额格式，日期表达满额状态', async () => {
      const usage = predictionUsage()
      usage.seven_day!.window_stats = { requests: 408, tokens: 38800000, cost: 1.5, user_cost: 1.95 }
      usage.seven_day!.prediction!.current = snapshot({ cost: 50, user_cost: 65 })
      usage.seven_day!.prediction!.recent_resets = [reset(1, { used_percent: 100, max_used_percent: 100, snapshot: snapshot({ kind: 'actual', used_percent: 100, cost: 50, user_cost: 65 }) }), reset(2, { snapshot: snapshot({ kind: 'actual', user_cost: undefined }) })]
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      await wrapper.get(rowSelector).trigger('click')
      const current = wrapper.get(`${rowSelector} [data-testid="prediction-tags"]`)
      expect(current.findAll('span').map(tag => tag.text())).toEqual(['13.6k req', '1.3B', 'A $50.00', 'U $65.00'])
      const entries = wrapper.findAll(entrySelector)
      expect(entries).toHaveLength(2)
      expect(entries[1].get('[data-testid="prediction-tags"]').findAll('span').map(tag => tag.text())).toEqual(['13.6k req', '1.3B', 'A $50.00', 'U $65.00'])
      expect(entries[0].get('[data-testid="prediction-tags"]').findAll('span')).toHaveLength(3)
      expect(entries[0].get('time').classes()).toEqual(expect.arrayContaining(['text-gray-500', 'dark:text-gray-400']))
      const actual = entries[1].get('[data-testid="prediction-history-status"]')
      expect(actual.text()).toMatch(/^\d{2}\/\d{2}$/)
      expect(actual.classes()).toEqual(expect.arrayContaining(['text-emerald-600', 'dark:text-emerald-400']))
      await wrapper.setProps({ batchedUsage: { ...usage, seven_day: { ...usage.seven_day!, utilization: 0, window_stats: null } } })
      const latest = wrapper.get(latestSelector)
      expect(latest.get('[data-testid="prediction-tags"]').findAll('span')).toHaveLength(3)
      expect(latest.get('time').classes()).toEqual(expect.arrayContaining(['text-gray-500', 'dark:text-gray-400']))
      expect(wrapper.findAll(entrySelector)).toHaveLength(1)
      expect(wrapper.get(entrySelector).get('time').classes()).toEqual(expect.arrayContaining(['text-emerald-600', 'dark:text-emerald-400']))
    })

    it('最近十个合法周期按时间降序保留缺失和无效快照，无历史仍保留操作入口', async () => {
      const usage = predictionUsage()
      usage.seven_day!.window_stats = null
      usage.seven_day!.prediction!.current = null
      usage.seven_day!.prediction!.recent_resets = [
        reset(1), reset(12),
        ...Array.from({ length: 10 }, (_, i) => reset(i + 2, { snapshot: i % 2 ? null : snapshot({ cost: Number.NaN }) }))
      ]
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      const latest = wrapper.get(latestSelector)
      expect(latest.get('time').attributes('datetime')).toBe(reset(12).ended_at)
      expect(latest.text()).toContain('1.0k req')
      expect(wrapper.find(historySelector).exists()).toBe(false)
      await latest.trigger('click')
      const older = wrapper.findAll(entrySelector)
      expect(older).toHaveLength(9)
      expect(older.every(entry => entry.text().includes('predictionStatsUnavailable'))).toBe(true)
      const entries = [latest, ...older]
      expect(entries).toHaveLength(10)
      expect(entries.map(entry => entry.get('time').attributes('datetime'))).toEqual(Array.from({ length: 10 }, (_, i) => reset(12 - i).ended_at))
      // 日期徽标让缺失统计的行也保持自然行高 + 0.25rem padding。
      expect(wrapper.get('[data-testid="seven-day-prediction-history"]').classes()).toEqual(expect.arrayContaining(['max-h-[calc(3lh+1.25rem)]', 'space-y-1', 'overflow-y-auto', 'w-max', 'min-w-full']))
      entries.forEach(entry => {
        expect(entry.classes().some(name => /^(leading-|h-|min-h-)/.test(name))).toBe(false)
        expect(entry.get('time').classes()).toContain('py-0.5')
      })
      const empty = predictionUsage()
      empty.seven_day!.window_stats = null
      empty.seven_day!.prediction!.current = null
      await wrapper.setProps({ batchedUsage: empty })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      expect(wrapper.find('[data-testid="seven-day-prediction-history"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="openai-usage-active-query-button"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="prediction-quota-reset"]').exists()).toBe(true)
    })

    it.each([true, false])('刷新保留正确入口及展开历史，账号切换复位（当前预测：%s）', async hasCurrent => {
      const usage = predictionUsage(hasCurrent ? {} : { utilization: 0, window_stats: null })
      usage.seven_day!.prediction!.recent_resets = [reset(1), reset(2)]
      const wrapper = await mountPrediction(usage)
      const summarySelector = hasCurrent ? rowSelector : latestSelector
      await wrapper.get(summarySelector).trigger('click')
      const refreshed = predictionUsage(hasCurrent ? {} : { utilization: 0, window_stats: null })
      if (hasCurrent) refreshed.seven_day!.window_stats!.requests = 60
      refreshed.seven_day!.prediction!.current = hasCurrent ? snapshot({ requests: 2000 }) : null
      refreshed.seven_day!.prediction!.recent_resets = [reset(1), reset(2)]
      await wrapper.setProps({ batchedUsageLoading: true })
      expect(wrapper.get(summarySelector).attributes('aria-expanded')).toBe('true')
      expect(wrapper.get(entrySelector).text()).toContain('1.0k req')
      await wrapper.setProps({ batchedUsage: refreshed, batchedUsageLoading: false })
      expect(wrapper.find(rowSelector).exists()).toBe(hasCurrent)
      expect(wrapper.find(latestSelector).exists()).toBe(!hasCurrent)
      expect(wrapper.get(summarySelector).attributes('aria-expanded')).toBe('true')
      expect(wrapper.get(summarySelector).text()).toContain(hasCurrent ? '2.0k req' : '1.0k req')
      expect(wrapper.findAll(entrySelector)).toHaveLength(hasCurrent ? 2 : 1)
      expect(wrapper.get(entrySelector).text()).toContain('1.0k req')
      const latest = hasCurrent ? wrapper.get(entrySelector) : wrapper.get(latestSelector)
      expect(latest.get('time').attributes('datetime')).toBe(reset(2).ended_at)
      await wrapper.setProps({ account: makeAccount({ id: ++accountID, platform: 'openai' }), batchedUsage: null })
      await wrapper.setProps({ batchedUsage: refreshed })
      expect(wrapper.get(summarySelector).attributes('aria-expanded')).toBe('false')
      expect(wrapper.get(summarySelector).text()).toContain(hasCurrent ? '2.0k req' : '1.0k req')
      expect(wrapper.find(historySelector).exists()).toBe(false)
    })

    it('预测到期改用最新历史入口，恢复后展开全部历史并保持本地状态', async () => {
      const usage = predictionUsage()
      usage.seven_day!.prediction!.recent_resets = [reset(1), reset(2)]
      const wrapper = await mountPrediction(usage)
      const requestBatch = wrapper.props('requestBatchedUsage') as ReturnType<typeof vi.fn>
      requestBatch.mockClear()
      await wrapper.get(rowSelector).trigger('click')
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      expect(wrapper.findAll(entrySelector)).toHaveLength(2)
      await vi.advanceTimersByTimeAsync(86400000)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(wrapper.text()).not.toContain('13.6k req')
      const latest = wrapper.get(latestSelector)
      expect(latest.text()).toContain('1.0k req')
      expect(latest.get('time').attributes('datetime')).toBe(reset(2).ended_at)
      expect(latest.attributes('aria-expanded')).toBe('true')
      expect(latest.element.lastElementChild?.textContent).toBe('▾')
      expect(wrapper.findAll(entrySelector)).toHaveLength(1)
      expect(wrapper.get(entrySelector).text()).toContain('1.0k req')
      expect(wrapper.get(entrySelector).get('time').attributes('datetime')).toBe(reset(1).ended_at)
      const restored = predictionUsage({ resets_at: '2026-09-11T12:34:56Z' })
      restored.updated_at = currentEnd
      restored.seven_day!.prediction!.recent_resets = usage.seven_day!.prediction!.recent_resets
      await wrapper.setProps({ batchedUsage: restored })
      expect(wrapper.find(latestSelector).exists()).toBe(false)
      expect(wrapper.get(rowSelector).text()).toContain('13.6k req')
      expect(wrapper.get(rowSelector).attributes('aria-expanded')).toBe('true')
      expect(wrapper.get(rowSelector).element.lastElementChild?.textContent).toBe('▾')
      expect(wrapper.findAll(entrySelector).map(entry => entry.get('time').attributes('datetime'))).toEqual([reset(2).ended_at, reset(1).ended_at])
      expect(requestBatch).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
    })

    it.each([undefined, null, -1, Number.NaN, Infinity, '408', Number.MAX_SAFE_INTEGER + 1])(
      '无效请求/token %s 不阻止独立有效金额展示', async invalid => {
        const usage = predictionUsage({ utilization: 20,
          window_stats: { requests: invalid as number, tokens: invalid as number, cost: 2, user_cost: 0 } })
        const wrapper = await mountPrediction(usage)
        expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
          'A $10.00', 'U $0.00'
        ])
      }
    )

    it.each([undefined, null, -1, Number.NaN, Infinity, '2'])('无效金额 %s 不影响有效请求或补零', async invalid => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 20,
        window_stats: { requests: 1, tokens: 0, cost: invalid as number, user_cost: invalid as number, standard_cost: 999 } }))
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual(['5 req', '0'])
    })

    it.each([{}, { requests: -1, tokens: Number.NaN, cost: Infinity }, { cost: Number.MAX_VALUE }])('没有可用指标时隐藏容量 %#', async stats => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 20,
        window_stats: stats as UsageProgress['window_stats'] }))
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it('低于 1% 的有效比例仍估算，金额独立且不回填用户成本', async () => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 0.5,
        window_stats: { cost: 2, standard_cost: 999 } as UsageProgress['window_stats'] }))
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual(['A $400.00'])
    })

    it('只有有效用户成本也独立显示估算', async () => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 20,
        window_stats: { user_cost: 1 } as UsageProgress['window_stats'] }))
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual(['U $5.00'])
    })

    it.each([
      { requests: 0, tokens: 0, cost: 0, user_cost: 1 },
      { requests: Number.MAX_SAFE_INTEGER + 1 },
      { tokens: Number.MAX_SAFE_INTEGER + 1 },
      { sample_start: 'invalid' },
      { sample_end: currentStart },
      { window_minutes: 0 },
      { kind: 'unknown' },
      { kind: 'actual', used_percent: 60 },
      { requests: -1, tokens: 1, cost: 1 },
      { requests: 1, tokens: -1, cost: 1 },
      { requests: 1, tokens: 1, cost: -1 },
      { requests: Number.NaN, tokens: 1, cost: 1 },
      { requests: 1, tokens: Infinity, cost: 1 },
      { requests: 1, tokens: 1, cost: Number.NaN },
      { requests: 1, tokens: 1, cost: undefined },
      { requests: '408', tokens: 1, cost: 1 }
    ])('独立快照异常不覆盖有效同窗口累计统计 %#', async stats => {
      const usage = predictionUsage()
      usage.seven_day!.prediction!.current = snapshot(stats as Partial<QuotaPredictionSnapshot>)
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
        '13.6k req', '1.3B', 'A $1834.33', 'U $178.33'
      ])
      expect(wrapper.get(rowSelector).attributes('data-source')).toBe('estimate')
    })

    it('低于 1% 的有效比例仍估算，金额独立且不回填用户成本', async () => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 0.5,
        window_stats: { cost: 2, standard_cost: 999 } as UsageProgress['window_stats'] }))
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual(['A $400.00'])
    })

    it('只有有效用户成本也独立显示估算', async () => {
      const wrapper = await mountPrediction(predictionUsage({ utilization: 20,
        window_stats: { user_cost: 1 } as UsageProgress['window_stats'] }))
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual(['U $5.00'])
    })

    it.each([undefined, null, -1, Number.NaN, Infinity])('无效 U %s 仅隐藏 U Tag', async userCost => {
      const usage = predictionUsage()
      usage.seven_day!.window_stats!.user_cost = userCost as number
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).findAll('[data-testid="prediction-tags"] > span')).toHaveLength(3)
      expect(wrapper.get(rowSelector).text()).toContain('A $1834.33')
    })

    it('有效请求的零费用快照正常展示', async () => {
      const usage = predictionUsage()
      usage.seven_day!.utilization = 100
      usage.seven_day!.window_stats = { requests: 1, tokens: 0, cost: 0, user_cost: 0 }
      usage.seven_day!.prediction!.current = snapshot({ requests: 1, tokens: 0, cost: 0, user_cost: 0 })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).text()).toContain('1 req')
      expect(wrapper.get(rowSelector).text()).toContain('A $0.00')
      expect(wrapper.get(rowSelector).text()).toContain('U $0.00')
    })

    it('有效零 U 保留，不从 A 或 standard_cost 推导', async () => {
      const usage = predictionUsage()
      usage.seven_day!.window_stats!.user_cost = 0
      usage.seven_day!.window_stats!.standard_cost = 999
      usage.seven_day!.prediction!.current!.user_cost = 0
      usage.seven_day!.prediction!.current!.standard_cost = 999
      const wrapper = await mountPrediction(usage)
      expect(wrapper.get(rowSelector).text()).toContain('U $0.00')
    })

    it.each(['expired', 'future', 'invalid', 'missing-reset', 'stale-stats'])(
      '当前窗口异常 %s 时隐藏', async scenario => {
        const usage = predictionUsage({ prediction: undefined })
        const progress = usage.seven_day!
        if (scenario === 'expired') vi.setSystemTime(currentEnd)
        if (scenario === 'future') vi.setSystemTime('2026-09-02T12:34:56Z')
        if (scenario === 'invalid') progress.resets_at = 'invalid'
        if (scenario === 'missing-reset') progress.resets_at = null
        if (scenario === 'stale-stats') usage.updated_at = '2026-09-02T12:34:56Z'
        const wrapper = await mountPrediction(usage)
        expect(wrapper.find(rowSelector).exists()).toBe(false)
      }
    )

    it('接受相同瞬间的非零时区边界，包含当前周期起点', async () => {
      vi.setSystemTime(currentStart)
      const usage = predictionUsage({ resets_at: '2026-09-10T20:34:56+08:00' })
      const wrapper = await mountPrediction(usage)
      expect(wrapper.find(rowSelector).exists()).toBe(true)
    })

    it('到期精确隐藏，重放缓存不会恢复预测且无网络轮询', async () => {
      const usage = predictionUsage()
      const wrapper = await mountPrediction(usage)
      await vi.advanceTimersByTimeAsync(86400000 - 1)
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(1)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      await wrapper.setProps({ batchedUsage: { ...usage } })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('账号切换清理旧预测和到期计时，新边界替换旧计时，卸载清理计时', async () => {
      const wrapper = await mountPrediction()
      const timersWithPrediction = vi.getTimerCount()
      await wrapper.setProps({ account: makeAccount({ id: ++accountID, platform: 'openai' }), batchedUsage: null })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(vi.getTimerCount()).toBeLessThan(timersWithPrediction)
      const usage = predictionUsage()
      usage.seven_day!.prediction!.current_start = '2026-09-04T12:34:56Z'
      usage.seven_day!.prediction!.current_end = '2026-09-11T12:34:56Z'
      usage.seven_day!.resets_at = '2026-09-11T12:34:56Z'
      await wrapper.setProps({ batchedUsage: usage })
      await vi.advanceTimersByTimeAsync(86400000)
      expect(wrapper.find(rowSelector).exists()).toBe(true)
      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
    })

    it('暂停账号后编辑仍关联同一用量且不触发自动请求', async () => {
      const wrapper = await mountPrediction()
      const requestBatch = wrapper.props('requestBatchedUsage') as ReturnType<typeof vi.fn>
      requestBatch.mockClear()
      await wrapper.setProps({ account: { ...wrapper.props('account'), status: 'inactive', updated_at: '2026-09-09T12:35:56Z' } })
      await wrapper.setProps({ account: { ...wrapper.props('account'), name: '编辑', updated_at: '2026-09-09T12:36:56Z' } })
      expect(wrapper.get(rowSelector).text()).toContain('13.6k req')
      expect(requestBatch).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each([
      { codex_7d_used_percent: 0 },
      { codex_7d_reset_at: '2026-09-11T12:34:56Z' },
      { codex_7d_window_minutes: 43200 }
    ])('用量窗口更新后编辑不能重新绑定失效快照 %#', async extra => {
      const wrapper = await mountPrediction(predictionUsage({ window_minutes: 10080 }))
      const account = wrapper.props('account')
      const requestBatch = wrapper.props('requestBatchedUsage') as ReturnType<typeof vi.fn>
      requestBatch.mockClear()
      await wrapper.setProps({ account: { ...account, extra } })
      expect(requestBatch).toHaveBeenCalledWith(wrapper.props('account'), { force: false, bypassCache: true })
      await wrapper.setProps({ account: { ...wrapper.props('account'), name: '编辑', updated_at: '2026-09-09T12:35:56Z' } })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(wrapper.find('usage-progress-bar-stub[label="7d"]').exists()).toBe(true)
      await wrapper.setProps({ batchedUsageLoading: true })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      const fresh = predictionUsage({ utilization: 0, window_minutes: 10080 })
      delete fresh.seven_day!.prediction
      await wrapper.setProps({ batchedUsage: fresh, batchedUsageLoading: false })
      expect(wrapper.find(rowSelector).exists()).toBe(false)
      expect(wrapper.find('usage-progress-bar-stub[label="7d"]').exists()).toBe(true)
    })

    it('主动查询沿用 active+force 请求更新预测，不新增独立预测请求', async () => {
      const fresh = predictionUsage()
      fresh.seven_day!.window_stats!.requests = 204
      fresh.seven_day!.prediction!.current = snapshot({ requests: 6800 })
      getUsage.mockResolvedValueOnce(predictionUsage()).mockResolvedValueOnce(fresh)
      const wrapper = mountPredictionCell(makeAccount({ id: ++accountID, platform: 'openai' }))
      wrappers.push(wrapper)
      await flushPromises()
      expect(wrapper.get(rowSelector).text()).toContain('13.6k req')
      await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
      await flushPromises()
      expect(wrapper.get(rowSelector).text()).toContain('6.8k req')
      expect(getUsage).toHaveBeenCalledTimes(2)
      expect(getUsage).toHaveBeenLastCalledWith(accountID, 'active', { force: true })
    })

    it('新刷新响应覆盖预测，较旧异步响应不得恢复旧预测', async () => {
      const oldRequest = createDeferred<AccountUsageInfo>()
      const newRequest = createDeferred<AccountUsageInfo>()
      getUsage.mockReturnValueOnce(oldRequest.promise).mockReturnValueOnce(newRequest.promise)
      const wrapper = mountPredictionCell(makeAccount({ id: ++accountID, platform: 'openai' }))
      wrappers.push(wrapper)
      await flushPromises()
      void (wrapper.vm.$.setupState as { loadActiveUsage: () => Promise<void> }).loadActiveUsage()
      await flushPromises()
      const newer = predictionUsage()
      newer.seven_day!.window_stats!.requests = 204
      newer.seven_day!.prediction!.current = snapshot({ requests: 6800 })
      newRequest.resolve(newer)
      await flushPromises()
      expect(wrapper.get(rowSelector).text()).toContain('6.8k req')
      oldRequest.resolve(predictionUsage())
      await flushPromises()
      expect(wrapper.get(rowSelector).text()).toContain('6.8k req')
      expect(getUsage).toHaveBeenCalledTimes(2)
    })

    it('切换账号后旧逐行响应不得恢复预测', async () => {
      const oldRequest = createDeferred<AccountUsageInfo>()
      getUsage.mockReturnValueOnce(oldRequest.promise).mockResolvedValueOnce({})
      const wrapper = mountPredictionCell(makeAccount({ id: ++accountID, platform: 'openai' }))
      wrappers.push(wrapper)
      await flushPromises()
      await wrapper.setProps({ account: makeAccount({ id: ++accountID, platform: 'openai' }) })
      await flushPromises()
      oldRequest.resolve(predictionUsage())
      await flushPromises()
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })

    it.each([
      { platform: 'anthropic', type: 'oauth' },
      { platform: 'openai', type: 'web' },
      { platform: 'openai', type: 'apikey' }
    ] as Partial<Account>[])('非目标账号不展示预测 %#', async account => {
      const wrapper = await mountPrediction(predictionUsage(), account)
      expect(wrapper.find(rowSelector).exists()).toBe(false)
    })
  })

  it('原样展示为 0 的 user_cost，不回退到其他成本字段', async () => {
    getUsage.mockResolvedValue({})
    const wrapper = mountUsageCell(makeAccount({
      platform: 'gemini',
      type: 'service_account'
    }))

    await wrapper.setProps({
      todayStats: {
        requests: 3,
        tokens: 1200,
        cost: 12.34,
        standard_cost: 56.78,
        user_cost: 0
      }
    })

    const userCost = wrapper.get('[title="usage.userBilled"]')
    expect(userCost.text()).toContain('U $0.00')
    expect(userCost.text()).not.toContain('12.34')
    expect(userCost.text()).not.toContain('56.78')
  })

  it.each([
    { label: 'active + schedulable', id: 7001, status: 'active', schedulable: true, expectedCalls: 1 },
    { label: 'active + schedulable omitted', id: 7002, status: 'active', schedulable: undefined, expectedCalls: 1 },
    { label: 'error', id: 7003, status: 'error', schedulable: true, expectedCalls: 1 },
    { label: 'inactive', id: 7004, status: 'inactive', schedulable: true, expectedCalls: 1 },
    { label: 'paused', id: 7005, status: 'active', schedulable: false, expectedCalls: 1 }
  ])('$label 账号挂载时允许读取用量（异常账号由后端限定只读缓存）', async ({ id, status, schedulable, expectedCalls }) => {
    getUsage.mockResolvedValue({})

    mountUsageCell(makeAccount({
      id,
      status: status as Account['status'],
      schedulable
    }))
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(expectedCalls)
    if (expectedCalls > 0) {
      expect(getUsage).toHaveBeenCalledWith(id)
    }
  })

  it.each([
    { id: 7011, status: 'active', schedulable: false },
    { id: 7012, status: 'error', schedulable: true }
  ])('账号 $id 优先使用有效前端缓存', async ({ id, status, schedulable }) => {
    const usage = makeOpenAIUsage(42)
    getUsage.mockResolvedValue(usage)
    const initial = mountUsageCell(makeAccount({ id, platform: 'openai' }))
    await flushPromises()
    initial.unmount()
    getUsage.mockClear()

    const wrapper = mountUsageCell(makeAccount({ id, platform: 'openai', status: status as Account['status'], schedulable }))
    await flushPromises()
    expect(getUsage).not.toHaveBeenCalled()
    expect((wrapper.vm.$.setupState as { usageInfo: unknown }).usageInfo).toEqual(usage)
    wrapper.unmount()
  })

  it('首次业务失败保留降级用量且不修改响应，异常账号重试及重挂载不命中失败缓存', async () => {
    const response = Object.freeze({ ...makeOpenAIUsage(42), error: 'temporary failure' })
    const account = makeAccount({ id: 7093, platform: 'openai' })
    getUsage.mockResolvedValueOnce(response).mockResolvedValueOnce(makeOpenAIUsage(61))
    const initial = mountUsageCell(account)
    await flushPromises()
    expect(initial.text()).toContain('temporary failure')
    expect((initial.vm.$.setupState as { usageInfo: unknown }).usageInfo).toEqual(response)
    await initial.setProps({ account: { ...account, status: 'error' } })
    await flushPromises()
    getUsage.mockClear()
    await (initial.vm.$.setupState as { loadActiveUsage: () => Promise<void> }).loadActiveUsage()
    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(account.id, 'active', { force: true })
    initial.unmount()

    // A successful cache-only retry remains reusable after remount.
    getUsage.mockClear()
    const remounted = mountUsageCell({ ...account, status: 'error' })
    await flushPromises()
    expect(getUsage).not.toHaveBeenCalled()
    remounted.unmount()
  })

  it('首次业务失败后重挂载会重新读取后端缓存而不是复用失败响应', async () => {
    const account = makeAccount({ id: 7094, platform: 'openai' })
    getUsage.mockResolvedValueOnce({ ...makeOpenAIUsage(42), error: 'temporary failure' }).mockResolvedValue({})
    const initial = mountUsageCell(account)
    await flushPromises()
    initial.unmount()
    getUsage.mockClear()
    const remounted = mountUsageCell({ ...account, status: 'error' })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(account.id)
    expect(remounted.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    remounted.unmount()
  })

  it('共享缓存最多保留500个账号并淘汰最早写入项', async () => {
    getUsage.mockResolvedValue(makeOpenAIUsage(42))
    for (let id = 10000; id <= 10500; id++) {
      const wrapper = mountUsageCell(makeAccount({ id, platform: 'openai' }))
      await flushPromises()
      wrapper.unmount()
    }
    getUsage.mockClear()
    const recent = mountUsageCell(makeAccount({ id: 10500, platform: 'openai' }))
    await flushPromises()
    expect(getUsage).not.toHaveBeenCalled()
    recent.unmount()
    const evicted = mountUsageCell(makeAccount({ id: 10000, platform: 'openai' }))
    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(10000)
    evicted.unmount()
  }, 60000)

  it('共享缓存按账号隔离且在五分钟边界过期', async () => {
    const usage = makeOpenAIUsage(42)
    getUsage.mockResolvedValueOnce(usage).mockResolvedValue({})
    const account = makeAccount({ id: 7091, platform: 'openai' })
    const initial = mountUsageCell(account)
    await flushPromises()
    initial.unmount()
    getUsage.mockClear()

    const other = mountUsageCell(makeAccount({ id: 7092, platform: 'openai', status: 'error' }))
    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(7092)
    expect(other.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    other.unmount()
    getUsage.mockClear()

    cacheClock += 5 * 60 * 1000 - 1
    const valid = mountUsageCell({ ...account, status: 'error' })
    await flushPromises()
    expect(getUsage).not.toHaveBeenCalled()
    expect((valid.vm.$.setupState as { usageInfo: unknown }).usageInfo).toEqual(usage)
    valid.unmount()

    cacheClock += 1
    const expired = mountUsageCell({ ...account, status: 'error' })
    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(7091)
    expect(expired.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    expired.unmount()
  })

  it.each([false, true])('异常账号缓存未命中显示占位符 -（桌面=%s）', async (desktop) => {
    setDesktopViewport(desktop)
    getUsage.mockResolvedValue({ five_hour: null, updated_at: '2026-05-09T00:00:00Z' })
    const wrapper = mountUsageCell(makeAccount({ id: desktop ? 7014 : 7015, status: 'error' }))
    await flushPromises()
    expect(wrapper.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    wrapper.unmount()
  })

  it.each([false, true].flatMap(batched => ['80', null].map(balance => ({ batched, balance }))))('OAuth same-second usage refresh shares its credits observation ($batched, $balance)', async ({ batched, balance }) => {
    const credits = (balance: string) => ({ balance, has_credits: true, unlimited: false })
    const account = makeAccount({ id: batched ? 9732 : 9731, platform: 'openai', type: 'oauth', status: 'active', extra: { codex_credits_snapshot: { fetched_at: 1, credits: credits('100') } } })
    const initial = { five_hour: null, seven_day: null, seven_day_sonnet: null, updated_at: null }
    const refreshed = { ...initial, openai_credits_snapshot: { fetched_at: 2, observed_at_unix_nano: '2000000002', credits: balance === null ? null : credits(balance) } }
    getUsage.mockResolvedValue(initial)
    const requestBatchedUsage = batched ? vi.fn() : null
    const wrapper = mount(AccountUsageCell, {
      props: { account, requestBatchedUsage, ...(batched ? { batchedUsage: initial } : {}) },
      global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
    })
    await flushPromises()
    expect(wrapper.get('[data-testid="openai-credits-toggle"]').text()).toContain('100')
    refreshOpenAIQuota.mockResolvedValue({ fetched_at: 2, observed_at_unix_nano: '2000000001', credits: credits('100'), cache_persisted: true })
    await wrapper.get('[data-testid="quota-query"]').trigger('click')
    await flushPromises()
    getUsage.mockClear()
    getUsage.mockResolvedValue(refreshed)
    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()
    if (batched) {
      expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
      await wrapper.setProps({ batchedUsage: refreshed })
      expect(getUsage).not.toHaveBeenCalled()
    } else {
      expect(getUsage).toHaveBeenCalledTimes(1)
    }
    if (balance === '80') expect(wrapper.get('[data-testid="openai-credits-toggle"]').text()).toContain('80')
    else expect(wrapper.find('[data-testid="openai-credits-toggle"]').exists()).toBe(false)
    expect(refreshOpenAIQuota).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it.each([false, true])('OpenAI OAuth 空缓存保留查询、次数和重置操作（批量=%s）', async (batched) => {
    const account = makeAccount({ id: 7301, platform: 'openai', type: 'oauth', status: 'error' })
    const emptyUsage = {
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      updated_at: '2026-05-09T00:00:00Z',
      source: 'passive' as const
    }
    const requestBatchedUsage = batched ? vi.fn() : null
    getUsage.mockResolvedValue(emptyUsage)
    refreshOpenAIQuota.mockResolvedValue({ rate_limit_reset_credits: { available_count: 1 } })
    resetOpenAIQuota.mockResolvedValue({ cache_refreshed: false })
    const wrapper = mount(AccountUsageCell, {
      props: { account, requestBatchedUsage, ...(batched ? { batchedUsage: emptyUsage } : {}) },
      global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    expect(wrapper.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="openai-quota-reset-cell"]')).toHaveLength(1)
    const query = wrapper.get('[data-testid="openai-usage-active-query-button"]')
    expect(query.attributes('disabled')).toBeUndefined()
    getUsage.mockClear()
    requestBatchedUsage?.mockClear()
    await query.trigger('click')
    await flushPromises()
    if (batched) {
      expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
    }
    // 非 active 账号继续复用已有缓存；批量模式继续由父级委托后端。
    expect(getUsage).not.toHaveBeenCalled()

    const quotaCell = wrapper.get('[data-testid="openai-quota-reset-cell"]')
    expect(quotaCell.findAll('[data-testid="quota-query"]')).toHaveLength(1)
    expect(quotaCell.findAll('[data-testid="quota-reset"]')).toHaveLength(1)
    const quotaQuery = quotaCell.get('[data-testid="quota-query"]')
    const quotaReset = quotaCell.get('[data-testid="quota-reset"]')
    expect(quotaReset.attributes('disabled')).toBeDefined()
    await quotaQuery.trigger('click')
    await flushPromises()
    expect(refreshOpenAIQuota).toHaveBeenCalledWith(account.id)
    expect(quotaReset.attributes('disabled')).toBeUndefined()
    await quotaReset.trigger('click')
    const confirm = wrapper.getComponent({ name: 'ConfirmDialog' })
    expect(confirm.props('show')).toBe(true)
    confirm.vm.$emit('confirm')
    await flushPromises()
    expect(resetOpenAIQuota).toHaveBeenCalledWith(account.id)
    wrapper.unmount()
  })

  it('Web 空缓存保留单个查询入口', async () => {
    const type = 'web'
    getUsage.mockResolvedValue({ five_hour: null })
    const wrapper = mountUsageCell(makeAccount({ id: 7303, platform: 'openai', type, status: 'error' }))
    await flushPromises()
    expect(wrapper.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    expect(wrapper.findAll('[data-testid="openai-usage-active-query-button"]')).toHaveLength(1)
    expect(wrapper.findComponent({ name: 'OpenAIQuotaResetCell' }).exists()).toBe(true)
    expect(wrapper.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(0)
    wrapper.unmount()
  })

  it('OpenAI OAuth 异常账号有缓存时保留真实窗口及单行操作', async () => {
    getUsage.mockResolvedValue(makeOpenAIUsage())
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ id: 7304, platform: 'openai', type: 'oauth', status: 'error' }) },
      global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="usage-cache-empty"]').exists()).toBe(false)
    const bars = wrapper.findAllComponents({ name: 'UsageProgressBar' })
    expect(bars).toHaveLength(2)
    expect(bars[0].props('utilization')).toBe(18)
    expect(bars[1].props('utilization')).toBe(36)
    expect(wrapper.findAll('[data-testid="openai-usage-active-query-button"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="openai-quota-reset-cell"]')).toHaveLength(1)
    wrapper.unmount()
  })

  it('OpenAI OAuth 影子账号空缓存仍遵守重置限制', async () => {
    getUsage.mockResolvedValue({ five_hour: null })
    refreshOpenAIQuota.mockResolvedValue({ rate_limit_reset_credits: { available_count: 1 } })
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ id: 7305, parent_account_id: 7304, platform: 'openai', type: 'oauth', status: 'error' }) },
      global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
    })
    await flushPromises()
    const buttons = wrapper.get('[data-testid="openai-quota-reset-cell"]').findAll('button')
    await buttons[1].trigger('click')
    await flushPromises()
    expect(buttons[2].attributes('disabled')).toBeDefined()
    expect(resetOpenAIQuota).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['anthropic', 'antigravity', 'grok'] as const)('%s 空缓存保留平台原有操作范围', async (platform) => {
    getUsage.mockResolvedValue({ five_hour: null })
    const wrapper = mountUsageCell(makeAccount({ id: 7302, platform, status: 'inactive' }))
    await flushPromises()
    expect(wrapper.get('[data-testid="usage-cache-empty"]').text()).toBe('-')
    expect(wrapper.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(0)
    expect(wrapper.findComponent({ name: 'OpenAIQuotaResetCell' }).exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'GrokQuotaProbeCell' }).exists()).toBe(platform === 'grok')
    expect(wrapper.findAll('button')).toHaveLength(0)
    wrapper.unmount()
  })

  it('异常账号前端缓存未命中时展示后端返回的缓存', async () => {
    const usage = makeOpenAIUsage(63)
    getUsage.mockResolvedValue(usage)
    const wrapper = mountUsageCell(makeAccount({ id: 7013, platform: 'openai', status: 'error' }))
    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(7013)
    expect((wrapper.vm.$.setupState as { usageInfo: unknown }).usageInfo).toEqual(usage)
    wrapper.unmount()
  })

  it('桌面端 Anthropic 账号恢复资格后自动 passive 加载', async () => {
    getUsage.mockResolvedValue({})
    const account = makeAccount({
      id: 7101,
      platform: 'anthropic',
      type: 'oauth',
      status: 'error'
    })
    const wrapper = mountUsageCell(account)

    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    getUsage.mockClear()

    await wrapper.setProps({
      account: makeAccount({
        ...account,
        status: 'active',
        updated_at: '2026-03-15T00:01:00Z'
      })
    })
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(1)
    expect(getUsage).toHaveBeenCalledWith(7101, 'passive')
  })

  it('移动端异常账号只读取缓存且不注册上游查询的可见性加载', async () => {
    setDesktopViewport(false)
    const intersectionObserver = vi.fn().mockImplementation(() => ({
      observe: vi.fn(),
      disconnect: vi.fn(),
      unobserve: vi.fn(),
      takeRecords: vi.fn(() => [])
    }))
    vi.stubGlobal('IntersectionObserver', intersectionObserver)
    getUsage.mockResolvedValue({})

    mountUsageCell(makeAccount({ id: 7201, status: 'error' }))
    await flushPromises()

    expect(intersectionObserver).not.toHaveBeenCalled()
    expect(getUsage).toHaveBeenCalledWith(7201)
  })

  it('移动端资格变化会清 pending，且旧 observer 回调不会污染恢复后的新 observer', async () => {
    setDesktopViewport(false)
    const observers: Array<{
      callback: IntersectionObserverCallback
      disconnect: ReturnType<typeof vi.fn>
      instance: IntersectionObserver
    }> = []
    const intersectionObserver = vi.fn().mockImplementation((callback: IntersectionObserverCallback) => {
      const disconnect = vi.fn()
      const instance = {
        observe: vi.fn(),
        disconnect,
        unobserve: vi.fn(),
        takeRecords: vi.fn(() => [])
      } as unknown as IntersectionObserver
      observers.push({ callback, disconnect, instance })
      return instance
    })
    vi.stubGlobal('IntersectionObserver', intersectionObserver)
    getUsage.mockResolvedValue({})
    const account = makeAccount({
      id: 7301,
      platform: 'anthropic',
      type: 'setup-token'
    })
    const wrapper = mountUsageCell(account)

    await flushPromises()
    expect(observers).toHaveLength(1)
    expect((wrapper.vm.$.setupState as { pendingAutoLoad: boolean }).pendingAutoLoad).toBe(true)
    expect(getUsage).not.toHaveBeenCalled()

    await wrapper.setProps({
      account: makeAccount({
        ...account,
        status: 'error',
        updated_at: '2026-03-15T00:01:00Z'
      })
    })
    await flushPromises()

    expect(observers[0].disconnect).toHaveBeenCalledTimes(1)
    expect((wrapper.vm.$.setupState as { pendingAutoLoad: boolean }).pendingAutoLoad).toBe(false)

    await wrapper.setProps({
      account: makeAccount({
        ...account,
        status: 'active',
        updated_at: '2026-03-15T00:02:00Z'
      })
    })
    await flushPromises()

    expect(observers).toHaveLength(2)
    expect((wrapper.vm.$.setupState as { pendingAutoLoad: boolean }).pendingAutoLoad).toBe(true)

    observers[0].callback(
      [{ isIntersecting: true } as IntersectionObserverEntry],
      observers[0].instance
    )
    await flushPromises()

    expect(getUsage).not.toHaveBeenCalled()
    expect((wrapper.vm.$.setupState as { pendingAutoLoad: boolean }).pendingAutoLoad).toBe(true)
    expect(observers[1].disconnect).not.toHaveBeenCalled()

    observers[1].callback(
      [{ isIntersecting: true } as IntersectionObserverEntry],
      observers[1].instance
    )
    await flushPromises()

    expect((wrapper.vm.$.setupState as { pendingAutoLoad: boolean }).pendingAutoLoad).toBe(false)
    expect(observers[1].disconnect).toHaveBeenCalledTimes(1)
    expect(getUsage).toHaveBeenCalledTimes(1)
    expect(getUsage).toHaveBeenCalledWith(7301, 'passive')
  })

  it('manual refresh requests the Excel row ID and rejects its older response', async () => {
    const account = makeAccount({ id: 98401, platform: 'openai', parent_account_id: 98400, upstream_protocol: 'excel' })
    const old = createDeferred<AccountUsageInfo>()
    getUsage.mockReturnValueOnce(old.promise).mockResolvedValueOnce(makeOpenAIUsage(35, 45))
    const wrapper = mountUsageCell(account)
    try {
      await flushPromises()
      await wrapper.setProps({ manualRefreshToken: 1 })
      await flushPromises()
      expect(getUsage.mock.calls).toEqual([[account.id], [account.id]])
      old.resolve(makeOpenAIUsage(99, 99))
      await flushPromises()
      expect((wrapper.vm.$.setupState as { usageInfo: AccountUsageInfo }).usageInfo.five_hour?.utilization).toBe(35)
    } finally { wrapper.unmount() }
    const remount = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(2)
    expect((remount.vm.$.setupState as { usageInfo: AccountUsageInfo }).usageInfo.five_hour?.utilization).toBe(35)
    remount.unmount()
  })

  it('coalesces active Excel queries and keeps their result over older ordinary responses', async () => {
    const account = makeAccount({ id: 98411, platform: 'openai', parent_account_id: 98410, upstream_protocol: 'excel' })
    const ordinary = createDeferred<AccountUsageInfo>()
    const forced = createDeferred<AccountUsageInfo>()
    getUsage.mockReturnValueOnce(ordinary.promise).mockReturnValueOnce(forced.promise)
    const wrapper = mountUsageCell(account)
    try {
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(1)
      const state = wrapper.vm.$.setupState as { loadActiveUsage: () => Promise<void>; usageInfo: AccountUsageInfo }
      const active = state.loadActiveUsage()
      void state.loadActiveUsage()
      await flushPromises()
      expect(getUsage.mock.calls).toEqual([[account.id], [account.id, 'active', { force: true }]])
      forced.resolve(makeOpenAIUsage(22, 44))
      await active
      ordinary.resolve(makeOpenAIUsage(90, 90))
      await flushPromises()
      expect(state.usageInfo.five_hour?.utilization).toBe(22)
      expect(wrapper.emitted('account-updated')).toBeUndefined()
    } finally { wrapper.unmount() }
  })

  it('restricted Excel reads by its row ID and missing snapshots stay unknown', async () => {
    const account = makeAccount({ id: 98421, platform: 'openai', status: 'error', parent_account_id: 98420, upstream_protocol: 'excel', extra: { openai_oauth_codex_5h_used_percent: 0 } })
    getUsage.mockResolvedValue({ updated_at: '', five_hour: null })
    const wrapper = mountUsageCell(account)
    try {
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(0)
      await wrapper.setProps({ manualRefreshToken: 1 })
      await flushPromises()
      expect(getUsage.mock.calls).toEqual([[account.id]])
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(0)
    } finally { wrapper.unmount() }
  })

  it.each([true, false])('首次挂载复用成功缓存，非 batch 刷新和 key 变化不强制，失败仍保留缓存，桌面=%s', async desktop => {
    setDesktopViewport(desktop)
    vi.stubGlobal('IntersectionObserver', undefined)
    const account = makeAccount({ id: 97401, platform: 'openai', type: 'oauth' })
    getUsage.mockResolvedValue(makeOpenAIUsage())
    const first = mountUsageCell(account)
    await flushPromises()
    first.unmount()
    const wrapper = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ manualRefreshToken: 1 })
    await flushPromises()
    expect(getUsage.mock.calls).toEqual([[account.id], [account.id]])
    getUsage.mockRejectedValueOnce(new Error('snapshot unavailable'))
    const updatedAccount = { ...account, updated_at: '2026-03-16T00:00:00Z' }
    await wrapper.setProps({ account: updatedAccount })
    await flushPromises()
    expect(getUsage.mock.calls).toEqual([[account.id], [account.id], [account.id]])
    expect(wrapper.findAll('usage-progress-bar-stub')).toHaveLength(2)
    expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('snapshot unavailable')
    wrapper.unmount()
    const remount = mountUsageCell(account)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(3)
    expect(remount.findAll('usage-progress-bar-stub')).toHaveLength(2)
    remount.unmount()

    const replacement = makeOpenAIUsage(42, 4200, 64, 6400)
    getUsage.mockResolvedValueOnce(replacement)
    const updatedRemount = mountUsageCell(updatedAccount)
    await flushPromises()
    expect(getUsage.mock.calls).toEqual([[account.id], [account.id], [account.id], [account.id]])
    expect((updatedRemount.vm.$.setupState as { usageInfo: AccountUsageInfo }).usageInfo).toEqual(replacement)
    updatedRemount.unmount()
    const cachedRemount = mountUsageCell(updatedAccount)
    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(4)
    expect((cachedRemount.vm.$.setupState as { usageInfo: AccountUsageInfo }).usageInfo).toEqual(replacement)
    cachedRemount.unmount()
  })

  it('批量管理下手动刷新强刷，key 变化和恢复资格仅跳过前端缓存', async () => {
    const account = makeAccount({ id: 97402, platform: 'openai', type: 'oauth' })
    const requestBatch = vi.fn()
    const wrapper = mountUsageCell(account, 0, requestBatch)
    await flushPromises()
    expect(requestBatch).toHaveBeenLastCalledWith(account, undefined)
    requestBatch.mockClear()
    await wrapper.setProps({ manualRefreshToken: 1 })
    expect(requestBatch).toHaveBeenLastCalledWith(account, { force: true })
    const updated = { ...account, updated_at: '2026-03-16T00:00:00Z' }
    await wrapper.setProps({ account: updated })
    expect(requestBatch).toHaveBeenLastCalledWith(updated, { force: false, bypassCache: true })
    await wrapper.setProps({ account: { ...updated, status: 'error' } })
    requestBatch.mockClear()
    await wrapper.setProps({ account: updated })
    expect(requestBatch.mock.calls).toEqual([[updated, { force: false, bypassCache: true }]])
    wrapper.unmount()
  })

  it.each([
    { label: 'active', id: 97403, status: 'active', schedulable: true, force: true },
    { label: 'paused', id: 97404, status: 'active', schedulable: false, force: true },
    { label: 'error', id: 97405, status: 'error', schedulable: true, force: false },
    { label: 'inactive', id: 97406, status: 'inactive', schedulable: true, force: false },
  ])('batch manualRefreshToken respects $label account eligibility', async ({ id, status, schedulable, force }) => {
    const account = makeAccount({ id, platform: 'openai', status: status as Account['status'], schedulable })
    const requestBatch = vi.fn()
    const wrapper = mountUsageCell(account, 0, requestBatch)
    try {
      await flushPromises()
      expect(requestBatch).toHaveBeenCalledWith(account, undefined)
      requestBatch.mockClear()

      await wrapper.setProps({ manualRefreshToken: 1 })
      await flushPromises()

      expect(requestBatch.mock.calls).toEqual(force ? [[account, { force: true }]] : [])
      expect(getUsage).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })

  it.each([false, true])('Codex renders missing 5h beside 7d and preserves real window data, Excel=%s', async excel => {
    const account = makeAccount({ id: excel ? 98802 : 98801, platform: 'openai', ...(excel ? { parent_account_id: 98800, upstream_protocol: 'excel' } : {}) })
    const usage = makeOpenAIUsage(0)
    const missing = { ...usage, five_hour: null }
    const original = JSON.stringify(missing)
    const wrapper = mount(AccountUsageCell, {
      props: { account, requestBatchedUsage: vi.fn(), batchedUsage: missing },
      global: { stubs: { OpenAIQuotaResetCell: true, AccountQuotaInfo: true } }
    })
    try {
      await flushPromises()
      const fiveHour = () => wrapper.findAllComponents(UsageProgressBar).find(bar => bar.props('label') === '5h')!
      const expectIdle = () => {
        expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label'))).toEqual(['5h', '7d'])
        expect(fiveHour().props('utilization')).toBe(0)
        expect(fiveHour().props('showNowWhenIdle')).toBe(true)
        expect(fiveHour().props('resetsAt')).toBeUndefined()
        expect(fiveHour().props('windowStats')).toBeUndefined()
        expect(fiveHour().get('[data-testid="usage-progress-percentage"]').text()).toBe('0%')
        expect(fiveHour().get('[data-testid="usage-progress-reset"]').text()).toBe('现在')
        expect(fiveHour().props('showEmptyStats')).toBe(false)
        expect(fiveHour().findAll('[class~="gap-1.5"] > span')).toHaveLength(0)
      }
      expectIdle()
      expect(JSON.stringify(missing)).toBe(original)
      const expectUnknown = (bar: ReturnType<typeof fiveHour>) => {
        expect(bar.get('[data-testid="usage-progress-percentage"]').text()).toBe('—')
        expect(bar.find('[data-testid="usage-progress-reset"]').exists()).toBe(false)
      }
      const unknownWeek = { ...usage.seven_day, utilization: 0, utilization_unknown: true, resets_at: null }
      await wrapper.setProps({ batchedUsage: { ...missing, seven_day: unknownWeek } })
      wrapper.findAllComponents(UsageProgressBar).forEach(expectUnknown)
      const statsOnly = { utilization: 0, utilization_unknown: true, resets_at: null, remaining_seconds: 0, window_stats: usage.five_hour.window_stats }
      await wrapper.setProps({ batchedUsage: { ...usage, five_hour: statsOnly } })
      expectUnknown(fiveHour())
      expect(fiveHour().text()).toContain('9 req')
      await wrapper.setProps({ batchedUsage: usage })
      expect(fiveHour().props('utilization')).toBe(0)
      expect(fiveHour().text()).toContain('0%')
      expect(fiveHour().props('resetsAt')).toBe(usage.five_hour.resets_at)
      expect(fiveHour().props('windowStats')).toEqual(usage.five_hour.window_stats)
      expect(fiveHour().text()).toContain('9 req')
      expect(fiveHour().text()).not.toContain('现在')
      await wrapper.setProps({ batchedUsage: makeOpenAIUsage(42) })
      expect(fiveHour().text()).toContain('42%')
      for (const windowStats of [undefined, null, { requests: 0, tokens: 0, cost: 0, user_cost: 0 }]) {
        const emptyStatsUsage = { ...usage, five_hour: { ...usage.five_hour, window_stats: windowStats }, seven_day: { ...usage.seven_day, window_stats: windowStats } }
        const originalStats = JSON.stringify(emptyStatsUsage)
        await wrapper.setProps({ batchedUsage: emptyStatsUsage })
        for (const bar of wrapper.findAllComponents(UsageProgressBar)) {
          const showStats = windowStats != null
          expect(bar.props('showEmptyStats')).toBe(showStats)
          expect(bar.findAll('[class~="gap-1.5"] > span').map(badge => badge.text())).toEqual(
            showStats ? ['0 req', '0', 'A $0.00', 'U $0.00'] : []
          )
        }
        expect(JSON.stringify(emptyStatsUsage)).toBe(originalStats)
      }
      for (const key of ['five_hour', 'seven_day'] as const) {
        for (const windowStats of [null, { requests: 0, tokens: 0, cost: 0, user_cost: 0 }]) {
          await wrapper.setProps({ batchedUsage: {
            ...usage,
            [key]: { ...usage[key], window_minutes: 7200, window_stats: windowStats }
          } })
          const fiveDay = wrapper.findAllComponents(UsageProgressBar).find(bar => bar.props('label') === '5d')!
          expect(fiveDay).toBeDefined()
          expect(fiveDay.props('showEmptyStats')).toBe(windowStats != null)
          expect(fiveDay.findAll('[class~="gap-1.5"] > span').map(badge => badge.text())).toEqual(
            windowStats ? ['0 req', '0', 'A $0.00', 'U $0.00'] : []
          )
          expect(fiveDay.get('[data-testid="usage-progress-label"]').text()).toBe('5d')
        }
      }
      await wrapper.setProps({ batchedUsage: { ...usage, five_hour: undefined } })
      expectIdle()
      await wrapper.setProps({ batchedUsage: { updated_at: '', five_hour: null, seven_day: null } })
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(0)
    } finally { wrapper.unmount() }
  })

  it.each([undefined, 'spark'] as const)('Spark retains its own window display, dimension=%s', async quota_dimension => {
    const account = makeAccount({ id: quota_dimension ? 98804 : 98803, platform: 'openai', parent_account_id: 98800, upstream_protocol: 'default', quota_dimension })
    const usage = makeOpenAIUsage(0)
    const wrapper = mountUsageCell(account, 0, vi.fn())
    try {
      await wrapper.setProps({ batchedUsage: { ...usage, five_hour: null } })
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label'))).toEqual(['7d'])
      await wrapper.setProps({ batchedUsage: usage })
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('utilization'))).toEqual([0, 36])
    } finally { wrapper.unmount() }
  })

  it('零利用率保留默认窗口标签，缺失5h显示空闲窗口', async () => {
    const usage: AccountUsageInfo = makeOpenAIUsage(0, 0, 0, 0)
    delete usage.five_hour!.window_minutes
    usage.seven_day!.window_minutes = 0
    getUsage.mockResolvedValue(usage)
    const wrapper = mountUsageCell(makeAccount({ id: 97403, platform: 'openai' }))
    await flushPromises()
    expect(wrapper.findAll('usage-progress-bar-stub').map(bar => bar.attributes('label'))).toEqual(['5h', '7d'])
    expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('utilization'))).toEqual([0, 0])
    getUsage.mockResolvedValue({ ...usage, five_hour: null })
    await wrapper.setProps({ manualRefreshToken: 1 })
    await flushPromises()
    expect(wrapper.findAll('usage-progress-bar-stub').map(bar => bar.attributes('label'))).toEqual(['5h', '7d'])
    expect(wrapper.findAllComponents(UsageProgressBar)[0]!.props()).toMatchObject({ utilization: 0, showNowWhenIdle: true })
    wrapper.unmount()
  })

  it('OpenAI key watcher 受门控，恢复资格且 key 变化时只自动加载一次', async () => {
    getUsage.mockResolvedValue({})
    const account = makeAccount({
      id: 7401,
      platform: 'openai',
      type: 'oauth',
      status: 'error',
      extra: {}
    })
    const wrapper = mountUsageCell(account)

    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    getUsage.mockClear()

    await wrapper.setProps({
      account: makeAccount({
        ...account,
        updated_at: '2026-03-15T00:01:00Z'
      })
    })
    await flushPromises()
    expect(getUsage).not.toHaveBeenCalled()

    await wrapper.setProps({
      account: makeAccount({
        ...account,
        status: 'active',
        updated_at: '2026-03-15T00:02:00Z'
      })
    })
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(1)
    expect(getUsage).toHaveBeenCalledWith(7401)
  })

  it.each([
    { label: 'error', id: 7501, status: 'error', schedulable: true, refreshCalls: 0 },
    { label: 'paused', id: 7502, status: 'active', schedulable: false, refreshCalls: 1 }
  ])('manualRefreshToken 为 $label 账号遵守缓存与获取规则', async ({ id, status, schedulable, refreshCalls }) => {
    getUsage.mockResolvedValue({})
    const wrapper = mountUsageCell(makeAccount({
      id,
      status: status as Account['status'],
      schedulable
    }))

    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    getUsage.mockClear()

    await wrapper.setProps({ manualRefreshToken: 1 })
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(refreshCalls)
  })

  it.each([
    { label: 'active + schedulable', id: 7551, status: 'active', schedulable: true, expectedCalls: 1 },
    { label: 'error', id: 7552, status: 'error', schedulable: true, expectedCalls: 1 },
    { label: 'disabled', id: 7553, status: 'inactive', schedulable: true, expectedCalls: 1 },
    { label: 'schedulable=false', id: 7554, status: 'active', schedulable: false, expectedCalls: 1 }
  ])('父级 batch 自动请求：$label', async ({ id, status, schedulable, expectedCalls }) => {
    const requestBatchedUsage = vi.fn()
    const account = makeAccount({
      id,
      platform: 'openai',
      type: 'web',
      status: status as Account['status'],
      schedulable,
      extra: {}
    })

    mountUsageCell(account, 0, requestBatchedUsage)
    await flushPromises()

    expect(requestBatchedUsage).toHaveBeenCalledTimes(expectedCalls)
    if (expectedCalls > 0) {
      expect(requestBatchedUsage).toHaveBeenCalledWith(account, undefined)
    }
  })

  it('异常账号手动查询仍优先使用已有缓存', async () => {
    getUsage.mockResolvedValue({})
    const wrapper = mountUsageCell(makeAccount({
      id: 7601,
      platform: 'openai',
      type: 'oauth',
      status: 'error',
      schedulable: false,
      extra: {}
    }))

    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)
    getUsage.mockClear()

    const setupState = wrapper.vm.$.setupState as {
      loadActiveUsage: () => Promise<void>
    }
    await setupState.loadActiveUsage()

    expect(getUsage).not.toHaveBeenCalled()
  })

  it.each(['oauth', 'setup-token'] as const)('keeps usage independent of historical ticket fields for OpenAI %s accounts', async (type) => {
    getUsage.mockResolvedValue({})
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: type === 'oauth' ? 9701 : 9702,
          platform: 'openai',
          type,
          codex_turn_tickets: [
            { model: 'gpt-6-astra', ready: true, remaining_seconds: 2520, blocked: false },
            { model: 'gpt-5.6-sol', ready: false, remaining_seconds: 0, blocked: true },
            { model: 'custom-model', ready: false, remaining_seconds: 0, blocked: false },
          ],
        }),
      },
      global: { stubs: {
        OpenAIQuotaResetCell: { template: '<div data-test="quota-reset" />' },
        UsageProgressBar: true,
        AccountQuotaInfo: true,
      } },
    })
    await flushPromises()
    expect(wrapper.text()).not.toContain('42m00s')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.codexTurnTicketPaused')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.codexTurnTicketMissing')
    if (type === 'setup-token') {
      expect(getUsage).not.toHaveBeenCalled()
      expect(wrapper.find('[data-test="quota-reset"]').exists()).toBe(false)
    }
    await wrapper.setProps({ account: { ...wrapper.props('account'), codex_turn_tickets: [] } })
    expect(wrapper.text()).not.toContain('codexTurnTicket')
    expect(wrapper.text()).not.toContain('42m00s')
    wrapper.unmount()
  })

  it('父级 batch force=true 对异常账号仍委托后端只读缓存', async () => {
    const requestBatchedUsage = vi.fn()
    const account = makeAccount({
      id: 7600,
      platform: 'openai',
      type: 'web',
      status: 'error',
      schedulable: false,
      extra: {}
    })
    const wrapper = mountUsageCell(account, 0, requestBatchedUsage)

    await flushPromises()
    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
    requestBatchedUsage.mockClear()

    const setupState = wrapper.vm.$.setupState as {
      loadActiveUsage: () => Promise<void>
    }
    await setupState.loadActiveUsage()

    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
    expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
    expect(getUsage).not.toHaveBeenCalled()
  })

  describe('OpenAI OAuth usage-query actions', () => {
    const genericHttpError = 'Request failed with status code 502'
    const querySelector = '[data-testid="openai-usage-active-query-button"]'
    const retrySelector = '[data-testid="account-usage-retry-button"]'

    it.each(['single', 'degraded', 'batch', 'batch-degraded'] as const)('%s failure keeps one query action and clears after a successful retry', async source => {
      const batched = source.startsWith('batch')
      const account = makeAccount({ id: 9820, platform: 'openai', type: 'oauth' })
      const requestBatchedUsage = batched ? vi.fn() : null
      const degradedUsage = { updated_at: '', error: genericHttpError }
      if (source === 'degraded') getUsage.mockResolvedValueOnce(degradedUsage)
      else getUsage.mockRejectedValueOnce({ status: 502, message: genericHttpError })
      const wrapper = mount(AccountUsageCell, {
        props: {
          account,
          requestBatchedUsage,
          batchedUsage: source === 'batch-degraded' ? degradedUsage : null,
          batchedUsageError: source === 'batch' ? genericHttpError : null,
        },
        global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
      })
      await flushPromises()

      expect(wrapper.text()).toContain(genericHttpError)
      expect(wrapper.findAll(querySelector)).toHaveLength(1)
      expect(wrapper.find(retrySelector).exists()).toBe(false)
      const footer = wrapper.get('[data-testid="openai-quota-reset-cell"]')
      expect(footer.findAll('button').map(button => button.attributes('data-testid'))).toEqual([
        'openai-usage-active-query-button', 'quota-query', 'quota-reset', 'referral-open'
      ])
      expect(wrapper.get(querySelector).attributes('disabled')).toBeUndefined()

      getUsage.mockReset()
      requestBatchedUsage?.mockClear()
      const pending = createDeferred<AccountUsageInfo>()
      getUsage.mockReturnValueOnce(pending.promise)
      requestBatchedUsage?.mockImplementation(() => {
        void wrapper.setProps({ batchedUsageLoading: true })
      })
      const query = wrapper.get(querySelector)
      await query.trigger('click')
      await flushPromises()
      expect(query.attributes('disabled')).toBeDefined()
      expect(query.get('svg').classes()).toContain('animate-spin')
      await query.trigger('click')
      if (batched) {
        expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
        expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
        expect(getUsage).not.toHaveBeenCalled()
        await wrapper.setProps({ batchedUsage: makeOpenAIUsage(), batchedUsageError: null, batchedUsageLoading: false })
      } else {
        expect(getUsage).toHaveBeenCalledTimes(1)
        expect(getUsage).toHaveBeenCalledWith(account.id, 'active', { force: true })
        pending.resolve(makeOpenAIUsage())
      }
      await flushPromises()
      expect(wrapper.text()).not.toContain(genericHttpError)
      expect(wrapper.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
      expect(wrapper.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(2)
      expect(wrapper.get(querySelector).attributes('disabled')).toBeUndefined()
      expect(wrapper.get(querySelector).get('svg').classes()).not.toContain('animate-spin')
      expect(wrapper.find(retrySelector).exists()).toBe(false)
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it.each([false, true])('retains the last usage snapshot after an HTTP 502 refresh failure (batched=%s)', async batched => {
      const account = makeAccount({ id: 9821, platform: 'openai', type: 'oauth' })
      const snapshot = makeOpenAIUsage(18, 900, 36)
      const original = JSON.stringify(snapshot)
      const requestBatchedUsage = batched ? vi.fn() : null
      getUsage.mockResolvedValueOnce(snapshot)
      const wrapper = mount(AccountUsageCell, {
        props: { account, requestBatchedUsage, batchedUsage: batched ? snapshot : null },
        global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
      })
      await flushPromises()
      getUsage.mockRejectedValueOnce({ response: { status: 502 }, message: genericHttpError })
      requestBatchedUsage?.mockClear()
      requestBatchedUsage?.mockImplementation(() => {
        void wrapper.setProps({ batchedUsageLoading: true })
      })
      await wrapper.get(querySelector).trigger('click')
      await flushPromises()
      if (batched) {
        await wrapper.setProps({ batchedUsage: null, batchedUsageError: genericHttpError, batchedUsageLoading: false })
        await flushPromises()
        expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
        expect(getUsage).not.toHaveBeenCalled()
      }
      const feedback = wrapper.get('[data-testid="account-usage-refresh-error"]')
      expect(feedback.text()).toBe(genericHttpError)
      expect(feedback.attributes('title')).toBe(genericHttpError)
      const bars = wrapper.findAllComponents({ name: 'UsageProgressBar' })
      expect(bars).toHaveLength(2)
      expect(bars[0].props('utilization')).toBe(18)
      expect(bars[1].props('utilization')).toBe(36)
      expect(JSON.stringify(snapshot)).toBe(original)
      expect(wrapper.findAll(querySelector)).toHaveLength(1)
      expect(wrapper.get(querySelector).attributes('disabled')).toBeUndefined()
      expect(wrapper.find(retrySelector).exists()).toBe(false)
      wrapper.unmount()
    })

    it.each([
      { platform: 'openai', type: 'setup-token' },
      { platform: 'anthropic', type: 'oauth' },
      { platform: 'anthropic', type: 'setup-token' },
      { platform: 'antigravity', type: 'oauth' },
      { platform: 'gemini', type: 'oauth' },
    ] as const)('keeps a retry action for $platform $type without the OAuth query row', async identity => {
      const wrapper = mount(AccountUsageCell, {
        props: {
          account: makeAccount({ id: 9822, ...identity }),
          requestBatchedUsage: vi.fn(),
          batchedUsageError: genericHttpError,
        },
        global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
      })
      await flushPromises()
      expect(wrapper.find(querySelector).exists()).toBe(false)
      expect(wrapper.findAll(retrySelector)).toHaveLength(1)
      expect(wrapper.get(retrySelector).attributes('disabled')).toBeUndefined()
      expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe(genericHttpError)
      expect(getUsage).not.toHaveBeenCalled()
      wrapper.unmount()
    })
  })

  it('Web 无用量时展示父级错误并允许重试', async () => {
    const type = 'web'
    const requestBatchedUsage = vi.fn()
    const wrapper = mountUsageCell(makeAccount({ id: 8761, platform: 'openai', type, extra: {} }), 0, requestBatchedUsage)
    await flushPromises()
    await wrapper.setProps({ batchedUsage: null, batchedUsageError: 'upstream unavailable', batchedUsageLoading: false })
    expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('upstream unavailable')
    const button = wrapper.get('[data-testid="openai-usage-active-query-button"]')
    expect(button.attributes('disabled')).toBeUndefined()
    requestBatchedUsage.mockClear()
    await button.trigger('click')
    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('单账号 HTTP 失败显示可见错误并允许再次查询', async () => {
    getUsage.mockRejectedValueOnce({ message: 'upstream unavailable' })
    const wrapper = mountUsageCell(makeAccount({ id: 8763, platform: 'openai', type: 'web', extra: {} }))
    await flushPromises()
    expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('upstream unavailable')
    getUsage.mockResolvedValueOnce(makeOpenAIUsage())
    const button = wrapper.get('[data-testid="openai-usage-active-query-button"]')
    expect(button.attributes('disabled')).toBeUndefined()
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('OpenAI Web 主动查询通过父级 batch callback 强制刷新当前账号', async () => {
    const requestBatchedUsage = vi.fn()
    const account = makeAccount({
      id: 7602,
      platform: 'openai',
      type: 'web',
      extra: {}
    })
    const wrapper = mountUsageCell(account, 0, requestBatchedUsage)

    await flushPromises()
    requestBatchedUsage.mockClear()

    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()

    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
    expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
    expect(getUsage).not.toHaveBeenCalled()
  })

  it.each([
    { label: '成功', batchedUsage: makeOpenAIUsage(), batchedUsageError: null },
    { label: '失败', batchedUsage: null, batchedUsageError: 'Failed' }
  ])('OpenAI Web 父级 batch 主动查询$label后停止按钮动画', async ({ batchedUsage, batchedUsageError }) => {
    const account = makeAccount({
      id: batchedUsage ? 7603 : 7604,
      platform: 'openai',
      type: 'web',
      extra: {}
    })
    const requestBatchedUsage = vi.fn()
    const wrapper = mount(AccountUsageCell, {
      props: {
        account,
        todayStats: {
          requests: 1,
          tokens: 100,
          cost: 0.01,
          standard_cost: 0.01,
          user_cost: 0.01
        },
        batchedUsage: makeOpenAIUsage(),
        batchedUsageLoading: false,
        requestBatchedUsage
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true,
          OpenAIQuotaResetCell: false,
          GrokQuotaProbeCell: true
        }
      }
    })

    await flushPromises()
    requestBatchedUsage.mockClear()
    requestBatchedUsage.mockImplementation(() => {
      void wrapper.setProps({ batchedUsageLoading: true })
    })

    const button = wrapper.get('[data-testid="openai-usage-active-query-button"]')
    await button.trigger('click')
    await flushPromises()

    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
    expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
    expect(button.attributes('disabled')).toBeDefined()
    expect(button.get('svg').classes()).toContain('animate-spin')

    await button.trigger('click')
    expect(requestBatchedUsage).toHaveBeenCalledTimes(1)

    await wrapper.setProps({
      batchedUsage,
      batchedUsageError,
      batchedUsageLoading: false
    })
    await flushPromises()

    const settledButton = wrapper.get('[data-testid="openai-usage-active-query-button"]')
    expect(settledButton.attributes('disabled')).toBeUndefined()
    expect(settledButton.get('svg').classes()).not.toContain('animate-spin')
  })

  it('renders eligible Ollama Cloud state and forwards query updates', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9001,
          platform: 'openai',
          type: 'apikey',
          ollama_cloud_usage: {
            account_id: 9001,
            eligible: true,
            configured: true,
            auto_refresh_enabled: true,
            encryption_key_configured: true,
            snapshot: {
              status: 'ok',
              last_attempt_at: '2026-07-23T00:00:00Z',
              next_refresh_at: '2026-07-23T01:00:00Z',
              data: {
                five_hour: { used_percent: 12 },
                seven_day: { used_percent: 34 }
              }
            }
          }
        })
      },
      global: {
        stubs: {
          OllamaCloudUsageCell: {
            props: ['account'],
            emits: ['updated'],
            template: '<button data-test="embedded-ollama" @click="$emit(\'updated\', { ...account.ollama_cloud_usage, auto_refresh_enabled: false })">{{ account.ollama_cloud_usage.snapshot.data.five_hour.used_percent }}</button>'
          },
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    expect(wrapper.get('[data-test="embedded-ollama"]').text()).toBe('12')
    expect(getUsage).not.toHaveBeenCalled()

    await wrapper.get('[data-test="embedded-ollama"]').trigger('click')

    const updatedAccount = wrapper.emitted<Account[]>('account-updated')?.[0]?.[0]
    expect(updatedAccount?.id).toBe(9001)
    expect(updatedAccount?.ollama_cloud_usage?.auto_refresh_enabled).toBe(false)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'] as const)(
    '%s apikey 账号 Ollama Cloud eligible 时渲染 Ollama 用量单元格并跳过 CN 子单元格',
    async (platform) => {
      const wrapper = mount(AccountUsageCell, {
        props: {
          account: makeAccount({
            id: 9002,
            platform,
            type: 'apikey',
            credentials: { account_mode: 'coding' },
            ollama_cloud_usage: makeOllamaUsage(9002)
          })
        },
        global: {
          stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
        }
      })

      await flushPromises()

      expect(wrapper.find('[data-test="embedded-ollama"]').exists()).toBe(true)
      expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(false)
      expect(wrapper.find('[data-test="cn-balance-cell"]').exists()).toBe(false)
      expect(wrapper.find('div[title="admin.accounts.cnProviders.noBalanceEndpoint"]').exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    }
  )

  it('CN 平台 Ollama Cloud eligible 账号的用量更新经 account-updated 透传', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9003,
          platform: 'kimi',
          type: 'apikey',
          credentials: { account_mode: 'coding' },
          ollama_cloud_usage: makeOllamaUsage(9003)
        })
      },
      global: {
        stubs: {
          ...cnUsageCellStubs,
          OllamaCloudUsageCell: {
            props: ['account'],
            emits: ['updated'],
            template: '<button data-test="embedded-ollama" @click="$emit(\'updated\', { ...account.ollama_cloud_usage, auto_refresh_enabled: false })" />'
          },
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await wrapper.get('[data-test="embedded-ollama"]').trigger('click')

    const updatedAccount = wrapper.emitted<Account[]>('account-updated')?.[0]?.[0]
    expect(updatedAccount?.id).toBe(9003)
    expect(updatedAccount?.ollama_cloud_usage?.auto_refresh_enabled).toBe(false)
  })

  it.each([
    { name: '无 ollama_cloud_usage', usage: undefined },
    { name: 'eligible=false', usage: makeOllamaUsage(9004, { eligible: false }) }
  ])('普通 kimi apikey 账号（$name）仍渲染 CN 子单元格', async ({ usage }) => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9004,
          platform: 'kimi',
          type: 'apikey',
          credentials: { account_mode: 'coding' },
          ollama_cloud_usage: usage
        })
      },
      global: {
        stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="cn-balance-cell"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="embedded-ollama"]').exists()).toBe(false)
  })

  it('Kiro 账号在用量列同时显示今日调用、Token 与 Credit 用量信息', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      kiro_credit: {
        used: 5,
        limit: 10,
        remaining: 5,
        utilization: 50,
        resets_at: '2030-01-01T00:00:00Z'
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 8999,
          platform: 'kiro',
          type: 'oauth'
        }),
        todayStats: {
          requests: 12,
          tokens: 345,
          cost: 1.23,
          user_cost: 2.34
        }
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const metricLabels = wrapper.findAll('span').map((node) => node.text())
    expect(metricLabels).toEqual(expect.arrayContaining([
      '12 req',
      '345',
      'A 1.23',
      'U 2.34',
      'Credit 5 / 10'
    ]))
    expect(metricLabels).not.toContain('A 1.23 Credit')
    expect(metricLabels).not.toContain('U 2.34 Credit')
    expect(wrapper.text()).not.toContain('$')
  })

  it('Kiro 账号显示 Credit 用量，不显示 Remaining，进度标签使用 1m', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      kiro_credit: {
        used: 40,
        limit: 100,
        remaining: 60,
        utilization: 40,
        resets_at: '2030-01-01T00:00:00Z',
        subscription_title: 'KIRO PRO+'
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9001,
          platform: 'kiro',
          type: 'apikey'
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(9001)
    expect(wrapper.text()).toContain('Credit 40 / 100')
    expect(wrapper.text()).not.toContain('Remaining')
    expect(wrapper.text()).toContain('KIRO PRO+')
    expect(wrapper.text()).toContain('1m|40|2030-01-01T00:00:00Z')
    expect(wrapper.text()).not.toContain('Credit|40|2030-01-01T00:00:00Z')
    expect(wrapper.text()).not.toContain('1d|')
    expect(wrapper.text()).not.toContain('7d|')
  })

  it.each(['opencode_go', 'kimi', 'zhipu', 'deepseek', 'minimax'] as const)(
    '%s 平台 OpenCode Go eligible 时只渲染 OpenCode 用量单元格并跳过 CN 子单元格',
    async (platform) => {
      const wrapper = mount(AccountUsageCell, {
        props: {
          account: makeAccount({
            id: 9100,
            platform,
            type: 'apikey',
            credentials: { account_mode: platform === 'opencode_go' ? 'go' : 'coding' },
            opencode_go_usage: makeOpenCodeGoUsage(9100)
          })
        },
        global: {
          stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
        }
      })

      await flushPromises()

      // 同一账号只渲染一次 OpenCode 用量单元格
      expect(wrapper.findAll('[data-test="opencode-go-cell"]')).toHaveLength(1)
      expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(false)
      expect(wrapper.find('[data-test="cn-balance-cell"]').exists()).toBe(false)
      expect(wrapper.find('[data-test="embedded-ollama"]').exists()).toBe(false)
      expect(wrapper.find('div[title="admin.accounts.cnProviders.noBalanceEndpoint"]').exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    }
  )

  it.each([
    { name: 'opencode_go（go 模式）', platform: 'opencode_go' as const, mode: 'go' },
    { name: 'kimi（coding 模式）', platform: 'kimi' as const, mode: 'coding' }
  ])('OpenCode Go 不合格时（$name）仍渲染 CN 子单元格', async ({ platform, mode }) => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9101,
          platform,
          type: 'apikey',
          credentials: { account_mode: mode },
          opencode_go_usage: makeOpenCodeGoUsage(9101, { eligible: false })
        })
      },
      global: {
        stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-test="opencode-go-cell"]')).toHaveLength(0)
  })

  it('openai apikey 挂载 OpenCode Go 时在非 CN 分支渲染一次且不渲染占位符', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9102,
          platform: 'openai',
          type: 'apikey',
          opencode_go_usage: makeOpenCodeGoUsage(9102)
        })
      },
      global: {
        stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
      }
    })

    await flushPromises()

    expect(wrapper.findAll('[data-test="opencode-go-cell"]')).toHaveLength(1)
    expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(false)
    // 用量单元格已渲染时不再叠加 `-` 占位符
    expect(wrapper.text()).not.toContain('-')
  })

  it('Command Code 账号渲染额度与积分余额单元格', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9103,
          platform: 'command_code',
          type: 'apikey',
          credentials: { api_key: 'user_test_key', account_mode: 'payg' }
        })
      },
      global: {
        stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="cn-balance-cell"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('-')
  })

  it('自定义中转的 Command Code 账号没有可查的用量接口，显示占位符', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9105,
          platform: 'command_code',
          type: 'apikey',
          credentials: { api_key: 'user_test_key', account_mode: 'payg', base_url: 'https://relay.example.com/v1' }
        })
      },
      global: {
        stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
      }
    })

    await flushPromises()

    expect(wrapper.find('div[title="admin.accounts.cnProviders.noBalanceEndpoint"]').exists()).toBe(true)
  })

  it('Cline 账号渲染 ClinePass 窗口与积分余额单元格', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9104,
          platform: 'cline',
          type: 'apikey',
          credentials: { api_key: 'sk-cline' }
        })
      },
      global: {
        stubs: { ...cnUsageCellStubs, UsageProgressBar: true, AccountQuotaInfo: true }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-test="cn-quota-cell"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="cn-balance-cell"]').exists()).toBe(true)
    // 子单元格可见时不显示 `-` 占位符（按量账号与订阅账号用同一套单元格）。
    expect(wrapper.text()).not.toContain('-')
  })

  describe('Antigravity Argon 与分族额度回退', () => {
    const wrappers: ReturnType<typeof mountUsageCell>[] = []
    let accountID = 45000
    const model = (utilization = 20, reset_time = '') => ({ utilization, reset_time })
    const modelUsage = {
      'gemini-3-pro-high': model(30), 'gemini-3-flash': model(40),
      'gemini-4-argon-high': model(0), 'claude-opus-4-6': model(50)
    }
    function mountAntigravity(usage: AccountUsageInfo, realProgress = false) {
      const wrapper = mount(AccountUsageCell, {
        props: { account: makeAccount({ id: ++accountID }), batchedUsage: usage, requestBatchedUsage: vi.fn() },
        global: { stubs: { UsageProgressBar: !realProgress, AccountQuotaInfo: true } }
      })
      wrappers.push(wrapper)
      return wrapper
    }
    afterEach(() => wrappers.splice(0).forEach(wrapper => wrapper.unmount()))

    it.each(['low', 'medium', 'high', 'future-preview', ''])('Argon 前缀变体 %s 独立显示', async variant => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: {
        [`  GEMINI-4-ARGON${variant ? `-${variant}` : ''}  `]: model(20)
      } })
      await flushPromises()
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars).toHaveLength(1)
      expect(bars[0].props()).toMatchObject({ label: 'admin.accounts.usageWindow.gemini4Argon',
        utilization: 20, labelWidth: 'fixed' })
      expect(bars[0].attributes('title')).toBe('admin.accounts.usageWindow.gemini4ArgonHint')
      expect(wrapper.findComponent(QuotaWindowPrediction).exists()).toBe(false)
    })

    it('Argon 多变体取最大使用率与最早绝对重置，零使用率也是有效额度', async () => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: {
        'gemini-3-pro-high': model(9),
        'gemini-4-argon-low': model(20, '2026-11-10T09:00:00Z'),
        'gemini-4-argon-medium': model(80, '2026-11-10T11:00:00+03:00'),
        ' GEMINI-4-ARGON-HIGH ': model(45, '2026-11-10T12:00:00Z'),
        'not-gemini-4-argon': model(100)
      } }, true)
      await flushPromises()
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars).toHaveLength(2)
      expect(bars[0].props('utilization')).toBe(9)
      expect(bars[1].props()).toMatchObject({ utilization: 80, resetsAt: '2026-11-10T11:00:00+03:00' })
      const label = bars[1].get('[data-testid="usage-progress-label"]')
      expect(label.classes()).toContain('w-[44px]')
      expect(label.classes()).toContain('truncate')
      expect(label.classes()).not.toContain('max-w-[72px]')
      await wrapper.setProps({ batchedUsage: { updated_at: '', antigravity_quota: { 'gemini-4-argon-high': model(0) } } })
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(1)
      expect(wrapper.findComponent(UsageProgressBar).props('utilization')).toBe(0)
    })

    it.each([
      ['gemini', ['Gemini', 'admin.accounts.usageWindow.gemini4Argon', 'admin.accounts.usageWindow.claude']],
      ['gemini-argon-wtu', ['Argon', 'admin.accounts.usageWindow.gemini3Pro', 'admin.accounts.usageWindow.gemini3Flash', 'admin.accounts.usageWindow.claude']],
      ['3p', ['Claude', 'admin.accounts.usageWindow.gemini3Pro', 'admin.accounts.usageWindow.gemini4Argon', 'admin.accounts.usageWindow.gemini3Flash']]
    ])('%s 的有效桶仅替代该族模型条', async (key, labels) => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: modelUsage,
        antigravity_quota_groups: [{ key: key as string, name: key as string,
          windows: [{ window: 'weekly', utilization: 0, resets_at: null }] }] })
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label'))).toEqual(
        labels
      )
      expect(wrapper.findAll('[data-testid="antigravity-seven-day-prediction"]')).toHaveLength(0)
    })

    it.each([
      'gemini-argon', 'gemini-argon-wtu', 'gemini-4-argon', 'gemini-4-argon-wtu',
      '  GEMINI-4-ARGON-FUTURE  ', '  GEMINI-ARGON-WTU  '
    ])('真实连字符桶 %s 显示 Argon 并保留周期与桶身份', async key => {
      const bucketId = `${key.trim().toLowerCase()}-weekly`
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: {
        'gemini-4-argon-high': model(80), 'gemini-4-argon-low': model(0), 'gemini-3-pro-high': model(30)
      }, antigravity_quota_groups: [{ key, name: 'Gemini 4 Argon', description: 'Argon quota group', windows: [{
        bucket_id: bucketId, window: 'weekly', window_minutes: 10080, utilization: 25, resets_at: null
      }] }] })
      await flushPromises()
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars.map(bar => bar.props('label'))).toEqual([
        'Argon', 'admin.accounts.usageWindow.gemini3Pro'
      ])
      expect(bars[0].attributes('title')).toBe('Argon · 7d\nGemini 4 Argon\nArgon quota group')
      expect(bars[0].attributes('title')).not.toContain(bucketId)
      expect(bars[0].props()).toMatchObject({ utilization: 25, labelWidth: 'fixed' })
      expect(wrapper.get('[data-testid="antigravity-quota-window"]').attributes('data-bucket-id')).toBe(bucketId)
      expect(wrapper.findComponent(QuotaWindowPrediction).props()).toMatchObject({
        historyId: `quota-prediction-history-${wrapper.props('account').id}-antigravity-weekly-${bucketId}`,
        resetKey: JSON.stringify([wrapper.props('account').id, 'weekly', bucketId])
      })
    })

    it.each(['gemini-argonish', 'gemini-4-argonish'])('相似前缀 %s 保留未知族和 Argon 模型回退', async key => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: { 'gemini-4-argon-high': model(80) },
        antigravity_quota_groups: [{ key, name: 'Future family', windows: [{
          bucket_id: `${key}-weekly`, window: 'weekly', utilization: 25, resets_at: null
        }] }] })
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label'))).toEqual([
        'Future family', 'admin.accounts.usageWindow.gemini4Argon'
      ])
    })

    it.each([
      undefined, null, [],
      [{ key: 'gemini-argon-wtu', name: 'Argon', windows: [] }],
      [{ key: 'gemini-argon-wtu', name: 'Argon', windows: null }],
      [{ key: 'gemini-argon-wtu', name: 'Argon', windows: [{ window: 'weekly', resets_at: null }] }],
      [{ key: 'gemini-argon-wtu', name: 'Argon', windows: [{ window: 'weekly', utilization: null, resets_at: null }] }]
    ])('缺失、空或未知比例摘要 %j 保留 Argon 模型回退', async groups => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: { 'gemini-4-argon-low': model(35) },
        antigravity_quota_groups: groups as AntigravityQuotaGroup[] | null | undefined })
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(1)
      expect(wrapper.findComponent(UsageProgressBar).props()).toMatchObject({
        label: 'admin.accounts.usageWindow.gemini4Argon', utilization: 35
      })
    })

    it.each([undefined, null, {}])('无额度来源 %j 不虚构模型或周期条', async quota => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: quota,
        antigravity_quota_groups: [{ key: 'gemini-argon-wtu', name: 'Argon', windows: [] }] })
      await flushPromises()
      expect(wrapper.findComponent(UsageProgressBar).exists()).toBe(false)
      expect(wrapper.findComponent(QuotaWindowPrediction).exists()).toBe(false)
      const activeQuery = wrapper.find('[data-testid="antigravity-active-query"]')
      expect(activeQuery.exists()).toBe(true)
      expect(activeQuery.text()).toBe('admin.accounts.usageWindow.activeQuery')
      expect(wrapper.text().replace(activeQuery.text(), '').trim()).toBe('-')
    })

    it('summary 独立 Argon 双窗与 AI Credits 不依赖模型数据', async () => {
      const windows = [
        { window: '5h', utilization: 0, resets_at: null },
        { window: 'weekly', utilization: 100, resets_at: '2026-11-17T00:00:00Z' }
      ]
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota_groups: [
        { key: 'gemini-argon-wtu', name: 'Gemini 4 Argon', windows }
      ], ai_credits: [{ credit_type: 'GOOGLE_ONE_AI', amount: 25, minimum_balance: 5 }] })
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => [bar.props('label'), bar.props('utilization'), bar.props('resetsAt')])).toEqual([
        ['Argon', 0, null],
        ['Argon', 100, windows[1].resets_at]
      ])
      expect(wrapper.text()).toContain('admin.accounts.aiCreditsBalance: 25')
      expect(wrapper.findAll('[data-testid="antigravity-seven-day-prediction"]')).toHaveLength(0)
    })

    it('未知族和周期保留真实名称且不替代已知族模型条', async () => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota: modelUsage, antigravity_quota_groups: [
        { key: 'future-family', name: 'Future models', windows: [{ window: 'monthly', utilization: 12, resets_at: null }] },
        { key: 'gemini-argon-wtu', name: 'Argon', windows: [{ window: 'fortnight', utilization: 15, resets_at: null }] }
      ] }, true)
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label'))).toEqual([
        'Future models', 'Argon', 'admin.accounts.usageWindow.gemini3Pro',
        'admin.accounts.usageWindow.gemini3Flash', 'admin.accounts.usageWindow.claude'
      ])
      const bars = wrapper.findAllComponents(UsageProgressBar)
      for (const bar of bars.slice(0, 2)) {
        expect(bar.props('labelWidth')).toBe('fixed')
        expect(bar.get('[data-testid="usage-progress-label"]').classes()).toContain('w-[44px]')
        expect(bar.get('[data-testid="usage-progress-label"]').classes()).toContain('truncate')
        expect(bar.attributes('title')).toContain(bar.props('label'))
      }
      expect(bars[2].props('labelWidth')).toBe('fixed')
      expect(wrapper.findComponent(QuotaWindowPrediction).exists()).toBe(false)
    })

    it('完整族名称常显，两个真实周期和模型详情在title与可访问名称保留', async () => {
      const wrapper = mountAntigravity({ updated_at: '', antigravity_quota_groups: [
        { key: '3p', name: 'Claude and GPT', windows: [
          { window: 'weekly', bucket_id: 'c-week', utilization: 10, resets_at: null },
          { window: '5h', bucket_id: 'c-short', utilization: 20, resets_at: null }
        ] },
        { key: 'gemini', name: 'Gemini Models', windows: [
          { window: 'weekly', bucket_id: 'g-week', utilization: 30, resets_at: null },
          { window: '5h', bucket_id: 'g-short', utilization: 40, resets_at: null }
        ] }
      ] }, true)
      await flushPromises()
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars.map(bar => bar.props('label'))).toEqual(['Gemini', 'Claude', 'Gemini', 'Claude'])
      for (const [index, bar] of bars.entries()) {
        const name = bar.get('[data-testid="usage-progress-label"]')
        expect(name.text()).toBe(index % 2 ? 'Claude' : 'Gemini')
        expect(name.attributes('aria-label')).toContain(index < 2 ? '5h' : '7d')
        expect(name.attributes('aria-label')).toContain(index % 2 ? 'Claude and GPT' : 'Gemini Models')
        expect(name.attributes('aria-label')).not.toContain(index % 2 ? 'c-' : 'g-')
        expect(name.attributes('aria-label')).toBe(`${bar.attributes('title')}${index < 2 ? '' : '\nadmin.accounts.usageWindow.predictionHistory'}`)
      }
      const originalUsage = JSON.stringify(wrapper.props('batchedUsage'))
      const weeklyGemini = wrapper.get('[data-testid="antigravity-quota-window"][data-bucket-id="g-week"]')
      const progress = weeklyGemini.findComponent(UsageProgressBar)
      const identity = wrapper.findComponent(QuotaWindowPrediction).props('historyId')
      await wrapper.setProps({ antigravityQuotaTagPrefixes: [{ group_key: ' GEMINI ', window: ' WEEKLY ', tag_prefix: ' G ' }] })
      expect(progress.props()).toMatchObject({ label: 'G', color: 'indigo', utilization: 30 })
      expect(progress.attributes('title')).toBe('G · 7d\nGemini Models')
      expect(progress.get('[data-testid="usage-progress-label"]').attributes('aria-label')).toContain('G · 7d')
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label'))).toEqual(['Gemini', 'Claude', 'G', 'Claude'])
      const longPrefix = String.fromCodePoint(0x10400).repeat(12)
      await wrapper.setProps({ antigravityQuotaTagPrefixes: [{ group_key: 'gemini', window: 'weekly', tag_prefix: longPrefix }] })
      const tag = progress.get('[data-testid="usage-progress-label"]')
      expect(tag.classes()).toContain('truncate')
      expect(tag.attributes('aria-label')).toContain(longPrefix)
      expect(progress.attributes('title')).toContain(longPrefix)
      expect(wrapper.findComponent(QuotaWindowPrediction).props('historyId')).toBe(identity)
      expect(JSON.stringify(wrapper.props('batchedUsage'))).toBe(originalUsage)
      await wrapper.setProps({ antigravityQuotaTagPrefixes: [{ group_key: 'gemini', window: 'weekly', tag_prefix: '' }] })
      expect(progress.props('label')).toBe('Gemini')
      for (const labels of [zhLocale.admin.accounts.usageWindow, enLocale.admin.accounts.usageWindow]) {
        expect(labels.gemini4Argon).toBe('Argon')
        expect(labels.gemini4ArgonHint).toBe('Gemini 4 Argon')
      }
    })
  })

  describe('Antigravity 按桶预测与周期记录', () => {
    const wrappers: ReturnType<typeof mountUsageCell>[] = []
    const baseTime = Date.parse('2026-11-10T12:00:00Z')
    let accountID = 46000
    const currentSelector = '[data-testid="antigravity-seven-day-prediction"]'
    const windowSelector = '[data-testid="antigravity-quota-window"]'
    const historySelector = '[data-testid="prediction-history-entry"]'
    const zeroStatsTags = ['0 req', '0', 'A $0.00', 'U $0.00']

    function bucketHistory(multiplier: number, index: number): QuotaPredictionReset {
      const ended = new Date(baseTime - (index + 1) * 7 * 86400000).toISOString()
      const start = new Date(Date.parse(ended) - 7 * 86400000).toISOString()
      const snapshot: QuotaPredictionSnapshot = { kind: 'actual', window_minutes: 10080,
        sample_start: start, sample_end: ended, used_percent: 100,
        requests: 70 * multiplier + index, tokens: 1000 * multiplier, cost: multiplier, user_cost: 2 * multiplier }
      return { cycle_id: `cycle-${index}`, cycle_start: start, reset_at: ended, ended_at: ended,
        reset_time: ended, end_reason: 'natural', max_used_percent: 100, actual_stats: snapshot,
        snapshot, stats_updated_at: ended, stats_unavailable: false, stats_stale: false,
        window_minutes: 10080, used_percent: 100 }
    }
    function bucketWindow(bucket: string, multiplier = 1, overrides: Partial<AntigravityQuotaWindow> = {}): AntigravityQuotaWindow {
      const end = new Date(baseTime + 86400000).toISOString()
      const start = new Date(Date.parse(end) - 7 * 86400000).toISOString()
      return { window: 'weekly', bucket_id: bucket, window_minutes: 10080,
        utilization: 20, resets_at: end, utilization_sampled_at: new Date(baseTime).toISOString(),
        window_stats: { requests: 20 * multiplier, tokens: 200 * multiplier, cost: 0.2 * multiplier, user_cost: 0.1 * multiplier },
        prediction: { current_start: start, current_end: end, current: null,
          recent_resets: [bucketHistory(multiplier, 0), bucketHistory(multiplier, 1)] }, ...overrides }
    }
    function bucketUsage(windows = [bucketWindow('gemini_weekly'), bucketWindow('gemini-argon-wtu_weekly', 2), bucketWindow('3p_weekly', 3)]): AccountUsageInfo {
      return { updated_at: new Date(Date.now()).toISOString(), antigravity_quota_groups: windows.map(window => ({
        key: window.bucket_id!.replace(/_weekly$/, ''), name: window.bucket_id!, windows: [window]
      })) }
    }
    function mountBuckets(usage = bucketUsage(), realProgress = false, attach = false) {
      const wrapper = mount(AccountUsageCell, { attachTo: attach ? document.body : undefined, props: {
        account: makeAccount({ id: ++accountID }), batchedUsage: usage, requestBatchedUsage: vi.fn()
      }, global: { stubs: { UsageProgressBar: !realProgress, AccountQuotaInfo: true } } })
      wrappers.push(wrapper)
      return wrapper
    }
    function focusElement(element: Element) {
      if (element instanceof HTMLElement) element.focus()
    }
    async function tabForward(wrapper: ReturnType<typeof mountBuckets>) {
      const current = document.activeElement as HTMLElement
      current.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
      // JSDOM has no native Tab navigation: advance real focus in the rendered tab order.
      const targets = [...wrapper.element.querySelectorAll<HTMLElement>('button:not([disabled]), [tabindex="0"], a[href]')]
      const next = targets[targets.indexOf(current) + 1]!
      expect(next).toBeDefined()
      next.focus()
      await wrapper.vm.$nextTick()
      return next
    }
    beforeEach(() => {
      nowSpy.mockRestore()
      vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
      vi.setSystemTime(baseTime)
    })
    afterEach(() => {
      wrappers.splice(0).forEach(wrapper => {
        const element = wrapper.element
        wrapper.unmount()
        element.remove()
      })
      vi.useRealTimers()
    })

    function queryWindowUsage(sampledAt = baseTime, requests: number | null = 14): AccountUsageInfo {
      const progress = bucketWindow('gemini_weekly', 1, {
        utilization: 1.729816, utilization_sampled_at: new Date(sampledAt).toISOString(),
        window_stats: requests === null ? null : {
          requests, tokens: requests === 14 ? 457421 : requests * 32673, cost: 0, user_cost: 0
        }
      })
      progress.prediction!.recent_resets = []
      return bucketUsage([progress])
    }
    function expectUnknownPrediction(wrapper: ReturnType<typeof mountBuckets>) {
      expect(wrapper.find(currentSelector).exists()).toBe(false)
      expect(wrapper.find('[data-testid="prediction-history-latest"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="antigravity-prediction-empty"]').exists()).toBe(false)
      const container = wrapper.get('[data-testid="antigravity-period-prediction"]')
      expect(container.text()).toBe('')
      expect(container.element.childElementCount).toBe(0)
      expect(container.classes()).toContain('empty:hidden')
    }
    async function completeBucketQuery(wrapper: ReturnType<typeof mountBuckets>, usage: AccountUsageInfo) {
      await wrapper.get('[data-testid="antigravity-active-query"]').trigger('click')
      await flushPromises()
      expect(wrapper.props('requestBatchedUsage')).toHaveBeenLastCalledWith(wrapper.props('account'), { force: true })
      await wrapper.setProps({ batchedUsageLoading: true })
      expect(wrapper.find('[data-testid="antigravity-active-query"]').exists()).toBe(false)
      await wrapper.setProps({ batchedUsage: usage, batchedUsageLoading: false })
      await flushPromises()
      expect(wrapper.get('[data-testid="antigravity-active-query"]').attributes('disabled')).toBeUndefined()
    }

    it('周样本超过五分钟仍保留14次实际统计及原预测且不自动查询', async () => {
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.text()).toContain('14 req')
      expect(stats.text()).toContain('457.4K')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.get(currentSelector).text()).toContain('26.4M')
      const requestsBefore = vi.mocked(wrapper.props('requestBatchedUsage')!).mock.calls.length
      await vi.advanceTimersByTimeAsync(300001)
      expect(stats.text()).toContain('14 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.props('requestBatchedUsage')).toHaveBeenCalledTimes(requestsBefore)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('周force查询保留最后完整快照，缺统计与旧序响应不替换配对预测', async () => {
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(300001)
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      await completeBucketQuery(wrapper, queryWindowUsage(baseTime, 15))
      expect(stats.text()).toContain('15 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('867 req')
      const newerSample = Date.now()
      await completeBucketQuery(wrapper, queryWindowUsage(newerSample, null))
      expect(stats.text()).toContain('15 req')
      expect(stats.attributes('data-stale')).toBe('true')
      expect(wrapper.get(currentSelector).text()).toContain('867 req')
      await vi.advanceTimersByTimeAsync(1)
      const latestSample = Date.now()
      await completeBucketQuery(wrapper, queryWindowUsage(latestSample, 16))
      expect(stats.text()).toContain('16 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('925 req')
      await wrapper.setProps({ batchedUsage: queryWindowUsage(newerSample, 15) })
      expect(stats.text()).toContain('16 req')
      expect(wrapper.get(currentSelector).text()).toContain('925 req')
      await wrapper.setProps({ batchedUsage: queryWindowUsage(latestSample, 16) })
      expect(wrapper.get(currentSelector).text()).toContain('925 req')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('新鲜周样本主动查询缺统计时保留原估算，同采样完整统计可修正并接受更新采样', async () => {
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      await completeBucketQuery(wrapper, queryWindowUsage(baseTime, 15))
      expect(stats.text()).toContain('15 req')
      expect(wrapper.get(currentSelector).text()).toContain('867 req')
      await vi.advanceTimersByTimeAsync(1000)
      const newSample = Date.now()
      await completeBucketQuery(wrapper, queryWindowUsage(newSample, null))
      expect(stats.text()).toContain('15 req')
      expect(stats.attributes('data-stale')).toBe('true')
      expect(wrapper.get(currentSelector).text()).toContain('867 req')
      await completeBucketQuery(wrapper, queryWindowUsage(baseTime, 16))
      expect(stats.text()).toContain('16 req')
      expect(wrapper.get(currentSelector).text()).toContain('925 req')
      await completeBucketQuery(wrapper, queryWindowUsage(newSample, 16))
      expect(stats.text()).toContain('16 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('925 req')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('周独立查询走active force接口，缺统计保留配对估算且本地成功结果不受batch属性覆盖', async () => {
      const account = makeAccount({ id: ++accountID })
      getUsage.mockResolvedValueOnce(queryWindowUsage())
      const wrapper = mount(AccountUsageCell, { props: { account, batchedUsage: queryWindowUsage(baseTime, 99) },
        global: { stubs: { UsageProgressBar: false, AccountQuotaInfo: true } } })
      wrappers.push(wrapper)
      await flushPromises()
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.text()).toContain('14 req')
      await vi.advanceTimersByTimeAsync(300001)
      getUsage.mockResolvedValueOnce(queryWindowUsage(baseTime, 15))
      await wrapper.get('[data-testid="antigravity-active-query"]').trigger('click')
      await flushPromises()
      expect(getUsage).toHaveBeenLastCalledWith(account.id, 'active', { force: true })
      expect(stats.text()).toContain('15 req')
      expect(wrapper.get(currentSelector).text()).toContain('867 req')
      getUsage.mockResolvedValueOnce(queryWindowUsage(Date.now(), null))
      await wrapper.get('[data-testid="antigravity-active-query"]').trigger('click')
      await flushPromises()
      expect(stats.text()).toContain('15 req')
      expect(wrapper.get(currentSelector).text()).toContain('867 req')
      await vi.advanceTimersByTimeAsync(1)
      const latestSample = Date.now()
      getUsage.mockResolvedValueOnce(queryWindowUsage(latestSample, 16))
      await wrapper.get('[data-testid="antigravity-active-query"]').trigger('click')
      await flushPromises()
      expect(getUsage).toHaveBeenLastCalledWith(account.id, 'active', { force: true })
      expect(stats.text()).toContain('16 req')
      expect(wrapper.get(currentSelector).text()).toContain('925 req')
      await wrapper.setProps({ batchedUsage: queryWindowUsage(latestSample, 98) })
      expect(stats.text()).toContain('16 req')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress').window_stats?.requests).toBe(16)
    })

    it('周真实零统计与已结束周期的实际零历史继续显示零', async () => {
      const progress = bucketWindow('gemini_weekly', 1, {
        utilization: 0, window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 }
      })
      const entry = bucketHistory(1, 0)
      const actual = { ...entry.snapshot!, used_percent: 0, requests: 0, tokens: 0, cost: 0, user_cost: 0 }
      progress.prediction!.recent_resets = [{ ...entry, max_used_percent: 0, used_percent: 0, actual_stats: actual, snapshot: actual }]
      const wrapper = mountBuckets(bucketUsage([progress]), true)
      await flushPromises()
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('0 req')
      const history = wrapper.get('[data-testid="prediction-history-latest"]')
      expect(history.findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
      expect(wrapper.find('[data-testid="antigravity-prediction-empty"]').exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('AG完整周快照跨过五分钟继续展示原估算，真实reset才清理', async () => {
      const usage = queryWindowUsage()
      const reset = Date.parse(usage.antigravity_quota_groups![0].windows[0].resets_at!)
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      const requestsBefore = vi.mocked(wrapper.props('requestBatchedUsage')!).mock.calls.length
      await vi.advanceTimersByTimeAsync(300001)
      expect(stats.text()).toContain('14 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(stats.attributes('data-sampled-at')).toBe(new Date(baseTime).toISOString())
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('sampleMaxAgeMs')).toBe(Number.POSITIVE_INFINITY)
      await vi.advanceTimersByTimeAsync(reset - Date.now() - 1)
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      await vi.advanceTimersByTimeAsync(1)
      expect(stats.findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expectUnknownPrediction(wrapper)
      expect(wrapper.props('requestBatchedUsage')).toHaveBeenCalledTimes(requestsBefore)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('AG缺统计的新比例不混算旧统计，后续有效新快照整体替换', async () => {
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(1000)
      const missing = queryWindowUsage(Date.now(), null)
      missing.antigravity_quota_groups![0].windows[0].utilization = 40
      await completeBucketQuery(wrapper, missing)
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.text()).toContain('14 req')
      expect(stats.attributes('data-stale')).toBe('true')
      expect(stats.attributes('title')).toContain('statsPendingRefresh')
      expect(stats.attributes('data-sampled-at')).toBe(new Date(baseTime).toISOString())
      const prediction = wrapper.findComponent(QuotaWindowPrediction)
      expect(prediction.props('progress')).toMatchObject({ utilization: 1.729816,
        utilization_sampled_at: new Date(baseTime).toISOString(), window_stats: { requests: 14 } })
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.findComponent(UsageProgressBar).props('utilization')).toBe(1.729816)
      await vi.advanceTimersByTimeAsync(1)
      const fresh = queryWindowUsage(Date.now(), 16)
      fresh.antigravity_quota_groups![0].windows[0].utilization = 8
      await completeBucketQuery(wrapper, fresh)
      expect(stats.text()).toContain('16 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('200 req')
      expect(prediction.props('progress').utilization).toBe(8)
      expect(wrapper.findComponent(UsageProgressBar).props('utilization')).toBe(8)
    })

    it.each((['batch', 'direct'] as const).flatMap(mode => [undefined, null].map(groups => ({ mode, groups }))))(
      'AG $mode部分成功响应groups=$groups保留有效组，显式空组与真实reset清理', async ({ mode, groups }) => {
        const initial = queryWindowUsage()
        const reset = Date.parse(initial.antigravity_quota_groups![0].windows[0].resets_at!)
        let wrapper: ReturnType<typeof mountBuckets>
        if (mode === 'batch') {
          wrapper = mountBuckets(initial, true)
        } else {
          getUsage.mockResolvedValueOnce(initial)
          wrapper = mount(AccountUsageCell, { props: { account: makeAccount({ id: ++accountID }) },
            global: { stubs: { UsageProgressBar: false, AccountQuotaInfo: true } } })
          wrappers.push(wrapper)
        }
        await flushPromises()
        const deliver = async (usage: AccountUsageInfo) => {
          if (mode === 'batch') {
            await completeBucketQuery(wrapper, usage)
          } else {
            getUsage.mockResolvedValueOnce(usage)
            await wrapper.get('[data-testid="antigravity-active-query"]').trigger('click')
            await flushPromises()
            expect(getUsage).toHaveBeenLastCalledWith(wrapper.props('account').id, 'active', { force: true })
          }
        }
        const partial: AccountUsageInfo = { updated_at: new Date(Date.now()).toISOString(),
          antigravity_quota_groups: groups,
          antigravity_quota: { 'gemini-3.1-pro-high': { utilization: 40, reset_time: new Date(reset).toISOString() } } }
        const original = JSON.stringify(partial)
        await deliver(partial)
        const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
        expect(stats.text()).toContain('14 req')
        expect(stats.attributes('data-stale')).toBe('true')
        expect(stats.attributes('data-sampled-at')).toBe(new Date(baseTime).toISOString())
        expect(stats.attributes('title')).toContain('statsPendingRefresh')
        expect(wrapper.get(currentSelector).text()).toContain('809 req')
        expect(wrapper.findComponent(UsageProgressBar).props('utilization')).toBe(1.729816)
        const loaded = wrapper.emitted('usage-loaded')!
        const accepted = loaded[loaded.length - 1][0] as AccountUsageInfo
        expect(accepted.antigravity_quota).toEqual(partial.antigravity_quota)
        if (mode === 'batch') {
          await wrapper.setProps({ batchedUsage: accepted })
          expect(wrapper.get(currentSelector).text()).toContain('809 req')
        }
        expect(JSON.stringify(partial)).toBe(original)

        await deliver({ ...partial, antigravity_quota_groups: [] })
        expect(wrapper.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
        expect(wrapper.find(currentSelector).exists()).toBe(false)
        await deliver(partial)
        expect(wrapper.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
        await vi.advanceTimersByTimeAsync(1)
        await deliver(queryWindowUsage(Date.now(), 16))
        expect(wrapper.get(currentSelector).text()).toContain('925 req')
        await deliver(partial)
        expect(wrapper.get(currentSelector).text()).toContain('925 req')
        await vi.advanceTimersByTimeAsync(reset - Date.now())
        expect(wrapper.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
        expect(wrapper.find(currentSelector).exists()).toBe(false)
      }
    )

    it('AG保留组时真实时钟每次读取递增仍可稳定更新，不递归触发快照watch', async () => {
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      let at = baseTime + 1000
      const movingClock = vi.spyOn(Date, 'now').mockImplementation(() => at++)
      try {
        await completeBucketQuery(wrapper, { updated_at: new Date(baseTime + 1000).toISOString(), antigravity_quota: {} })
        expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('14 req')
        expect(wrapper.get(currentSelector).text()).toContain('809 req')
        expect(movingClock).toHaveBeenCalled()
      } finally {
        movingClock.mockRestore()
      }
    })

    it.each([undefined, null])('AG首次groups=%s或账号切换无完整快照时不借其它账号的有效组', async groups => {
      const partial: AccountUsageInfo = { updated_at: new Date(baseTime).toISOString(), antigravity_quota_groups: groups,
        antigravity_quota: { 'gemini-3.1-pro-high': { utilization: 40, reset_time: new Date(baseTime + 86400000).toISOString() } } }
      const cold = mountBuckets(partial, true)
      await flushPromises()
      expect(cold.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      await wrapper.setProps({ account: makeAccount({ id: ++accountID }), batchedUsage: partial })
      expect(wrapper.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
      expect(wrapper.find(currentSelector).exists()).toBe(false)
    })

    it('AG同采样原位更改比例保持原配对，更新采样后才接受新比例', async () => {
      const usage = reactive(queryWindowUsage())
      const progress = usage.antigravity_quota_groups![0].windows[0]
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      progress.utilization = 40
      await wrapper.vm.$nextTick()
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress').utilization).toBe(1.729816)
      progress.window_stats!.requests = 28
      await wrapper.vm.$nextTick()
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('14 req')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      await vi.advanceTimersByTimeAsync(1)
      progress.utilization_sampled_at = new Date(Date.now()).toISOString()
      await wrapper.vm.$nextTick()
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('28 req')
      expect(wrapper.get(currentSelector).text()).toContain('70 req')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress').utilization).toBe(40)
    })

    it.each([
      { name: 'future', sampled: baseTime + 1 },
      { name: 'before-window', sampled: baseTime - 6 * 86400000 - 1 },
      { name: 'reset-boundary', sampled: baseTime + 86400000 },
      { name: 'invalid', sampled: 'invalid' }
    ])('AG无效采样$name不覆盖完整旧快照，首次无效仍保持未知', async ({ sampled }) => {
      const response = queryWindowUsage()
      const progress = response.antigravity_quota_groups![0].windows[0]
      progress.utilization = 40
      progress.utilization_sampled_at = typeof sampled === 'number' ? new Date(sampled).toISOString() : sampled
      progress.window_stats = { requests: 99, tokens: 999999, cost: 1, user_cost: 1 }
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      await wrapper.setProps({ batchedUsage: response })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('14 req')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress').utilization).toBe(1.729816)
      const cold = mountBuckets(response, true)
      await flushPromises()
      expect(cold.get('[data-testid="antigravity-period-stats"]').text()).toContain('0 req')
      expectUnknownPrediction(cold)
    })

    it('AG刷新失败与旧序响应保留完整快照，超过五分钟仍不混用新比例', async () => {
      const wrapper = mountBuckets(queryWindowUsage(), true)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(300001)
      const failed = queryWindowUsage(Date.now(), null)
      failed.antigravity_quota_groups![0].windows[0].utilization = 40
      await wrapper.setProps({ batchedUsage: failed, batchedUsageError: 'synthetic refresh failure' })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('14 req')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      const older = queryWindowUsage(baseTime - 1, 99)
      older.antigravity_quota_groups![0].windows[0].utilization = 40
      await wrapper.setProps({ batchedUsage: older, batchedUsageError: null })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('14 req')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress')).toMatchObject({
        utilization: 1.729816, utilization_sampled_at: new Date(baseTime).toISOString(), window_stats: { requests: 14 }
      })
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('AG首次超过五分钟但仍在真实窗口内的完整样本可直接展示', async () => {
      const wrapper = mountBuckets(queryWindowUsage(baseTime - 300001), true)
      await flushPromises()
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('14 req')
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('809 req')
    })

    it('周统计原位更新与整对象替换均同步当前行和预测，保留原采样时间', async () => {
      const usage = reactive(bucketUsage([bucketWindow('gemini_weekly', 1, {
        utilization: 1.729816,
        window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 }
      })]))
      const progress = usage.antigravity_quota_groups![0].windows[0]
      const stats = progress.window_stats!
      const sampledAt = progress.utilization_sampled_at
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const current = () => wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(current().text()).toContain('0 req')

      stats.requests = 13
      stats.tokens = 413164
      await wrapper.vm.$nextTick()
      expect(progress.window_stats).toBe(stats)
      expect(current().text()).toContain('13 req')
      expect(current().text()).toContain('413.2K')
      expect(wrapper.get(currentSelector).text()).toContain('752 req')
      expect(wrapper.get(currentSelector).text()).toContain('23.9M')
      expect(current().attributes('data-sampled-at')).toBe(sampledAt)
      expect(progress.utilization_sampled_at).toBe(sampledAt)

      progress.window_stats = { requests: 26, tokens: 826328, cost: 0, user_cost: 0 }
      await wrapper.vm.$nextTick()
      expect(current().text()).toContain('26 req')
      expect(current().text()).toContain('826.3K')
      expect(wrapper.get(currentSelector).text()).toContain('1.5k req')
      expect(wrapper.get(currentSelector).text()).toContain('47.8M')
      expect(current().attributes('data-sampled-at')).toBe(sampledAt)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each(['requests', 'tokens'] as const)('5h %s原位从零变非零显示统计，归零后隐藏', async field => {
      const usage = reactive(bucketUsage([bucketWindow('gemini_5h', 1, {
        window: '5h', window_minutes: 300, utilization: 0,
        resets_at: new Date(baseTime + 3600000).toISOString(),
        window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 }
      })]))
      const progress = usage.antigravity_quota_groups![0].windows[0]
      const stats = progress.window_stats!
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const current = () => wrapper.find('[data-testid="antigravity-period-stats"]')
      expect(current().exists()).toBe(false)

      stats[field] = field === 'requests' ? 2 : 12345
      await wrapper.vm.$nextTick()
      expect(progress.window_stats).toBe(stats)
      expect(current().exists()).toBe(true)
      expect(current().text()).toContain(field === 'requests' ? '2 req' : '12.3K')
      expect(wrapper.findComponent(UsageProgressBar).props('utilization')).toBe(0)

      stats[field] = 0
      await wrapper.vm.$nextTick()
      expect(current().exists()).toBe(false)
      expect(wrapper.findComponent(UsageProgressBar).exists()).toBe(true)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each([
      { field: 'cost', value: 2, current: 'A $2.00', predicted: 'A $10.00' },
      { field: 'user_cost', value: 0.5, current: 'U $0.50', predicted: 'U $2.50' }
    ] as const)('$field原位更新同步当前费用和预测且不更新采样时间', async ({ field, value, current, predicted }) => {
      const usage = reactive(bucketUsage([bucketWindow('gemini_weekly', 1, {
        window_stats: { requests: 20, tokens: 200, cost: 0 }
      })]))
      const progress = usage.antigravity_quota_groups![0].windows[0]
      const stats = progress.window_stats!
      const sampledAt = progress.utilization_sampled_at
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const currentRow = () => wrapper.get('[data-testid="antigravity-period-stats"]')
      if (field === 'user_cost') {
        expect(currentRow().findComponent(UsageWindowStats).props('windowStats')?.user_cost).toBeUndefined()
        stats.user_cost = 0
        await wrapper.vm.$nextTick()
        expect(currentRow().findComponent(UsageWindowStats).props('windowStats')?.user_cost).toBe(0)
      }
      stats[field] = value
      await wrapper.vm.$nextTick()
      expect(progress.window_stats).toBe(stats)
      expect(currentRow().text()).toContain(current)
      expect(wrapper.get(currentSelector).text()).toContain(predicted)
      expect(currentRow().attributes('data-sampled-at')).toBe(sampledAt)
      expect(progress.utilization_sampled_at).toBe(sampledAt)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('standard_cost原位更新保留完整快照且不改变A/U展示口径', async () => {
      const usage = reactive(bucketUsage([bucketWindow('gemini_weekly')]))
      const stats = usage.antigravity_quota_groups![0].windows[0].window_stats!
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const current = wrapper.get('[data-testid="antigravity-period-stats"]')
      const currentText = current.text()
      const predictionText = wrapper.get(currentSelector).text()
      stats.standard_cost = 999
      await wrapper.vm.$nextTick()
      expect(current.findComponent(UsageWindowStats).props('windowStats')?.standard_cost).toBe(999)
      expect(current.text()).toBe(currentText)
      expect(wrapper.get(currentSelector).text()).toBe(predictionText)
    })

    it.each([null, { requests: 0, tokens: 0, cost: 0, user_cost: 0 }])('周当前统计为%j时继续显示零占位', async windowStats => {
      const wrapper = mountBuckets(bucketUsage([bucketWindow('gemini_weekly', 1, { window_stats: windowStats })]), true)
      await flushPromises()
      const current = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(current.text()).toContain('0 req')
      expect(current.text()).toContain('A $0.00')
      expect(current.text()).toContain('U $0.00')
    })

    it('同窗口原位统计修正保留原采样时间并同步完整估算', async () => {
      const usage = reactive(bucketUsage([bucketWindow('gemini_weekly')]))
      const progress = usage.antigravity_quota_groups![0].windows[0]
      const sampledAt = progress.utilization_sampled_at
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(300001)
      progress.window_stats!.requests = 99
      await wrapper.vm.$nextTick()
      const current = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(current.text()).toContain('99 req')
      expect(current.attributes('data-stale')).toBe('false')
      expect(current.attributes('data-sampled-at')).toBe(sampledAt)
      expect(progress.utilization_sampled_at).toBe(sampledAt)
      expect(wrapper.get(currentSelector).text()).toContain('495 req')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('两个周期共享统计各一份，三族预测与实际历史跟随当前来源且切源折叠', async () => {
      const usage = bucketUsage()
      for (const [index, group] of usage.antigravity_quota_groups!.entries()) {
        group.windows.unshift(bucketWindow(`${group.key}_5h`, index + 4, {
          window: '5h', window_minutes: 300, resets_at: new Date(baseTime + 3600000).toISOString()
        }))
      }
      usage.seven_day = { utilization: 20, resets_at: null, remaining_seconds: 0,
        window_stats: { requests: 999999, tokens: 999999, cost: 999999, user_cost: 999999 } }
      const original = JSON.stringify(usage)
      const wrapper = mountBuckets(usage, true)
      await wrapper.setProps({ todayStats: { requests: 888888, tokens: 888888, cost: 888888, user_cost: 88.88 } })
      await flushPromises()
      const todaySummary = wrapper.get('[data-testid="antigravity-today-stats"]')
      expect(todaySummary.text().replace(/\s+/g, ' ')).toContain('888.9K req · 888.9K ·')
      expect(todaySummary.get('[title="usage.accountBilled"]').text()).toBe('A $888888.00')
      expect(todaySummary.get('[title="usage.userBilled"]').text()).toBe('· U $88.88')
      const periods = wrapper.findAll('[data-testid="antigravity-quota-period"]')
      expect(periods.map(period => period.attributes('data-window'))).toEqual(['5h', 'weekly'])
      expect(periods.map(period => period.findAll(windowSelector).map(bar => bar.findComponent(UsageProgressBar).props('label'))))
        .toEqual([['Gemini', 'Claude', 'Argon'], ['Gemini', 'Claude', 'Argon']])
      expect(wrapper.findAll(windowSelector)).toHaveLength(6)
      expect(wrapper.findAll(currentSelector)).toHaveLength(1)
      expect(wrapper.findAll('[data-testid="antigravity-period-stats"]')).toHaveLength(2)
      const shortStats = periods[0].get('[data-testid="antigravity-period-stats"]')
      expect(shortStats.text()).toContain('80 req')
      const weekly = periods[1]
      const shared = weekly.get('[data-testid="antigravity-period-stats"]')
      const sharedNode = shared.element
      const rowNodes = weekly.findAll(windowSelector).map(row => row.element)
      const ids: string[] = []
      for (const [bucket, multiplier] of [['gemini_weekly', 1], ['3p_weekly', 3], ['gemini-argon-wtu_weekly', 2]] as const) {
        const source = weekly.findAll(windowSelector).find(row => row.attributes('data-bucket-id') === bucket)!
        await source.get('[data-testid="usage-progress-label"]').trigger('mouseover')
        const row = weekly.get(currentSelector)
        expect(row.findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
          `${100 * multiplier} req`, `${multiplier.toFixed(1)}K`, `A $${multiplier.toFixed(2)}`, `U $${(0.5 * multiplier).toFixed(2)}`
        ])
        expect(shared.text()).toContain(`${20 * multiplier} req`)
        expect(shared.attributes('data-bucket-id')).toBe(bucket)
        expect(source.findComponent(UsageProgressBar).props('windowStats')).toBeUndefined()
        expect(row.attributes('aria-expanded')).toBe('false')
        const id = row.attributes('aria-controls')
        ids.push(id)
        expect(id).toContain(`quota-prediction-history-${wrapper.props('account').id}-antigravity-weekly-`)
        await row.trigger('click')
        expect(weekly.get('[role="region"]').attributes('id')).toBe(id)
        const entries = weekly.findAll(historySelector)
        expect(entries).toHaveLength(2)
        expect(entries[0].text()).toContain(`${70 * multiplier} req`)
        expect(entries[0].text()).toContain(`A $${multiplier.toFixed(2)}`)
        expect(wrapper.findAll('[role="region"]')).toHaveLength(1)
        expect(weekly.get('[data-testid="antigravity-period-stats"]').element).toBe(sharedNode)
        expect(weekly.findAll(windowSelector).map(row => row.element)).toEqual(rowNodes)
        expect(shortStats.text()).toContain('80 req')
      }
      expect(new Set(ids).size).toBe(3)
      await weekly.trigger('mouseleave')
      expect(shared.attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(wrapper.findAll('[role="region"]')).toHaveLength(0)
      expect(wrapper.text()).not.toContain('999')
      for (const period of periods) {
        expect(period.text()).not.toContain('888')
        expect(period.find('[data-testid="antigravity-today-stats"]').exists()).toBe(false)
      }
      expect(JSON.stringify(usage)).toBe(original)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('完整桶 key 在重排和采样刷新后保留各自展开，新桶与新账号状态隔离', async () => {
      const usage = bucketUsage()
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const argon = () => wrapper.findAll(windowSelector).find(window => window.attributes('data-bucket-id') === 'gemini-argon-wtu_weekly')!
      const argonNode = argon().element
      const periodNode = wrapper.get('[data-testid="antigravity-quota-period"]').element
      await argon().get('[data-testid="usage-progress-track"]').trigger('mouseover')
      await wrapper.get(currentSelector).trigger('click')
      const id = wrapper.get('[role="region"]').attributes('id')
      await wrapper.setProps({ batchedUsageLoading: true })
      expect(argon().element).toBe(argonNode)
      expect(wrapper.get('[role="region"]').attributes('id')).toBe(id)
      const reordered = { ...usage, antigravity_quota_groups: [...usage.antigravity_quota_groups!].reverse() }
      await wrapper.setProps({ batchedUsage: reordered, batchedUsageLoading: false })
      expect(wrapper.get('[role="region"]').attributes('id')).toBe(id)
      expect(argon().element).toBe(argonNode)
      expect(wrapper.get('[data-testid="antigravity-quota-period"]').element).toBe(periodNode)
      expect(wrapper.findAll('[role="region"]')).toHaveLength(1)
      const fresh = bucketUsage([bucketWindow('gemini-argon-wtu_weekly', 2, { utilization: 40 })])
      await wrapper.setProps({ batchedUsage: fresh })
      expect(wrapper.get('[role="region"]').attributes('id')).toBe(id)
      expect(argon().element).toBe(argonNode)
      expect(wrapper.get('[data-testid="antigravity-quota-period"]').element).toBe(periodNode)
      fresh.antigravity_quota_groups![0].windows[0] = bucketWindow('gemini-argon-new_weekly', 2)
      await wrapper.setProps({ batchedUsage: { ...fresh } })
      expect(wrapper.findAll('[role="region"]')).toHaveLength(0)
      await wrapper.get(currentSelector).trigger('click')
      const previousId = wrapper.get(currentSelector).attributes('aria-controls')
      await wrapper.setProps({ account: makeAccount({ id: ++accountID }), batchedUsage: bucketUsage() })
      expect(wrapper.findAll('[role="region"]')).toHaveLength(0)
      expect(wrapper.get(currentSelector).attributes('aria-controls')).not.toBe(previousId)
    })

    it('真实采样同窗口持续展示，缓存读取保留采样与历史交互', async () => {
      const usage = bucketUsage()
      const wrapper = mountBuckets(usage)
      await flushPromises()
      expect(wrapper.findAll(currentSelector)).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(300000)
      expect(wrapper.findAll(currentSelector)).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(wrapper.find(currentSelector).exists()).toBe(true)
      expect(wrapper.findAll('[data-testid="prediction-history-latest"]')).toHaveLength(0)
      await wrapper.setProps({ batchedUsage: { ...usage, updated_at: new Date(Date.now()).toISOString() } })
      expect(wrapper.find(currentSelector).exists()).toBe(true)
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-sampled-at')).toBe(new Date(baseTime).toISOString())
      await wrapper.get(currentSelector).trigger('click')
      expect(wrapper.findAll('[role="region"]')).toHaveLength(1)
      expect(wrapper.findAll(historySelector)).toHaveLength(2)
    })

    it.each([['5h', 300], ['weekly', 10080]] as const)('%s 同窗口保留完整统计，新样本整体更新且不随样本年龄失效', async (period, minutes) => {
      const progress = bucketWindow('gemini-argon-wtu_weekly', 2, {
        window: period, window_minutes: minutes, resets_at: new Date(baseTime + 3600000).toISOString()
      })
      const usage = bucketUsage([progress])
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const stats = () => wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats)
      const sharedNode = stats().element
      expect(stats().text()).toContain('40 req')
      expect(stats().text()).toContain('A $0.40')
      expect(stats().text()).toContain('U $0.20')
      expect(stats().props('showEmptyStats')).toBe(period !== '5h')
      expect(wrapper.findComponent(UsageProgressBar).text()).not.toContain('req')
      await vi.advanceTimersByTimeAsync(300000)
      expect(stats().props('windowStats')).toEqual(progress.window_stats)
      expect(stats().element).toBe(sharedNode)
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-stale')).toBe('false')
      await vi.advanceTimersByTimeAsync(1)
      expect(stats().props('windowStats')).toEqual(progress.window_stats)
      expect(stats().props('showEmptyStats')).toBe(period !== '5h')
      expect(stats().text()).toContain('40 req')
      expect(stats().text()).toContain('A $0.40')
      const pending = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(pending.attributes('data-stale')).toBe('false')
      expect(pending.attributes('title')).not.toContain('statsPendingRefresh')
      expect(pending.attributes('data-sampled-at')).toBe(progress.utilization_sampled_at)
      expect(pending.attributes('aria-label')).toBe(pending.attributes('title'))
      expect(wrapper.findComponent(UsageProgressBar).text()).toContain('20%')
      await wrapper.setProps({ batchedUsage: { ...usage, updated_at: new Date(Date.now()).toISOString() } })
      expect(stats().props('windowStats')).toEqual(progress.window_stats)
      const fresh = { ...progress, utilization_sampled_at: new Date(Date.now()).toISOString(),
        window_stats: { requests: 55, tokens: 550, cost: 0.55, user_cost: 0.25 } }
      await wrapper.setProps({ batchedUsage: bucketUsage([fresh]) })
      expect(stats().text()).toContain('55 req')
      expect(stats().text()).toContain('A $0.55')
      expect(pending.attributes('data-stale')).toBe('false')
      await vi.advanceTimersByTimeAsync(300001)
      expect(stats().props('windowStats')).toEqual(fresh.window_stats)
      expect(pending.attributes('data-stale')).toBe('false')
      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
    })

    it('各桶按各自真实reset清理统计，其他桶完整快照与历史继续可用', async () => {
      const windows = [
        bucketWindow('gemini_weekly', 1, { resets_at: new Date(baseTime + 60000).toISOString() }),
        bucketWindow('gemini-argon-wtu_weekly', 2, { utilization_sampled_at: new Date(baseTime - 290000).toISOString() }),
        bucketWindow('3p_weekly', 3)
      ]
      const wrapper = mountBuckets(bucketUsage(windows), true)
      await flushPromises()
      const hasStats = async () => {
        const values: boolean[] = []
        for (const bucket of ['gemini_weekly', 'gemini-argon-wtu_weekly', '3p_weekly']) {
          await wrapper.get(`${windowSelector}[data-bucket-id="${bucket}"] [data-testid="usage-progress-label"]`).trigger('mouseover')
          values.push(Boolean(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')))
        }
        return values
      }
      expect(await hasStats()).toEqual([true, true, true])
      await vi.advanceTimersByTimeAsync(10001)
      expect(await hasStats()).toEqual([true, true, true])
      await wrapper.get(`${windowSelector}[data-bucket-id="gemini-argon-wtu_weekly"] [data-testid="usage-progress-label"]`).trigger('mouseover')
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-stale')).toBe('false')
      await vi.advanceTimersByTimeAsync(49999)
      expect(await hasStats()).toEqual([false, true, true])
      await wrapper.get(`${windowSelector}[data-bucket-id="gemini_weekly"] [data-testid="usage-progress-label"]`).trigger('mouseover')
      expect(wrapper.findAll('[data-testid="antigravity-period-stats"] [class~="gap-1.5"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
      await vi.advanceTimersByTimeAsync(240001)
      expect(await hasStats()).toEqual([false, true, true])
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(3)
      expect(wrapper.get(currentSelector).text()).toContain('300 req')
      await wrapper.get(`${windowSelector}[data-bucket-id="gemini_weekly"] [data-testid="usage-progress-label"]`).trigger('mouseover')
      expect(wrapper.findAll('[data-testid="prediction-history-latest"]')).toHaveLength(1)
      expect(wrapper.find(currentSelector).exists()).toBe(false)
    })

    it('鼠标通路与周期内部移动保留来源，离开恢复默认且多账户隔离', async () => {
      const usage = bucketUsage()
      for (const group of usage.antigravity_quota_groups!) {
        group.windows.unshift(bucketWindow(`${group.key}_5h`, 4, {
          window: '5h', window_minutes: 300, resets_at: new Date(baseTime + 3600000).toISOString()
        }))
      }
      const wrapper = mountBuckets(usage, true)
      const otherAccount = mountBuckets(usage, true)
      await flushPromises()
      const period = (window: string) => wrapper.get(`[data-testid="antigravity-quota-period"][data-window="${window}"]`)
      const row = (bucket: string) => wrapper.get(`${windowSelector}[data-bucket-id="${bucket}"]`)
      const summary = (window = 'weekly') => period(window).get('[data-testid="antigravity-period-stats"]')
      const claude = row('3p_weekly').get('[data-testid="usage-progress-label"]')
      expect(claude.text()).toBe('Claude')
      expect(claude.attributes('title') || row('3p_weekly').findComponent(UsageProgressBar).attributes('title')).toContain('7d')
      expect(claude.attributes('aria-label')).toContain('3p_weekly')
      expect(claude.attributes('tabindex')).toBe('0')
      await claude.trigger('mouseover')
      expect(claude.attributes('aria-pressed')).toBe('true')
      expect(summary().attributes('data-bucket-id')).toBe('3p_weekly')
      await row('gemini_weekly').trigger('mouseover')
      await summary().trigger('mouseover')
      expect(summary().attributes('data-bucket-id')).toBe('3p_weekly')
      await period('weekly').get(currentSelector).trigger('click')
      const history = period('weekly').get('[role="region"]')
      expect(summary().attributes('data-bucket-id')).toBe('3p_weekly')
      expect(history.text()).toContain('210 req')
      await row('gemini-argon-wtu_5h').get('[data-testid="usage-progress-track"]').trigger('mouseover')
      expect(summary('5h').attributes('data-bucket-id')).toBe('gemini-argon-wtu_5h')
      expect(summary().attributes('data-bucket-id')).toBe('3p_weekly')
      expect(otherAccount.get('[data-testid="antigravity-quota-period"][data-window="weekly"] [data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(otherAccount.get(currentSelector).attributes('aria-controls')).not.toBe(period('weekly').get(currentSelector).attributes('aria-controls'))
      await period('5h').trigger('mouseleave')
      expect(summary('5h').attributes('data-bucket-id')).toBe('gemini_5h')
      expect(summary().attributes('data-bucket-id')).toBe('3p_weekly')
      await period('weekly').trigger('mouseleave')
      expect(summary().attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(period('weekly').find('[role="region"]').exists()).toBe(false)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it.each([
      ['hover', false], ['focus', false], ['hover', true], ['focus', true]
    ] as const)('混合输入先离开%s，同桶=%s，保留另一端来源，双方离开才默认', async (firstLeave, sameBucket) => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      const other = mountBuckets(bucketUsage(), true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const summary = period.get('[data-testid="antigravity-period-stats"]')
      const focused = period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`)
      focusElement(focused.element)
      await wrapper.vm.$nextTick()
      const hoveredBucket = sameBucket ? '3p_weekly' : 'gemini-argon-wtu_weekly'
      await period.get(`${windowSelector}[data-bucket-id="${hoveredBucket}"] [data-testid="usage-progress-track"]`).trigger('mouseover')
      expect(summary.attributes('data-bucket-id')).toBe(hoveredBucket)
      const focusOutside = async () => {
        focusElement(wrapper.get('[data-testid="antigravity-active-query"]').element)
        await wrapper.vm.$nextTick()
      }
      if (firstLeave === 'hover') {
        await period.trigger('mouseleave')
        expect(summary.attributes('data-bucket-id')).toBe('3p_weekly')
        expect(document.activeElement).toBe(focused.element)
        await focusOutside()
      } else {
        await focusOutside()
        expect(summary.attributes('data-bucket-id')).toBe(hoveredBucket)
        await period.trigger('mouseleave')
      }
      expect(summary.attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(other.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('刷新分别校验hover与focus来源，移除其中一端的桶仍保留另一端有效桶', async () => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      focusElement(period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`).element)
      await period.get(`${windowSelector}[data-bucket-id="gemini-argon-wtu_weekly"] [data-testid="usage-progress-track"]`).trigger('mouseover')
      const summary = period.get('[data-testid="antigravity-period-stats"]')
      const claudeNode = period.get(`${windowSelector}[data-bucket-id="3p_weekly"]`).element
      expect(summary.attributes('data-bucket-id')).toBe('gemini-argon-wtu_weekly')
      await wrapper.setProps({ batchedUsage: bucketUsage([bucketWindow('gemini_weekly'), bucketWindow('3p_weekly', 3)]) })
      expect(summary.attributes('data-bucket-id')).toBe('3p_weekly')
      expect(period.get(`${windowSelector}[data-bucket-id="3p_weekly"]`).element).toBe(claudeNode)
      await wrapper.setProps({ batchedUsage: bucketUsage([bucketWindow('gemini_weekly')]) })
      expect(summary.attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(wrapper.findAll(windowSelector)).toHaveLength(1)
    })

    it.each([
      ['gemini_weekly', 1, 0, 'Enter'], ['gemini_weekly', 1, 1, ' '],
      ['3p_weekly', 3, 2, 'Enter'], ['3p_weekly', 3, 3, ' '],
      ['gemini-argon-wtu_weekly', 2, 4, 'Enter'], ['gemini-argon-wtu_weekly', 2, 5, ' ']
    ] as const)('按真实Tab顺序到%s的第%s族/%s位置，%s激活聚焦同源历史', async (bucket, multiplier, tabCount, key) => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const summary = period.get('[data-testid="antigravity-period-stats"]')
      const controls = period.get('[data-testid="antigravity-period-prediction"]')
      const first = period.get('[data-testid="usage-progress-label"]')
      focusElement(first.element)
      await wrapper.vm.$nextTick()
      for (let index = 0; index < tabCount; index++) await tabForward(wrapper)
      const source = document.activeElement as HTMLElement
      expect(source.closest(windowSelector)?.getAttribute('data-bucket-id')).toBe(bucket)
      expect(source.getAttribute('aria-controls')).toBe(controls.attributes('id'))
      expect(source.getAttribute('aria-label')).toContain('admin.accounts.usageWindow.predictionHistory')
      expect(summary.attributes('data-bucket-id')).toBe(bucket)
      source.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }))
      await flushPromises()
      const trigger = period.get(currentSelector)
      expect(document.activeElement).toBe(trigger.element)
      expect(summary.attributes('data-bucket-id')).toBe(bucket)
      expect(controls.attributes('aria-label')).toContain(bucket)
      expect(trigger.attributes('aria-controls')).toContain(bucket)
      expect(trigger.attributes('aria-expanded')).toBe('false')
      await trigger.trigger('click')
      const history = period.get('[role="region"]')
      expect(history.text()).toContain(`${70 * multiplier} req`)
      expect(await tabForward(wrapper)).toBe(history.element)
      await period.trigger('mouseleave')
      expect(summary.attributes('data-bucket-id')).toBe(bucket)
      expect(document.activeElement).toBe(history.element)
      expect(await tabForward(wrapper)).toBe(wrapper.get('[data-testid="antigravity-active-query"]').element)
      expect(summary.attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('依次Tab经过全部桶后仍可进入末桶历史，已有历史聚焦时保留鼠标源', async () => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const first = period.get('[data-testid="usage-progress-label"]')
      focusElement(first.element)
      await wrapper.vm.$nextTick()
      for (let index = 0; index < 6; index++) await tabForward(wrapper)
      expect(document.activeElement).toBe(period.get(currentSelector).element)
      const summary = period.get('[data-testid="antigravity-period-stats"]')
      expect(summary.attributes('data-bucket-id')).toBe('gemini-argon-wtu_weekly')
      await period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-track"]`).trigger('mouseover')
      expect(summary.attributes('data-bucket-id')).toBe('3p_weekly')
      expect(await tabForward(wrapper)).toBe(wrapper.get('[data-testid="antigravity-active-query"]').element)
      expect(summary.attributes('data-bucket-id')).toBe('3p_weekly')
      await period.trigger('mouseleave')
      expect(summary.attributes('data-bucket-id')).toBe('gemini_weekly')
    })

    it.each(['5h', 'weekly'])('%s 无历史时Enter/Space保持原生焦点且不生成历史入口', async window => {
      const progress = bucketWindow('3p_weekly', 3, { window, prediction: undefined,
        window_minutes: window === '5h' ? 300 : 10080, resets_at: new Date(baseTime + 3600000).toISOString() })
      const wrapper = mountBuckets(bucketUsage([progress]), true, true)
      await flushPromises()
      const source = wrapper.get('[data-testid="usage-progress-label"]')
      focusElement(source.element)
      await wrapper.vm.$nextTick()
      for (const key of ['Enter', ' ']) {
        await source.trigger('keydown', { key })
        await flushPromises()
        expect(document.activeElement).toBe(source.element)
      }
      expect(wrapper.find('button[aria-controls]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      if (window === '5h') expect(source.attributes('aria-controls')).toBeUndefined()
    })

    it.each(['usage-progress-label', 'usage-progress-track'])('%s的纯合成click激活同源历史且不会留下hover来源', async testId => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const source = period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="${testId}"]`)
      expect(document.activeElement).toBe(document.body)
      source.element.dispatchEvent(new MouseEvent('click', { detail: 0, bubbles: true, cancelable: true }))
      await flushPromises()
      const trigger = period.get(currentSelector)
      expect(document.activeElement).toBe(trigger.element)
      expect(trigger.attributes('aria-controls')).toContain('3p_weekly')
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      expect(await tabForward(wrapper)).toBe(wrapper.get('[data-testid="antigravity-active-query"]').element)
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
    })

    it.each(['5h', 'weekly'])('%s无历史的纯合成click聚焦来源，离焦后回默认', async window => {
      const windows = ['gemini_weekly', '3p_weekly'].map(bucket => bucketWindow(bucket, 1, {
        window, prediction: undefined, window_minutes: window === '5h' ? 300 : 10080,
        resets_at: new Date(baseTime + 3600000).toISOString()
      }))
      const wrapper = mountBuckets(bucketUsage(windows), true, true)
      await flushPromises()
      const source = wrapper.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`)
      source.element.dispatchEvent(new MouseEvent('click', { detail: 0, bubbles: true, cancelable: true }))
      await flushPromises()
      expect(document.activeElement).toBe(source.element)
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      focusElement(wrapper.get('[data-testid="antigravity-active-query"]').element)
      await wrapper.vm.$nextTick()
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
    })

    it('纯mouseover只切来源，pointer click与键盘使用同一历史激活路径', async () => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const source = period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-track"]`)
      await source.trigger('mouseover')
      expect(document.activeElement).toBe(document.body)
      expect(period.get(currentSelector).attributes('aria-expanded')).toBe('false')
      source.element.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true, cancelable: true }))
      await flushPromises()
      expect(document.activeElement).toBe(period.get(currentSelector).element)
      expect(period.get(currentSelector).attributes('aria-controls')).toContain('3p_weekly')
      expect(await tabForward(wrapper)).toBe(wrapper.get('[data-testid="antigravity-active-query"]').element)
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      await period.trigger('mouseleave')
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
    })

    it.each(['hover', 'refresh'])('%s卸载聚焦的历史区域且未发focusout时，清理失效focus来源', async change => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const source = period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`)
      focusElement(source.element)
      await source.trigger('keydown', { key: 'Enter' })
      await period.get(currentSelector).trigger('click')
      const history = period.get('[role="region"]')
      focusElement(history.element)
      await wrapper.vm.$nextTick()
      expect(document.activeElement).toBe(history.element)
      const focusout = vi.fn()
      period.element.addEventListener('focusout', focusout)
      if (change === 'hover') {
        await period.get(`${windowSelector}[data-bucket-id="gemini-argon-wtu_weekly"] [data-testid="usage-progress-track"]`).trigger('mouseover')
      } else {
        const usage = bucketUsage()
        usage.antigravity_quota_groups!.find(group => group.key === '3p')!.windows[0].prediction!.recent_resets = []
        await wrapper.setProps({ batchedUsage: usage })
      }
      await flushPromises()
      expect(history.element.isConnected).toBe(false)
      expect(document.activeElement).toBe(document.body)
      expect(focusout).not.toHaveBeenCalled()
      const summary = period.get('[data-testid="antigravity-period-stats"]')
      expect(summary.attributes('data-bucket-id')).toBe(change === 'hover' ? 'gemini-argon-wtu_weekly' : 'gemini_weekly')
      await period.trigger('mouseleave')
      expect(summary.attributes('data-bucket-id')).toBe('gemini_weekly')
    })

    it.each([1, 3])('周当前零统计与%s条已结束历史共存，三族切换隔离且最新记录不重复', async historyCount => {
      const buckets = [['gemini_weekly', 1], ['3p_weekly', 3], ['gemini-argon-wtu_weekly', 2]] as const
      const usage = bucketUsage(buckets.map(([bucket, multiplier]) => {
        const progress = bucketWindow(bucket, multiplier, {
          utilization: 0, window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 }
        })
        progress.prediction!.recent_resets = Array.from({ length: historyCount }, (_, index) => bucketHistory(multiplier, index))
        return progress
      }))
      const original = JSON.stringify(usage)
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      for (const [bucket, multiplier] of buckets) {
        await period.get(`${windowSelector}[data-bucket-id="${bucket}"] [data-testid="usage-progress-label"]`).trigger('mouseover')
        const current = period.get('[data-testid="antigravity-period-stats"]')
        expect(current.attributes('data-bucket-id')).toBe(bucket)
        expect(current.findAll('[class~="gap-1.5"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
        expect(period.find(currentSelector).exists()).toBe(false)
        const latest = period.get('[data-testid="prediction-history-latest"]')
        expect(latest.text()).toContain(`${70 * multiplier} req`)
        expect(period.findAll(historySelector)).toHaveLength(0)
        if (historyCount === 1) {
          expect(latest.element.tagName).toBe('DIV')
          expect(period.find('[role="region"]').exists()).toBe(false)
        } else {
          expect(latest.attributes('aria-expanded')).toBe('false')
          await latest.trigger('click')
          const entries = period.findAll(historySelector)
          expect(entries).toHaveLength(historyCount - 1)
          expect(entries.map(entry => entry.findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())))
            .toEqual([1, 2].map(index => [
              `${70 * multiplier + index} req`, `${multiplier.toFixed(1)}K`,
              `A $${multiplier.toFixed(2)}`, `U $${(2 * multiplier).toFixed(2)}`
            ]))
          expect(period.findAll('[role="region"]')).toHaveLength(1)
          expect(current.findAll('[class~="gap-1.5"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
        }
      }
      expect(JSON.stringify(usage)).toBe(original)
      expect(getUsage).not.toHaveBeenCalled()
      expect(getStats).not.toHaveBeenCalled()
    })

    it('只有一条最新历史时键盘激活聚焦同源可访问容器', async () => {
      const progress = bucketWindow('3p_weekly', 3, { window_stats: null })
      progress.prediction!.recent_resets = [bucketHistory(3, 0)]
      const wrapper = mountBuckets(bucketUsage([progress]), true, true)
      await flushPromises()
      const source = wrapper.get('[data-testid="usage-progress-track"]')
      focusElement(source.element)
      await source.trigger('keydown', { key: 'Enter' })
      await flushPromises()
      const prediction = wrapper.get('[data-testid="antigravity-period-prediction"]')
      expect(document.activeElement).toBe(prediction.element)
      expect(prediction.attributes('id')).toBe(source.attributes('aria-controls'))
      expect(prediction.attributes('aria-label')).toContain('3p_weekly')
      expect(prediction.get('[data-testid="prediction-history-latest"]').text()).toContain('210 req')
      expect(prediction.find('button').exists()).toBe(false)
    })

    it('未知桶和周期保留稳定顺序，无Gemini时选首个真实桶，缺失统计不借其它来源', async () => {
      const windows = [
        bucketWindow('future_monthly', 8, { window: 'monthly', window_minutes: 43200 }),
        bucketWindow('gemini-argon-wtu_weekly', 2),
        bucketWindow('3p_weekly', 3, { window_stats: null }),
        bucketWindow('unknown_weekly', 4),
        bucketWindow('future_fortnight', 5, { window: 'fortnight', window_minutes: 20160 }),
        bucketWindow('gemini-argon-wtu_5h', 6, { window: '5h', window_minutes: 300, resets_at: new Date(baseTime + 3600000).toISOString() })
      ]
      const usage = bucketUsage(windows)
      const wrapper = mountBuckets(usage, true)
      await wrapper.setProps({ todayStats: { requests: 777777, tokens: 777777, cost: 777777, user_cost: 77.77 } })
      await flushPromises()
      const todaySummary = wrapper.get('[data-testid="antigravity-today-stats"]')
      expect(todaySummary.text().replace(/\s+/g, ' ')).toContain('777.8K req · 777.8K ·')
      expect(todaySummary.get('[title="usage.accountBilled"]').text()).toBe('A $777777.00')
      expect(todaySummary.get('[title="usage.userBilled"]').text()).toBe('· U $77.77')
      const periods = wrapper.findAll('[data-testid="antigravity-quota-period"]')
      expect(periods.map(period => period.attributes('data-window'))).toEqual(['5h', 'weekly', 'monthly', 'fortnight'])
      const weekly = periods[1]
      expect(weekly.findAll(windowSelector).map(row => row.attributes('data-bucket-id')))
        .toEqual(['3p_weekly', 'gemini-argon-wtu_weekly', 'unknown_weekly'])
      const summary = weekly.get('[data-testid="antigravity-period-stats"]')
      expect(summary.attributes('data-bucket-id')).toBe('3p_weekly')
      expect(summary.get('[data-testid="usage-stats-source"]').text()).toBe('Claude')
      expect(summary.findAll('[class~="gap-1.5"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label')))
        .toEqual(['Argon', 'Claude', 'Argon', 'unknown_weekly', 'future_monthly', 'future_fortnight'])
      await weekly.get(`${windowSelector}[data-bucket-id="unknown_weekly"] [data-testid="usage-progress-track"]`).trigger('mouseover')
      expect(summary.text()).toContain('80 req')
      expect(summary.attributes('data-bucket-id')).toBe('unknown_weekly')
      expect(summary.get('[data-testid="usage-stats-source"]').attributes('title')).toBe('unknown_weekly')
      expect(summary.get('[data-testid="usage-stats-source"]').classes()).toContain('w-[44px]')
      await weekly.trigger('mouseleave')
      expect(summary.findAll('[class~="gap-1.5"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
      expect(summary.attributes('data-bucket-id')).toBe('3p_weekly')
      for (const period of periods) {
        expect(period.text()).not.toContain('777')
        expect(period.find('[data-testid="antigravity-today-stats"]').exists()).toBe(false)
      }
      expect(periods[0].get('[data-testid="antigravity-period-stats"]').text()).toContain('120 req')
      expect(periods[2].get('[data-testid="usage-progress-label"]').attributes('aria-label')).toContain('monthly')
    })

    it('实际零统计可见，未知或非法比例不生成条目，刷新移除当前桶回退且保留有效节点', async () => {
      const zero = bucketWindow('gemini_weekly', 1, {
        utilization: 0, window_stats: { requests: 0, tokens: 0, cost: 0, user_cost: 0 }
      })
      const usage = bucketUsage([zero, bucketWindow('3p_weekly', 3), bucketWindow('gemini-argon-wtu_weekly', 2)])
      const invalid = [undefined, null, -1, Number.NaN, Number.POSITIVE_INFINITY].map((utilization, index) => ({
        key: `invalid-${index}`, name: 'invalid', windows: [{ ...bucketWindow(`invalid-${index}`), utilization }]
      }))
      usage.antigravity_quota_groups!.push(...invalid as AntigravityQuotaGroup[])
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const summary = period.get('[data-testid="antigravity-period-stats"]')
      const summaryNode = summary.element
      const geminiNode = period.get(`${windowSelector}[data-bucket-id="gemini_weekly"]`).element
      expect(wrapper.findAll(windowSelector)).toHaveLength(3)
      expect(summary.findAll('[class~="gap-1.5"] > span').map(tag => tag.text()))
        .toEqual(['0 req', '0', 'A $0.00', 'U $0.00'])
      expect(wrapper.find(currentSelector).exists()).toBe(false)
      await period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`).trigger('mouseover')
      await wrapper.get(currentSelector).trigger('click')
      expect(wrapper.find('[role="region"]').exists()).toBe(true)
      await wrapper.setProps({ batchedUsage: bucketUsage([bucketWindow('gemini-argon-wtu_weekly', 2), zero]) })
      expect(summary.attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(wrapper.find('[role="region"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="antigravity-quota-period"]').element).toBe(period.element)
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').element).toBe(summaryNode)
      expect(wrapper.get(`${windowSelector}[data-bucket-id="gemini_weekly"]`).element).toBe(geminiNode)
    })

    it.each([{}, { paidTier: { id: 'g1-pro-tier' } }, { currentTier: { id: 'future-tier' } }])('不合格警告独立于tier且用量列不重复等级 %j', async tier => {
      const wrapper = mountBuckets()
      await wrapper.setProps({ account: makeAccount({ id: wrapper.props('account').id,
        extra: { load_code_assist: { ...tier, ineligibleTiers: [{ reason: 'blocked' }] } } }) })
      await flushPromises()
      const warning = wrapper.get('[data-testid="antigravity-ineligible-warning"]')
      expect(warning.attributes('aria-label')).toBe('admin.accounts.ineligibleWarning')
      expect(warning.attributes('tabindex')).toBe('0')
      expect(wrapper.text()).not.toContain('admin.accounts.tier.')
      expect(wrapper.findAll(windowSelector)).toHaveLength(3)
    })

    it('Antigravity 过期实际历史明确标记，最新记录和展开记录均不展示旧费用', async () => {
      const window = bucketWindow('gemini-argon-wtu_weekly', 2)
      window.prediction!.recent_resets[0].stats_stale = true
      window.prediction!.recent_resets[1].stats_unavailable = true
      const usage = bucketUsage([window])
      const original = JSON.stringify(usage)
      const wrapper = mountBuckets(usage)
      await flushPromises()
      await wrapper.get(currentSelector).trigger('click')
      const entries = wrapper.findAll(historySelector)
      expect(entries[0].text()).toContain('predictionStatsStale')
      expect(entries[0].text()).not.toContain('140 req')
      expect(entries[0].text()).not.toContain('A $2.00')
      expect(entries[1].text()).toContain('predictionStatsUnavailable')
      expect(entries[1].text()).not.toContain('141 req')
      const noCurrent = { ...window, window_stats: null,
        prediction: { ...window.prediction!, current: null } }
      const historyOnly = mountBuckets(bucketUsage([noCurrent]))
      await flushPromises()
      const latest = historyOnly.get('[data-testid="prediction-history-latest"]')
      expect(latest.text()).toContain('predictionStatsStale')
      expect(latest.text()).not.toContain('140 req')
      expect(latest.text()).not.toContain('A $2.00')
      const restored = { ...noCurrent, prediction: { ...noCurrent.prediction,
        recent_resets: noCurrent.prediction.recent_resets.map(entry => ({ ...entry, stats_stale: false, stats_unavailable: false })) } }
      await historyOnly.setProps({ batchedUsage: bucketUsage([restored]) })
      expect(historyOnly.get('[data-testid="prediction-history-latest"]').text()).toContain('140 req')
      expect(historyOnly.get('[data-testid="prediction-history-latest"]').text()).not.toContain('predictionStatsStale')
      expect(JSON.stringify(usage)).toBe(original)
    })

    it('默认共享预测组件保持既有 stale 历史展示，仅 opt-in 时标示统计未更新', async () => {
      const window = bucketWindow('gemini-argon-wtu_weekly', 2, { window_stats: null })
      window.prediction!.current = null
      window.prediction!.recent_resets[0].stats_stale = true
      const shared = mount(QuotaWindowPrediction, { props: { progress: window,
        fallbackWindowMinutes: 10080, sampleMaxAgeMs: 300000, historyId: 'default-stale-history', resetKey: 'default' } })
      try {
        expect(shared.get('[data-testid="prediction-history-latest"]').text()).toContain('140 req')
        expect(shared.text()).not.toContain('predictionStatsStale')
        await shared.setProps({ respectHistoryStatsStale: true })
        expect(shared.get('[data-testid="prediction-history-latest"]').text()).toContain('predictionStatsStale')
        expect(shared.text()).not.toContain('140 req')
        await shared.setProps({ respectHistoryStatsStale: false })
        expect(shared.get('[data-testid="prediction-history-latest"]').text()).toContain('140 req')
      } finally { shared.unmount() }
    })

    it.each([
      { resets_at: null }, { resets_at: 'invalid' }, { window_minutes: 0 }, { window_minutes: undefined },
      { utilization_sampled_at: undefined }, { utilization_sampled_at: new Date(baseTime + 1).toISOString() },
      { window_stats: null, prediction: undefined }, { utilization: 0 }
    ])('无合格当前样本 %j 保留进度与历史而不生成预测', async overrides => {
      const window = bucketWindow('gemini-argon-wtu_weekly', 2, overrides)
      const wrapper = mountBuckets(bucketUsage([window]))
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(1)
      if (overrides.utilization !== 0) expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expect(wrapper.find(currentSelector).exists()).toBe(false)
      expect(wrapper.find('[data-testid="prediction-history-latest"]').exists()).toBe(Boolean(window.prediction))
    })

    it('缺少完整桶身份仅显示真实进度，不启用预测或记录', async () => {
      const usage = bucketUsage([bucketWindow('gemini-argon-wtu_weekly')])
      usage.antigravity_quota_groups![0].windows[0].bucket_id = undefined
      const wrapper = mountBuckets(usage)
      await flushPromises()
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(1)
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expect(wrapper.find(currentSelector).exists()).toBe(false)
      expect(wrapper.find('[data-testid="prediction-history-latest"]').exists()).toBe(false)
    })

    it.each([['5h', 300], ['weekly', 10080]] as const)('%s 同周期nil保留完整快照和原估算，并标明原采样待刷新', async (window, minutes) => {
      const progress = bucketWindow('gemini_weekly', 2, { window, window_minutes: minutes,
        resets_at: new Date(baseTime + 3600000).toISOString() })
      const original = JSON.stringify(progress)
      const wrapper = mountBuckets(bucketUsage([progress]), true)
      await flushPromises()
      const missing = { ...progress, window_stats: null }
      await wrapper.setProps({ batchedUsage: bucketUsage([missing]) })
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.text()).toContain('40 req')
      expect(stats.attributes('data-stale')).toBe('true')
      expect(stats.attributes('data-sampled-at')).toBe(progress.utilization_sampled_at)
      expect(stats.attributes('title')).toContain('statsPendingRefresh')
      expect(stats.attributes('aria-label')).toBe(stats.attributes('title'))
      expect(wrapper.find(currentSelector).exists()).toBe(window === 'weekly')
      if (window === 'weekly') {
        expect(wrapper.findComponent(QuotaWindowPrediction).props('progress')).toMatchObject({
          utilization: progress.utilization, utilization_sampled_at: progress.utilization_sampled_at,
          window_stats: progress.window_stats
        })
      }
      expect(JSON.stringify(progress)).toBe(original)
    })

    it('同周期旧响应保留最新完整配对，缺统计沿用快照且有效统计可恢复', async () => {
      const initial = bucketWindow('gemini_weekly')
      const wrapper = mountBuckets(bucketUsage([initial]), true)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(60000)
      const fresh = bucketWindow('gemini_weekly', 5, { utilization_sampled_at: new Date(Date.now()).toISOString() })
      await wrapper.setProps({ batchedUsage: bucketUsage([fresh]) })
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.text()).toContain('100 req')
      const old = { ...initial, window_stats: { requests: 999, tokens: 999, cost: 999 } }
      await wrapper.setProps({ batchedUsage: bucketUsage([old]) })
      expect(stats.text()).toContain('100 req')
      expect(stats.text()).not.toContain('999')
      expect(stats.attributes('data-sampled-at')).toBe(fresh.utilization_sampled_at)
      expect(stats.attributes('data-stale')).toBe('true')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('estimateEnabled')).toBe(true)
      expect(wrapper.get(currentSelector).text()).toContain('500 req')
      expect(wrapper.find('[data-testid="prediction-history-latest"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('4.9K req')
      await wrapper.setProps({ batchedUsage: bucketUsage([{ ...fresh, window_stats: null }]) })
      expect(stats.attributes('data-stale')).toBe('true')
      await wrapper.setProps({ batchedUsage: bucketUsage([old]) })
      expect(stats.text()).toContain('100 req')
      expect(stats.attributes('data-stale')).toBe('true')
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress').window_stats).not.toEqual(old.window_stats)
      expect(wrapper.findComponent(QuotaWindowPrediction).props('progress').window_stats).toEqual(fresh.window_stats)
      await wrapper.setProps({ batchedUsage: bucketUsage([fresh]) })
      expect(stats.text()).toContain('100 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('500 req')
      await vi.advanceTimersByTimeAsync(1)
      const newer = bucketWindow('gemini_weekly', 6, { utilization_sampled_at: new Date(Date.now()).toISOString() })
      await wrapper.setProps({ batchedUsage: bucketUsage([newer]) })
      expect(stats.text()).toContain('120 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(stats.attributes('data-sampled-at')).toBe(newer.utilization_sampled_at)
      expect(wrapper.get(currentSelector).text()).toContain('600 req')
    })

    it.each([
      { bucket_id: 'new-bucket_weekly' }, { window: 'fortnight', window_minutes: 20160 },
      { resets_at: new Date(baseTime + 2 * 86400000).toISOString() }, { window_minutes: 20160 }
    ])('周期身份或元数据变化%j清理旧快照且回到旧身份也不恢复', async change => {
      const initial = bucketWindow('gemini_weekly')
      const wrapper = mountBuckets(bucketUsage([initial]), true)
      await flushPromises()
      const changed = { ...initial, ...change, window_stats: null }
      await wrapper.setProps({ batchedUsage: bucketUsage([changed]) })
      expect(wrapper.find('[data-testid="antigravity-period-stats"]').exists()).toBe(changed.window === 'weekly')
      expect(wrapper.text()).not.toContain('20 req')
      await wrapper.setProps({ batchedUsage: bucketUsage([{ ...initial, window_stats: null }]) })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
    })

    it('桶删除、账号切换及重新挂载均不恢复其它上下文快照', async () => {
      const initial = bucketWindow('gemini_weekly', 2)
      const wrapper = mountBuckets(bucketUsage([initial]), true)
      const other = mountBuckets(bucketUsage([bucketWindow('gemini_weekly', 3)]), true)
      await flushPromises()
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').text()).toContain('40 req')
      expect(other.get('[data-testid="antigravity-period-stats"]').text()).toContain('60 req')
      await wrapper.setProps({ batchedUsage: bucketUsage([]) })
      await wrapper.setProps({ batchedUsage: bucketUsage([{ ...initial, window_stats: null }]) })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      await wrapper.setProps({ batchedUsage: bucketUsage([initial]) })
      const previousAccount = wrapper.props('account')
      await wrapper.setProps({ account: makeAccount({ id: ++accountID }), batchedUsage: bucketUsage([{ ...initial, window_stats: null }]) })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      await wrapper.setProps({ account: previousAccount })
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      wrapper.unmount()
      const remounted = mountBuckets(bucketUsage([{ ...initial, window_stats: null }]), true)
      expect(remounted.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expect(other.get('[data-testid="antigravity-period-stats"]').text()).toContain('60 req')
    })

    it('恢复可见时保留同窗口快照，并核对真实时钟在精确reset清理', async () => {
      const reset = baseTime + 3600000
      const progress = bucketWindow('gemini_weekly', 2, { resets_at: new Date(reset).toISOString() })
      const wrapper = mountBuckets(bucketUsage([progress]), true)
      await flushPromises()
      vi.setSystemTime(baseTime + 300001)
      document.dispatchEvent(new Event('visibilitychange'))
      await wrapper.vm.$nextTick()
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.text()).toContain('40 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('200 req')
      vi.setSystemTime(reset - 1)
      document.dispatchEvent(new Event('visibilitychange'))
      await wrapper.vm.$nextTick()
      expect(stats.text()).toContain('40 req')
      await vi.advanceTimersByTimeAsync(1)
      expect(stats.findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expect(stats.attributes('data-sampled-at')).toBeUndefined()
      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
    })

    it('5h零值或缺失统计不占位，有用量才显示，始终不渲染预测且周期仅有正常行距', async () => {
      const usage = bucketUsage([bucketWindow('gemini_weekly'), bucketWindow('3p_weekly')])
      for (const group of usage.antigravity_quota_groups!) {
        group.windows.unshift(bucketWindow(`${group.key}_5h`, 2, { window: '5h', window_minutes: 300,
          resets_at: new Date(baseTime + 3600000).toISOString(),
          window_stats: group.key === 'gemini' ? { requests: 0, tokens: 0, cost: 0 } : { requests: 9, tokens: 900, cost: 0.09 } }))
      }
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const short = wrapper.get('[data-testid="antigravity-quota-period"][data-window="5h"]')
      expect(short.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
      expect(short.element.firstElementChild?.getAttribute('data-testid')).toBe('antigravity-quota-window')
      expect(short.findComponent(QuotaWindowPrediction).exists()).toBe(false)
      expect(short.find('[data-testid="antigravity-period-prediction"]').exists()).toBe(false)
      const claude = short.get(`${windowSelector}[data-bucket-id="3p_5h"] [data-testid="usage-progress-content"]`)
      vi.spyOn(claude.element, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 100, 220, 20))
      claude.element.dispatchEvent(new MouseEvent('mouseover', { bubbles: true, clientX: 20, clientY: 110 }))
      await wrapper.vm.$nextTick()
      expect(short.get('[data-testid="antigravity-period-stats"]').text()).toContain('9 req')
      expect(short.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('showEmptyStats')).toBe(false)
      const gemini = short.get(`${windowSelector}[data-bucket-id="gemini_5h"] [data-testid="usage-progress-content"]`)
      gemini.element.dispatchEvent(new MouseEvent('mouseover', { bubbles: true, clientX: 20, clientY: 110 }))
      await wrapper.vm.$nextTick()
      expect(short.get('[data-testid="usage-stats-source"]').text()).toBe('Claude')
      gemini.element.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: 20, clientY: 90 }))
      await wrapper.vm.$nextTick()
      expect(short.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
      await short.trigger('mouseleave')
      expect(short.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
      const missing = structuredClone(usage)
      missing.antigravity_quota_groups![0].windows[0] = { ...missing.antigravity_quota_groups![0].windows[0],
        bucket_id: 'new-gemini-5h', window_stats: null }
      await wrapper.setProps({ batchedUsage: missing })
      expect(short.find('[data-testid="antigravity-period-stats"]').exists()).toBe(false)
      const periods = wrapper.findAll('[data-testid="antigravity-quota-period"]')
      expect(periods.map(period => period.classes())).toEqual([['space-y-1'], ['space-y-1']])
      expect(periods.every(period => period.findAll(windowSelector).every(row => row.classes().join() === 'rounded'))).toBe(true)
      expect(wrapper.get('[data-testid="antigravity-quota-period"][data-window="weekly"] [data-testid="antigravity-period-stats"]').text()).toContain('20 req')
    })

    it('整行触摸选择持续且每周期独立，刷新保留选择，历史显式展开并可切回鼠标键盘', async () => {
      const usage = bucketUsage()
      for (const group of usage.antigravity_quota_groups!) {
        group.windows.unshift(bucketWindow(`${group.key}_5h`, 4, { window: '5h', window_minutes: 300,
          resets_at: new Date(baseTime + 3600000).toISOString() }))
      }
      const wrapper = mountBuckets(usage, true, true)
      await flushPromises()
      const period = (window: string) => wrapper.get(`[data-testid="antigravity-quota-period"][data-window="${window}"]`)
      const row = (bucket: string) => wrapper.get(`${windowSelector}[data-bucket-id="${bucket}"]`)
      const tap = async (bucket: string) => {
        const root = row(bucket).findComponent(UsageProgressBar).element
        for (const type of ['pointerdown', 'pointerup', 'click']) {
          root.dispatchEvent(Object.assign(new MouseEvent(type, { bubbles: true, clientX: 180, clientY: 20, detail: type === 'click' ? 1 : 0 }),
            { pointerType: 'touch', pointerId: 1 }))
        }
        await flushPromises()
      }
      const sourceLabels = (window: string) => period(window).findAll('[data-testid="usage-stats-source"]').map(tag => tag.text())
      expect(sourceLabels('5h')).toEqual(['Gemini'])
      expect(sourceLabels('weekly')).toEqual(['Gemini', 'Gemini'])
      await tap('3p_weekly')
      expect(sourceLabels('weekly')).toEqual(['Claude', 'Claude'])
      expect(sourceLabels('5h')).toEqual(['Gemini'])
      await tap('gemini-argon-wtu_weekly')
      expect(sourceLabels('weekly')).toEqual(['Argon', 'Argon'])
      expect(sourceLabels('5h')).toEqual(['Gemini'])
      await tap('3p_weekly')
      expect(document.activeElement).toBe(document.body)
      expect(period('weekly').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      expect(period('weekly').get(currentSelector).attributes('aria-expanded')).toBe('false')
      await period('weekly').trigger('mouseleave')
      await row('3p_weekly').get('[data-testid="usage-progress-label"]').trigger('mouseover')
      expect(row('3p_weekly').attributes('data-highlighted')).toBe('true')
      await tap('3p_weekly')
      await tap('gemini-argon-wtu_5h')
      expect(period('5h').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini-argon-wtu_5h')
      expect(period('weekly').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      expect(sourceLabels('5h')).toEqual(['Argon'])
      expect(sourceLabels('weekly')).toEqual(['Claude', 'Claude'])
      await period('weekly').get(currentSelector).trigger('click')
      expect(period('weekly').get('[role="region"]').text()).toContain('210 req')
      await wrapper.setProps({ batchedUsage: { ...usage, antigravity_quota_groups: [...usage.antigravity_quota_groups!].reverse() } })
      expect(period('weekly').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      expect(period('weekly').get(currentSelector).attributes('aria-expanded')).toBe('true')
      const mouseTarget = row('3p_weekly').get('[data-testid="usage-progress-content"]')
      mouseTarget.element.dispatchEvent(Object.assign(new MouseEvent('pointerover', { bubbles: true }), { pointerType: 'mouse' }))
      await mouseTarget.trigger('mouseover')
      await period('weekly').trigger('mouseleave')
      expect(period('weekly').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
      focusElement(row('3p_weekly').get('[data-testid="usage-progress-label"]').element)
      await wrapper.vm.$nextTick()
      expect(period('weekly').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      expect(period('5h').get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini-argon-wtu_5h')
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('weekly实际统计保留四tag，预测空态保留容器并在切源后恢复', async () => {
      const noHistory = bucketWindow('gemini_weekly', 2, { prediction: undefined })
      const empty = bucketWindow('3p_weekly', 1, { window_stats: null, prediction: undefined })
      const usage = bucketUsage([noHistory, empty])
      const original = JSON.stringify(usage)
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      const footer = wrapper.get('[data-testid="antigravity-period-prediction"]')
      const statsNode = stats.element
      const footerNode = footer.element
      expect(wrapper.get(currentSelector).text()).toContain('200 req')
      await wrapper.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`).trigger('mouseover')
      const topTags = stats.findAll('[class~="gap-1.5"] > span')
      expect(topTags.map(tag => tag.text())).toEqual(zeroStatsTags)
      expect(stats.get('[data-testid="usage-stats-source"]').text()).toBe('Claude')
      expect(stats.findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expectUnknownPrediction(wrapper)
      expect(footer.findComponent(QuotaWindowPrediction).props('progress')).toMatchObject({ window_stats: null, prediction: undefined })
      await wrapper.get(`${windowSelector}[data-bucket-id="gemini_weekly"] [data-testid="usage-progress-track"]`).trigger('mouseover')
      expect(stats.text()).toContain('40 req')
      expect(wrapper.find(currentSelector).exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(300001)
      expect(stats.text()).toContain('40 req')
      expect(stats.attributes('data-stale')).toBe('false')
      expect(wrapper.get(currentSelector).text()).toContain('200 req')
      await vi.advanceTimersByTimeAsync(Date.parse(noHistory.resets_at!) - Date.now())
      expect(stats.text()).toContain('0 req')
      expectUnknownPrediction(wrapper)
      const cold = mountBuckets(bucketUsage([noHistory]), true)
      expectUnknownPrediction(cold)
      expect(cold.get('[data-testid="antigravity-period-stats"]').findAll('[class~="gap-1.5"] > span').map(tag => tag.text())).toEqual(zeroStatsTags)
      expect(cold.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toBeNull()
      expect(stats.element).toBe(statsNode)
      expect(footer.element).toBe(footerNode)
      expect(JSON.stringify(usage)).toBe(original)
    })

    it('统计前缀使用当前来源与共用灰色tag，选择不改变模型行背景', async () => {
      const wrapper = mountBuckets(bucketUsage(), true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const rows = period.findAll(windowSelector)
      expect(rows.every(row => row.attributes('data-highlighted') === 'false')).toBe(true)
      const claude = period.get(`${windowSelector}[data-bucket-id="3p_weekly"]`)
      await claude.get('[data-testid="usage-progress-percentage"]').trigger('mouseover')
      const content = claude.get('[data-testid="usage-progress-content"]')
      expect(claude.attributes('data-highlighted')).toBe('true')
      expect(content.classes()).toEqual(['flex', 'items-center', 'gap-1', 'w-fit'])
      const stats = period.get('[data-testid="antigravity-period-stats"]')
      const source = stats.get('[data-testid="usage-stats-source"]')
      expect(source.text()).toBe('Claude')
      expect(source.classes()).toEqual(expect.arrayContaining(['w-[44px]', 'truncate', 'text-center', 'text-[9px]', 'text-gray-500', 'dark:text-gray-400']))
      expect(stats.get('[class~="gap-1.5"] > span').classes().every(name => source.classes().includes(name))).toBe(true)
      expect(stats.findComponent(UsageWindowStats).classes()).toContain('gap-1')
      expect(period.get('[data-testid="antigravity-period-prediction"] [data-testid="usage-stats-source"]').text()).toBe('Claude')
      expect(stats.classes()).toContain('overflow-x-auto')
      expect(claude.classes()).toEqual(['rounded'])
      expect(content.classes().some(name => /(?:ring|border)/.test(name))).toBe(false)
      expect(claude.get('[data-testid="usage-progress-label"]').classes()).toContain('focus-visible:outline-gray-500')
      await period.get(`${windowSelector}[data-bucket-id="gemini_weekly"]`).trigger('mouseover')
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('3p_weekly')
      await period.trigger('mouseleave')
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(rows.every(row => row.attributes('data-highlighted') === 'false')).toBe(true)
    })

    it.each(['usage-progress-percentage', 'usage-progress-reset'])('%s的辅助click也可激活同源共享历史', async target => {
      const wrapper = mountBuckets(bucketUsage(), true, true)
      await flushPromises()
      const source = wrapper.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="${target}"]`)
      source.element.dispatchEvent(new MouseEvent('click', { detail: 0, bubbles: true, cancelable: true }))
      await flushPromises()
      expect(document.activeElement).toBe(wrapper.get(currentSelector).element)
      expect(wrapper.get(currentSelector).attributes('aria-controls')).toContain('3p_weekly')
    })

    it.each(['5h', 'weekly'])('精确隐藏Gemini %s只影响该周期，真实family不复活legacy', async hiddenWindow => {
      const usage = bucketUsage()
      for (const group of usage.antigravity_quota_groups!) {
        group.windows.unshift(bucketWindow(`${group.key}_5h`, 4, { window: '5h', window_minutes: 300,
          resets_at: new Date(baseTime + 3600000).toISOString() }))
      }
      usage.antigravity_quota = { 'gemini-3-pro-high': { utilization: 88, reset_time: '' } }
      const original = JSON.stringify(usage)
      const wrapper = mountBuckets(usage, true)
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: ' GEMINI ', window: ` ${hiddenWindow.toUpperCase()} ` }] })
      const period = wrapper.get(`[data-testid="antigravity-quota-period"][data-window="${hiddenWindow}"]`)
      expect(period.findAll(windowSelector).map(row => row.findComponent(UsageProgressBar).props('label'))).toEqual(['Claude', 'Argon'])
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe(`3p_${hiddenWindow}`)
      const otherWindow = hiddenWindow === '5h' ? 'weekly' : '5h'
      expect(wrapper.get(`[data-testid="antigravity-quota-period"][data-window="${otherWindow}"]`).findAll(windowSelector)).toHaveLength(3)
      expect(wrapper.findAllComponents(UsageProgressBar).some(bar => bar.props('label') === 'admin.accounts.usageWindow.gemini3Pro')).toBe(false)
      expect(JSON.stringify(usage)).toBe(original)
      expect(getUsage).not.toHaveBeenCalled()
    })

    it('隐藏活动桶回退剩余真实源，隐藏整个周期后保留积分、警告和查询', async () => {
      const usage = bucketUsage()
      usage.ai_credits = [{ credit_type: 'GOOGLE_ONE_AI', amount: 12, minimum_balance: 0 }]
      const wrapper = mountBuckets(usage, true)
      await flushPromises()
      const period = wrapper.get('[data-testid="antigravity-quota-period"]')
      const geminiNode = period.get(`${windowSelector}[data-bucket-id="gemini_weekly"]`).element
      await period.get(`${windowSelector}[data-bucket-id="3p_weekly"] [data-testid="usage-progress-label"]`).trigger('mouseover')
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: '3p', window: 'weekly' }] })
      expect(period.get('[data-testid="antigravity-period-stats"]').attributes('data-bucket-id')).toBe('gemini_weekly')
      expect(period.get(`${windowSelector}[data-bucket-id="gemini_weekly"]`).element).toBe(geminiNode)
      await wrapper.setProps({ account: { ...wrapper.props('account'), extra: { load_code_assist: { ineligibleTiers: [{}] } } },
        antigravityHiddenQuotaWindows: usage.antigravity_quota_groups!.map(group => ({ group_key: group.key, window: 'weekly' })) })
      expect(wrapper.find('[data-testid="antigravity-quota-period"]').exists()).toBe(false)
      expect(wrapper.findComponent(UsageProgressBar).exists()).toBe(false)
      expect(wrapper.text()).toContain('admin.accounts.aiCreditsBalance: 12')
      expect(wrapper.find('[data-testid="antigravity-ineligible-warning"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="antigravity-active-query"]').exists()).toBe(true)
    })

    it('隐藏规则精确区分Argon key、未知组周期与通配字符字面量，异常标识保持可见', async () => {
      const keys = ['gemini-argon-wtu', 'gemini-4-argon-wtu', '未来模型', '*', 'future other', 'gemini\n', 'gemini\uFEFF', '3p']
      const usage: AccountUsageInfo = { updated_at: '', antigravity_quota_groups: keys.map((key, index) => ({
        key, name: `Family ${index}`, windows: [bucketWindow(`bucket-${index}`, 1, { window: index === 2 ? 'monthly' : index === 7 ? 'weekly\uFEFF' : 'weekly' })]
      })) }
      const wrapper = mountBuckets(usage, true)
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [
        { group_key: ' GEMINI-ARGON-WTU ', window: ' WEEKLY ' },
        { group_key: '未来模型', window: 'monthly' }, { group_key: '*', window: 'weekly' },
        { group_key: 'future other', window: 'weekly' }, { group_key: 'gemini', window: 'weekly' },
        { group_key: 'gemini-4-argon-wtu', window: 'week\uFEFFly' }, { group_key: '3p', window: 'weekly' }
      ] })
      expect(wrapper.findAll(windowSelector).map(row => row.attributes('data-bucket-id'))).toEqual(['bucket-5', 'bucket-6', 'bucket-1', 'bucket-7'])
      expect(wrapper.get(`${windowSelector}[data-bucket-id="bucket-1"]`).findComponent(UsageProgressBar).props('label')).toBe('Argon')
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: 'gemini\n', window: 'weekly' },
        { group_key: 'gemini\uFEFF', window: 'weekly' }, { group_key: '3p', window: 'weekly\uFEFF' }] })
      expect(wrapper.findAll(windowSelector)).toHaveLength(8)
    })

    it('允许内部普通空格的未知组与周期按规范化精确隐藏，不移除或折叠内部空格', async () => {
      const usage: AccountUsageInfo = { updated_at: '', antigravity_quota_groups: [
        { key: ' Future Group ', name: 'Future', windows: [bucketWindow('future', 1, { window: ' Custom Window ' })] }
      ] }
      const wrapper = mountBuckets(usage, true)
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: 'futuregroup', window: 'custom window' }] })
      expect(wrapper.findAll(windowSelector)).toHaveLength(1)
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: 'FUTURE GROUP', window: 'CUSTOM WINDOW' }] })
      expect(wrapper.findAll(windowSelector)).toHaveLength(0)
      expect(wrapper.find('[data-testid="antigravity-active-query"]').exists()).toBe(true)
    })

    it.each([undefined, null, []])('summary缺失%j时仅抑制有隐藏配置family的legacy，无配置family保留', async groups => {
      const usage: AccountUsageInfo = { updated_at: '', antigravity_quota_groups: groups,
        antigravity_quota: { 'gemini-3-pro-high': { utilization: 12, reset_time: '' },
          'gemini-4-argon-high': { utilization: 23, reset_time: '' }, 'claude-opus-4-6': { utilization: 34, reset_time: '' } } }
      const wrapper = mountBuckets(usage, true)
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: 'gemini', window: '5h' }] })
      expect(wrapper.findAllComponents(UsageProgressBar).map(bar => bar.props('label')))
        .toEqual(['admin.accounts.usageWindow.gemini4Argon', 'admin.accounts.usageWindow.claude'])
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [{ group_key: 'unknown', window: '5h' }] })
      expect(wrapper.findAllComponents(UsageProgressBar)).toHaveLength(3)
    })

    it('独立获取usage的路径使用同一隐藏设置，不因设置变化增加请求', async () => {
      const usage = bucketUsage()
      getUsage.mockResolvedValue(usage)
      const wrapper = mount(AccountUsageCell, { props: { account: makeAccount({ id: ++accountID }),
        antigravityHiddenQuotaWindows: [{ group_key: 'gemini', window: 'weekly' }] },
        global: { stubs: { AccountQuotaInfo: true } } })
      wrappers.push(wrapper)
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(1)
      expect(wrapper.findAll(windowSelector).map(row => row.attributes('data-bucket-id'))).toEqual(['3p_weekly', 'gemini-argon-wtu_weekly'])
      await wrapper.setProps({ antigravityHiddenQuotaWindows: [] })
      expect(wrapper.findAll(windowSelector)).toHaveLength(3)
      expect(getUsage).toHaveBeenCalledTimes(1)
      await wrapper.get('[data-testid="antigravity-active-query"]').trigger('click')
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(2)
      expect(wrapper.findAll(windowSelector)).toHaveLength(3)
    })

    it('本桶累计统计支持首次查询和后续重新拉取', async () => {
      const wrapper = mountBuckets(bucketUsage([bucketWindow('gemini-argon-wtu_weekly', 2)]))
      await flushPromises()
      expect(wrapper.get(currentSelector).text()).toContain('200 req')
      const unavailable = bucketWindow('gemini-argon-wtu_weekly', 2, { window_stats: null })
      await wrapper.setProps({ batchedUsage: bucketUsage([unavailable]) })
      expect(wrapper.get(currentSelector).text()).toContain('200 req')
      const stats = wrapper.get('[data-testid="antigravity-period-stats"]')
      expect(stats.findComponent(UsageWindowStats).props('windowStats')).toEqual({ requests: 40, tokens: 400, cost: 0.4, user_cost: 0.2 })
      expect(stats.attributes('data-stale')).toBe('true')
      expect(wrapper.find('[data-testid="prediction-history-latest"]').exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(1)
      const refreshed = bucketWindow('gemini-argon-wtu_weekly', 2, { utilization: 40,
        utilization_sampled_at: new Date(Date.now()).toISOString(),
        window_stats: { requests: 120, tokens: 1200, cost: 1.2, user_cost: 0.4 } })
      await wrapper.setProps({ batchedUsage: bucketUsage([refreshed]) })
      expect(wrapper.get(currentSelector).findAll('[data-testid="prediction-tags"] > span').map(tag => tag.text())).toEqual([
        '300 req', '3.0K', 'A $3.00', 'U $1.00'
      ])
      expect(wrapper.get('[data-testid="antigravity-period-stats"]').findComponent(UsageWindowStats).props('windowStats')).toEqual(refreshed.window_stats)
    })
  })

  it('Antigravity 用量窗口保持原配色且 Claude 使用 44px amber 标签', async () => {
    const quota = { utilization: 40, reset_time: '2099-03-01T11:00:00Z' }
    const usage: AccountUsageInfo = {
      updated_at: '',
      antigravity_quota: {
        'gemini-3-pro-high': { ...quota },
        'gemini-3-flash': { ...quota },
        'gemini-3.1-flash-image': { ...quota },
        'claude-opus-4-6': { ...quota }
      }
    }
    const original = JSON.stringify(usage)
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 9831, platform: 'antigravity', type: 'oauth' }),
        requestBatchedUsage: vi.fn(),
        batchedUsage: usage
      },
      global: { stubs: { AccountQuotaInfo: true } }
    })
    try {
      await flushPromises()
      const bars = wrapper.findAllComponents(UsageProgressBar)
      expect(bars.map(bar => bar.props('color'))).toEqual(['indigo', 'emerald', 'purple', 'amber'])
      expect(bars[3].props('label')).toBe('admin.accounts.usageWindow.claude')
      for (const bar of bars) {
        const label = bar.get('[data-testid="usage-progress-label"]')
        expect(label.classes()).toContain('w-[44px]')
        expect(label.classes()).toContain('whitespace-nowrap')
        expect(label.classes()).toContain(`bg-${bar.props('color')}-100`)
        expect(bar.get('.h-1\\.5').classes()).toContain('w-16')
        expect(bar.get('.h-1\\.5 + span').classes()).toContain('w-[32px]')
        expect(bar.props('windowStats')).toBeUndefined()
        expect(bar.findAll('[class~="gap-1.5"] > span')).toHaveLength(0)
      }
      expect(JSON.stringify(usage)).toBe(original)
      expect(getUsage).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it('Antigravity 图片用量会聚合新旧 image 模型', async () => {
    getUsage.mockResolvedValue({
      antigravity_quota: {
        'gemini-2.5-flash-image': {
          utilization: 45,
          reset_time: '2026-03-01T11:00:00Z'
        },
        'gemini-3.1-flash-image': {
          utilization: 20,
          reset_time: '2026-03-01T10:00:00Z'
        },
        'gemini-3-pro-image': {
          utilization: 70,
          reset_time: '2026-03-01T09:00:00Z'
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 1001,
          platform: 'antigravity',
          type: 'oauth',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.usageWindow.gemini3Image|70|2026-03-01T09:00:00Z')
  })

  it('Antigravity shows the 5-hour and weekly window of each quota group when the summary is present', async () => {
    getUsage.mockResolvedValue({
      antigravity_quota: {
        'gemini-3-flash': { utilization: 99, reset_time: '2026-11-11T15:52:48Z' }
      },
      antigravity_quota_groups: [
        {
          key: 'gemini',
          name: 'Gemini Models',
          windows: [
            { window: '5h', utilization: 60, resets_at: '2026-11-04T20:52:48Z' },
            { window: 'weekly', utilization: 25, resets_at: '2026-11-11T15:52:48Z' }
          ]
        },
        {
          key: '3p',
          name: 'Claude and GPT models',
          windows: [
            { window: '5h', utilization: 0, resets_at: null },
            { window: 'weekly', utilization: 10, resets_at: '2026-11-11T15:52:48Z' }
          ]
        },
        {
          key: 'gemini-argon-wtu',
          name: 'Gemini 4 Argon',
          windows: [{ window: 'weekly', utilization: 20, resets_at: '2026-11-11T17:11:15Z' }]
        }
      ]
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 1003, platform: 'antigravity', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const bars = wrapper.findAll('.usage-bar').map((bar) => bar.text())
    expect(bars).toEqual([
      'Gemini|60|2026-11-04T20:52:48Z',
      'Claude|0|',
      'Gemini|25|2026-11-11T15:52:48Z',
      'Claude|10|2026-11-11T15:52:48Z',
      'Argon|20|2026-11-11T17:11:15Z'
    ])
    // The per-model figure (one tighter window per model) is not shown next to the real windows.
    expect(wrapper.text()).not.toContain('gemini3Flash')
  })

  it('Antigravity query button refreshes past the server cache', async () => {
    const first = {
      antigravity_quota_groups: [
        { key: '3p', name: 'Claude and GPT models', windows: [{ window: 'weekly', utilization: 100, resets_at: '2026-11-12T03:39:37Z' }] }
      ]
    }
    const upgraded = {
      antigravity_quota_groups: [
        { key: '3p', name: 'Claude and GPT models', windows: [{ window: 'weekly', utilization: 0, resets_at: '2026-11-14T21:22:49Z' }] }
      ]
    }
    getUsage.mockResolvedValueOnce(first).mockResolvedValueOnce(upgraded)

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 1006, platform: 'antigravity', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })
    await flushPromises()
    expect(wrapper.find('.usage-bar').text()).toContain('|100|')

    const button = wrapper.find('[data-testid="antigravity-active-query"]')
    expect(button.exists()).toBe(true)
    expect(button.text()).toContain('admin.accounts.usageWindow.activeQuery')
    await button.trigger('click')
    await flushPromises()

    // An active query that bypasses the cache (an upgrade or reset shows at once).
    expect(getUsage).toHaveBeenLastCalledWith(1006, 'active', { force: true })
    expect(wrapper.find('.usage-bar').text()).toContain('|0|2026-11-14T21:22:49Z')
  })

  it('Antigravity 会显示 AI Credits 余额信息', async () => {
    getUsage.mockResolvedValue({
      ai_credits: [
        {
          credit_type: 'GOOGLE_ONE_AI',
          amount: 25,
          minimum_balance: 5
        }
      ]
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 1002,
          platform: 'antigravity',
          type: 'oauth',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.aiCreditsBalance')
    expect(wrapper.text()).toContain('25')
  })


  describe('OpenAI quota freshness', () => {
    const observedAt = '2026-11-11T03:33:55Z'
    const querySelector = '[data-testid="openai-usage-active-query-button"]'
    const quotaTitle = (updatedAt?: string | null) => `admin.accounts.usageWindow.activeQuery\nadmin.accounts.usageWindow.quotaObservedAt ${updatedAt ? formatDateTime(updatedAt) : 'admin.accounts.usageWindow.quotaObservationUnknown'}`
    const snapshot = (): AccountUsageInfo => ({
      source: 'passive',
      updated_at: observedAt,
      five_hour: null,
      seven_day: { utilization: 100, resets_at: null, remaining_seconds: 0 },
      seven_day_sonnet: null
    })
    const stubs = {
      UsageProgressBar: {
        props: ['label', 'utilization'],
        template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
      },
      OpenAIQuotaResetCell: { template: '<div><slot name="pre-actions" /></div>' }
    }

    it.each([
      { name: 'formatted sampling time', updatedAt: observedAt, observed: true },
      { name: 'legacy cache without a timestamp', updatedAt: undefined, observed: true },
      { name: 'legacy cache with a null timestamp', updatedAt: null, observed: true },
      { name: 'quota without an observation', updatedAt: observedAt, observed: false },
    ])('keeps $name in the query title without a permanent sampling row', async ({ updatedAt, observed }) => {
      getUsage.mockResolvedValue({ ...snapshot(), updated_at: updatedAt, seven_day: { ...snapshot().seven_day!, utilization_unknown: !observed } })
      const wrapper = mount(AccountUsageCell, {
        props: { account: makeAccount({ id: 8100, platform: 'openai', type: 'oauth' }) },
        global: { stubs }
      })
      await flushPromises()
      const query = wrapper.get(querySelector)
      expect(query.attributes('title')).toBe(observed ? quotaTitle(updatedAt) : 'admin.accounts.usageWindow.activeQuery')
      expect(query.text()).toBe('admin.accounts.usageWindow.activeQuery')
      expect(query.attributes('disabled')).toBeUndefined()
      expect(wrapper.find('time').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.quotaObservedAt')
      expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.quotaObservationUnknown')
      wrapper.unmount()
    })

    it('marks a degraded HTTP 200 response as failed without hiding the last observation', async () => {
      getUsage.mockResolvedValue({
        ...snapshot(),
        error_code: 'quota_refresh_failed',
        error: 'Could not refresh quota'
      })
      const wrapper = mount(AccountUsageCell, {
        props: { account: makeAccount({ id: 8101, platform: 'openai', type: 'oauth' }) },
        global: { stubs }
      })
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toContain('quotaRefreshFailedCached')
      expect(wrapper.text()).toContain('7d|100')
      expect(wrapper.get(querySelector).attributes('title')).toBe(quotaTitle(observedAt))
      wrapper.unmount()
    })

    it('shows a failed manual refresh and clears the warning only after a successful retry', async () => {
      getUsage.mockResolvedValueOnce(snapshot()).mockRejectedValueOnce(new Error('401'))
      const wrapper = mount(AccountUsageCell, {
        props: { account: makeAccount({ id: 8102, platform: 'openai', type: 'oauth' }) },
        global: { stubs }
      })
      await flushPromises()
      await wrapper.get('button').trigger('click')
      await flushPromises()
      expect(getUsage).toHaveBeenLastCalledWith(8102, 'active', { force: true })
      expect(wrapper.get('[role="alert"]').text()).toContain('quotaRefreshFailedCached')
      expect(wrapper.text()).toContain('7d|100')
      expect(wrapper.get(querySelector).attributes('title')).toBe(quotaTitle(observedAt))

      const refreshedAt = '2026-11-12T15:08:56Z'
      getUsage.mockResolvedValueOnce({
        ...snapshot(), source: 'active', updated_at: refreshedAt,
        seven_day: { utilization: 0, resets_at: null, remaining_seconds: 0 }
      })
      await wrapper.get('button').trigger('click')
      await flushPromises()
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('7d|0')
      expect(wrapper.get(querySelector).attributes('title')).toBe(quotaTitle(refreshedAt))
      wrapper.unmount()
    })

    it('shows batch refresh failure alongside the retained snapshot', async () => {
      const wrapper = mount(AccountUsageCell, {
        props: {
          account: makeAccount({ id: 8103, platform: 'openai', type: 'oauth' }),
          batchedUsage: snapshot(), batchedUsageError: 'Failed', requestBatchedUsage: vi.fn()
        },
        global: { stubs }
      })
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toContain('quotaRefreshFailedCached')
      expect(wrapper.get(querySelector).attributes('title')).toBe(quotaTitle(observedAt))
      wrapper.unmount()
    })

    const expectFirstDegradedQuota = async (batched: boolean, unknown: boolean) => {
      const account = makeAccount({ id: 190810 + (batched ? 2 : 0) + Number(unknown), platform: 'openai', type: 'oauth' })
      const response = Object.freeze({
        ...snapshot(),
        updated_at: unknown ? null : observedAt,
        seven_day: {
          ...snapshot().seven_day!,
          utilization: unknown ? 0 : 100,
          utilization_unknown: unknown,
          window_stats: { requests: 2, tokens: 100, cost: 0, standard_cost: 0, user_cost: 0 }
        },
        error_code: 'quota_refresh_failed',
        error: 'Could not refresh quota'
      })
      const original = JSON.stringify(response)
      getUsage.mockResolvedValueOnce(response)
      const wrapper = mount(AccountUsageCell, {
        props: {
          account,
          batchedUsage: batched ? response : null,
          requestBatchedUsage: batched ? vi.fn() : null
        },
        global: { stubs: { OpenAIQuotaResetCell: stubs.OpenAIQuotaResetCell } }
      })
      await flushPromises()

      expect(wrapper.get('[role="alert"]').text()).toContain(unknown ? 'quotaRefreshFailedUnknown' : 'quotaRefreshFailedCached')
      expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('Could not refresh quota')
      expect(wrapper.text()).toContain('2 req')
      expect(wrapper.find('time').exists()).toBe(false)
      expect(wrapper.get(querySelector).attributes('title')).toBe(unknown ? 'admin.accounts.usageWindow.activeQuery' : quotaTitle(observedAt))
      const sevenDay = wrapper.findAllComponents(UsageProgressBar).find(bar => bar.props('label') === '7d')
      expect(sevenDay?.props('utilization')).toBe(unknown ? 0 : 100)
      expect(sevenDay?.props('utilizationUnknown')).toBe(unknown)
      expect((wrapper.vm.$.setupState as { usageInfo: AccountUsageInfo }).usageInfo).toEqual(response)
      expect(JSON.stringify(response)).toBe(original)
      if (batched) expect(getUsage).not.toHaveBeenCalled()
      else expect(getUsage).toHaveBeenCalledWith(account.id)
      wrapper.unmount()

      getUsage.mockReset().mockResolvedValueOnce(snapshot())
      const remounted = mount(AccountUsageCell, {
        props: { account: { ...account, status: 'error' } },
        global: { stubs }
      })
      await flushPromises()
      expect(getUsage).toHaveBeenCalledTimes(1)
      expect(getUsage).toHaveBeenCalledWith(account.id)
      remounted.unmount()
    }

    it.each([false, true])('keeps first degraded batch quota visible without caching it as success (unknown=%s)', async unknown => {
      await expectFirstDegradedQuota(true, unknown)
    })

    it.each([false, true])('keeps first degraded single quota visible without caching it as success (unknown=%s)', async unknown => {
      await expectFirstDegradedQuota(false, unknown)
    })

    it('shows local usage with an unknown percentage when no quota has been fetched', async () => {
      getUsage.mockResolvedValue({
        ...snapshot(), updated_at: null,
        seven_day: {
          utilization: 0,
          utilization_unknown: true,
          resets_at: null,
          remaining_seconds: 0,
          window_stats: { requests: 2, tokens: 100, cost: 0, standard_cost: 0, user_cost: 0 }
        },
        error_code: 'quota_refresh_failed', error: 'Could not refresh quota'
      })
      const wrapper = mount(AccountUsageCell, {
        props: { account: makeAccount({ id: 8104, platform: 'openai', type: 'oauth' }) },
        global: { stubs: { OpenAIQuotaResetCell: stubs.OpenAIQuotaResetCell } }
      })
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toContain('quotaRefreshFailedUnknown')
      expect(wrapper.find('time').exists()).toBe(false)
      expect(wrapper.text()).toContain('2 req')
      expect(wrapper.text()).toContain('—')
      expect(wrapper.text()).not.toContain('0%')
      expect(wrapper.text()).not.toContain('usage.resetNow')
      wrapper.unmount()
    })
  })

  it('OpenAI Login 账号有 image_gen 额度时直接显示剩余次数', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      openai_image_gen: {
        utilization: 20,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        used_requests: 8,
        limit_requests: 10,
        remaining_requests: 5
      },
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2100,
          platform: 'openai',
          type: 'web',
          extra: {}
        }),
        todayStats: {
          requests: 12,
          tokens: 3456,
          cost: 0.34,
          standard_cost: 0.34,
          user_cost: 0.56
        }
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2100)
    // today stats 仍然渲染
    expect(wrapper.text()).toContain('12 req')
    expect(wrapper.text()).toContain('A $0.34')
    expect(wrapper.text()).toContain('U $0.56')
    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptImageGen')
    // 冲突取舍：显式 remaining_requests 优先于 limit_requests-used_requests 推导值。
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:5')
    expect(wrapper.findAll('[data-testid="openai-usage-active-query-button"]')).toHaveLength(1)
    expect(wrapper.find('.usage-bar').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptInitPending')
  })

  it('OpenAI Login 账号使用 remaining_requests 显示图片生成与图片上传剩余次数', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      openai_image_gen: {
        utilization: 0,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        remaining_requests: 5
      },
      openai_file_upload: {
        utilization: 100,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        remaining_requests: 0
      },
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2105,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptImageGen')
    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptFileUpload')
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:5')
    expect(wrapper.get('[data-testid="openai-login-file-upload-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:0')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptLimitUnknown')
  })

  it('OpenAI Login 账号 init 没有 file_upload 限制时也显示无限额', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      openai_image_gen: {
        utilization: 0,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        remaining_requests: 5
      },
      openai_file_upload: null,
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2106,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptFileUpload')
    expect(wrapper.get('[data-testid="openai-login-file-upload-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptUnlimited')
  })

  it('OpenAI Login 免费额度中文标签使用图片生成和图片上传', () => {
    expect(zhLocale.admin.accounts.usageWindow.chatgptImageGen).toBe('图片生成')
    expect(zhLocale.admin.accounts.usageWindow.chatgptFileUpload).toBe('图片上传')
  })

  describe('Web unified resource actions', () => {
    const type = 'web'
    it.each(['stats', 'quota', 'loading', 'error', 'empty'] as const)('%s keeps one bottom action row with real resource components', async (state) => {
      const account = makeAccount({ id: 9500, platform: 'openai', type, extra: {} })
      const requestBatchedUsage = vi.fn()
      const usage: AccountUsageInfo = {
        updated_at: '',
        openai_image_gen: { utilization: 20, used_requests: 8, limit_requests: 10, remaining_seconds: 3600, resets_at: '2099-01-01T00:00:00Z' },
        openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
      }
      const wrapper = mount(AccountUsageCell, {
        props: {
          account, requestBatchedUsage,
          todayStats: state === 'stats' ? { requests: 12, tokens: 100, cost: 0.1, standard_cost: 0.1 } : null,
          batchedUsage: state === 'stats' || state === 'quota' ? usage : state === 'error' ? { updated_at: '', error: 'Web quota unavailable' } : null,
          batchedUsageLoading: state === 'loading'
        },
        global: { stubs: { UsageProgressBar: true, AccountQuotaInfo: true, ConfirmDialog: true } }
      })
      await flushPromises()
      const footer = wrapper.get('[data-testid="openai-quota-reset-cell"]')
      expect(wrapper.findAll('[data-testid="openai-usage-active-query-button"]')).toHaveLength(1)
      expect(wrapper.find('[data-testid="account-usage-retry-button"]').exists()).toBe(false)
      expect(footer.findAll('button').map(button => button.attributes('data-testid'))).toEqual([
        'openai-usage-active-query-button', 'quota-query', 'quota-reset', 'referral-open'
      ])
      expect(footer.element.parentElement?.lastElementChild).toBe(footer.element)
      expect(wrapper.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(0)
      const query = footer.get('[data-testid="openai-usage-active-query-button"]')
      expect(query.attributes('disabled') !== undefined).toBe(state === 'loading')
      expect(footer.get('[data-testid="quota-reset"]').attributes('disabled')).toBeDefined()
      expect(refreshOpenAIQuota).not.toHaveBeenCalled()
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
      requestBatchedUsage.mockClear()
      if (state === 'loading') {
        await query.trigger('click')
        expect(requestBatchedUsage).not.toHaveBeenCalled()
      } else {
        await query.trigger('click')
        expect(requestBatchedUsage).toHaveBeenCalledTimes(1)
        expect(requestBatchedUsage).toHaveBeenCalledWith(account, { force: true })
      }
      wrapper.unmount()
    })

    it('queries reset credits without replacing Web usage or mutating resource snapshots', async () => {
      const account = makeAccount({ id: 9501, platform: 'openai', type, extra: {
        codex_reset_credit_snapshot: { available_count: 1, credits: [{ expires_at: '2099-07-03T04:05:06Z' }] },
        codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance: '73' }, fetched_at: 1 }
      } })
      const original = JSON.stringify(account)
      getUsage.mockResolvedValue({ updated_at: '', openai_image_gen: { utilization: 20, used_requests: 8, limit_requests: 10 } })
      refreshOpenAIQuota.mockResolvedValue({ fetched_at: 2, rate_limit_reset_credits: { available_count: 3, credits: [{ expires_at: '2099-07-05T04:05:06Z' }] }, five_hour: { utilization: 90 } })
      const wrapper = mountUsageCell(account)
      await flushPromises()
      const quota = wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()
      expect(wrapper.get('[data-testid="quota-query"]').text()).toContain('1')
      getUsage.mockClear()
      await wrapper.get('[data-testid="quota-query"]').trigger('click')
      await flushPromises()
      expect(refreshOpenAIQuota).toHaveBeenCalledTimes(1)
      expect(refreshOpenAIQuota).toHaveBeenCalledWith(account.id)
      expect(wrapper.get('[data-testid="quota-query"]').text()).toContain('3')
      expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe(quota)
      expect(wrapper.findAllComponents({ name: 'UsageProgressBar' })).toHaveLength(0)
      expect(getUsage).not.toHaveBeenCalled()
      expect(JSON.stringify(account)).toBe(original)
      expect(wrapper.emitted('account-updated')).toBeUndefined()
      wrapper.unmount()
    })
  })

  it('OpenAI Web 账号同时有 today stats 与免费额度时只渲染一个主动刷新按钮且点击仍 active+force', async () => {
    getUsage
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 20,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 8,
          limit_requests: 10
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
      })
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:01:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 30,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 5,
          limit_requests: 10
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:01:00Z'
      })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2111,
          platform: 'openai',
          type: 'web',
          extra: {}
        }),
        todayStats: {
          requests: 12,
          tokens: 3456,
          cost: 0.34,
          standard_cost: 0.34,
          user_cost: 0.56
        }
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const activeQueryButtons = wrapper.findAll('[data-testid="openai-usage-active-query-button"]')
    expect(activeQueryButtons).toHaveLength(1)
    expect(wrapper.text()).toContain('12 req')
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:2')

    await activeQueryButtons[0].trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenLastCalledWith(2111, 'active', { force: true })
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:5')
  })

  it('OpenAI Login 账号 usage 返回错误时优先显示错误态而不是 today stats', async () => {
    getUsage.mockResolvedValue({
      error: 'failed to refresh OpenAI Web usage',
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      openai_image_gen: null,
      openai_file_upload: null,
      openai_chatgpt_init_updated_at: null
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2104,
          platform: 'openai',
          type: 'web',
          extra: {}
        }),
        todayStats: {
          requests: 12,
          tokens: 3456,
          cost: 0.34,
          standard_cost: 0.34,
          user_cost: 0.56
        }
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2104)
    expect(wrapper.text()).toContain('failed to refresh OpenAI Web usage')
    expect(wrapper.text()).not.toContain('12 req')
    expect(wrapper.text()).not.toContain('A $0.34')
    expect(wrapper.text()).not.toContain('U $0.56')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptImageGen')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptInitPending')
    expect(wrapper.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
  })

  it('OpenAI Login 账号有 image_gen 额度时点击主动刷新会 active+force 并更新剩余次数', async () => {
    getUsage
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 20,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 8,
          limit_requests: 10
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
      })
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:01:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 60,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 4,
          limit_requests: 10
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:01:00Z'
      })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2102,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2102)
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:2')

    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenLastCalledWith(2102, 'active', { force: true })
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:6')
  })

  it('OpenAI Login 账号 limit 缺失但 progress 存在时显示限额未知而不是无限额', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      openai_image_gen: {
        utilization: 20,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        used_requests: 8
      },
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2103,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const imageGenValue = wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()
    expect(imageGenValue).toBe('admin.accounts.usageWindow.chatgptLimitUnknown')
    expect(imageGenValue).not.toBe('admin.accounts.usageWindow.chatgptUnlimited')
  })

  it('OpenAI Login 账号 init 没有 image_gen 限制时显示无限额', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      openai_image_gen: null,
      openai_file_upload: null,
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2101,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2101)
    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptImageGen')
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptUnlimited')
    expect(wrapper.find('[data-testid="openai-usage-active-query-button"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptInitPending')
    expect(wrapper.find('.usage-bar').exists()).toBe(false)
  })

  it('OpenAI OAuth 快照已过期时首屏会重新请求 usage', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        window_minutes: 300,
        utilization: 15,
        resets_at: '2026-03-08T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 3,
          tokens: 300,
          cost: 0.03,
          standard_cost: 0.03,
          user_cost: 0.03
        }
      },
      seven_day: {
        window_minutes: 10080,
        utilization: 77,
        resets_at: '2026-03-13T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 3,
          tokens: 300,
          cost: 0.03,
          standard_cost: 0.03,
          user_cost: 0.03
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2000,
          platform: 'openai',
          type: 'oauth',
          extra: {
            codex_usage_updated_at: '2026-03-07T00:00:00Z',
            codex_5h_used_percent: 12,
            codex_5h_reset_at: '2026-03-08T12:00:00Z',
            codex_7d_used_percent: 34,
            codex_7d_reset_at: '2026-03-13T12:00:00Z'
          }
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2000)
    expect(wrapper.text()).toContain('5h|15|300')
    expect(wrapper.text()).toContain('7d|77|300')
  })

  it('OpenAI OAuth 有 usage 窗口时显示主动刷新按钮，点击后 active+force 并更新 UI', async () => {
    getUsage
      .mockResolvedValueOnce({
        five_hour: {
          window_minutes: 300,
          utilization: 18,
          resets_at: '2099-03-07T12:00:00Z',
          remaining_seconds: 3600,
          window_stats: {
            requests: 9,
            tokens: 900,
            cost: 0.09,
            standard_cost: 0.09,
            user_cost: 0.09
          }
        },
        seven_day: null
      })
      .mockResolvedValueOnce({
        five_hour: {
          window_minutes: 300,
          utilization: 42,
          resets_at: '2099-03-07T12:00:00Z',
          remaining_seconds: 3600,
          window_stats: {
            requests: 10,
            tokens: 4200,
            cost: 0.42,
            standard_cost: 0.42,
            user_cost: 0.42
          }
        },
        seven_day: null
      })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2011,
          platform: 'openai',
          type: 'oauth',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2011)
    expect(wrapper.text()).toContain('5h|18|900')
    const activeQueryButton = wrapper.get('[data-testid="openai-usage-active-query-button"]')

    await activeQueryButton.trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenLastCalledWith(2011, 'active', { force: true })
    expect(wrapper.text()).toContain('5h|42|4200')
  })

  it('OpenAI OAuth 有 usage 窗口数据时仍显示重置限额入口', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        window_minutes: 300,
        utilization: 18,
        resets_at: '2099-03-07T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      },
      seven_day: {
        window_minutes: 10080,
        utilization: 36,
        resets_at: '2099-03-13T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2012,
          platform: 'openai',
          type: 'oauth',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('5h|18|900')
    expect(wrapper.text()).toContain('7d|36|900')
    expect(wrapper.get('[data-testid="openai-quota-reset-cell"]').exists()).toBe(true)
  })

  it('普通 OpenAI OAuth 仅有 Plus priority 时仍展示用量', async () => {
    getUsage.mockResolvedValue({
      plus_priority: {
        utilization: 56,
        resets_at: '2099-03-08T12:00:00Z',
        remaining_seconds: 10800
      }
    })
    const wrapper = mountUsageCell(makeAccount({
      id: 2199,
      platform: 'openai',
      type: 'oauth'
    }))

    await flushPromises()

    const bars = wrapper.findAllComponents({ name: 'UsageProgressBar' })
    expect(bars).toHaveLength(2)
    expect(bars[0].props()).toMatchObject({ label: '5h', utilization: 0, utilizationUnknown: true, showNowWhenIdle: true })
    expect(bars[1].props()).toMatchObject({
      label: 'admin.accounts.usageWindow.chatgptPlusPriority',
      utilization: 56,
      resetsAt: '2099-03-08T12:00:00Z'
    })
    wrapper.unmount()
  })

  it('普通 OpenAI OAuth 分开展示 5h、7d 与 Plus priority，不渲染 Login 媒体字段', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        window_minutes: 300,
        utilization: 12,
        resets_at: '2099-03-07T12:00:00Z',
        remaining_seconds: 3600
      },
      seven_day: {
        window_minutes: 10080,
        utilization: 34,
        resets_at: '2099-03-13T12:00:00Z',
        remaining_seconds: 7200
      },
      plus_priority: {
        utilization: 56,
        resets_at: '2099-03-08T12:00:00Z',
        remaining_seconds: 10800
      },
      media_usage: {
        image_gen: 99
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2104,
          platform: 'openai',
          type: 'oauth',
          credentials: {
            chatgpt_plan_type: 'plus',
            subscription_expires_at: '2030-02-03T04:05:06Z'
          }
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true,
          OpenAIQuotaResetCell: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('5h|12')
    expect(wrapper.text()).toContain('7d|34')
    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptPlusPriority|56')
    expect(wrapper.find('[data-testid="openai-plan-type"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-subscription-expires-at"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-login-media-image-usage"]').exists()).toBe(false)
  })

  it('OpenAI Login 账号 usage.error 时显示错误，不显示无限额或成功额度态', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      error: 'upstream failed',
      openai_image_gen: {
        utilization: 20,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        used_requests: 8,
        limit_requests: 10
      },
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2105,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('upstream failed')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptUnlimited')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptRemaining')
    expect(wrapper.find('[data-testid="openai-login-image-gen-quota-value"]').exists()).toBe(false)
  })

  it('OpenAI Web 账号优先显示显式剩余额度并兼容旧字段，点击后 active+force', async () => {
    getUsage
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 20,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 8,
          limit_requests: 10,
          remaining_requests: 5
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
      })
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:01:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 30,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 5,
          limit_requests: 10
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:01:00Z'
      })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2110,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2110)
    // 冲突取舍：新快照显式 remaining_requests=5 优先于旧字段推导值 10-8=2。
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:5')

    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenLastCalledWith(2110, 'active', { force: true })
    // 兼容取舍：旧快照缺少 remaining_requests 时仍使用 limit_requests-used_requests。
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:5')
  })

  it('OpenAI Login 用量窗口不再展示套餐和订阅到期，但保留媒体次数与剩余额度', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      media_usage: {
        image_gen: 7
      },
      openai_image_gen: {
        utilization: 80,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        remaining_requests: 2
      },
      openai_file_upload: {
        utilization: 70,
        resets_at: '2030-01-01T00:00:00Z',
        remaining_seconds: 3600,
        remaining_requests: 3
      },
      openai_chatgpt_init_updated_at: '2026-05-09T00:00:00Z'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2112,
          platform: 'openai',
          type: 'web',
          credentials: {
            plan_type: 'plus',
            chatgpt_plan_type: 'free',
            subscription_expires_at: '2030-02-03T04:05:06Z'
          }
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-testid="openai-plan-type"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="openai-subscription-expires-at"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="openai-login-media-image-usage"]').text()).toContain('7 req')
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:2')
    expect(wrapper.get('[data-testid="openai-login-file-upload-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:3')
  })

  it('OpenAI Login 账号复用底部资源操作并保留 Web 额度视图', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        window_minutes: 300,
        utilization: 18,
        resets_at: '2099-03-07T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      },
      seven_day: {
        window_minutes: 10080,
        utilization: 36,
        resets_at: '2099-03-13T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2013,
          platform: 'openai',
          type: 'web',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-testid="openai-quota-reset-cell"]').exists()).toBe(true)
    expect(wrapper.findAll('.usage-bar')).toHaveLength(0)
  })

  it('OpenAI OAuth 有 codex 快照时仍然使用 /usage API 数据渲染', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        window_minutes: 300,
        utilization: 18,
        resets_at: '2099-03-07T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      },
      seven_day: {
        window_minutes: 10080,
        utilization: 36,
        resets_at: '2099-03-13T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2001,
          platform: 'openai',
          type: 'oauth',
          extra: {
            codex_usage_updated_at: '2099-03-07T10:00:00Z',
            codex_5h_used_percent: 12,
            codex_5h_reset_at: '2099-03-07T12:00:00Z',
            codex_7d_used_percent: 34,
            codex_7d_reset_at: '2099-03-13T12:00:00Z'
          }
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2001)
    // 单一数据源：始终使用 /usage API 返回值，忽略 codex 快照
    expect(wrapper.text()).toContain('5h|18|900')
    expect(wrapper.text()).toContain('7d|36|900')
  })

  it.each(['oauth', 'setup-token'] as const)('Claude %s 分别估算 5h 和 7d，不混用模型专属窗口费用', async (type) => {
    getUsage.mockResolvedValue({
      five_hour: {
        utilization: 25, resets_at: null, remaining_seconds: 0,
        window_stats: { requests: 1, tokens: 100, cost: 2, user_cost: 20 }
      },
      seven_day: {
        utilization: 40, resets_at: null, remaining_seconds: 0,
        window_stats: { requests: 2, tokens: 200, cost: 12, user_cost: 120 }
      },
      seven_day_sonnet: { utilization: 50, resets_at: null, remaining_seconds: 0 },
      seven_day_fable: { utilization: 60, resets_at: null, remaining_seconds: 0 }
    })
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ id: type === 'oauth' ? 6761 : 6762, platform: 'anthropic', type }) },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'windowStats', 'estimatedTotalCost'],
            template: '<div>{{ label }}|{{ windowStats?.cost ?? "none" }}|{{ estimatedTotalCost ?? "none" }}</div>'
          },
          ClaudeResetCreditsCell: true
        }
      }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('5h|2|8')
    expect(wrapper.text()).toContain('7d|12|30')
    expect(wrapper.text()).toContain('7d S|none|none')
    expect(wrapper.text()).toContain('7d F|none|none')
    wrapper.unmount()
  })

  it.each([
    { utilization: 0, cost: 12 },
    { utilization: -1, cost: 12 },
    { utilization: Number.NaN, cost: 12 },
    { utilization: Number.POSITIVE_INFINITY, cost: 12 },
    { utilization: 40, cost: 0 },
    { utilization: 40, cost: -1 },
    { utilization: 40, cost: Number.POSITIVE_INFINITY },
    { utilization: 40, cost: undefined },
    { utilization: undefined, cost: 12 }
  ])('Claude 缺少有效费用或使用率时隐藏估算 (%o)', async ({ utilization, cost }) => {
    const window = {
      utilization, resets_at: null, remaining_seconds: 0,
      window_stats: { requests: 1, tokens: 100, cost }
    }
    getUsage.mockResolvedValue({ five_hour: window, seven_day: window })
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeAccount({ id: 6763, platform: 'anthropic', type: 'setup-token' }) },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'estimatedTotalCost'],
            template: '<div>{{ label }}|{{ estimatedTotalCost ?? "none" }}</div>'
          },
          ClaudeResetCreditsCell: true
        }
      }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('5h|none')
    expect(wrapper.text()).toContain('7d|none')
    wrapper.unmount()
  })

  it('仅为 OpenAI OAuth 7d 窗口计算预计总费用', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        utilization: 25,
        resets_at: null,
        remaining_seconds: 0,
        window_stats: { requests: 1, tokens: 100, cost: 2 }
      },
      seven_day: {
        utilization: 40,
        resets_at: null,
        remaining_seconds: 0,
        window_stats: { requests: 2, tokens: 200, cost: 12 }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 6752, platform: 'openai', type: 'oauth' })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'estimatedTotalCost'],
            template: '<div class="usage-bar">{{ label }}|{{ estimatedTotalCost ?? "none" }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('5h|none')
    expect(wrapper.text()).toContain('7d|30')
  })

  it.each([
    { id: 6801, utilization: 0, cost: 12 },
    { id: 6802, utilization: -1, cost: 12 },
    { id: 6803, utilization: Number.NaN, cost: 12 },
    { id: 6804, utilization: 40, cost: 0 },
    { id: 6805, utilization: 40, cost: Number.POSITIVE_INFINITY }
  ])('OpenAI OAuth 7d 输入无效时不显示预计总费用 (%o)', async ({ id, utilization, cost }) => {
    getUsage.mockResolvedValue({
      seven_day: {
        utilization,
        resets_at: null,
        remaining_seconds: 0,
        window_stats: { requests: 1, tokens: 100, cost }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id,
          platform: 'openai',
          type: 'oauth'
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'estimatedTotalCost'],
            template: '<div class="usage-bar">{{ label }}|{{ estimatedTotalCost ?? "none" }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('7d|none')
    expect(wrapper.text()).not.toMatch(/Infinity|NaN/)
  })

  it('OpenAI OAuth 主动刷新返回业务错误时保留旧用量并在下方追加错误', async () => {
    const refreshErrorMessage = `failed to refresh usage: ${'upstream unavailable '.repeat(5)}`
    getUsage
      .mockResolvedValueOnce(makeOpenAIUsage())
      .mockResolvedValueOnce({
        ...makeOpenAIUsage(91, 9100, 92, 9200),
        error: refreshErrorMessage
      })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 2014, platform: 'openai', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenLastCalledWith(2014, 'active', { force: true })
    expect(wrapper.text()).toContain('5h|18|900')
    expect(wrapper.text()).toContain('7d|36|900')
    expect(wrapper.text()).not.toContain('5h|91|9100')
    expect(wrapper.text()).not.toContain('7d|92|9200')
    const refreshError = wrapper.get('[data-testid="account-usage-refresh-error"]')
    expect(refreshError.text()).toBe(`${refreshErrorMessage.slice(0, 80)}…`)
    expect(refreshError.attributes('title')).toBe(refreshErrorMessage)
  })

  it('OpenAI OAuth 主动刷新请求 reject 时保留旧用量并显示提取后的错误', async () => {
    getUsage
      .mockResolvedValueOnce(makeOpenAIUsage())
      .mockRejectedValueOnce({
        response: {
          data: {
            detail: 'usage detail rejected',
            error: 'response error fallback',
            message: 'response message fallback'
          }
        },
        error: 'top-level error fallback',
        message: 'top-level message fallback'
      })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 2015, platform: 'openai', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('5h|18|900')
    expect(wrapper.text()).toContain('7d|36|900')
    expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('usage detail rejected')
    consoleError.mockRestore()
  })

  it('账号 A 的延迟主动刷新失败在切换到账号 B 后不会写入 refreshError', async () => {
    const accountARefresh = createDeferred<ReturnType<typeof makeOpenAIUsage>>()
    getUsage
      .mockResolvedValueOnce(makeOpenAIUsage())
      .mockImplementationOnce(() => accountARefresh.promise)
      .mockResolvedValueOnce(makeOpenAIUsage(42, 4200, 64, 6400))
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const accountA = makeAccount({ id: 2024, platform: 'openai', type: 'oauth', extra: {} })
    const accountB = makeAccount({ id: 2025, platform: 'openai', type: 'oauth', extra: {} })
    const wrapper = mount(AccountUsageCell, {
      props: { account: accountA },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    const setupState = wrapper.vm.$.setupState as {
      loadActiveUsage: () => Promise<void>
    }
    const accountARefreshPromise = setupState.loadActiveUsage()
    await flushPromises()

    await wrapper.setProps({ account: accountB })
    await flushPromises()
    expect(wrapper.text()).toContain('5h|42|4200')

    accountARefresh.reject({ response: { data: { detail: 'stale account A failure' } } })
    await accountARefreshPromise
    await flushPromises()

    expect(wrapper.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('5h|42|4200')
    expect(consoleError).not.toHaveBeenCalled()
    consoleError.mockRestore()
  })

  it('OpenAI OAuth 主动刷新失败后再次成功会清错、更新用量和缓存', async () => {
    getUsage
      .mockResolvedValueOnce(makeOpenAIUsage())
      .mockResolvedValueOnce({ error: 'temporary refresh failure' })
      .mockResolvedValueOnce(makeOpenAIUsage(42, 4200, 64, 6400))
    const account = makeAccount({ id: 2017, platform: 'openai', type: 'oauth', extra: {} })
    const mountOptions = {
      props: { account },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    }
    const wrapper = mount(AccountUsageCell, mountOptions)

    await flushPromises()
    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('temporary refresh failure')

    await wrapper.get('[data-testid="openai-usage-active-query-button"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('5h|42|4200')
    expect(wrapper.text()).toContain('7d|64|6400')
    expect(wrapper.text()).not.toContain('5h|18|900')

    getUsage.mockClear()
    const setupState = wrapper.vm.$.setupState as {
      loadUsage: () => Promise<void>
    }
    await setupState.loadUsage()

    expect(getUsage).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('5h|42|4200')
    expect(wrapper.text()).toContain('7d|64|6400')
  })

  it('manualRefreshToken 后台刷新错误保留已有用量并展示错误', async () => {
    getUsage
      .mockResolvedValueOnce(makeOpenAIUsage())
      .mockResolvedValueOnce({
        ...makeOpenAIUsage(88, 8800, 89, 8900),
        error: 'background refresh failed'
      })
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 2018, platform: 'openai', type: 'oauth', extra: {} }),
        manualRefreshToken: 0
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    await wrapper.setProps({ manualRefreshToken: 1 })
    await flushPromises()

    expect(wrapper.get('[data-testid="account-usage-refresh-error"]').text()).toBe('background refresh failed')
    expect(wrapper.find('.usage-bar').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('5h|88|8800')
  })

  it('OpenAI OAuth 有现成快照时，手动刷新信号会触发 usage 重拉', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        window_minutes: 300,
        utilization: 18,
        resets_at: '2099-03-07T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      },
      seven_day: {
        window_minutes: 10080,
        utilization: 36,
        resets_at: '2099-03-13T12:00:00Z',
        remaining_seconds: 3600,
        window_stats: {
          requests: 9,
          tokens: 900,
          cost: 0.09,
          standard_cost: 0.09,
          user_cost: 0.09
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2010,
          platform: 'openai',
          type: 'oauth',
          extra: {
            codex_usage_updated_at: '2099-03-07T10:00:00Z',
            codex_5h_used_percent: 12,
            codex_5h_reset_at: '2099-03-07T12:00:00Z',
            codex_7d_used_percent: 34,
            codex_7d_reset_at: '2099-03-13T12:00:00Z'
          },
          rate_limit_reset_at: null
        }),
        manualRefreshToken: 0
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    // mount 时已经拉取一次
    expect(getUsage).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ manualRefreshToken: 1 })
    await flushPromises()

    // 手动刷新再拉一次
    expect(getUsage).toHaveBeenCalledTimes(2)
    expect(getUsage).toHaveBeenLastCalledWith(2010)
    // 单一数据源：始终使用 /usage API 值
    expect(wrapper.text()).toContain('5h|18|900')
  })

  it('OpenAI OAuth 在无 codex 快照时会回退显示 usage 接口窗口', async () => {
	getUsage.mockResolvedValue({
	  five_hour: {
	    window_minutes: 300,
	    utilization: 0,
	    resets_at: null,
	    remaining_seconds: 0,
	    window_stats: {
	      requests: 2,
	      tokens: 27700,
	      cost: 0.06,
	      standard_cost: 0.06,
	      user_cost: 0.06
	    }
	  },
	  seven_day: {
	    window_minutes: 10080,
	    utilization: 0,
	    resets_at: null,
	    remaining_seconds: 0,
	    window_stats: {
	      requests: 2,
	      tokens: 27700,
	      cost: 0.06,
	      standard_cost: 0.06,
	      user_cost: 0.06
	    }
	  }
	})

		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 2002,
		      platform: 'openai',
		      type: 'oauth',
		      extra: {}
		    })
		  },
	  global: {
	    stubs: {
	      UsageProgressBar: {
	        props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
	        template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
	      },
	      AccountQuotaInfo: true
	    }
	  }
	})

	await flushPromises()

	expect(getUsage).toHaveBeenCalledWith(2002)
	expect(wrapper.text()).toContain('5h|0|27700')
	expect(wrapper.text()).toContain('7d|0|27700')
  })

  it('OpenAI OAuth 在行数据刷新但仍无 codex 快照时会重新拉取 usage', async () => {
	getUsage
	  .mockResolvedValueOnce({
	    five_hour: {
	      window_minutes: 300,
	      utilization: 0,
	      resets_at: null,
	      remaining_seconds: 0,
	      window_stats: {
	        requests: 1,
	        tokens: 100,
	        cost: 0.01,
	        standard_cost: 0.01,
	        user_cost: 0.01
	      }
	    },
	    seven_day: null
	  })
	  .mockResolvedValueOnce({
	    five_hour: {
	      window_minutes: 300,
	      utilization: 0,
	      resets_at: null,
	      remaining_seconds: 0,
	      window_stats: {
	        requests: 2,
	        tokens: 200,
	        cost: 0.02,
	        standard_cost: 0.02,
	        user_cost: 0.02
	      }
	    },
	    seven_day: null
	  })

		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 2003,
		      platform: 'openai',
		      type: 'oauth',
		      updated_at: '2026-03-07T10:00:00Z',
		      extra: {}
		    })
		  },
	  global: {
	    stubs: {
	      UsageProgressBar: {
	        props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
	        template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
	      },
	      AccountQuotaInfo: true
	    }
	  }
	})

	await flushPromises()
	expect(wrapper.text()).toContain('5h|0|100')
	expect(getUsage).toHaveBeenCalledTimes(1)

	await wrapper.setProps({
	  account: makeAccount({
	    id: 2003,
	    platform: 'openai',
	    type: 'oauth',
	    updated_at: '2026-03-07T10:01:00Z',
	    extra: {}
	  })
	})

	await flushPromises()
	expect(getUsage).toHaveBeenCalledTimes(2)
	expect(wrapper.text()).toContain('5h|0|200')
  })

  it('OpenAI 重置响应更新账号行后重新拉取 usage', async () => {
    getUsage.mockResolvedValue({
      five_hour: {
        utilization: 0,
        resets_at: null,
        remaining_seconds: 0
      },
      seven_day: null
    })
    const account = makeAccount({
      id: 2004,
      platform: 'openai',
      type: 'oauth',
      updated_at: '2026-03-07T10:00:00Z',
      extra: {}
    })
    const wrapper = mount(AccountUsageCell, {
      props: { account },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true,
          OpenAIQuotaResetCell: {
            props: ['account'],
            emits: ['account-updated'],
            template: '<button data-test="quota-reset-result" @click="$emit(\'account-updated\', { ...account, updated_at: \'2026-03-07T10:01:00Z\' })" />'
          }
        }
      }
    })

    await flushPromises()
    expect(getUsage).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-test="quota-reset-result"]').trigger('click')
    const updatedAccount = wrapper.emitted<Account[]>('account-updated')?.[0]?.[0]
    expect(updatedAccount?.updated_at).toBe('2026-03-07T10:01:00Z')

    await wrapper.setProps({ account: updatedAccount as Account })
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(2)
  })

  it('OpenAI OAuth 已限额时显示 /usage API 返回的限额数据', async () => {
	getUsage.mockResolvedValue({
	  five_hour: {
	    window_minutes: 300,
	    utilization: 100,
	    resets_at: '2026-03-07T12:00:00Z',
	    remaining_seconds: 3600,
	    window_stats: {
	      requests: 211,
	      tokens: 106540000,
	      cost: 38.13,
	      standard_cost: 38.13,
	      user_cost: 38.13
	    }
	  },
	  seven_day: {
	    window_minutes: 10080,
	    utilization: 100,
	    resets_at: '2026-03-13T12:00:00Z',
	    remaining_seconds: 3600,
	    window_stats: {
	      requests: 211,
	      tokens: 106540000,
	      cost: 38.13,
	      standard_cost: 38.13,
	      user_cost: 38.13
	    }
	  }
	})

		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 2004,
		      platform: 'openai',
		      type: 'oauth',
		      rate_limit_reset_at: '2099-03-07T12:00:00Z',
		      extra: {
		        codex_5h_used_percent: 0,
		        codex_7d_used_percent: 0
		      }
		    })
		  },
	  global: {
	    stubs: {
	      UsageProgressBar: {
	        props: ['label', 'utilization', 'resetsAt', 'windowStats', 'color'],
	        template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
	      },
	      AccountQuotaInfo: true
	    }
	  }
	})

	await flushPromises()

  expect(getUsage).toHaveBeenCalledWith(2004)
  expect(wrapper.text()).toContain('5h|100|106540000')
  expect(wrapper.text()).toContain('7d|100|106540000')
  })

  it('OpenAI Login 账号无免费额度字段时显示 pending 文案和主动刷新按钮，点击后 active+force 可显示额度', async () => {
    getUsage
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null
      })
      .mockResolvedValueOnce({
        updated_at: '2026-05-09T00:01:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        openai_image_gen: {
          utilization: 30,
          resets_at: '2030-01-01T00:00:00Z',
          remaining_seconds: 3600,
          used_requests: 7,
          limit_requests: 10
        },
        openai_chatgpt_init_updated_at: '2026-05-09T00:01:00Z'
      })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 2111,
          platform: 'openai',
          type: 'web',
          credentials: {
            session: {
              cookie_header: 'sensitive-session-cookie'
            },
            access_token: 'sensitive-access-token'
          }
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            template: '<div class="usage-bar">usage bar</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(2111)
    // 没有 image_gen / file_upload 时展示 pending 文案（i18n key）
    expect(wrapper.text()).toContain('admin.accounts.usageWindow.chatgptInitPending')
    expect(wrapper.find('.usage-bar').exists()).toBe(false)
    const activeQueryButton = wrapper.get('[data-testid="openai-usage-active-query-button"]')

    await activeQueryButton.trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenLastCalledWith(2111, 'active', { force: true })
    expect(wrapper.get('[data-testid="openai-login-image-gen-quota-value"]').text()).toBe('admin.accounts.usageWindow.chatgptRemaining:3')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.chatgptInitPending')

    // 不应泄漏敏感 credentials 字段
    expect(wrapper.text()).not.toContain('sensitive-session-cookie')
    expect(wrapper.text()).not.toContain('sensitive-access-token')
  })

  it('非 OpenAI 账号不显示 OpenAI 主动刷新按钮', async () => {
    getUsage.mockResolvedValue({
      updated_at: '2026-05-09T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      kiro_credit: {
        used: 1,
        limit: 10,
        remaining: 9,
        utilization: 10,
        resets_at: '2030-01-01T00:00:00Z'
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 9002,
          platform: 'kiro',
          type: 'oauth'
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-testid="openai-usage-active-query-button"]').exists()).toBe(false)
  })

  it('Key 账号会展示 today stats 徽章并带 A/U 提示', async () => {
		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 3001,
		      platform: 'anthropic',
		      type: 'apikey'
		    }),
		    todayStats: {
		      requests: 1_000_000,
		      tokens: 1_000_000_000,
		      cost: 12.345,
		      standard_cost: 12.345,
		      user_cost: 6.789
		    }
		  },
		  global: {
		    stubs: {
		      UsageProgressBar: true,
		      AccountQuotaInfo: true
		    }
		  }
		})

		await flushPromises()

		expect(wrapper.text()).toContain('1.0M req')
		expect(wrapper.text()).toContain('1.0B')
		expect(wrapper.text()).toContain('A $12.35')
		expect(wrapper.text()).toContain('U $6.79')

		const badges = wrapper.findAll('span[title]')
		expect(badges.some(node => node.attributes('title') === 'usage.accountBilled')).toBe(true)
		expect(badges.some(node => node.attributes('title') === 'usage.userBilled')).toBe(true)
  })

  it('Grok OAuth compact UI drops local chips and header quota bars', async () => {
    getUsage.mockResolvedValue({
      grok_local_usage: {
        requests: 4,
        tokens: 1200,
        cost: 0.12,
        standard_cost: 0.12,
        user_cost: 0.34
      },
      grok_request_quota: {
        limit: 10,
        remaining: -2,
        reset_at: '2026-07-09T16:00:00Z'
      },
      grok_quota_snapshot_state: 'observed'
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 3861, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(getUsage).toHaveBeenCalledWith(3861)
    expect(wrapper.text()).not.toContain('4 req')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokRequests|')
  })

  it('Grok paid monthly limits show 30d bar without free 24h', async () => {
    getUsage.mockResolvedValue({
      grok_billing: {
        period_type: 'weekly',
        usage_percent: null,
        used_percent: 12,
        monthly_limit_cents: 25_000,
        used_cents: 3_000,
        plan: ''
      },
      grok_entitlement_status: 'free',
      grok_token_quota: { limit: 1_000, remaining: 250 }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4402, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).toContain('30d|')
    expect(wrapper.text()).not.toContain('24h|')
  })

  it('Grok OAuth uses the official weekly billing percentage when available', async () => {
    getUsage.mockResolvedValue({
      grok_billing: {
        period_type: 'weekly',
        usage_percent: 37,
        period_end: '2026-07-16T03:25:00Z',
        plan: 'SuperGrok'
      },
      grok_local_usage: {
        requests: 5,
        tokens: 2_200_000,
        cost: 4.42,
        standard_cost: 4.42,
        user_cost: 0.44
      },
      grok_request_quota: { limit: 100, remaining: 100 },
      grok_token_quota: { limit: 2_000_000, remaining: 2_000_000 }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4201, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'remainingCapacity'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ resetsAt }}|{{ remainingCapacity }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('7d|37|2026-07-16T03:25:00Z')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokRequests|')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokTokens|')
    expect(wrapper.text()).not.toContain('2M|')
  })

  it.each([
    { tokens: 0, expected: 0 },
    { tokens: 500_000, expected: 50 },
    { tokens: 1_000_000, expected: 100 },
    { tokens: 1_100_000, expected: 100 }
  ])('Grok Free derives its 1M quota from local tokens: $tokens -> $expected%', async ({ tokens, expected }) => {
    getUsage.mockResolvedValue({
      grok_free_token_limit: 1_000_000,
      grok_billing: {
        period_type: 'weekly',
        usage_percent: null,
        plan: ''
      },
      grok_local_usage_24h: {
        requests: 5,
        tokens,
        cost: 0,
        standard_cost: 0,
        user_cost: 0
      },
      grok_request_quota: { limit: 100, remaining: 100 },
      grok_token_quota: { limit: 1_000_000, remaining: 1_000_000 }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4300 + expected, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain(`24h|${expected}`)
    expect(wrapper.findAll('.usage-bar')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokRequests|')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokTokens|')
    expect(wrapper.text()).not.toContain('7d|')
  })

  it('Grok Free uses rolling 24h usage instead of today-only usage', async () => {
    getUsage.mockResolvedValue({
      grok_free_token_limit: 1_000_000,
      grok_billing: { period_type: 'weekly', usage_percent: null, plan: '' },
      grok_local_usage: {
        requests: 2,
        tokens: 250_000,
        cost: 0,
        standard_cost: 0
      },
      grok_local_usage_24h: {
        requests: 12,
        tokens: 750_000,
        cost: 0,
        standard_cost: 0
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4398, platform: 'grok', type: 'oauth', extra: {} }),
        todayStats: {
          requests: 2,
          tokens: 200_000,
          cost: 0,
          standard_cost: 0
        }
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'title'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ title }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('24h|75|admin.accounts.usageWindow.grokFreeQuota24hHint')
    expect(wrapper.text()).not.toContain('7d|')
    expect(wrapper.text()).not.toContain('200.0K')
    expect(wrapper.text()).not.toContain('250.0K')
  })

  it('Grok Free does not substitute today stats when rolling 24h usage is unavailable', async () => {
    getUsage.mockResolvedValue({
      grok_free_token_limit: 1_000_000,
      grok_billing: { period_type: 'weekly', usage_percent: null, plan: '' },
      grok_local_usage: {
        requests: 1,
        tokens: 250_000,
        cost: 0,
        standard_cost: 0,
        user_cost: 0
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4399, platform: 'grok', type: 'oauth', extra: {} }),
        todayStats: {
          requests: 4,
          tokens: 1_000_000,
          cost: 0,
          standard_cost: 0,
          user_cost: 0
        }
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.findAll('.usage-bar')).toHaveLength(0)
    expect(wrapper.text()).not.toContain('24h|')
    expect(wrapper.text()).not.toContain('1.0M')
    expect(wrapper.text()).not.toContain('250.0K')
  })

  it('Grok JWT free tier shows 24h bar even when leftover Heavy billing metrics remain', async () => {
    getUsage.mockResolvedValue({
      grok_free_token_limit: 500_000,
      subscription_tier: 'free',
      grok_billing: {
        plan: 'SuperGrok Heavy',
        monthly_limit_cents: 150_000,
        usage_percent: 10,
        used_percent: 5
      },
      grok_local_usage_24h: {
        requests: 2,
        tokens: 250_000,
        cost: 0,
        standard_cost: 0
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4404, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).toContain('24h|')
    expect(wrapper.text()).not.toContain('7d|')
    expect(wrapper.text()).not.toContain('30d|')
  })

  it('Grok SuperGrok Lite stays on paid 7d bar, not free 24h', async () => {
    getUsage.mockResolvedValue({
      subscription_tier: 'supergrok_lite',
      grok_billing: {
        period_type: 'weekly',
        plan: 'SuperGrok',
        usage_percent: 20
      },
      grok_local_usage_24h: {
        requests: 1,
        tokens: 100,
        cost: 0,
        standard_cost: 0
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4405, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).toContain('7d|')
    expect(wrapper.text()).not.toContain('24h|')
  })

  it('Grok credential Free tier keeps the 1M fallback when billing is unavailable', async () => {
    getUsage.mockResolvedValue({
      grok_free_token_limit: 1_000_000,
      subscription_tier: 'FREE',
      grok_local_usage_24h: {
        requests: 3,
        tokens: 1_000_000,
        cost: 0,
        standard_cost: 0
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4403, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('24h|100')
  })

  it('Grok Free 24h bar shows rolling local usage chips', async () => {
    getUsage.mockResolvedValue({
      grok_free_token_limit: 1_000_000,
      grok_billing: { period_type: 'weekly', usage_percent: null, plan: '' },
      grok_local_usage: {
        requests: 2,
        tokens: 250_000,
        cost: 0,
        standard_cost: 0
      },
      grok_local_usage_24h: {
        requests: 12,
        tokens: 750_000,
        cost: 0.12,
        standard_cost: 0.12,
        user_cost: 0.04
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4410, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'windowStats'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).toContain('24h|75|750000')
    expect(wrapper.text()).not.toContain('|250000')
    expect(wrapper.text()).not.toContain('7d|')
  })

  it('Grok SuperGrok and Heavy bars show period-aligned local 7d and 30d usage', async () => {
    getUsage.mockResolvedValue({
      subscription_tier: 'SuperGrok Heavy',
      grok_billing: {
        period_type: 'weekly',
        usage_percent: 37,
        used_percent: 12,
        monthly_limit_cents: 150_000,
        period_end: '2026-07-16T03:25:00Z',
        billing_period_end: '2026-08-01T00:00:00Z',
        plan: 'SuperGrok Heavy'
      },
      grok_local_usage: {
        requests: 1,
        tokens: 99,
        cost: 0,
        standard_cost: 0
      },
      grok_local_usage_24h: {
        requests: 2,
        tokens: 100,
        cost: 0,
        standard_cost: 0
      },
      grok_local_usage_7d: {
        requests: 8,
        tokens: 2_200_000,
        cost: 4.42,
        standard_cost: 4.42
      },
      grok_local_usage_monthly: {
        requests: 20,
        tokens: 8_000_000,
        cost: 18.5,
        standard_cost: 18.5
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4411, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'windowStats'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).toContain('7d|37|2200000')
    expect(wrapper.text()).toContain('30d|12|8000000')
    expect(wrapper.text()).not.toContain('|99')
    expect(wrapper.text()).not.toContain('|100')
    expect(wrapper.text()).not.toContain('24h|')
  })

  it('Grok paid bars fall back to official seven_day and thirty_day window_stats', async () => {
    getUsage.mockResolvedValue({
      subscription_tier: 'SuperGrok',
      grok_billing: {
        period_type: 'weekly',
        usage_percent: 20,
        used_percent: 8,
        monthly_limit_cents: 25_000,
        plan: 'SuperGrok'
      },
      seven_day: {
        utilization: 20,
        window_stats: {
          requests: 6,
          tokens: 1_500_000,
          cost: 3.1,
          standard_cost: 3.1
        }
      },
      thirty_day: {
        utilization: 8,
        window_stats: {
          requests: 14,
          tokens: 4_400_000,
          cost: 9.2,
          standard_cost: 9.2
        }
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4412, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'windowStats'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}|{{ windowStats?.tokens }}</div>'
          },
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).toContain('7d|20|1500000')
    expect(wrapper.text()).toContain('30d|8|4400000')
  })

  it('Grok paid hides zero prepaid and hides used/limit when monthly limit is 0', async () => {
    getUsage.mockResolvedValue({
      subscription_tier: 'SuperGrok',
      grok_billing: {
        period_type: 'weekly',
        usage_percent: 20,
        prepaid_balance: 0,
        monthly_limit: 0,
        monthly_used: 3.5,
        plan: 'SuperGrok'
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4413, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokPrepaid')
    expect(wrapper.text()).not.toContain('admin.accounts.usageWindow.grokUsed')
    expect(wrapper.text()).not.toContain('3.5/0')
  })

  it('Grok paid shows used/limit without prepaid, and prepaid without a zero monthly limit', async () => {
    getUsage.mockResolvedValueOnce({
      subscription_tier: 'SuperGrok',
      grok_billing: {
        period_type: 'weekly',
        usage_percent: 20,
        monthly_limit: 25,
        monthly_used: 3.5,
        plan: 'SuperGrok'
      }
    })

    const usedOnly = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4414, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })
    await flushPromises()
    expect(usedOnly.text()).not.toContain('admin.accounts.usageWindow.grokPrepaid')
    expect(usedOnly.text()).toContain('admin.accounts.usageWindow.grokUsed')
    expect(usedOnly.text()).toContain('3.50/25.0')

    getUsage.mockResolvedValueOnce({
      subscription_tier: 'SuperGrok Heavy',
      grok_billing: {
        period_type: 'weekly',
        usage_percent: 20,
        prepaid_balance: 12.5,
        monthly_limit: 0,
        monthly_used: 8,
        plan: 'SuperGrok Heavy'
      }
    })
    const prepaidOnly = mount(AccountUsageCell, {
      props: {
        account: makeAccount({ id: 4415, platform: 'grok', type: 'oauth', extra: {} })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })
    await flushPromises()
    expect(prepaidOnly.text()).toContain('admin.accounts.usageWindow.grokPrepaid')
    expect(prepaidOnly.text()).toContain('$12.5')
    expect(prepaidOnly.text()).not.toContain('admin.accounts.usageWindow.grokUsed')
    expect(prepaidOnly.text()).not.toContain('8.00/0')
  })

  it('Key 账号在 today stats loading 时显示骨架屏', async () => {
		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 3002,
		      platform: 'anthropic',
		      type: 'apikey'
		    }),
		    todayStats: null,
		    todayStatsLoading: true
		  },
		  global: {
		    stubs: {
		      UsageProgressBar: true,
		      AccountQuotaInfo: true
		    }
		  }
		})

		await flushPromises()

		expect(wrapper.findAll('.animate-pulse').length).toBeGreaterThan(0)
  })

  it('Key 账号在无 today stats 且无配额时显示可展开的零值用量', async () => {
		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 3003,
		      platform: 'anthropic',
		      type: 'apikey',
		      quota_limit: 0,
		      quota_daily_limit: 0,
		      quota_weekly_limit: 0
		    }),
		    todayStats: null,
		    todayStatsLoading: false
		  },
		  global: {
		    stubs: {
		      UsageProgressBar: true,
		      AccountQuotaInfo: true
		    }
		  }
		})

		await flushPromises()

    expect(wrapper.get('[data-testid="apikey-today-usage"]').text()).toContain('0 req')
    expect(wrapper.get('[data-testid="apikey-today-usage"]').text()).toContain('A $0.00')
    expect(wrapper.get('[data-testid="apikey-today-usage"]').attributes('aria-expanded')).toBe('false')
  })

  it('Vertex 账号会在 Gemini 用量窗口里展示 today stats 徽章', async () => {
		const wrapper = mount(AccountUsageCell, {
		  props: {
		    account: makeAccount({
		      id: 4001,
		      platform: 'gemini',
		      type: 'service_account',
          credentials: {
            tier_id: 'vertex',
            project_id: 'vertex-proj',
            client_email: 'svc@vertex-proj.iam.gserviceaccount.com',
            location: 'global'
          },
		      extra: {}
		    }),
		    todayStats: {
		      requests: 0,
		      tokens: 0,
		      cost: 0,
		      standard_cost: 0,
		      user_cost: 0
		    }
		  },
		  global: {
		    stubs: {
		      UsageProgressBar: true,
		      AccountQuotaInfo: true
		    }
		  }
		})

		await flushPromises()

		expect(wrapper.text()).toContain('0 req')
		expect(wrapper.text()).toContain('0')
		expect(wrapper.text()).toContain('A $0.00')
		expect(wrapper.text()).toContain('U $0.00')
		expect(wrapper.text()).toContain('vertex')
		expect(wrapper.text()).not.toContain('admin.accounts.gemini.quotaPolicy.title')
		expect(wrapper.text()).not.toContain('admin.accounts.gemini.rateLimit.unlimited')
		expect(getUsage).not.toHaveBeenCalled()
  })

  it('Vertex 账号不设上限时不显示配额进度条', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 4011,
          platform: 'gemini',
          type: 'service_account',
          credentials: { tier_id: 'vertex', project_id: 'vertex-proj', location: 'global' },
          extra: {}
        }),
        todayStats: {
          requests: 3,
          tokens: 1200,
          cost: 0.42,
          standard_cost: 0.42,
          user_cost: 0.5
        }
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('A $0.42')
    expect(wrapper.findAll('usage-progress-bar-stub')).toHaveLength(0)
    expect(getUsage).not.toHaveBeenCalled()
  })

  it('Vertex 账号设置了配额上限时显示配额进度条', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 4012,
          platform: 'gemini',
          type: 'service_account',
          credentials: { tier_id: 'vertex', project_id: 'vertex-proj', location: 'global' },
          extra: { quota_daily_start: new Date().toISOString() },
          quota_used: 123.456,
          quota_limit: 500,
          quota_daily_limit: 50,
          quota_daily_used: 12.5
        }),
        todayStats: null,
        todayStatsLoading: false
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const bars = wrapper.findAll('usage-progress-bar-stub')
    expect(bars.map((bar) => bar.attributes('label'))).toEqual(['1d', 'total'])
    expect(getUsage).not.toHaveBeenCalled()
  })

  it('Gemini 第三方上游 API Key 按普通 Key 账号展示今日统计与额度，不显示 Gemini 徽章', async () => {
    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 4002,
          platform: 'gemini',
          type: 'apikey',
          credentials: {
            base_url: 'https://relay.example.com/gemini',
            api_key: 'sk-relay',
            tier_id: 'aistudio_free'
          },
          extra: {},
          quota_daily_limit: 10,
          quota_daily_used: 2.5
        }),
        todayStats: {
          requests: 123,
          tokens: 2300000,
          cost: 1.79,
          standard_cost: 1.79,
          user_cost: 0
        }
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const text = wrapper.text()
    expect(text).not.toContain('api key')
    expect(text).not.toContain('ai studio')
    expect(text).not.toContain('free')
    expect(text).not.toContain('relay.example.com')
    expect(wrapper.find('account-quota-info-stub').exists()).toBe(false)
    expect(text).toContain('123 req')
    expect(text).toContain('A $1.79')
    expect(text).toContain('U $0.00')
    const bars = wrapper.findAll('usage-progress-bar-stub')
    expect(bars.map((bar) => bar.attributes('label'))).toEqual(['1d'])
    expect(text).not.toContain('admin.accounts.gemini.quotaPolicy.title')
    expect(text).not.toContain('admin.accounts.gemini.quotaPolicy.simulatedNote')
    expect(text).not.toContain('admin.accounts.gemini.rateLimit.unlimited')
    expect(getUsage).not.toHaveBeenCalled()
  })

  it('Gemini 官方 API Key 保留 AI Studio 等级与模拟配额', async () => {
    getUsage.mockResolvedValue({
      gemini_pro_daily: {
        utilization: 20,
        resets_at: '2026-10-11T07:00:00Z',
        remaining_seconds: 3600
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 4003,
          platform: 'gemini',
          type: 'apikey',
          credentials: {
            base_url: 'https://generativelanguage.googleapis.com',
            api_key: 'AIza-official',
            tier_id: 'aistudio_paid'
          },
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: true,
          AccountQuotaInfo: true
        }
      }
    })

    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('ai studio paid')
    expect(text).toContain('admin.accounts.gemini.quotaPolicy.title')
    expect(text).toContain('admin.accounts.gemini.quotaPolicy.simulatedNote')
    expect(getUsage).toHaveBeenCalledWith(4003)
  })

  it('Anthropic OAuth 会渲染 7d F (Fable) 进度条，且 7d S 逻辑保留', async () => {
    getUsage.mockResolvedValue({
      source: 'passive',
      five_hour: {
        utilization: 41,
        resets_at: '2026-07-03T10:00:00Z',
        remaining_seconds: 3600
      },
      seven_day: {
        utilization: 56,
        resets_at: '2026-07-06T22:00:00Z',
        remaining_seconds: 300000
      },
      seven_day_sonnet: {
        utilization: 30,
        resets_at: '2026-07-06T22:00:00Z',
        remaining_seconds: 300000
      },
      seven_day_fable: {
        utilization: 100,
        resets_at: '2026-07-06T22:00:00Z',
        remaining_seconds: 300000
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 3001,
          platform: 'anthropic',
          type: 'oauth',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('5h|41')
    expect(wrapper.text()).toContain('7d|56')
    expect(wrapper.text()).toContain('7d S|30')
    expect(wrapper.text()).toContain('7d F|100')
  })

  it('Anthropic OAuth 无 Fable 数据时不渲染 7d F 进度条', async () => {
    getUsage.mockResolvedValue({
      source: 'passive',
      five_hour: {
        utilization: 41,
        resets_at: '2026-07-03T10:00:00Z',
        remaining_seconds: 3600
      },
      seven_day: {
        utilization: 56,
        resets_at: '2026-07-06T22:00:00Z',
        remaining_seconds: 300000
      }
    })

    const wrapper = mount(AccountUsageCell, {
      props: {
        account: makeAccount({
          id: 3002,
          platform: 'anthropic',
          type: 'oauth',
          extra: {}
        })
      },
      global: {
        stubs: {
          UsageProgressBar: {
            props: ['label', 'utilization', 'resetsAt', 'color'],
            template: '<div class="usage-bar">{{ label }}|{{ utilization }}</div>'
          },
          AccountQuotaInfo: true,
        }
      }
    })

    await flushPromises()

    expect(wrapper.text()).toContain('5h|41')
    expect(wrapper.text()).toContain('7d|56')
    expect(wrapper.text()).not.toContain('7d S')
    expect(wrapper.text()).not.toContain('7d F')
  })
})
