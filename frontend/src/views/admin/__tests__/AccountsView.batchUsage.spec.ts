
import AccountsView from '../AccountsView.vue'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountIntelligenceTestModal from '@/components/admin/account/AccountIntelligenceTestModal.vue'
import { observeIntelligence, testIntelligence, cancelIntelligence } from '@/api/admin/accounts'

vi.mock('@/api/admin/accounts', async () => ({ ...await vi.importActual('@/api/admin/accounts'), getById, observeIntelligence: vi.fn(), testIntelligence: vi.fn(), cancelIntelligence: vi.fn() }))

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

