import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountBulkOperationsPanel from '@/components/admin/account/AccountBulkOperationsPanel.vue'
import AccountsView from '../AccountsView.vue'

enableAutoUnmount(afterEach)

const {
  listAccounts,
  listWithEtag,
  getUpstreamBillingRatesWithEtag,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  previewBulkUpdateTargets,
  resolveBulkUpdateTargets,
  getBatchAvailableModels,
  previewBatchDelete,
  confirmBatchDelete,
  getUsage,
  getBatchUsage,
  getById,
  refreshCredentials,
  batchDelete,
  batchRefresh,
  bulkUpdate,
  setPrivacy,
  exportData,
  getAllProxiesWithCount,
  getAllGroups,
  probeUpstreamBilling,
  probeUpstreamBillingBatch,
  showError,
  showSuccess
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getUpstreamBillingRatesWithEtag: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  previewBulkUpdateTargets: vi.fn(),
  resolveBulkUpdateTargets: vi.fn(),
  getBatchAvailableModels: vi.fn(),
  previewBatchDelete: vi.fn(),
  confirmBatchDelete: vi.fn(),
  getUsage: vi.fn(),
  getBatchUsage: vi.fn(),
  getById: vi.fn(),
  refreshCredentials: vi.fn(),
  batchDelete: vi.fn(),
  batchRefresh: vi.fn(),
  bulkUpdate: vi.fn(),
  setPrivacy: vi.fn(),
  exportData: vi.fn(),
  getAllProxiesWithCount: vi.fn(),
  getAllGroups: vi.fn(),
  probeUpstreamBilling: vi.fn(),
  probeUpstreamBillingBatch: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag,
      getUpstreamBillingRatesWithEtag,
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      previewBulkUpdateTargets,
      resolveBulkUpdateTargets,
      previewBatchDelete,
      confirmBatchDelete,
      getUsage,
      getById,
      refreshCredentials,
      exportData,
      delete: vi.fn(),
      batchDelete,
      batchClearError: vi.fn(),
      batchRefresh,
      probeUpstreamBilling,
      probeUpstreamBillingBatch,
      bulkUpdate,
      setSchedulable: vi.fn(),
      setPrivacy
    },
    proxies: {
      getAllWithCount: getAllProxiesWithCount
    },
    groups: {
      getAll: getAllGroups
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    token: 'test-token',
    isSimpleMode: false
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

const makeAccount = (overrides: Record<string, unknown> = {}) => ({
  id: 10,
  name: 'OpenAI Compact',
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  schedulable: true,
  extra: {},
  credentials: {},
  current_concurrency: 0,
  current_window_cost: 0,
  active_sessions: 0,
  ...overrides
})

const makeGroup = (overrides: Record<string, unknown> = {}) => ({
  id: 1,
  name: 'Active Group',
  platform: 'openai',
  status: 'active',
  ...overrides
})

const DataTableStub = {
  props: {
    columns: Array,
    data: Array,
    serverSideSort: Boolean,
    multiSort: Boolean,
    defaultSorts: Array,
    sortStorageKey: String,
    clearableSort: Boolean
  },
  emits: ['sort-state-change'],
  setup(_props: Record<string, unknown>, { expose }: any) {
    const setSortState = vi.fn()
    expose({ setSortState })
    return { setSortState }
  },
  computed: {
    columnKeys(): string {
      return ((this as any).columns || []).map((column: { key: string }) => column.key).join(',')
    }
  },
  template: `
    <div data-test="data-table">
      <span v-for="column in columns" :key="column.key" data-test="column-key">{{ column.key }}</span>
      <div data-test="data-table-columns">{{ columnKeys }}</div>
      <button
        type="button"
        data-test="emit-sort-state"
        @click="$emit('sort-state-change', [{ key: 'status', order: 'asc' }, { key: 'id', order: 'desc' }])"
      >sort state</button>
      <slot name="header-select" />
      <div v-for="row in data" :key="row.id" data-test="data-row">
        <div data-test="select-row"><slot name="cell-select" :row="row" /></div>
        <slot name="cell-platform_type" :row="row" />
        <slot name="cell-created_at" :value="row.created_at" :row="row" />
        <div data-test="account-rate"><slot name="cell-rate_multiplier" :row="row" /></div>
        <div data-test="account-capacity"><slot name="cell-capacity" :row="row" /></div>
      </div>
    </div>
  `
}

const ProbeDataTableStub = {
  props: ['data'],
  template: `
    <div>
      <div v-for="row in data" :key="row.id">
        <div data-test="account-rate"><slot name="cell-rate_multiplier" :row="row" /></div>
        <span data-test="upstream-billing-snapshot" :data-status="row.extra?.upstream_billing_probe?.status || ''"></span>
        <slot name="cell-upstream_billing_rate" :row="row" />
      </div>
    </div>
  `
}

const AccountBulkActionsBarStub = {
  props: ['selectedIds'],
  emits: ['edit-filtered', 'probe-upstream-billing'],
  template: `
    <div>
      <button data-test="edit-filtered" @click="$emit('edit-filtered')">edit filtered</button>
      <button data-test="probe-upstream-billing" @click="$emit('probe-upstream-billing')">probe</button>
    </div>
  `
}

    await flushPromises()
    Object.assign((wrapper.vm as any).params, groupFilters)

const BulkEditAccountModalStub = {
  props: ['show', 'target'],
  template: '<div data-test="bulk-edit-modal" :data-show="String(show)" :data-target-mode="target?.mode ?? \'\'"></div>'
}

describe('admin AccountsView bulk edit scope', () => {
  beforeEach(() => {
    localStorage.clear()

    await wrapper.get('[data-test="account-table-actions"] [data-test="test-filtered"]').trigger('click')
    await flushPromises()
    expect(resolveBulkUpdateTargets).toHaveBeenLastCalledWith(expect.objectContaining(groupFilters))

    const exportButton = wrapper.findAll('button').find(button => button.text() === 'admin.accounts.dataExport')
    expect(exportButton).toBeTruthy()
    await exportButton!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="confirm-dialog-confirm"]').trigger('click')
    await flushPromises()
    expect(exportData).toHaveBeenLastCalledWith({
      includeProxies: true,
      filters: expect.objectContaining(groupFilters)
    })
  })

  it('opens bulk edit in filtered-results mode from the bulk actions dropdown', async () => {
    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
          },
          DataTable: DataTableStub,
          Pagination: true,
          ConfirmDialog: true,
          AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /></div>' },
          AccountTableFilters: { template: '<div></div>' },
          AccountBulkActionsBar: AccountBulkActionsBarStub,
          AccountActionMenu: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: BulkEditAccountModalStub,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-test="edit-filtered"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes('data-show')).toBe('true')
    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes('data-target-mode')).toBe('filtered')
  })

  it('renders the created_at column by default', async () => {
    listAccounts.mockResolvedValue({
      items: [
        {
          id: 1,
          name: 'test-account',
          platform: 'anthropic',
          type: 'oauth',
          status: 'active',
          schedulable: true,
          created_at: '2026-03-07T10:00:00Z',
          updated_at: '2026-03-07T10:00:00Z'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })

    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
          },
          DataTable: DataTableStub,
          Pagination: true,
          ConfirmDialog: true,
          AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /></div>' },
          AccountTableFilters: { template: '<div></div>' },
          AccountBulkActionsBar: AccountBulkActionsBarStub,
          AccountActionMenu: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: BulkEditAccountModalStub,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()

    const columnKeys = wrapper.findAll('[data-test="column-key"]').map(node => node.text())
    expect(columnKeys).toContain('created_at')
    const columns = wrapper.getComponent(DataTableStub).props('columns') as Array<{ key: string; label: string; sortable: boolean }>
    expect(columns.find(column => column.key === 'created_at')).toMatchObject({
      label: 'admin.accounts.columns.createdAt',
      sortable: true
    })
  })

  it('reads only the global enabled state once and passes it to every upstream billing cell', async () => {
    listAccounts.mockResolvedValue({
      items: [
        {
          id: 1,
          name: 'upstream',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          created_at: '2026-07-13T00:00:00Z',
          updated_at: '2026-07-13T00:00:00Z'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getUpstreamBillingProbeSettings.mockResolvedValue({
      enabled: false,
      get interval_minutes(): never {
        throw new Error('AccountsView must not read interval_minutes')
      }
    })

    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="table" /></div>' },
          DataTable: {
            props: ['data'],
            template: '<div><div v-for="row in data" :key="row.id"><slot name="cell-upstream_billing_rate" :row="row" /></div></div>'
          },
          UpstreamBillingRateCell: {
            props: ['globalProbeEnabled'],
            template: '<span data-test="upstream-billing-cell" :data-global-enabled="String(globalProbeEnabled)"></span>'
          },
          Pagination: true,
          ConfirmDialog: true,
          AccountTableActions: true,
          AccountTableFilters: true,
          AccountBulkActionsBar: true,
          AccountActionMenu: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: true,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()

    expect(getUpstreamBillingProbeSettings).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="upstream-billing-cell"]').attributes('data-global-enabled')).toBe('false')
  })

  it('re-reads the global probe enabled state in parallel with the account list on manual refresh', async () => {
    const initialAccounts = {
      items: [makeAccount({ id: 1, type: 'apikey' })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    }
    const refreshedAccounts = {
      ...initialAccounts,
      items: [makeAccount({ id: 2, type: 'apikey' })]
    }
    const refreshedSettings = { enabled: true }
    let resolveAccountListRefresh!: (value: typeof refreshedAccounts) => void
    let resolveSettingsRefresh!: (value: typeof refreshedSettings) => void
    const accountListRefresh = new Promise<typeof refreshedAccounts>(resolve => {
      resolveAccountListRefresh = resolve
    })
    const settingsRefresh = new Promise<typeof refreshedSettings>(resolve => {
      resolveSettingsRefresh = resolve
    })

    listAccounts
      .mockResolvedValueOnce(initialAccounts)
      .mockReturnValueOnce(accountListRefresh)
    getUpstreamBillingProbeSettings
      .mockResolvedValueOnce({ enabled: false })
      .mockReturnValueOnce(settingsRefresh)

    const wrapper = mountAccountsView({
      DataTable: {
        props: ['data'],
        template: '<div><div v-for="row in data" :key="row.id"><slot name="cell-upstream_billing_rate" :row="row" /></div></div>'
      },
      UpstreamBillingRateCell: {
        props: ['globalProbeEnabled'],
        template: '<span data-test="upstream-billing-cell" :data-global-enabled="String(globalProbeEnabled)"></span>'
      }
    })

    await flushPromises()

    expect(listAccounts).toHaveBeenCalledTimes(1)
    expect(getUpstreamBillingProbeSettings).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="account-table-actions"]').attributes('data-loading')).toBe('false')
    expect(wrapper.get('[data-test="upstream-billing-cell"]').attributes('data-global-enabled')).toBe('false')

    await wrapper.get('[data-test="account-refresh-action"]').trigger('click')

    expect(listAccounts).toHaveBeenCalledTimes(2)
    expect(getUpstreamBillingProbeSettings).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-test="account-table-actions"]').attributes('data-loading')).toBe('true')
    expect(wrapper.get('[data-test="upstream-billing-cell"]').attributes('data-global-enabled')).toBe('false')

    resolveAccountListRefresh(refreshedAccounts)
    resolveSettingsRefresh(refreshedSettings)
    await flushPromises()

    expect(wrapper.get('[data-test="upstream-billing-cell"]').attributes('data-global-enabled')).toBe('true')
    expect(wrapper.get('[data-test="account-table-actions"]').attributes('data-loading')).toBe('false')
  })

  it('disables bulk actions, reports progress, and patches snapshots while a batch probe is running', async () => {
    const account = makeAccount({
      id: 7,
      name: 'account-7',
      type: 'apikey',
      rate_multiplier: 0.25,
      extra: {},
      created_at: '2026-07-13T00:00:00Z',
      updated_at: '2026-07-13T00:00:00Z'
    })
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })

    let resolveProbe!: (results: Array<Record<string, unknown>>) => void
    probeUpstreamBillingBatch.mockImplementation(() => new Promise(resolve => {
      resolveProbe = resolve
    }))

    const SnapshotDataTableStub = {
      props: {
        columns: Array,
        data: Array,
        serverSideSort: Boolean,
        multiSort: Boolean,
        defaultSorts: Array,
        sortStorageKey: String,
        clearableSort: Boolean
      },
      emits: ['sort-state-change'],
      setup(_props: Record<string, unknown>, { expose }: any) {
        expose({ setSortState: vi.fn() })
      },
      template: `
        <div data-test="snapshot-data-table">
          <slot name="header-select" />
          <div v-for="row in data" :key="row.id" data-test="snapshot-row">
            <div data-test="select-row"><slot name="cell-select" :row="row" /></div>
            <div data-test="account-rate"><slot name="cell-rate_multiplier" :row="row" /></div>
            <span data-test="upstream-billing-snapshot" :data-status="row.extra?.upstream_billing_probe?.status || ''"></span>
          </div>
        </div>
      `
    }

    const wrapper = mountAccountsView({ DataTable: SnapshotDataTableStub })
    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="probe-upstream-billing"]').trigger('click')

    expect(probeUpstreamBillingBatch).toHaveBeenCalledWith([7])
    expect(wrapper.get('[data-test="bulk-actions-stub"]').attributes('data-disabled')).toBe('true')
    expect(JSON.parse(wrapper.get('[data-test="progress-list-stub"]').attributes('data-items'))[0]).toEqual(expect.objectContaining({
      status: 'running',
      processed: 0,
      total: 1,
      success: 0,
      failed: 0
    }))

    resolveProbe([
      {
        account_id: 7,
        snapshot: {
          status: 'ok',
          data: { effective_rate_multiplier: 0.5 },
          last_attempt_at: '2026-07-13T00:00:00Z',
          next_probe_at: '2026-07-13T00:30:00Z',
          synced_rate_multiplier: 0.5
        }
      }
    ])
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-actions-stub"]').attributes('data-disabled')).toBe('false')
    expect(wrapper.get('[data-test="bulk-actions-stub"]').attributes('data-selected')).toBe('7')
    expect(wrapper.get('[data-test="upstream-billing-snapshot"]').attributes('data-status')).toBe('ok')
    expect(wrapper.get('[data-test="account-rate"]').text()).toBe('0.50x')
    expect(listAccounts).toHaveBeenCalledTimes(1)
    expect(JSON.parse(wrapper.get('[data-test="progress-list-stub"]').attributes('data-items'))[0]).toEqual(expect.objectContaining({
      status: 'success',
      processed: 1,
      total: 1,
      success: 1,
      failed: 0,
      message: 'admin.accounts.upstreamBilling.batchCompleted'
    }))
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.upstreamBilling.batchCompleted')
  })

  it('keeps failed batch probes selected and exposes their error through toast and progress details', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({ id: 7, name: 'account-7', type: 'apikey' })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    probeUpstreamBillingBatch.mockResolvedValue([{ account_id: 7, error: 'upstream rejected probe' }])

    const wrapper = mountAccountsView()
    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="probe-upstream-billing"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-actions-stub"]').attributes('data-selected')).toBe('7')
    expect(showError).toHaveBeenCalledWith('admin.accounts.upstreamBilling.batchPartial')
    expect(JSON.parse(wrapper.get('[data-test="progress-list-stub"]').attributes('data-items'))[0]).toEqual(expect.objectContaining({
      status: 'error',
      processed: 1,
      total: 1,
      success: 0,
      failed: 1,
      logs: [expect.objectContaining({
        accountId: 7,
        status: 'error',
        message: 'upstream rejected probe'
      })]
    }))
  })

  it('submits selected account IDs from every page for backend eligibility checks', async () => {
    const account = (id: number) => ({
      id,
      name: `account-${id}`,
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      created_at: '2026-07-13T00:00:00Z',
      updated_at: '2026-07-13T00:00:00Z'
    })
    listAccounts
      .mockResolvedValueOnce({ items: [account(7)], total: 2, page: 1, page_size: 1, pages: 2 })
      .mockResolvedValueOnce({ items: [account(11)], total: 2, page: 2, page_size: 1, pages: 2 })

    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="table" /><slot name="pagination" /></div>' },
          DataTable: DataTableStub,
          Pagination: PaginationStub,
          ConfirmDialog: true,
          AccountTableActions: true,
          AccountTableFilters: true,
          AccountBulkActionsBar: AccountBulkActionsBarStub,
          AccountActionMenu: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: BulkEditAccountModalStub,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="probe-upstream-billing"]').trigger('click')
    await flushPromises()

    expect(probeUpstreamBillingBatch).toHaveBeenCalledWith([7, 11])
  })

  it('updates the current page locally after a batch probe', async () => {
    const account = (id: number, rateMultiplier: number) => ({
      id,
      name: `account-${id}`,
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      rate_multiplier: rateMultiplier,
      created_at: '2026-07-13T00:00:00Z',
      updated_at: '2026-07-13T00:00:00Z'
    })
    listAccounts
      .mockResolvedValueOnce({ items: [account(7, 0.25)], total: 2, page: 1, page_size: 1, pages: 2 })
      .mockResolvedValueOnce({ items: [account(11, 0.25)], total: 2, page: 2, page_size: 1, pages: 2 })
      .mockResolvedValueOnce({ items: [account(11, 0.065)], total: 2, page: 2, page_size: 1, pages: 2 })
    probeUpstreamBillingBatch.mockResolvedValue([
      {
        account_id: 11,
        snapshot: {
          status: 'ok',
          data: { effective_rate_multiplier: 0.065 },
          synced_rate_multiplier: 0.065,
          last_attempt_at: '2026-07-13T00:00:00Z',
          next_probe_at: '2026-07-13T00:30:00Z'
        }
      }
    ])

    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="table" /><slot name="pagination" /></div>' },
          DataTable: DataTableStub,
          AccountBulkActionsBar: AccountBulkActionsBarStub,
          AccountTableActions: true,
          AccountTableFilters: true,
          AccountActionMenu: true,
          Pagination: PaginationStub,
          ConfirmDialog: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: BulkEditAccountModalStub,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="probe-upstream-billing"]').trigger('click')
    await flushPromises()

    expect(probeUpstreamBillingBatch).toHaveBeenCalledWith([11])
    expect(listAccounts).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-test="account-rate"]').text()).toBe('0.065x')
  })

  it('clamps a preserved upstream-billing-sorted page when compact reconciliation shrinks the page count', async () => {
    localStorage.setItem('account-table-sort-v4', JSON.stringify({ sorts: [{ key: 'upstream_billing_rate', order: 'asc' }] }))
    const account = (id: number, rateMultiplier: number) => makeAccount({
      id,
      name: `account-${id}`,
      type: 'apikey',
      rate_multiplier: rateMultiplier
    })
    listAccounts
      .mockResolvedValueOnce({ items: [account(7, 0.25)], total: 3, page: 1, page_size: 20, pages: 3 })
      .mockResolvedValueOnce({ items: [account(11, 0.25)], total: 3, page: 3, page_size: 20, pages: 3 })
      .mockResolvedValueOnce({ items: [], total: 2, page: 3, page_size: 20, pages: 2 })
      .mockResolvedValueOnce({ items: [account(11, 0.065)], total: 2, page: 2, page_size: 20, pages: 2 })
    getUpstreamBillingRatesWithEtag.mockResolvedValueOnce({
      notModified: false,
      etag: 'upstream-rates-page-shrunk',
      data: { items: [], total: 2, page: 3, page_size: 20 }
    })
    probeUpstreamBillingBatch.mockResolvedValue([
      {
        account_id: 11,
        snapshot: {
          status: 'ok',
          data: { effective_rate_multiplier: 0.065 },
          last_attempt_at: '2026-07-13T00:00:00Z',
          next_probe_at: '2026-07-13T00:30:00Z'
        }
      }
    ])

    const wrapper = mountAccountsView({ Pagination: PaginationStub })

    await flushPromises()
    ;(wrapper.vm as any).handlePageChange(3)
    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="probe-upstream-billing"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(probeUpstreamBillingBatch).toHaveBeenCalledWith([11])
    expect(getUpstreamBillingRatesWithEtag).toHaveBeenCalledWith(
      3,
      expect.any(Number),
      expect.objectContaining({ sort_by: 'upstream_billing_rate', sort_order: 'asc' }),
      expect.objectContaining({ etag: null, signal: expect.any(AbortSignal) })
    )
    expect(listAccounts.mock.calls.map(call => call[0])).toEqual([1, 3, 3, 2])
    expect((wrapper.vm as any).pagination.page).toBe(2)
    expect(wrapper.get('[data-test="account-rate"]').text()).toBe('0.065x')
    expect(showError).not.toHaveBeenCalled()
  })

  it('runs a follow-up compact refresh when a newer probe snapshot arrives during an in-flight refresh', async () => {
    localStorage.setItem('account-table-sort-v4', JSON.stringify({ sorts: [{ key: 'upstream_billing_rate', order: 'asc' }] }))
    const firstAccount = makeAccount({ id: 7, type: 'apikey', rate_multiplier: 0.25 })
    const secondAccount = makeAccount({ id: 11, type: 'apikey', rate_multiplier: 0.5 })
    let resolveFirstRefresh!: (value: { notModified: boolean; etag: string | null; data: null }) => void
    const firstRefresh = new Promise<{ notModified: boolean; etag: string | null; data: null }>(resolve => {
      resolveFirstRefresh = resolve
    })
    listAccounts.mockResolvedValue({ items: [firstAccount, secondAccount], total: 2, page: 1, page_size: 20, pages: 1 })
    getUpstreamBillingRatesWithEtag
      .mockReturnValueOnce(firstRefresh)
      .mockResolvedValueOnce({ notModified: true, etag: 'upstream-rates-follow-up', data: null })
    probeUpstreamBilling.mockImplementation(async (accountID: number) => ({
      account_id: accountID,
      snapshot: {
        status: 'ok',
        data: { effective_rate_multiplier: accountID === 7 ? 0.065 : 0.125 },
        last_attempt_at: '2026-07-13T00:00:00Z',
        next_probe_at: '2026-07-13T00:30:00Z'
      }
    }))
    const wrapper = mountAccountsView()

    await flushPromises()
    const firstProbe = (wrapper.vm as any).handleProbeUpstreamBilling(firstAccount)
    await flushPromises()
    expect(getUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(1)

    const secondProbe = (wrapper.vm as any).handleProbeUpstreamBilling(secondAccount)
    await flushPromises()
    expect(getUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(1)

    resolveFirstRefresh({ notModified: true, etag: 'upstream-rates-first', data: null })
    await Promise.all([firstProbe, secondProbe])
    await flushPromises()

    expect(probeUpstreamBilling).toHaveBeenNthCalledWith(1, 7)
    expect(probeUpstreamBilling).toHaveBeenNthCalledWith(2, 11)
    expect(getUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(2)
    expect(listAccounts).toHaveBeenCalledTimes(1)
  })

  it('does not report a successful batch probe as failed when reconciliation is skipped', async () => {
    const account = {
      id: 7,
      name: 'account-7',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      rate_multiplier: 0.25,
      created_at: '2026-07-13T00:00:00Z',
      updated_at: '2026-07-13T00:00:00Z'
    }
    listAccounts.mockResolvedValueOnce({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    probeUpstreamBillingBatch.mockResolvedValue([
      {
        account_id: 7,
        snapshot: {
          status: 'ok',
          data: { effective_rate_multiplier: 0.065 },
          last_attempt_at: '2026-07-13T00:00:00Z',
          next_probe_at: '2026-07-13T00:30:00Z'
        }
      }
    ])
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})

    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="table" /></div>' },
          DataTable: DataTableStub,
          AccountBulkActionsBar: AccountBulkActionsBarStub,
          AccountTableActions: true,
          AccountTableFilters: true,
          AccountActionMenu: true,
          Pagination: true,
          ConfirmDialog: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: BulkEditAccountModalStub,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-test="select-row"] input').trigger('change')
    await wrapper.get('[data-test="probe-upstream-billing"]').trigger('click')
    await flushPromises()

    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.upstreamBilling.batchCompleted')
    consoleError.mockRestore()
  })

  it('reloads a rate-multiplier-sorted list only when a synced multiplier changes the sort value', async () => {
    localStorage.setItem('account-table-sort-v4', JSON.stringify({ sorts: [{ key: 'rate_multiplier', order: 'asc' }] }))
    const account = (rateMultiplier: number) => makeAccount({
      id: 7,
      name: 'account-7',
      type: 'apikey',
      rate_multiplier: rateMultiplier,
      extra: { upstream_billing_probe_enabled: true }
    })
    listAccounts
      .mockResolvedValueOnce({ items: [account(0.25)], total: 1, page: 1, page_size: 20, pages: 1 })
      .mockResolvedValueOnce({ items: [account(0.065)], total: 1, page: 1, page_size: 20, pages: 1 })
    probeUpstreamBilling.mockResolvedValue({
      account_id: 7,
      snapshot: {
        status: 'ok',
        data: { effective_rate_multiplier: 0.065 },
        last_attempt_at: '2026-07-13T00:00:00Z',
        next_probe_at: '2026-07-13T00:30:00Z',
        synced_rate_multiplier: 0.065
      }
    })

    const wrapper = mountAccountsView({ DataTable: ProbeDataTableStub })
    await flushPromises()

    await wrapper.get('[data-testid="upstream-billing-probe"]').trigger('click')
    await flushPromises()
    expect(listAccounts).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-test="account-rate"]').text()).toBe('0.065x')

    await wrapper.get('[data-testid="upstream-billing-probe"]').trigger('click')
    await flushPromises()
    expect(probeUpstreamBilling).toHaveBeenCalledTimes(2)
    expect(listAccounts).toHaveBeenCalledTimes(2)
  })

  it('patches the single-account snapshot and synced multiplier without reloading a normally sorted list', async () => {
    const account = {
      id: 7,
      name: 'account-7',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      rate_multiplier: 0.25,
      extra: { upstream_billing_probe_enabled: true },
      created_at: '2026-07-13T00:00:00Z',
      updated_at: '2026-07-13T00:00:00Z'
    }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    probeUpstreamBilling.mockResolvedValue({
      account_id: 7,
      snapshot: {
        status: 'ok',
        data: { effective_rate_multiplier: 0.065 },
        last_attempt_at: '2026-07-13T00:00:00Z',
        next_probe_at: '2026-07-13T00:30:00Z',
        synced_rate_multiplier: 0.065
      }
    })

    const wrapper = mount(AccountsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="table" /></div>' },
          DataTable: ProbeDataTableStub,
          AccountBulkActionsBar: true,
          AccountTableActions: true,
          AccountTableFilters: true,
          AccountActionMenu: true,
          Pagination: true,
          ConfirmDialog: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountStatsModal: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: true,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          Icon: true
        }
      }
    })

    await flushPromises()
    await wrapper.get('[data-testid="upstream-billing-probe"]').trigger('click')
    await flushPromises()

    expect(probeUpstreamBilling).toHaveBeenCalledWith(7)
    expect(listAccounts).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="account-rate"]').text()).toBe('0.065x')
    expect(wrapper.get('[data-test="upstream-billing-snapshot"]').attributes('data-status')).toBe('ok')
  })
})
