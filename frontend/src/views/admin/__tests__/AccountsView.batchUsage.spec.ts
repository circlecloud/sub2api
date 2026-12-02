import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { KeepAlive, defineComponent, h, ref, type Component } from 'vue'
import { useGoogleSettingsStore } from '@/stores/googleSettings'

import AccountsView from '../AccountsView.vue'
import { activeIntelligenceEngine } from '@/utils/intelligenceEngine'
import { accountBatchUsageCache, clearAccountBatchUsageCache } from '@/utils/accountBatchUsageCache'
import { formatDateTime } from '@/utils/format'
import AccountUsageCell from '@/components/account/AccountUsageCell.vue'
import EditAccountModal from '@/components/account/EditAccountModal.vue'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountIntelligenceTestModal from '@/components/admin/account/AccountIntelligenceTestModal.vue'
import { observeIntelligence, testIntelligence, cancelIntelligence } from '@/api/admin/accounts'
import { getGoogleSettings, getOpenAISettings, updateGoogleSettings, type GoogleSettings } from '@/api/admin/settings'

vi.mock('@/api/admin/accounts', async () => ({ ...await vi.importActual('@/api/admin/accounts'), getById, observeIntelligence: vi.fn(), testIntelligence: vi.fn(), cancelIntelligence: vi.fn() }))
vi.mock('@/api/admin/settings', async () => ({ ...await vi.importActual('@/api/admin/settings'), getOpenAISettings: vi.fn(), getGoogleSettings: vi.fn(), updateGoogleSettings: vi.fn() }))
import type { Account, AccountUsageInfo, IntelligenceTestEvent } from '@/types'

const {
  updateAccount,
  getById,
  getUsage,
  listAccounts,
  listWithEtag,
  getBatchTodayStats,
  getBatchUsage,
  getAllProxies,
  getAllProxiesWithCount,
  getAllGroups
} = vi.hoisted(() => ({
  getById: vi.fn(),
  updateAccount: vi.fn(),
  getUsage: vi.fn(),
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getBatchUsage: vi.fn(),
  getAllProxies: vi.fn(),
  getAllProxiesWithCount: vi.fn(),
  getAllGroups: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getById,
      update: updateAccount,
      getUsage,
      getAvailableModels: vi.fn().mockResolvedValue([]),
      list: listAccounts,
      listWithEtag,
      getBatchTodayStats,
      getBatchUsage,
      getUpstreamBillingProbeSettings: vi.fn().mockResolvedValue({ enabled: true, interval_minutes: 30 }),
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn()
    },
    settings: { getWebSearchEmulationConfig: vi.fn().mockResolvedValue({}), getSettings: vi.fn().mockResolvedValue({}) },
    tlsFingerprintProfiles: { list: vi.fn().mockResolvedValue([]) },
    proxies: {
      getAll: getAllProxies,
      getAllWithCount: getAllProxiesWithCount
    },
    groups: {
      getAll: getAllGroups
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    token: 'test-token'
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
      te: () => false,
      locale: { value: 'en' }
    })
  }
})

const DataTableStub = {
  props: ['data'],
  template: `
    <div>
      <div v-for="row in data" :key="row.id">
        <div :data-test="'platform-' + row.id"><slot name="cell-platform_type" :row="row" /></div>
        <slot name="cell-usage_7d_remaining" :row="row" />
        <slot name="cell-capacity" :row="row" />
        <div :data-test="'actions-' + row.id"><slot name="cell-actions" :row="row" /></div>
      </div>
    </div>
  `
}

const AccountUsageCellStub = {
  props: ['account', 'batchedUsage', 'batchedUsageError', 'batchedUsageLoading', 'requestBatchedUsage', 'antigravityHiddenQuotaWindows', 'antigravityQuotaTagPrefixes'],
  template: `
    <div>
      <button
        :data-test="'auto-usage-' + account.id"
        @click="requestBatchedUsage(account)"
      >
        auto
      </button>
      <button
        :data-test="'force-usage-' + account.id"
        @click="requestBatchedUsage(account, { force: true })"
      >
        refresh
      </button>
      <button :data-test="'bypass-usage-' + account.id" @click="requestBatchedUsage(account, { bypassCache: true, force: false })">reload</button>
      <span :data-test="'usage-error-' + account.id">{{ batchedUsageError }}</span>
      <span :data-test="'usage-data-' + account.id">{{ batchedUsage?.five_hour?.utilization }}</span>
      <span :data-test="'usage-loading-' + account.id">{{ batchedUsageLoading ? 'loading' : 'idle' }}</span>
    </div>
  `
}

const baseAccount = {
  status: 'active',
  schedulable: true,
  concurrency: 1,
  priority: 0,
  error_message: null,
  last_used_at: null,
  expires_at: null,
  auto_pause_on_expired: false,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z'
}

const accounts = [
  { ...baseAccount, id: 101, name: 'openai-web', platform: 'openai', type: 'web' },
  { ...baseAccount, id: 102, name: 'openai-web-platform', platform: 'openai', type: 'web' },
  { ...baseAccount, id: 103, name: 'non-openai-web', platform: 'anthropic', type: 'web' },
  { ...baseAccount, id: 104, name: 'kiro-oauth', platform: 'kiro', type: 'oauth' },
  { ...baseAccount, id: 105, name: 'kiro-api-key', platform: 'kiro', type: 'apikey' },
  { ...baseAccount, id: 106, name: 'kiro-unknown', platform: 'kiro', type: 'unknown' },
  { ...baseAccount, id: 107, name: 'error-openai-web', platform: 'openai', type: 'web', status: 'error' },
  { ...baseAccount, id: 108, name: 'disabled-openai-web', platform: 'openai', type: 'web', status: 'inactive' },
  { ...baseAccount, id: 109, name: 'unschedulable-openai-web', platform: 'openai', type: 'web', schedulable: false }
]

function createDeferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

function mountView(realUsageAndEdit = false, realIntelligence = false, realProgress = false, component: Component = AccountsView) {
  return mount(component, {
    attachTo: realProgress ? document.body : undefined,
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
        },
        DataTable: DataTableStub,
        AccountUsageCell: realUsageAndEdit ? false : AccountUsageCellStub,
        OpenAIQuotaResetCell: { template: '<div><slot name="pre-actions" /></div>' },
        UsageProgressBar: !realProgress,
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ModelRestrictionSettings: true,
        ProxySelector: true,
        GroupSelector: true,
        HelpTooltip: true,
        Pagination: true,
        ConfirmDialog: true,
        AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /></div>' },
        AccountTableFilters: { template: '<div></div>' },
        AccountBulkActionsBar: true,
        AccountActionMenu: true,
        ImportDataModal: true,
        ReAuthAccountModal: true,
        AccountTestModal: true,
        AccountIntelligenceTestModal: realIntelligence ? false : true,
        AccountStatsModal: true,
        ScheduledTestsPanel: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        ErrorPassthroughRulesModal: true,
        TLSFingerprintProfilesModal: true,
        CreateAccountModal: true,
        EditAccountModal: realUsageAndEdit ? false : true,
        BulkEditAccountModal: true,
        PlatformTypeBadge: true,
        AccountCapacityCell: true,
        AccountStatusIndicator: true,
        AccountTodayStatsCell: true,
        AccountGroupsCell: true,
        Icon: true
      }
    }
  })
}

async function flushUsageBatch() {
  await new Promise(resolve => setTimeout(resolve, 0))
  await flushPromises()
}

enableAutoUnmount(afterEach)

describe('admin AccountsView batched usage eligibility', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getGoogleSettings).mockReset().mockResolvedValue({ antigravity_model_ids: ['gemini-3-pro-high'], antigravity_hidden_quota_windows: [] })
    vi.mocked(updateGoogleSettings).mockReset()
    clearAccountBatchUsageCache()
    localStorage.clear()
    vi.mocked(getOpenAISettings).mockReset().mockResolvedValue({  } as Awaited<ReturnType<typeof getOpenAISettings>>)

    updateAccount.mockReset()
    getById.mockReset()
    vi.mocked(observeIntelligence).mockReset()
    vi.mocked(testIntelligence).mockReset()
    vi.mocked(cancelIntelligence).mockReset()
    getUsage.mockReset()
    listAccounts.mockReset()
    listWithEtag.mockReset()
    getBatchTodayStats.mockReset()
    getBatchUsage.mockReset()
    getAllProxies.mockReset()
    getAllProxiesWithCount.mockReset()
    getAllGroups.mockReset()

    listAccounts.mockResolvedValue({
      items: accounts,
      total: accounts.length,
      page: 1,
      page_size: 20,
      pages: 1
    })
    listWithEtag.mockResolvedValue({
      notModified: true,
      etag: null,
      data: null
    })
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getBatchUsage.mockResolvedValue({ usage: {}, errors: {} })
    getAllProxies.mockResolvedValue([])
    getAllProxiesWithCount.mockResolvedValue([])
    getAllGroups.mockResolvedValue([])
  })

  it.each([undefined, 'unsupported-engine'])('skips %s account engine identities and initializes from a later supported row', async engine => {
    const previous = activeIntelligenceEngine.value
    activeIntelligenceEngine.value = undefined
    const state = { enabled: true, applicable: true, history_count: 5, models: [] }
    listAccounts.mockResolvedValue({ items: [{ ...accounts[0], intelligence_status: { ...state, engine } }, { ...accounts[1], intelligence_status: { ...state, engine: 'lm-detector' } }], total: 2, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    try {
      await flushPromises()
      expect(activeIntelligenceEngine.value).toBe('lm-detector')
      expect(listAccounts).toHaveBeenCalledTimes(1)
      expect(testIntelligence).not.toHaveBeenCalled()
      expect(cancelIntelligence).not.toHaveBeenCalled()
    } finally { wrapper.unmount(); activeIntelligenceEngine.value = previous }
  })

  it('merges terminal fresh history after an older pending read without polling or another GET', async () => {
    const oldRound = { engine: 'lm-detector' as const, checked_at: '2026-01-01T00:00:00Z', request_model: 'model-a', upstream_model: 'routed-a', round_id: 'old', execution: { status: 'completed', completed_samples: 3, total_samples: 3, requests: 3 }, analysis: { status: 'scored' as const, calibrated: true, valid_samples: 3, probability: 0.9 }, comparison: { status: 'match' as const }, policy: { applied: false }, source: {} }
    const live = { ...accounts[0], intelligence_status: { engine: 'lm-detector', enabled: true, applicable: true, runtime_available: true, history_count: 5, models: [{ request_model: 'model-a', model: 'routed-a', mode: 'observe', running: true, running_until: new Date(Date.now() + 600_000).toISOString(), task_id: 'view-terminal-task', history: [oldRound] }] } } as Account
    const newRound = { ...oldRound, round_id: 'fresh', checked_at: '2026-01-01T00:01:00Z', comparison: { status: 'mismatch' as const } }
    const fresh = { ...live, intelligence_status: { ...live.intelligence_status!, models: [{ ...live.intelligence_status!.models[0]!, running: false, history: [newRound] }] } }
    const oldRead = createDeferred<Account>()
    const freshRead = createDeferred<Account>()
    getById.mockReturnValueOnce(oldRead.promise).mockReturnValueOnce(freshRead.promise)
    listAccounts.mockResolvedValue({ items: [live], total: 1, page: 1, page_size: 20, pages: 1 })
    let receive!: (message: IntelligenceTestEvent) => void
    vi.mocked(observeIntelligence).mockImplementation((_id, _task, signal, callback) => {
      receive = callback
      return new Promise(resolve => signal.addEventListener('abort', () => resolve(), { once: true }))
    })
    const wrapper = mountView(false, true)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      cell.vm.$emit('test-intelligence', cell.props('account'), 'model-a')
      await flushPromises()
      expect(getById).toHaveBeenCalledTimes(1)
      expect(observeIntelligence).toHaveBeenCalledTimes(1)
      receive({ event: 'snapshot', data: { engine: 'lm-detector', task_id: 'view-terminal-task', version: 2, source: 'background', account_id: live.id, request_model: 'model-a', upstream_model: 'routed-a', expected_model_id: 'model-a', mode: 'observe', total: 3, status: 'completed', samples: [], saved: true, result: { result: newRound, saved: true }, started_at: '', updated_at: '' } })
      await flushPromises()
      expect(getById).toHaveBeenCalledTimes(1)
      expect(cell.props('account').intelligence_status!.models[0]!.history[0]!.round_id).toBe('old')
      oldRead.resolve({ ...live, intelligence_status: { ...live.intelligence_status! } })
      await flushPromises()
      expect(getById).toHaveBeenCalledTimes(2)
      freshRead.resolve(fresh)
      await flushPromises()
      expect(cell.props('account').intelligence_status).toEqual(fresh.intelligence_status)
      expect(wrapper.getComponent(AccountIntelligenceTestModal).props('account')!.intelligence_status).toEqual(fresh.intelligence_status)
      expect(getById).toHaveBeenCalledTimes(2)
      expect(listAccounts).toHaveBeenCalledTimes(1)
      expect(listWithEtag).not.toHaveBeenCalled()
      expect(testIntelligence).not.toHaveBeenCalled()
      expect(cancelIntelligence).not.toHaveBeenCalled()
    } finally {
      oldRead.resolve(live)
      freshRead.resolve(fresh)
      wrapper.unmount()
      await flushPromises()
    }
  })

  it('merges saved detection into the row and open details, rejecting late scope and status snapshots', async () => {
    const original: Account['intelligence_status'] = { engine: 'lm-detector', enabled: true, applicable: true, history_count: 5, models: [] }
    listAccounts.mockResolvedValue({ items: [{ ...baseAccount, intelligence_status: original }], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    await flushPromises()
    const cell = wrapper.getComponent(AccountCapacityCell)
    const row = cell.props('account')
    const scope = cell.props('snapshotScope')
    getById.mockResolvedValueOnce(null)
    cell.vm.$emit('test-intelligence', row, 'model')
    await flushPromises()
    const updated = { ...original, enabled: false }
    cell.vm.$emit('merge-intelligence', row.id, updated, scope, row.intelligence_status)
    await flushPromises()
    expect(cell.props('account').intelligence_status).toEqual(updated)
    expect(wrapper.getComponent(AccountIntelligenceTestModal).props('account').intelligence_status).toEqual(updated)
    expect(getById).toHaveBeenCalledTimes(1)
    expect(listAccounts).toHaveBeenCalledTimes(1)
    cell.vm.$emit('merge-intelligence', row.id, original, scope, row.intelligence_status)
    cell.vm.$emit('merge-intelligence', row.id, original, scope! + 1, cell.props('account').intelligence_status)
    await flushPromises()
    expect(cell.props('account').intelligence_status).toEqual(updated)
    expect(wrapper.getComponent(AccountIntelligenceTestModal).props('account').intelligence_status).toEqual(updated)
    wrapper.unmount()
  })

  it.each([
    { status: 'inactive', historyOnly: false, retry: false },
    { status: 'active', historyOnly: false, retry: false },
    { status: 'inactive', historyOnly: true, retry: false },
    { status: 'active', historyOnly: false, retry: true },
    { status: 'active', historyOnly: true, retry: true }
  ])('真实编辑 PUT 保存后保留预测或最新历史入口及展开状态 $status history=$historyOnly retry=$retry', async ({ status, historyOnly, retry }) => {
    const now = Date.now()
    const end = new Date(now + 86400000).toISOString()
    const account = { ...baseAccount, id: status === 'inactive' ? 9101 : 9102, name: 'before', notes: '',
      platform: 'openai', type: 'oauth', status, credentials: {}, proxy_id: null, extra: {
        codex_usage_updated_at: new Date(now).toISOString(), codex_7d_used_percent: historyOnly ? 0 : 25,
        codex_7d_reset_at: end, codex_7d_window_minutes: 10080
      }, group_ids: [] } as unknown as Account
    const snapshot = { kind: 'estimate' as const, window_minutes: 10080, used_percent: 25,
      sample_start: new Date(now - 3600000).toISOString(), sample_end: new Date(now).toISOString(),
      requests: 13600, tokens: 68000000, cost: 23, user_cost: 2.3 }
    const usage: AccountUsageInfo = { updated_at: new Date(now).toISOString(), seven_day: { utilization: historyOnly ? 0 : 25, resets_at: end, remaining_seconds: 86400,
      // 25% 的同窗口累计请求数对应满额 13.60k；历史模式不提供当前累计统计。
      window_stats: historyOnly ? null : { requests: 3400, tokens: 17000000, cost: 5.75 },
      prediction: { current_start: new Date(now - 6 * 86400000).toISOString(), current_end: end,
        current: historyOnly ? null : snapshot, recent_resets: [1, 2].map(daysAgo => ({
          cycle_id: `previous-${daysAgo}`, reset_time: new Date(now - daysAgo * 86400000).toISOString(),
          cycle_start: new Date(now - (7 + daysAgo) * 86400000).toISOString(), reset_at: new Date(now - daysAgo * 86400000).toISOString(),
          ended_at: new Date(now - daysAgo * 86400000).toISOString(), end_reason: 'natural' as const, max_used_percent: 25,
          actual_stats: null, stats_updated_at: new Date(now).toISOString(), stats_unavailable: false, stats_stale: false,
          window_minutes: 10080, used_percent: 25, snapshot: { ...snapshot, kind: 'actual' as const, requests: daysAgo === 1 ? 1000 : 500 }
        })) } } }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValue({ usage: { [account.id]: usage }, errors: {} })
    getUsage.mockResolvedValue(usage)
    const wrapper = mountView(true)
    try {
      await flushPromises()
      await flushUsageBatch()
      const cell = wrapper.getComponent(AccountUsageCell)
      const summarySelector = historyOnly ? '[data-testid="prediction-history-latest"]' : '[data-testid="seven-day-prediction"]'
      const assertUsageDisplay = (expanded: boolean) => {
        expect(cell.find('[data-testid="seven-day-prediction"]').exists()).toBe(!historyOnly)
        expect(cell.find('[data-testid="prediction-history-latest"]').exists()).toBe(historyOnly)
        const summary = cell.get(summarySelector)
        expect(summary.text()).toContain(historyOnly ? '1.0k req' : '13.6k req')
        expect(summary.attributes('aria-expanded')).toBe(String(expanded))
        expect(summary.element.lastElementChild?.textContent).toBe(expanded ? '▾' : '▸')
        expect(cell.find('[data-testid="seven-day-prediction-history"]').exists()).toBe(expanded)
        const entries = cell.findAll('[data-testid="prediction-history-entry"]')
        expect(entries).toHaveLength(expanded ? (historyOnly ? 1 : 2) : 0)
        const latest = historyOnly ? summary : expanded ? entries[0] : null
        if (latest) {
          expect(latest.get('[data-testid="prediction-tags"]').findAll('span').map(tag => tag.text())).toEqual([
            '1.0k req', '68.0M', 'A $23.00', 'U $2.30'
          ])
          expect(latest.get('time').attributes('datetime')).toBe(new Date(now - 86400000).toISOString())
        }
        if (expanded) {
          const dates = [new Date(now - 86400000).toISOString(), new Date(now - 2 * 86400000).toISOString()]
          expect(entries.map(entry => entry.get('time').attributes('datetime'))).toEqual(historyOnly ? dates.slice(1) : dates)
          expect(entries.at(-1)!.text()).toContain('500 req')
          if (historyOnly) expect(cell.get('[data-testid="seven-day-prediction-history"]').text()).not.toContain('1.0k req')
        }
      }
      assertUsageDisplay(false)
      const batchCalls = getBatchUsage.mock.calls.length
      await cell.get(summarySelector).trigger('click')
      expect(getBatchUsage.mock.calls).toHaveLength(batchCalls)
      assertUsageDisplay(true)
      const initialUsage = cell.props('batchedUsage')
      for (const [field, value] of [['name', 'renamed'], ['notes', 'edited notes']] as const) {
        const saved = { ...cell.props('account'), [field]: value, updated_at: new Date(now + (field === 'name' ? 1000 : 2000)).toISOString() }
        if (retry && field === 'name') getBatchUsage.mockResolvedValueOnce({ usage: {}, errors: { [account.id]: 'refresh failed' } })
        expect(saved).not.toHaveProperty('seven_day')
        getById.mockResolvedValueOnce(cell.props('account'))
        updateAccount.mockResolvedValueOnce(saved)
        await wrapper.get(`[data-test="actions-${account.id}"] button`).trigger('click')
        await flushPromises()
        const modal = wrapper.getComponent(EditAccountModal)
        await modal.get(field === 'name' ? '[data-tour="edit-account-form-name"]' : 'textarea').setValue(value)
        await modal.get('#edit-account-form').trigger('submit')
        await flushPromises()
        await flushUsageBatch()
        expect(updateAccount).toHaveBeenLastCalledWith(account.id, expect.objectContaining({ [field]: value }))
        expect(modal.emitted('updated')?.at(-1)?.[0]).toEqual(saved)
        expect(cell.props('account')[field]).toBe(value)
        expect(cell.props('batchedUsage')).toBe(initialUsage)
        assertUsageDisplay(true)
        expect(cell.props('batchedUsageError')).toBe(retry && field === 'name' ? 'refresh failed' : null)
      }
      expect(getUsage).not.toHaveBeenCalled()
      expect(getBatchUsage.mock.calls).toEqual(status === 'inactive'
        ? [[[account.id], false]]
        : [[[account.id], false], [[account.id], false], [[account.id], false]])
    } finally {
      wrapper.unmount()
    }
  })

  it.each([false, true])('real OAuth page shows the first degraded batch window without caching it as success (unknown=%s)', async unknown => {
    const account = { ...baseAccount, id: 98401 + Number(unknown), name: 'first-degraded-oauth', platform: 'openai', type: 'oauth' }
    const observedAt = '2026-11-11T03:33:55Z'
    const response: AccountUsageInfo = Object.freeze({
      source: 'passive',
      updated_at: unknown ? null : observedAt,
      five_hour: null,
      seven_day: {
        utilization: unknown ? 0 : 100,
        utilization_unknown: unknown,
        resets_at: null,
        remaining_seconds: 0,
        window_stats: { requests: 2, tokens: 100, cost: 0, standard_cost: 0, user_cost: 0 }
      },
      error_code: 'quota_refresh_failed',
      error: 'Could not refresh quota'
    })
    const original = JSON.stringify(response)
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValueOnce({
      usage: { [account.id]: response },
      errors: unknown ? { [account.id]: 'Could not refresh quota' } : {}
    })
    let wrapper = mountView(true, false, true)
    try {
      await flushPromises()
      await flushUsageBatch()
      const cell = wrapper.getComponent(AccountUsageCell)
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false]])
      expect(getUsage).not.toHaveBeenCalled()
      expect(cell.props('batchedUsage')).toEqual(response)
      expect(cell.props('batchedUsageError')).toBe('Could not refresh quota')
      expect(cell.props('batchedUsageLoading')).toBe(false)
      expect(cell.get('[role="alert"]').text()).toContain(unknown ? 'quotaRefreshFailedUnknown' : 'quotaRefreshFailedCached')
      expect(cell.get('[data-testid="account-usage-refresh-error"]').text()).toBe('Could not refresh quota')
      expect(cell.text()).toContain('2 req')
      const queryTitle = 'admin.accounts.usageWindow.activeQuery'
      expect(cell.get('[data-testid="openai-usage-active-query-button"]').attributes('title')).toBe(
        unknown ? queryTitle : `${queryTitle}\nadmin.accounts.usageWindow.quotaObservedAt ${formatDateTime(observedAt)}`
      )
      expect(cell.find('time').exists()).toBe(false)
      const sevenDay = cell.findAllComponents({ name: 'UsageProgressBar' }).find(bar => bar.props('label') === '7d')
      expect(sevenDay?.props('utilization')).toBe(unknown ? 0 : 100)
      expect(sevenDay?.props('utilizationUnknown')).toBe(unknown)
      expect(JSON.stringify(response)).toBe(original)
      expect(accountBatchUsageCache.get(account.id)).toBeUndefined()
      wrapper.unmount()

      const recovered: AccountUsageInfo = {
        source: 'passive', updated_at: observedAt,
        seven_day: { ...response.seven_day!, utilization: 65, utilization_unknown: false }
      }
      getBatchUsage.mockResolvedValueOnce({ usage: { [account.id]: recovered }, errors: {} })
      wrapper = mountView(true, false, true)
      await flushPromises()
      await flushUsageBatch()
      const remounted = wrapper.getComponent(AccountUsageCell)
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false], [[account.id], false]])
      expect(getUsage).not.toHaveBeenCalled()
      expect(remounted.props('batchedUsage')).toEqual(recovered)
      expect(remounted.props('batchedUsageError')).toBeNull()
      expect(remounted.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
      expect(remounted.find('[role="alert"]').exists()).toBe(false)
      expect(accountBatchUsageCache.get(account.id)?.data).toEqual(recovered)
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['http', 'account', 'embedded'] as const)('real OAuth usage actions retain one query across parent %s failures and successful retries', async kind => {
    const account = { ...baseAccount, id: 98400, name: 'openai-oauth', platform: 'openai', type: 'oauth' }
    const snapshot: AccountUsageInfo = {
      updated_at: '', five_hour: { utilization: 42 }, seven_day: { utilization: 36 }
    }
    const genericHttpError = 'Request failed with status code 502'
    const querySelector = '[data-testid="openai-usage-active-query-button"]'
    const retrySelector = '[data-testid="account-usage-retry-button"]'
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValueOnce({ usage: { [account.id]: snapshot }, errors: {} })
    const wrapper = mountView(true)
    try {
      await flushPromises()
      await flushUsageBatch()
      const cell = wrapper.getComponent(AccountUsageCell)
      expect(cell.props('batchedUsage')).toEqual(snapshot)
      expect(cell.findAll(querySelector)).toHaveLength(1)

      const pending = createDeferred<{ usage: Record<string, AccountUsageInfo>; errors: Record<string, string> }>()
      getBatchUsage.mockReturnValueOnce(pending.promise)
      const query = cell.get(querySelector)
      await query.trigger('click')
      await flushUsageBatch()
      expect(query.attributes('disabled')).toBeDefined()
      expect(cell.props('batchedUsageLoading')).toBe(true)
      await query.trigger('click')
      await flushUsageBatch()
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false], [[account.id], true]])
      if (kind === 'http') {
        pending.reject({ status: 502, message: genericHttpError })
      } else {
        pending.resolve({
          usage: kind === 'embedded' ? { [account.id]: { ...snapshot, error: genericHttpError } } : {},
          errors: kind === 'account' ? { [account.id]: genericHttpError } : {}
        })
      }
      await flushPromises()
      await flushUsageBatch()

      expect(cell.props('batchedUsageError')).toBe(genericHttpError)
      const feedback = cell.get('[data-testid="account-usage-refresh-error"]')
      expect(feedback.text()).toBe(genericHttpError)
      expect(feedback.attributes('title')).toBe(genericHttpError)
      expect(cell.findAll(querySelector)).toHaveLength(1)
      expect(cell.find(retrySelector).exists()).toBe(false)
      expect(cell.get(querySelector).attributes('disabled')).toBeUndefined()
      expect(cell.props('batchedUsage')).toEqual(snapshot)
      expect(cell.findAllComponents({ name: 'UsageProgressBar' }).map(bar => bar.props('utilization'))).toEqual([42, 36])
      expect(getUsage).not.toHaveBeenCalled()

      const refreshed = { ...snapshot, five_hour: { utilization: 65 } }
      getBatchUsage.mockResolvedValueOnce({ usage: { [account.id]: refreshed }, errors: {} })
      await cell.get(querySelector).trigger('click')
      await flushUsageBatch()
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false], [[account.id], true], [[account.id], true]])
      expect(cell.props('batchedUsageError')).toBeNull()
      expect(cell.props('batchedUsage')).toEqual(refreshed)
      expect(cell.props('batchedUsageLoading')).toBe(false)
      expect(cell.find('[data-testid="account-usage-refresh-error"]').exists()).toBe(false)
      expect(cell.text()).not.toContain(genericHttpError)
      expect(cell.findAll(querySelector)).toHaveLength(1)
      expect(cell.get(querySelector).attributes('disabled')).toBeUndefined()
      expect(cell.find(retrySelector).exists()).toBe(false)
      expect(cell.findAllComponents({ name: 'UsageProgressBar' }).map(bar => bar.props('utilization'))).toEqual([65, 36])
      expect(getUsage).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['http', 'account'])('shows %s failures, retains prior usage and allows retry', async (kind) => {
    getBatchUsage.mockResolvedValueOnce({ usage: { 101: { five_hour: { utilization: 42 } } }, errors: {} })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await flushUsageBatch()
    if (kind === 'http') {
      getBatchUsage.mockRejectedValueOnce({ response: { data: { message: 'upstream unavailable' } } })
    } else {
      getBatchUsage.mockResolvedValueOnce({ usage: {}, errors: { 101: 'upstream unavailable' } })
    }
    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(wrapper.get('[data-test="usage-error-101"]').text()).toBe('upstream unavailable')
    expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')
    expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('idle')
    getBatchUsage.mockResolvedValueOnce({ usage: { 101: { five_hour: { utilization: 45 } } }, errors: {} })
    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(wrapper.get('[data-test="usage-error-101"]').text()).toBe('')
    expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('45')
    wrapper.unmount()
  })

  it.each(['embedded', 'separate'])('首次 %s 业务失败不会写入批量成功缓存，异常账号可重试', async (kind) => {
    getBatchUsage.mockResolvedValueOnce({
      usage: { 107: { five_hour: { utilization: 42 }, ...(kind === 'embedded' ? { error: 'temporary failure' } : {}) } },
      errors: kind === 'separate' ? { 107: 'temporary failure' } : {}
    })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="auto-usage-107"]').trigger('click')
    await flushUsageBatch()
    expect(wrapper.get('[data-test="usage-error-107"]').text()).toBe('temporary failure')
    expect(wrapper.get('[data-test="usage-loading-107"]').text()).toBe('idle')
    getBatchUsage.mockClear()
    getBatchUsage.mockResolvedValueOnce({ usage: { 107: { five_hour: { utilization: 45 } } }, errors: {} })
    await wrapper.get('[data-test="auto-usage-107"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).toHaveBeenCalledWith([107], false)
    expect(wrapper.get('[data-test="usage-error-107"]').text()).toBe('')
    expect(wrapper.get('[data-test="usage-data-107"]').text()).toBe('45')
    wrapper.unmount()
  })

  it('prediction 随已有批量响应及缓存原样透传，强制刷新不会被旧批量响应覆盖', async () => {
    const oauthAccount = { ...baseAccount, id: 110, name: 'openai-oauth', platform: 'openai', type: 'oauth' }
    listAccounts.mockResolvedValue({ items: [oauthAccount], total: 1, page: 1, page_size: 20, pages: 1 })
    const makeUsage = (requests: number) => ({
      updated_at: '2026-09-09T00:00:00Z',
      seven_day: {
        utilization: 3,
        resets_at: '2026-09-10T00:00:00Z',
        remaining_seconds: 86400,
        window_stats: { requests, tokens: 38800000, cost: 55.03, user_cost: 5.35 },
        prediction: {
          current_start: '2026-09-03T00:00:00Z',
          current_end: '2026-09-10T00:00:00Z',
          current: {
            kind: 'estimate', window_minutes: 10080,
            sample_start: '2026-09-03T00:00:00Z', sample_end: '2026-09-09T00:00:00Z', used_percent: 3,
            requests: requests * 10, tokens: 388000000, cost: 550.3, user_cost: 53.5
          },
          recent_resets: [{
            cycle_id: 'previous-cycle', reset_time: '2026-09-03T00:00:00Z', window_minutes: 43200, used_percent: 60,
            snapshot: {
              kind: 'estimate', window_minutes: 43200,
              sample_start: '2026-08-04T00:00:00Z', sample_end: '2026-09-03T00:00:00Z', used_percent: 60,
              requests: 1000, tokens: 10000000, cost: 100, user_cost: 10
            }
          }]
        }
      }
    })
    const cached = makeUsage(408)
    getBatchUsage.mockResolvedValueOnce({ usage: { '110': cached }, errors: {} })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="auto-usage-110"]').trigger('click')
    await flushUsageBatch()
    const cell = () => wrapper.findComponent(AccountUsageCellStub)
    expect(cell().props('batchedUsage')).toEqual(cached)
    await wrapper.get('[data-test="auto-usage-110"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(cell().props('batchedUsage').seven_day.prediction).toEqual(cached.seven_day.prediction)

    const oldRequest = createDeferred<{ usage: Record<string, ReturnType<typeof makeUsage>>; errors: Record<string, string> }>()
    const freshRequest = createDeferred<{ usage: Record<string, ReturnType<typeof makeUsage>>; errors: Record<string, string> }>()
    getBatchUsage.mockReturnValueOnce(oldRequest.promise).mockReturnValueOnce(freshRequest.promise)
    await wrapper.get('[data-test="bypass-usage-110"]').trigger('click')
    await flushUsageBatch()
    await wrapper.get('[data-test="force-usage-110"]').trigger('click')
    await flushUsageBatch()
    const fresh = makeUsage(800)
    freshRequest.resolve({ usage: { '110': fresh }, errors: {} })
    await flushPromises()
    expect(cell().props('batchedUsage')).toEqual(fresh)
    oldRequest.resolve({ usage: { '110': makeUsage(1) }, errors: {} })
    await flushPromises()
    expect(cell().props('batchedUsage')).toEqual(fresh)
    await flushUsageBatch()
    expect(getBatchUsage.mock.calls).toEqual([[[110], false], [[110], false], [[110], true]])
    wrapper.unmount()
  })

  it('Google共享设置每页一次加载，KeepAlive首次不重复，重新激活复用在途并刷新已完成数据', async () => {
    const pending = createDeferred<GoogleSettings>()
    const settings: GoogleSettings = { antigravity_model_ids: ['gemini-3-pro-high'],
      antigravity_hidden_quota_windows: [{ group_key: 'gemini', window: 'weekly' }] }
    vi.mocked(getGoogleSettings).mockReturnValueOnce(pending.promise).mockResolvedValue(settings)
    const visible = ref(true)
    const host = defineComponent({ setup: () => () => h(KeepAlive, null, {
      default: () => visible.value ? h(AccountsView) : null
    }) })
    const wrapper = mountView(false, false, false, host)
    await flushPromises()
    expect(getGoogleSettings).toHaveBeenCalledTimes(1)
    visible.value = false
    await flushPromises()
    visible.value = true
    await flushPromises()
    expect(getGoogleSettings).toHaveBeenCalledTimes(1)
    pending.resolve(settings)
    await flushPromises()
    expect(wrapper.findAllComponents(AccountUsageCell).every(cell =>
      JSON.stringify(cell.props('antigravityHiddenQuotaWindows')) === JSON.stringify(settings.antigravity_hidden_quota_windows)
    )).toBe(true)
    visible.value = false
    await flushPromises()
    visible.value = true
    await flushPromises()
    expect(getGoogleSettings).toHaveBeenCalledTimes(2)
    expect(getUsage).not.toHaveBeenCalled()
  })

  it('Google设置读取失败下发全部显示，已有缓存设置不覆盖新错误状态', async () => {
    const store = useGoogleSettingsStore()
    store.settings = { antigravity_model_ids: ['gemini-3-pro-high'],
      antigravity_hidden_quota_windows: [{ group_key: 'gemini', window: 'weekly' }] }
    store.loadState = 'loaded'
    vi.mocked(getGoogleSettings).mockRejectedValueOnce(new Error('settings unavailable'))
    const wrapper = mountView()
    await flushPromises()
    expect(store.loadState).toBe('error')
    expect(store.settings.antigravity_hidden_quota_windows).toHaveLength(1)
    expect(wrapper.findAllComponents(AccountUsageCell).every(cell => cell.props('antigravityHiddenQuotaWindows').length === 0)).toBe(true)
    expect(getGoogleSettings).toHaveBeenCalledTimes(1)
  })

  it('Google保存后的共享显示设置即时作用于所有真实用量单元格且不额外请求usage', async () => {
    const rows = [9261, 9262].map(id => ({ ...baseAccount, id, name: `ag-${id}`, platform: 'antigravity', type: 'oauth' }))
    listAccounts.mockResolvedValue({ items: rows, total: rows.length, page: 1, page_size: 20, pages: 1 })
    const settings: GoogleSettings = { antigravity_model_ids: ['gemini-3-pro-high'],
      antigravity_hidden_quota_windows: [{ group_key: 'gemini', window: 'weekly' }] }
    vi.mocked(getGoogleSettings).mockResolvedValue(settings)
    const usage: AccountUsageInfo = { updated_at: new Date().toISOString(), antigravity_quota_groups:
      ['gemini', '3p', 'gemini-argon-wtu'].map(key => ({ key, name: key, windows: [{ window: 'weekly', bucket_id: key,
        utilization: 20, window_minutes: 10080, resets_at: new Date(Date.now() + 3600000).toISOString(),
        utilization_sampled_at: new Date().toISOString(), window_stats: { requests: 20, tokens: 200, cost: 2 } }] })) }
    getBatchUsage.mockResolvedValue({ usage: Object.fromEntries(rows.map(row => [row.id, usage])), errors: {} })
    const wrapper = mountView(true, false, true)
    await flushPromises()
    await flushUsageBatch()
    const cells = wrapper.findAllComponents(AccountUsageCell)
    expect(cells).toHaveLength(2)
    expect(cells.every(cell => cell.findAll('[data-testid="usage-progress-label"]').map(label => label.text()).join(',') === 'Claude,Argon')).toBe(true)
    const updated = { ...settings, antigravity_hidden_quota_windows: [{ group_key: '3p', window: 'weekly' }],
      antigravity_quota_tag_prefixes: [{ group_key: 'gemini', window: 'weekly', tag_prefix: 'G' }] }
    vi.mocked(updateGoogleSettings).mockResolvedValue(updated)
    await useGoogleSettingsStore().save({ antigravity_hidden_quota_windows: updated.antigravity_hidden_quota_windows,
      antigravity_quota_tag_prefixes: updated.antigravity_quota_tag_prefixes })
    await flushPromises()
    expect(cells.every(cell => cell.findAll('[data-testid="usage-progress-label"]').map(label => label.text()).join(',') === 'G,Argon')).toBe(true)
    expect(cells.every(cell => cell.get('[data-testid="antigravity-quota-window"]').attributes('data-bucket-id') === 'gemini')).toBe(true)
    expect(cells.every(cell => cell.get('[data-testid="usage-progress-label"]').attributes('aria-label')?.startsWith('G · 7d'))).toBe(true)
    expect(getGoogleSettings).toHaveBeenCalledTimes(1)
    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(getUsage).not.toHaveBeenCalled()
  })

  it('Antigravity 双周期共享批量数据，多账户交互隔离且平台tier仅显示一份', async () => {
    const rows = [
      { ...baseAccount, id: 9251, name: 'antigravity-pro', platform: 'antigravity', type: 'oauth',
        extra: { load_code_assist: { paidTier: { id: 'g1-pro-tier' }, ineligibleTiers: [{ reason: 'blocked' }] } } },
      { ...baseAccount, id: 9252, name: 'antigravity-ultra', platform: 'antigravity', type: 'oauth',
        extra: { load_code_assist: { currentTier: { id: 'g1-ultra-tier' } } } }
    ]
    listAccounts.mockResolvedValue({ items: rows, total: rows.length, page: 1, page_size: 20, pages: 1 })
    const makeAntigravityUsage = (accountId: number): AccountUsageInfo => ({
      updated_at: new Date().toISOString(),
      antigravity_quota_groups: ['gemini-argon-wtu', '3p', 'gemini'].map((key, index) => ({
        key, name: key,
        windows: ['weekly', '5h'].map(window => ({
          window, bucket_id: `${accountId}-${key}-${window}`, window_minutes: window === 'weekly' ? 10080 : 300,
          utilization: 20, utilization_sampled_at: new Date().toISOString(),
          resets_at: new Date(Date.now() + 3600000).toISOString(),
          window_stats: { requests: 10 * (index + 1), tokens: 100 * (index + 1), cost: index + 1, user_cost: index + 2 }
        }))
      }))
    })
    getBatchUsage.mockResolvedValue({ usage: Object.fromEntries(rows.map(row => [row.id, makeAntigravityUsage(row.id)])), errors: {} })
    const wrapper = mountView(true, false, true)
    await flushPromises()
    await flushUsageBatch()
    expect(getBatchUsage.mock.calls).toEqual([[[9251, 9252], false]])
    const cells = wrapper.findAllComponents(AccountUsageCell)
    expect(cells).toHaveLength(2)
    const first = cells.find(cell => cell.props('account').id === 9251)!
    const second = cells.find(cell => cell.props('account').id === 9252)!
    for (const cell of cells) {
      expect(cell.findAll('[data-testid="antigravity-quota-period"]').map(period => period.attributes('data-window')))
        .toEqual(['5h', 'weekly'])
      expect(cell.findAll('[data-testid="usage-progress-label"]').map(label => label.text()))
        .toEqual(['Gemini', 'Claude', 'Argon', 'Gemini', 'Claude', 'Argon'])
    }
    expect(wrapper.get('[data-test="platform-9251"]').text()).toBe('admin.accounts.tier.pro')
    expect(wrapper.get('[data-test="platform-9252"]').text()).toBe('admin.accounts.tier.ultra')
    expect(wrapper.text().match(/admin\.accounts\.tier\.pro/g)).toHaveLength(1)
    expect(wrapper.text().match(/admin\.accounts\.tier\.ultra/g)).toHaveLength(1)
    expect(first.find('[data-testid="antigravity-ineligible-warning"]').exists()).toBe(true)
    expect(second.find('[data-testid="antigravity-ineligible-warning"]').exists()).toBe(false)
    const summary = (cell: typeof first, window: string) => cell.get(`[data-testid="antigravity-quota-period"][data-window="${window}"] [data-testid="antigravity-period-stats"]`)
    await first.get('[data-bucket-id="9251-3p-weekly"] [data-testid="usage-progress-label"]').trigger('mouseover')
    expect(summary(first, 'weekly').attributes('data-bucket-id')).toBe('9251-3p-weekly')
    expect(summary(first, 'weekly').text()).toContain('20 req')
    expect(summary(first, '5h').attributes('data-bucket-id')).toBe('9251-gemini-5h')
    expect(summary(second, 'weekly').attributes('data-bucket-id')).toBe('9252-gemini-weekly')
    const focusedTrack = second.get('[data-bucket-id="9252-gemini-argon-wtu-5h"] [data-testid="usage-progress-track"]').element as HTMLElement
    focusedTrack.focus()
    await wrapper.vm.$nextTick()
    expect(summary(second, '5h').attributes('data-bucket-id')).toBe('9252-gemini-argon-wtu-5h')
    expect(summary(first, 'weekly').attributes('data-bucket-id')).toBe('9251-3p-weekly')
    await first.get('[data-testid="antigravity-quota-period"][data-window="weekly"]').trigger('mouseleave')
    expect(summary(first, 'weekly').attributes('data-bucket-id')).toBe('9251-gemini-weekly')
    await flushUsageBatch()
    expect(getBatchUsage.mock.calls).toEqual([[[9251, 9252], false]])
    expect(getUsage).not.toHaveBeenCalled()
  })

  it('Excel shadow first render shares a non-forced batch with its Web parent and displays the returned 30d window', async () => {
    const parent = { ...baseAccount, id: 9200, name: 'web-parent', platform: 'openai', type: 'web' }
    const shadow = { ...baseAccount, id: 9201, name: 'excel-shadow', platform: 'openai', type: 'oauth',
      parent_account_id: parent.id, upstream_protocol: 'excel',
      credentials: { plan_type: 'free', chatgpt_plan_type: 'free' } }
    listAccounts.mockResolvedValue({ items: [parent, shadow], total: 2, page: 1, page_size: 20, pages: 1 })
    const pending = createDeferred<{ usage: Record<string, AccountUsageInfo>; errors: Record<string, string> }>()
    getBatchUsage.mockReturnValueOnce(pending.promise)
    const usage: AccountUsageInfo = {
      updated_at: new Date().toISOString(),
      five_hour: null,
      seven_day: { utilization: 35, window_minutes: 43200,
        resets_at: new Date(Date.now() + 86400000).toISOString(), remaining_seconds: 86400 }
    }
    const wrapper = mountView(true)
    try {
      await flushPromises()
      await flushUsageBatch()
      expect(getBatchUsage.mock.calls).toEqual([[[parent.id, shadow.id], false]])
      expect(getUsage).not.toHaveBeenCalled()
      const cell = wrapper.findAllComponents(AccountUsageCell).find(item => item.props('account').id === shadow.id)!
      expect(cell.props('batchedUsageLoading')).toBe(true)

      pending.resolve({ usage: { [parent.id]: { updated_at: '', five_hour: null, seven_day: null }, [shadow.id]: usage }, errors: {} })
      await flushPromises()
      await flushUsageBatch()
      expect(cell.props('batchedUsageLoading')).toBe(false)
      expect(cell.props('batchedUsage')).toEqual(usage)
      const bars = cell.findAllComponents({ name: 'UsageProgressBar' })
      expect(bars.map(bar => bar.props('label'))).toEqual(['5h', '30d'])
      const fiveHour = bars.find(bar => bar.props('label') === '5h')!
      expect(fiveHour.props('utilization')).toBe(0)
      expect(fiveHour.props('showNowWhenIdle')).toBe(true)
      expect(fiveHour.props('showEmptyStats')).toBe(false)
      expect(fiveHour.props('resetsAt')).toBeUndefined()
      expect(fiveHour.props('windowStats')).toBeUndefined()
      const bar = bars.find(bar => bar.props('label') === '30d')!
      expect(bar.props('utilization')).toBe(35)
      expect(bar.props('resetsAt')).toBe(usage.seven_day!.resets_at)
      expect(getBatchUsage.mock.calls).toEqual([[[parent.id, shadow.id], false]])
      expect(getUsage).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })

  it('automatic batch usage includes paused accounts and reads backend caches for abnormal accounts', async () => {
    const wrapper = mountView()
    await flushPromises()

    for (const id of [101, 107, 108, 109]) {
      await wrapper.get(`[data-test="auto-usage-${id}"]`).trigger('click')
    }
    await flushUsageBatch()

    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(getBatchUsage).toHaveBeenCalledWith([101, 107, 108, 109], false)
  })

  it.each([107, 109])('account %i reuses valid cache without another batch request', async (id) => {
    getBatchUsage.mockResolvedValue({ usage: { [id]: { five_hour: { utilization: 42 } } }, errors: {} })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get(`[data-test="auto-usage-${id}"]`).trigger('click')
    await flushUsageBatch()
    getBatchUsage.mockClear()
    await wrapper.get(`[data-test="auto-usage-${id}"]`).trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).not.toHaveBeenCalled()
    expect(wrapper.get(`[data-test="usage-loading-${id}"]`).text()).toBe('idle')
    wrapper.unmount()
  })

  it('abnormal account force request still reads backend cache without forcing probes', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="force-usage-107"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).toHaveBeenCalledWith([107], false)
    wrapper.unmount()
  })

  it.each(['openai', 'kiro'])('restores %s usage immediately after AccountsView unmount and remount', async platform => {
    const account = { ...baseAccount, id: 97111, name: 'oauth', platform, type: 'oauth' }
    const usage = { updated_at: '', five_hour: { utilization: 42 } }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValue({ usage: { [account.id]: usage }, errors: {} })
    const first = mountView(true)
    await flushPromises()
    await flushUsageBatch()
    expect(first.getComponent(AccountUsageCell).props('batchedUsage')).toEqual(usage)
    first.unmount()
    getBatchUsage.mockClear()

    const second = mountView(true)
    try {
      await flushPromises()
      expect(second.getComponent(AccountUsageCell).props('batchedUsage')).toEqual(usage)
      expect(second.getComponent(AccountUsageCell).props('batchedUsageLoading')).toBe(false)
      await flushUsageBatch()
      expect(getBatchUsage).not.toHaveBeenCalled()
      expect(getUsage).not.toHaveBeenCalled()
    } finally {
      second.unmount()
    }
  })

  it.each([
    ['oauth', 5 * 60 * 1000],
    ['firefly', 3 * 60 * 1000]
  ] as const)('expires remounted %s snapshots at their original TTL', async (type, ttl) => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1_800_000_000_000)
    const account = { ...baseAccount, id: 97112, name: type, platform: 'openai', type, credentials: { auth_mode: 'adobe' } }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValue({ usage: { [account.id]: { five_hour: { utilization: 42 } } }, errors: {} })
    let wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-97112"]').trigger('click')
      await flushUsageBatch()
      wrapper.unmount()
      now.mockReturnValue(1_800_000_000_000 + ttl - 1)
      wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-97112"]').trigger('click')
      expect(wrapper.get('[data-test="usage-data-97112"]').text()).toBe('42')
      expect(wrapper.get('[data-test="usage-loading-97112"]').text()).toBe('idle')
      expect(getBatchUsage).toHaveBeenCalledTimes(1)
      wrapper.unmount()
      now.mockReturnValue(1_800_000_000_000 + ttl)
      wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-97112"]').trigger('click')
      expect(wrapper.get('[data-test="usage-loading-97112"]').text()).toBe('loading')
      await flushUsageBatch()
      expect(getBatchUsage).toHaveBeenCalledTimes(2)
    } finally {
      wrapper.unmount()
      now.mockRestore()
    }
  })

  it.each(['updated_at', 'credentials', 'proxy_id', 'session'])('invalidates remounted snapshots after %s changes', async field => {
    const account = { ...accounts[0] }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValue({ usage: { 101: { five_hour: { utilization: 42 } } }, errors: {} })
    const first = mountView()
    await flushPromises()
    await first.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    first.unmount()
    if (field === 'session') clearAccountBatchUsageCache()
    else Object.assign(account, { [field]: field === 'credentials' ? { access_token: 'new' } : field === 'proxy_id' ? 2 : '2026-02-01T00:00:00Z' })
    const second = mountView()
    try {
      await flushPromises()
      await second.get('[data-test="auto-usage-101"]').trigger('click')
      expect(second.get('[data-test="usage-data-101"]').text()).toBe('')
      expect(second.get('[data-test="usage-loading-101"]').text()).toBe('loading')
      await flushUsageBatch()
      expect(getBatchUsage).toHaveBeenCalledTimes(2)
    } finally {
      second.unmount()
    }
  })

  it('forces a remounted snapshot refresh and preserves the successful snapshot after failure', async () => {
    getBatchUsage.mockResolvedValueOnce({ usage: { 101: { five_hour: { utilization: 42 } } }, errors: {} })
    let wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
      await flushUsageBatch()
      wrapper.unmount()
      wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
      getBatchUsage.mockResolvedValueOnce({ usage: { 101: { error: 'failed' } }, errors: {} })
      await wrapper.get('[data-test="force-usage-101"]').trigger('click')
      await flushUsageBatch()
      expect(getBatchUsage).toHaveBeenLastCalledWith([101], true)
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')
      wrapper.unmount()
      wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
      await flushUsageBatch()
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')
      expect(wrapper.get('[data-test="usage-error-101"]').text()).toBe('')
      expect(getBatchUsage).toHaveBeenCalledTimes(2)
    } finally {
      wrapper.unmount()
    }
  })

  it('rejects an old session response after clearing its visible snapshot', async () => {
    const pending = createDeferred<{ usage: Record<string, AccountUsageInfo>; errors: Record<string, string> }>()
    getBatchUsage.mockReturnValueOnce(pending.promise)
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
      await flushUsageBatch()
      clearAccountBatchUsageCache()
      pending.resolve({ usage: { 101: { updated_at: '', five_hour: { utilization: 42 } } }, errors: {} })
      await flushPromises()
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('')
      await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
      await flushUsageBatch()
      expect(getBatchUsage).toHaveBeenCalledTimes(2)
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['openai', 'kiro'])('keeps %s usage cached across unchanged ETag polling', async platform => {
    vi.useFakeTimers()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const account = { ...baseAccount, id: 97110, name: 'oauth', platform, type: 'oauth' }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValue({ usage: { [account.id]: { updated_at: '', five_hour: { utilization: 0 } } }, errors: {} })
    const wrapper = mountView(true)
    try {
      await flushPromises()
      await vi.advanceTimersByTimeAsync(1)
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false]])
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(listWithEtag).toHaveBeenCalled()
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false]])
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(listWithEtag.mock.calls.length).toBeGreaterThanOrEqual(2)
      expect(getBatchUsage.mock.calls).toEqual([[[account.id], false]])
      expect(getUsage).not.toHaveBeenCalled()
      expect(wrapper.getComponent(AccountUsageCell).props('batchedUsage')?.five_hour?.utilization).toBe(0)
    } finally {
      wrapper.unmount()
      hidden.mockRestore()
      vi.useRealTimers()
    }
  })

  it.each([true, false])('refreshes only the requested Excel row with parent visible=%s', async parentVisible => {
    const parent = { ...baseAccount, id: 98200, name: 'parent', platform: 'openai', type: 'web' } as Account
    const excel = { ...parent, id: 98201, name: 'excel', type: 'oauth', parent_account_id: parent.id, upstream_protocol: 'excel' } as Account
    const sibling = { ...excel, id: 98202, name: 'sibling' }
    const spark = { ...excel, id: 98203, name: 'spark', upstream_protocol: 'default', quota_dimension: 'spark' } as Account
    const rows = [...(parentVisible ? [parent] : []), excel, sibling, spark]
    listAccounts.mockResolvedValue({ items: rows, total: rows.length, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockImplementation(async ids => ({ usage: Object.fromEntries(ids.map((id: number) => [id, id === parent.id
      ? { updated_at: '', openai_image_gen: { utilization: 20 } }
      : { updated_at: '', five_hour: { utilization: 35, window_stats: { requests: 12, tokens: 345, cost: 0.6 } } }])), errors: {} }))
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get(`[data-test="force-usage-${excel.id}"]`).trigger('click')
      await flushUsageBatch()
      await flushUsageBatch()
      expect(getById).not.toHaveBeenCalled()
      expect(getBatchUsage.mock.calls).toEqual([[[excel.id], true]])
      const cells = wrapper.findAllComponents(AccountUsageCellStub)
      const cell = cells.find(cell => cell.props('account').id === excel.id)!
      expect(cell.props('batchedUsage').five_hour.window_stats).toEqual({ requests: 12, tokens: 345, cost: 0.6 })
      expect(cell.props('batchedUsage').openai_image_gen).toBeUndefined()
      for (const row of rows.filter(row => row.id !== excel.id)) {
        expect(cells.find(cell => cell.props('account').id === row.id)!.props('batchedUsage')).toBeNull()
      }
    } finally { wrapper.unmount() }
  })

  it('mobile active refresh requests only the current Excel row', async () => {
    const media = vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: false, media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn() }))
    const parent = { ...baseAccount, id: 98600, name: 'parent', platform: 'openai', type: 'web' } as Account
    const excel = { ...parent, id: 98601, name: 'excel', type: 'oauth', parent_account_id: parent.id, upstream_protocol: 'excel' } as Account
    const rows = [parent, excel]
    listAccounts.mockResolvedValue({ items: rows, total: 2, page: 1, page_size: 20, pages: 1 })
    getById.mockImplementation(async id => rows.find(row => row.id === id))
    getUsage.mockImplementation(async id => id === parent.id ? { updated_at: '', openai_image_gen: { utilization: 20 } } : { updated_at: '', five_hour: { utilization: 35 } })
    const wrapper = mountView(true)
    try {
      await flushPromises()
      getUsage.mockClear()
      const cell = wrapper.findAllComponents(AccountUsageCell).find(cell => cell.props('account').id === excel.id)!
      await (cell.vm.$.setupState as { loadActiveUsage: () => Promise<void> }).loadActiveUsage()
      await flushUsageBatch()
      await flushUsageBatch()
      expect(getBatchUsage).not.toHaveBeenCalled()
      expect(getUsage.mock.calls.filter(call => call[2]?.force)).toEqual([[excel.id, 'active', { force: true }]])
      expect(getUsage.mock.calls).toEqual([[excel.id, 'active', { force: true }]])
      expect(getById).not.toHaveBeenCalled()
      expect(cell.props('batchedUsage')?.openai_image_gen).toBeUndefined()
    } finally { wrapper.unmount(); media.mockRestore() }
  })

  it('applies a reset DTO only to the requested Excel row', async () => {
    const parent = { ...baseAccount, id: 98610, name: 'parent', platform: 'openai', type: 'web' } as Account
    const excel = { ...parent, id: 98611, name: 'excel', type: 'oauth', parent_account_id: parent.id, upstream_protocol: 'excel' } as Account
    listAccounts.mockResolvedValue({ items: [parent, excel], total: 2, page: 1, page_size: 20, pages: 1 })
    const updated = { ...excel, extra: { codex_reset_credit_snapshot: { available_count: 0 } } }
    const wrapper = mountView()
    try {
      await flushPromises()
      const cells = wrapper.findAllComponents(AccountUsageCellStub)
      cells[1].vm.$emit('account-updated', updated)
      await flushUsageBatch()
      expect(cells[1].props('account')).toEqual(updated)
      expect(cells[0].props('account')).toEqual(parent)
      expect(getById).not.toHaveBeenCalled()
      expect(getBatchUsage).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it('coalesces repeated forced requests while the current forced batch is pending', async () => {
    const pending = createDeferred<{ usage: Record<string, AccountUsageInfo>; errors: Record<string, string> }>()
    getBatchUsage.mockReturnValueOnce(pending.promise)
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="force-usage-101"]').trigger('click')
      await flushUsageBatch()
      await wrapper.get('[data-test="force-usage-101"]').trigger('click')
      await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
      await flushUsageBatch()
      expect(getBatchUsage.mock.calls).toEqual([[[101], true]])
      pending.resolve({ usage: {}, errors: {} })
      await flushPromises()
    } finally { wrapper.unmount() }
  })

  it('isolates mixed forced and ordinary accounts and upgrades only the queued account', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await wrapper.get('[data-test="auto-usage-102"]').trigger('click')
    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage.mock.calls).toEqual([[[102], false], [[101], true]])
    wrapper.unmount()
  })

  it('bypasses only the frontend cache and retains it after refresh failure', async () => {
    getBatchUsage.mockResolvedValueOnce({ usage: { 101: { five_hour: { utilization: 42 } } }, errors: {} })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    getBatchUsage.mockRejectedValueOnce(new Error('refresh failed'))
    await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).toHaveBeenLastCalledWith([101], false)
    expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')
    wrapper.unmount()
  })

  it.each(['resolve', 'reject'])('coalesces ordinary cache bypasses while a slow request is pending and can %s', async outcome => {
    const request = createDeferred<{ usage: Record<string, unknown>; errors: Record<string, string> }>()
    getBatchUsage.mockReturnValueOnce(request.promise)
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
      await flushUsageBatch()
      for (let attempt = 0; attempt < 3; attempt++) {
        await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
        await flushUsageBatch()
      }
      expect(getBatchUsage.mock.calls).toEqual([[[101], false]])
      expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('loading')
      if (outcome === 'resolve') request.resolve({ usage: { 101: { five_hour: { utilization: 42 } } }, errors: {} })
      else request.reject(new Error('read failed'))
      await flushPromises()
      expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('idle')
      if (outcome === 'resolve') expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')
      else expect(wrapper.get('[data-test="usage-error-101"]').text()).not.toBe('')
      getBatchUsage.mockResolvedValueOnce({ usage: { 101: { five_hour: { utilization: 43 } } }, errors: {} })
      await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
      await flushUsageBatch()
      expect(getBatchUsage.mock.calls).toEqual([[[101], false], [[101], false]])
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('43')
      expect(wrapper.get('[data-test="usage-error-101"]').text()).toBe('')
      expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('idle')
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['resolve', 'reject'])('keeps newer forced results when an older passive request %s', async outcome => {
    const oldRequest = createDeferred<{ usage: Record<string, unknown>; errors: Record<string, string> }>()
    const activeRequest = createDeferred<{ usage: Record<string, unknown>; errors: Record<string, string> }>()
    getBatchUsage.mockReturnValueOnce(oldRequest.promise).mockReturnValueOnce(activeRequest.promise)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await flushUsageBatch()
    await wrapper.get('[data-test="bypass-usage-101"]').trigger('click')
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(getBatchUsage.mock.calls).toEqual([[[101], false], [[101], true]])
    expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('loading')
    activeRequest.resolve({ usage: { 101: { five_hour: { utilization: 65 } } }, errors: {} })
    await flushPromises()
    if (outcome === 'resolve') oldRequest.resolve({ usage: { 101: { five_hour: { utilization: 10 } } }, errors: {} })
    else oldRequest.reject(new Error('old failure'))
    await flushPromises()
    expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('65')
    expect(wrapper.get('[data-test="usage-error-101"]').text()).toBe('')
    expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('idle')
    wrapper.unmount()
  })

  it.each(['oauth', 'setup-token'])('routes Anthropic %s explicit queries to source=active and preserves ordinary batches', async type => {
    const anthropic = { ...baseAccount, id: 111, name: 'anthropic', platform: 'anthropic', type }
    listAccounts.mockResolvedValue({ items: [accounts[0], anthropic], total: 2, page: 1, page_size: 20, pages: 1 })
    getUsage.mockResolvedValue({ updated_at: '', five_hour: { utilization: 55 } })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="auto-usage-111"]').trigger('click')
    await wrapper.get('[data-test="force-usage-111"]').trigger('click')
    await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
    await flushUsageBatch()
    expect(getUsage).toHaveBeenCalledWith(111, 'active', { force: true })
    expect(getBatchUsage.mock.calls).toEqual([[[101], false]])
    expect(wrapper.get('[data-test="usage-data-111"]').text()).toBe('55')
    expect(wrapper.get('[data-test="usage-loading-111"]').text()).toBe('idle')
    wrapper.unmount()
  })

  it('queues forced batch usage for both OpenAI Web account type aliases', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await wrapper.get('[data-test="force-usage-102"]').trigger('click')
    await flushUsageBatch()

    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(getBatchUsage).toHaveBeenCalledWith([101, 102], true)
  })

  it('forced batch usage keeps manual refresh available for ineligible accounts', async () => {
    const wrapper = mountView()
    await flushPromises()

    for (const id of [107, 108, 109]) {
      await wrapper.get(`[data-test="force-usage-${id}"]`).trigger('click')
    }
    await flushUsageBatch()

    expect(getBatchUsage).toHaveBeenCalledTimes(2)
    expect(getBatchUsage).toHaveBeenCalledWith([107, 108], false)
    expect(getBatchUsage).toHaveBeenCalledWith([109], true)
  })

  it('queues forced batch usage for Kiro OAuth and API Key accounts', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="force-usage-104"]').trigger('click')
    await wrapper.get('[data-test="force-usage-105"]').trigger('click')
    await flushUsageBatch()

    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(getBatchUsage).toHaveBeenCalledWith([104, 105], true)
  })

  it('保留旧估算直到批量刷新成功提交新快照', async () => {
    const deferred = createDeferred<{ usage: Record<string, unknown>; errors: Record<string, string> }>()
    getBatchUsage
      .mockResolvedValueOnce({ usage: { '101': { five_hour: { utilization: 42 } } }, errors: {} })
      .mockImplementationOnce(() => deferred.promise)
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="auto-usage-101"]').trigger('click')
      await flushUsageBatch()
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')

      await wrapper.get('[data-test="force-usage-101"]').trigger('click')
      await new Promise(resolve => setTimeout(resolve, 0))
      await flushPromises()
      expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('loading')
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('42')

      deferred.resolve({ usage: { '101': { five_hour: { utilization: 45 } } }, errors: {} })
      await flushPromises()
      expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('idle')
      expect(wrapper.get('[data-test="usage-data-101"]').text()).toBe('45')
    } finally {
      wrapper.unmount()
    }
  })

  it.each([
    { label: '成功', reject: false },
    { label: '失败', reject: true }
  ])('forced batch usage $label后清除当前账号 loading', async ({ reject }) => {
    const deferred = createDeferred<{ usage: Record<string, unknown>; errors: Record<string, string> }>()
    getBatchUsage.mockImplementationOnce(() => deferred.promise)
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="force-usage-101"]').trigger('click')
    await new Promise(resolve => setTimeout(resolve, 0))
    await flushPromises()

    expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('loading')

    if (reject) {
      deferred.reject(new Error('batch failed'))
    } else {
      deferred.resolve({ usage: { '101': {} }, errors: {} })
    }
    await flushPromises()

    expect(wrapper.get('[data-test="usage-loading-101"]').text()).toBe('idle')
  })

  it.each([
    { id: 103, label: 'another platform web type' },
    { id: 106, label: 'unknown Kiro type' }
  ])('does not queue batch usage for $label', async ({ id }) => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get(`[data-test="force-usage-${id}"]`).trigger('click')
    await flushUsageBatch()

    expect(getBatchUsage).not.toHaveBeenCalled()
  })
})
