import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountBulkOperationsPanel from '@/components/admin/account/AccountBulkOperationsPanel.vue'
import AccountsView from '../AccountsView.vue'

vi.mock('@/stores/googleSettings', () => ({
  useGoogleSettingsStore: () => ({ settings: null, loadState: 'idle', catalogRevision: 0, load: vi.fn().mockResolvedValue(null) })
}))
import { getAccountEditCapabilities } from '@/utils/accountEditCapabilities'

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
      getBatchAvailableModels,
      previewBatchDelete,
      confirmBatchDelete,
      getUsage,
      getBatchUsage,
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
      t: (key: string) => key,
      locale: ref('en')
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

const nonDefaultAccountFilters = {
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  openai_plan_type: 'pro',
  privacy_mode: '__unset__',
  has_refresh_token: 'yes',
  group: '1,2',
  group_exclude: '3',
  group_match: 'exact',
  last_used_filter: 'range',
  last_used_start_date: '2026-04-01',
  last_used_end_date: '2026-04-30'
}

const AccountTableFiltersStub = {
  props: ['searchQuery', 'filters', 'groups'],
  emits: ['update:searchQuery', 'update:filters', 'change'],
  setup(_props: Record<string, unknown>, { emit, expose }: any) {
    const resetPendingSearch = vi.fn()
    const triggerSearch = () => {
      emit('update:searchQuery', 'id:42')
      setTimeout(() => emit('change'), 300)
    }
    const triggerNonDefaultFilters = () => {
      emit('update:searchQuery', 'id:99')
      emit('update:filters', { ...nonDefaultAccountFilters })
      emit('change')
    }
    const triggerOpenAIPlanFilter = () => {
      emit('update:filters', { ..._props.filters, openai_plan_type: 'pro' })
      emit('change')
    }

    expose({ resetPendingSearch })
    return { resetPendingSearch, triggerSearch, triggerNonDefaultFilters, triggerOpenAIPlanFilter }
  },
  template: `
    <div data-test="account-table-filters">
      <button type="button" data-test="account-filter-search" @click="triggerSearch">search</button>
      <button type="button" data-test="account-filter-openai-plan" @click="triggerOpenAIPlanFilter">plan filter</button>
      <button type="button" data-test="account-filter-non-default" @click="triggerNonDefaultFilters">non default filters</button>
    </div>
  `
}

const PaginationStub = {
  emits: ['update:page'],
  template: '<button data-test="next-page" @click="$emit(\'update:page\', 2)">next</button>'
}

const AccountBulkActionsBarStub = {
  props: ['selectedIds', 'disabled'],
  emits: [
    'delete',
    'edit-selected',
    'refresh-selected',
    'set-privacy',
    'probe-upstream-billing',
    'edit-filtered',
    'clear-selected',
    'select-page'
  ],
  template: `
    <div
      v-if="(selectedIds || []).length > 0"
      data-test="bulk-actions-stub"
      :data-disabled="String(disabled)"
      :data-selected="(selectedIds || []).join(',')"
    >
      <button data-test="edit-filtered" :disabled="disabled" @click="$emit('edit-filtered')">edit filtered</button>
      <button data-test="bulk-edit-selected" :disabled="disabled" @click="$emit('edit-selected')">edit selected</button>
      <button data-test="bulk-delete-selected" :disabled="disabled" @click="$emit('delete')">delete selected</button>
      <button data-test="bulk-refresh-token" :disabled="disabled" @click="$emit('refresh-selected')">refresh selected token</button>
      <button data-test="bulk-set-privacy-selected" :disabled="disabled" @click="$emit('set-privacy')">set selected privacy</button>
      <button data-test="probe-upstream-billing" :disabled="disabled" @click="$emit('probe-upstream-billing')">probe</button>
      <button data-test="select-page" :disabled="disabled" @click="$emit('select-page')">select page</button>
      <button data-test="clear-selected" :disabled="disabled" @click="$emit('clear-selected')">clear selected</button>
    </div>
  `
}

const AccountBulkOperationsPanelStub = {
  props: ['filteredCount', 'disabled'],
  emits: ['edit-filtered', 'delete-filtered', 'test-filtered', 'refresh-usage-filtered', 'enable-scheduling-filtered', 'disable-scheduling-filtered'],
  template: `
    <div
      data-test="bulk-operations-stub"
      :data-disabled="String(disabled)"
      :data-filtered-count="String(filteredCount)"
    >
      <button data-test="edit-filtered" :disabled="disabled" @click="$emit('edit-filtered')">edit filtered</button>
      <button data-test="delete-filtered" :disabled="disabled" @click="$emit('delete-filtered')">delete filtered</button>
      <button data-test="test-filtered" :disabled="disabled" @click="$emit('test-filtered')">test filtered</button>
      <button data-test="refresh-usage-filtered" :disabled="disabled" @click="$emit('refresh-usage-filtered')">refresh usage filtered</button>
      <button data-test="enable-scheduling-filtered" :disabled="disabled" @click="$emit('enable-scheduling-filtered')">enable scheduling filtered</button>
      <button data-test="disable-scheduling-filtered" :disabled="disabled" @click="$emit('disable-scheduling-filtered')">disable scheduling filtered</button>
    </div>
  `
}

const AccountBulkDeletePreviewDialogStub = {
  props: ['show', 'preview', 'previewing', 'confirming', 'previewError'],
  emits: ['close', 'preview', 'confirm'],
  template: `
    <div v-if="show" data-test="account-delete-filtered-dialog">
      <span data-test="account-delete-filtered-count">{{ preview?.matched_count ?? 0 }}</span>
      <span data-test="account-delete-filtered-error">{{ previewError }}</span>
      <button data-test="account-delete-filtered-preview" :disabled="previewing || confirming" @click="$emit('preview')">preview</button>
      <button data-test="account-delete-filtered-confirm" :disabled="!preview || preview.matched_count <= 0 || previewing || confirming" @click="$emit('confirm')">confirm</button>
    </div>
  `
}

const AccountBulkOperationProgressListStub = {
  props: ['items'],
  emits: ['view-details', 'dismiss'],
  computed: {
    itemsJson(): string {
      return JSON.stringify((this as any).items || [])
    }
  },
  template: `
    <div data-test="progress-list-stub" :data-count="String((items || []).length)" :data-items="itemsJson">
      <button
        v-if="(items || []).length > 0"
        type="button"
        data-test="bulk-operation-view-details"
        @click="$emit('view-details', items[0])"
      >view details</button>
      <button
        v-if="(items || []).length > 0"
        type="button"
        data-test="bulk-operation-dismiss"
        @click="$emit('dismiss', items[0])"
      >dismiss</button>
    </div>
  `
}

const AccountBulkOperationDetailsModalStub = {
  props: ['show', 'item'],
  emits: ['close'],
  computed: {
    itemJson(): string {
      return JSON.stringify((this as any).item || null)
    },
    logText(): string {
      return (((this as any).item?.logs || []) as Array<{ accountId: number; message: string }>)
        .map(log => `${log.accountId}:${log.message}`)
        .join('|')
    }
  },
  template: `
    <div v-if="show" data-test="bulk-operation-details-modal" :data-item="itemJson">
      <div data-test="bulk-operation-details-log-text">{{ logText }}</div>
      <button type="button" data-test="bulk-operation-details-close" @click="$emit('close')">close</button>
    </div>
  `
}

const AccountBulkOperationOptionsModalStub = {
  props: ['show', 'title', 'scopeLabel', 'actionLabel', 'targetCount', 'defaultConcurrency', 'maxConcurrency'],
  emits: ['confirm', 'close'],
  template: `
    <div
      v-if="show"
      data-test="bulk-operation-options-modal"
      :data-title="title"
      :data-scope-label="scopeLabel"
      :data-action-label="actionLabel"
      :data-target-count="String(targetCount)"
      :data-default-concurrency="String(defaultConcurrency ?? '')"
      :data-max-concurrency="String(maxConcurrency ?? '')"
    >
      <button data-test="bulk-operation-options-confirm" @click="$emit('confirm', 2)">confirm</button>
      <button data-test="bulk-operation-options-close" @click="$emit('close')">close</button>
    </div>
  `
}

const BulkEditAccountModalStub = {
  props: ['show', 'target', 'groups', 'selectedAccounts'],
  emits: ['updated', 'close', 'refreshCapabilities'],
  computed: {
    groupNames(): string {
      return (((this as any).groups || []) as Array<{ name: string }>).map(group => group.name).join(',')
    }
  },
  template: `
    <div
      data-test="bulk-edit-modal"
      :data-show="String(show)"
      :data-target-mode="target?.mode ?? ''"
      :data-preview-count="String(target?.previewCount ?? '')"
      :data-target-platforms="(target?.selectedPlatforms || []).join(',')"
      :data-target-types="(target?.selectedTypes || []).join(',')"
      :data-platforms="(target?.selectedPlatforms || []).join(',')"
      :data-types="(target?.selectedTypes || []).join(',')"
      :data-groups="groupNames"
    >
      <button v-if="show" data-test="bulk-edit-emit-updated" @click="$emit('updated')">updated</button>
    </div>
  `
}

const AccountBatchTestModalStub = {
  props: ['show', 'accountIds', 'scope'],
  template: '<div data-test="batch-test-modal" :data-show="String(show)" :data-account-ids="accountIds.join(\',\')" :data-scope="scope"></div>'
}

const PlatformTypeBadgeStub = {
  props: ['platform', 'type', 'planType', 'kiroOverageStatus', 'compactState', 'compactClass', 'compactTitle'],
  template: `
    <div
      data-test="platform-type-badge"
      :data-platform="platform"
      :data-type="type"
      :data-plan-type="planType || ''"
      :data-kiro-overage-status="kiroOverageStatus || ''"
      :data-compact-state="compactState || ''"
      :data-compact-class="compactClass || ''"
      :data-compact-title="compactTitle || ''"
    ></div>
  `
}

function mountAccountsView(stubOverrides: Record<string, unknown> = {}) {
  return mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><section data-test="filters-slot"><slot name="filters" /></section><section data-test="table-slot"><slot name="table" /></section><section data-test="pagination-slot"><slot name="pagination" /></section></div>'
        },
        DataTable: DataTableStub,
        Pagination: true,
        ConfirmDialog: {
          props: ['show'],
          emits: ['confirm', 'cancel'],
          template: '<div v-if="show" data-test="confirm-dialog"><slot /><button data-test="confirm-dialog-confirm" @click="$emit(\'confirm\')">confirm</button></div>'
        },
        AccountTableActions: {
          props: ['loading', 'disabled'],
          emits: ['create', 'refresh'],
          template: `
            <div
              data-test="account-table-actions"
              :data-disabled="String(disabled)"
              :data-loading="String(loading)"
            >
              <slot name="before" />
              <button type="button" data-test="account-refresh-action" @click="$emit('refresh')">refresh</button>
              <slot name="after" />
              <slot name="beforeCreate" />
              <button type="button" data-test="account-create-action" @click="$emit('create')">create</button>
              <slot name="afterCreate" />
            </div>
          `
        },
        AccountTableFilters: AccountTableFiltersStub,
        AccountBulkActionsBar: AccountBulkActionsBarStub,
        AccountBulkOperationsPanel: AccountBulkOperationsPanelStub,
        AccountBulkDeletePreviewDialog: AccountBulkDeletePreviewDialogStub,
        AccountBulkOperationProgressList: AccountBulkOperationProgressListStub,
        AccountBulkOperationOptionsModal: AccountBulkOperationOptionsModalStub,
        AccountBulkOperationDetailsModal: AccountBulkOperationDetailsModalStub,
        AccountActionMenu: true,
        ImportDataModal: true,
        ReAuthAccountModal: true,
        AccountTestModal: true,
        AccountStatsModal: true,
        AccountBatchTestModal: AccountBatchTestModalStub,
        ScheduledTestsPanel: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        ErrorPassthroughRulesModal: true,
        TLSFingerprintProfilesModal: true,
        CreateAccountModal: true,
        EditAccountModal: true,
        BulkEditAccountModal: BulkEditAccountModalStub,
        PlatformTypeBadge: PlatformTypeBadgeStub,
        AccountCapacityCell: true,
        AccountStatusIndicator: true,
        AccountTodayStatsCell: true,
        AccountGroupsCell: true,
        AccountUsageCell: true,
        Icon: true,
        ...stubOverrides
      }
    }
  })
}

describe('admin AccountsView bulk operations', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  beforeEach(() => {
    localStorage.clear()

    listAccounts.mockReset()
    listWithEtag.mockReset()
    getUpstreamBillingRatesWithEtag.mockReset()
    getBatchTodayStats.mockReset()
    getUpstreamBillingProbeSettings.mockReset()
    previewBulkUpdateTargets.mockReset()
    resolveBulkUpdateTargets.mockReset()
    getBatchAvailableModels.mockReset()
    previewBatchDelete.mockReset()
    confirmBatchDelete.mockReset()
    getUsage.mockReset()
    getById.mockReset()
    refreshCredentials.mockReset()
    batchDelete.mockReset()
    batchRefresh.mockReset()
    bulkUpdate.mockReset()
    setPrivacy.mockReset()
    exportData.mockReset()
    getAllProxiesWithCount.mockReset()
    getAllGroups.mockReset()
    probeUpstreamBilling.mockReset()
    probeUpstreamBillingBatch.mockReset()
    showError.mockReset()
    showSuccess.mockReset()

    vi.spyOn(window, 'confirm').mockReturnValue(true)

    listAccounts.mockResolvedValue({
      items: [],
      total: 25,
      page: 1,
      page_size: 20,
      pages: 2
    })
    listWithEtag.mockResolvedValue({
      notModified: true,
      etag: null,
      data: null
    })
    getUpstreamBillingRatesWithEtag.mockResolvedValue({
      notModified: true,
      etag: null,
      data: null
    })
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: true, interval_minutes: 30 })
    previewBulkUpdateTargets.mockResolvedValue({ count: 5, platforms: ['openai'], types: ['oauth'] })
    previewBatchDelete.mockResolvedValue({
      filters_hash: 'delete-filters-hash',
      preview_token: 'delete-token',
      confirmed_hash: 'delete-confirmed-hash',
      confirmed_count: 3,
      account_ids: [10, 11, 12],
      accounts: [
        { id: 10, name: 'Parent', platform: 'openai', type: 'oauth', is_shadow: false },
        { id: 11, name: 'Shadow', platform: 'openai', type: 'oauth', parent_account_id: 10, is_shadow: true },
        { id: 12, name: 'Direct', platform: 'openai', type: 'oauth', is_shadow: false }
      ],
      matched_count: 3,
      summary: {
        direct_count: 2,
        shadow_count: 1,
        missing_count: 0,
        platforms: ['openai'],
        types: ['oauth']
      },
      expires_at: '2026-08-21T12:00:00Z'
    })
    confirmBatchDelete.mockResolvedValue({ deleted_count: 3, direct_deleted_count: 2, shadow_count: 1 })
    resolveBulkUpdateTargets.mockResolvedValue({
      total: 2,
      items: [
        { id: 10, platform: 'openai', type: 'oauth' },
        { id: 20, platform: 'openai', type: 'oauth' }
      ]
    })
    getBatchAvailableModels.mockResolvedValue({
      count: 2,
      signature_count: 1,
      models: [{ id: 'gpt-5.4', display_name: 'GPT-5.4' }],
      representative_accounts: [{ id: 10, name: 'OpenAI OAuth', platform: 'openai', type: 'oauth' }]
    })
    getUsage.mockResolvedValue({ updated_at: '2026-04-30T00:00:00Z' })
    getById.mockImplementation(async (id: number) => makeAccount({ id, rate_limit_reset_at: null }))
    refreshCredentials.mockResolvedValue({ account: makeAccount({ credentials: { refreshed: true } }) })
    batchDelete.mockResolvedValue({ total: 0, success: 0, failed: 0, success_ids: [], failed_ids: [] })
    batchRefresh.mockResolvedValue({ total: 0, success: 0, failed: 0 })
    bulkUpdate.mockResolvedValue({ success: 0, failed: 0, success_ids: [], failed_ids: [], results: [] })
    setPrivacy.mockResolvedValue(makeAccount({ extra: { privacy_mode: 'privacy_set' } }))
    exportData.mockResolvedValue({ exported_at: '2026-04-30T00:00:00Z', proxies: [], accounts: [] })
    vi.stubGlobal('URL', {
      ...URL,
      createObjectURL: vi.fn(() => 'blob:accounts-export'),
      revokeObjectURL: vi.fn()
    })
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    getAllProxiesWithCount.mockResolvedValue([])
    getAllGroups.mockResolvedValue([
      makeGroup({ id: 1, name: 'Active Group', status: 'active' }),
      makeGroup({ id: 2, name: 'Inactive Group', status: 'inactive' })
    ])
    probeUpstreamBilling.mockResolvedValue({})
    probeUpstreamBillingBatch.mockResolvedValue([])
  })

  it('loads account proxies with pool member counts for selector display', async () => {
    mountAccountsView()
    await flushPromises()

    expect(getAllProxiesWithCount).toHaveBeenCalledTimes(1)
  })

  it('replaces rows during auto refresh when proxy pool assignment metadata changes', async () => {
    vi.useFakeTimers()
    Object.defineProperty(document, 'hidden', { configurable: true, value: false })
    const initial = makeAccount({
      proxy_pool_assignment: {
        desired_count: 2,
        assigned_count: 1,
        available_count: 1,
        effective_concurrency: 3,
        status: 'degraded',
        proxy_concurrency_slots: [{ member_id: 101, current_concurrency: 1, max_concurrency: 3 }]
      }
    })
    const refreshed = makeAccount({
      proxy_pool_assignment: {
        desired_count: 2,
        assigned_count: 2,
        available_count: 2,
        effective_concurrency: 6,
        status: 'ready',
        proxy_concurrency_slots: [
          { member_id: 101, current_concurrency: 1, max_concurrency: 3 },
          { member_id: 102, current_concurrency: 0, max_concurrency: 3, address: 'http://proxy-b.example:8080' }
        ]
      }
    })
    listAccounts.mockResolvedValueOnce({ items: [initial], total: 1, page: 1, page_size: 20, pages: 1 })
    listWithEtag.mockResolvedValue({
      notModified: false,
      etag: 'etag-2',
      data: { items: [refreshed], total: 1, page: 1, page_size: 20, pages: 1 }
    })

    const wrapper = mountAccountsView({
      AccountCapacityCell: {
        props: ['account'],
        template: '<div>{{ account.proxy_pool_assignment?.assigned_count }} assigned / {{ account.proxy_pool_assignment?.status }}</div>'
      }
    })
    await flushPromises()
    expect(wrapper.get('[data-test="account-capacity"]').text()).toContain('1 assigned')

    await wrapper.get('[data-test="account-auto-refresh-toggle"]').trigger('click')
    await wrapper.get('[data-test="account-auto-refresh-enable"]').trigger('click')
    await wrapper.get('[data-test="account-auto-refresh-toggle"]').trigger('click')
    await vi.advanceTimersByTimeAsync(31_000)
    await flushPromises()

    expect(listWithEtag).toHaveBeenCalled()
    expect(wrapper.get('[data-test="account-capacity"]').text()).toContain('2 assigned')
    expect(wrapper.get('[data-test="account-capacity"]').text()).toContain('ready')
    wrapper.unmount()
  })

  it.each([
    {
      name: 'assignment missing',
      refreshed: { proxy_pool_assignment: undefined },
      expected: '0 / 0 / 0',
    },
    {
      name: 'assignment null',
      refreshed: { proxy_pool_assignment: null },
      expected: '0 / 0 / 0',
    },
    {
      name: 'assignment slots empty',
      refreshed: {
        current_concurrency: 1,
        proxy_pool_assignment: {
          desired_count: 2,
          assigned_count: 0,
          available_count: 0,
          effective_concurrency: 0,
          status: 'degraded',
          proxy_concurrency_slots: [],
        },
      },
      expected: '1 / 0 / 0',
    },
    {
      name: 'current concurrency zero',
      refreshed: {
        current_concurrency: 0,
        proxy_pool_assignment: {
          desired_count: 2,
          assigned_count: 1,
          available_count: 1,
          effective_concurrency: 3,
          status: 'degraded',
          proxy_concurrency_slots: [{ member_id: 101, current_concurrency: 1, max_concurrency: 3 }],
        },
      },
      expected: '0 / 1 / 1',
    },
  ])('treats $name as an authoritative auto-refresh snapshot', async ({ refreshed, expected }) => {
    vi.useFakeTimers()
    Object.defineProperty(document, 'hidden', { configurable: true, value: false })
    const initial = makeAccount({
      current_concurrency: 1,
      proxy_pool_assignment: {
        desired_count: 2,
        assigned_count: 1,
        available_count: 1,
        effective_concurrency: 3,
        status: 'degraded',
        proxy_concurrency_slots: [{ member_id: 101, current_concurrency: 1, max_concurrency: 3 }],
      },
    })
    listAccounts.mockResolvedValueOnce({ items: [initial], total: 1, page: 1, page_size: 20, pages: 1 })
    listWithEtag.mockResolvedValue({
      notModified: false,
      etag: 'etag-empty-runtime',
      data: { items: [makeAccount(refreshed)], total: 1, page: 1, page_size: 20, pages: 1 },
    })

    const wrapper = mountAccountsView({
      AccountCapacityCell: {
        props: ['account'],
        template: '<div>{{ account.current_concurrency }} / {{ account.proxy_pool_assignment?.proxy_concurrency_slots?.length ?? 0 }} / {{ account.proxy_pool_assignment?.assigned_count ?? 0 }}</div>',
      },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="account-capacity"]').text()).toContain('1 / 1 / 1')

    await wrapper.get('[data-test="account-auto-refresh-toggle"]').trigger('click')
    await wrapper.get('[data-test="account-auto-refresh-enable"]').trigger('click')
    await wrapper.get('[data-test="account-auto-refresh-toggle"]').trigger('click')
    await vi.advanceTimersByTimeAsync(31_000)
    await flushPromises()

    expect(wrapper.get('[data-test="account-capacity"]').text()).toContain(expected)
    wrapper.unmount()
  })

  it('does not render an upstream billing settings editor in the account tools menu', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-tools-toggle"]').trigger('click')

    expect(getUpstreamBillingProbeSettings).toHaveBeenCalledTimes(1)
    expect(wrapper.find('#upstream-billing-probe-interval').exists()).toBe(false)
    expect(wrapper.find('[aria-label="admin.accounts.upstreamBilling.autoProbeSettings"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.accounts.upstreamBilling.autoProbeSettings')
  })

  it('renders Kiro platform/type badge in the account list with purple classes', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({
        id: 902,
        platform: 'kiro',
        type: 'oauth',
        extra: { kiro_subscription_title: 'KIRO PRO' }
      })],
      total: 1,
      page: 1,
      page_size: 20
    })

    const wrapper = mountAccountsView({ PlatformTypeBadge: false })
    await flushPromises()

    const platformBadge = wrapper.get('[data-testid="platform-badge"]')
    expect(platformBadge.text()).toContain('Kiro')
    expect(platformBadge.classes()).toEqual(expect.arrayContaining(['bg-purple-100', 'text-purple-700']))

    const typeBadge = wrapper.get('[data-testid="type-badge"]')
    expect(typeBadge.text()).toContain('OAuth')
    expect(typeBadge.classes()).toEqual(expect.arrayContaining(['bg-purple-100', 'text-purple-600']))
  })

  it('deduplicates Firefly desktop usage and passes through an error snapshot', async () => {
    vi.useFakeTimers()
    const account = makeAccount({ id: 903, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20 })
    getBatchUsage.mockReset()
    getBatchUsage.mockResolvedValue({ usage: { '903': { firefly_adobe: { available: 70, stale: true, needs_reauth: true }, error: 'Login expired' } }, errors: { '903': 'Login expired' } })
    const wrapper = mountAccountsView({ DataTable: {
      props: ['data'],
      template: '<div><slot v-for="row in data" name="cell-usage_7d_remaining" :row="row" /></div>'
    }, AccountUsageCell: {
      props: ['account', 'requestBatchedUsage', 'batchedUsage'],
      template: '<div><button data-test="request-firefly-usage" @click="requestBatchedUsage(account)">query</button><span data-test="firefly-batch-value">{{ batchedUsage?.firefly_adobe?.available }}</span></div>'
    } })
    await flushPromises()
    await wrapper.get('[data-test="request-firefly-usage"]').trigger('click')
    await wrapper.get('[data-test="request-firefly-usage"]').trigger('click')
    await vi.advanceTimersByTimeAsync(100)
    await flushPromises()
    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(getBatchUsage).toHaveBeenCalledWith([903], false)
    expect(wrapper.get('[data-test="firefly-batch-value"]').text()).toBe('70')
    expect(getUsage).not.toHaveBeenCalled()
    wrapper.unmount()
    vi.useRealTimers()
  })

  it.each([false, true])('invalidates Firefly identity cache and pending responses on reload (pending=%s)', async (pending) => {
    vi.useFakeTimers()
    const account = makeAccount({ id: 904, platform: 'openai', type: 'firefly', credentials: { auth_mode: 'adobe' } })
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20 })
    let resolveOld!: (value: unknown) => void
    getBatchUsage.mockReset()
    const oldResponse = { usage: { '904': { firefly_adobe: { available: 70 } } }, errors: {} }
    getBatchUsage.mockImplementationOnce(() => pending ? new Promise(resolve => { resolveOld = resolve }) : Promise.resolve(oldResponse))
    getBatchUsage.mockResolvedValue({ usage: { '904': { firefly_adobe: { available: 25 } } }, errors: {} })
    const wrapper = mountAccountsView({ DataTable: {
      props: ['data'], template: '<div><slot v-for="row in data" name="cell-usage_7d_remaining" :row="row" /></div>'
    }, AccountUsageCell: {
      props: ['account', 'requestBatchedUsage', 'batchedUsage'],
      template: '<div><button data-test="request-firefly-usage" @click="requestBatchedUsage(account)">query</button><span data-test="firefly-batch-value">{{ batchedUsage?.firefly_adobe?.available }}</span></div>'
    } })
    await flushPromises()
    await wrapper.get('[data-test="request-firefly-usage"]').trigger('click')
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    listAccounts.mockResolvedValue({ items: [{ ...account, updated_at: '2026-09-18T12:00:00Z' }], total: 1, page: 1, page_size: 20 })
    await wrapper.get('[data-test="account-refresh-action"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="firefly-batch-value"]').text()).toBe('')
    await wrapper.get('[data-test="request-firefly-usage"]').trigger('click')
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(getBatchUsage).toHaveBeenCalledTimes(2)
    if (pending) { resolveOld(oldResponse); await flushPromises() }
    expect(wrapper.get('[data-test="firefly-batch-value"]').text()).toBe('25')
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('passes FireFly account type through to the platform/type badge', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({ id: 903, platform: 'openai', type: 'firefly' })],
      total: 1,
      page: 1,
      page_size: 20
    })

    const wrapper = mountAccountsView()
    await flushPromises()

    expect(wrapper.get('[data-test="platform-type-badge"]').attributes()).toMatchObject({
      'data-platform': 'openai',
      'data-type': 'firefly'
    })
  })

  it('passes Kiro Free overage status to the platform/type badge', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({
        id: 901,
        platform: 'kiro',
        type: 'oauth',
        extra: {
          kiro_subscription_title: 'KIRO FREE',
          kiro_overage_status: 'ENABLED'
        }
      })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountAccountsView()

    await flushPromises()

    const badge = wrapper.get('[data-test="platform-type-badge"]')
    expect(badge.attributes('data-plan-type')).toBe('KIRO FREE')
    expect(badge.attributes('data-kiro-overage-status')).toBe('ENABLED')
  })

  it('falls back to Kiro credentials plan_type when synced extra title is missing', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({
        id: 903,
        platform: 'kiro',
        type: 'oauth',
        extra: { kiro_overage_status: 'DISABLED' },
        credentials: { plan_type: 'KIRO FREE' }
      })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountAccountsView()

    await flushPromises()

    const badge = wrapper.get('[data-test="platform-type-badge"]')
    expect(badge.attributes('data-plan-type')).toBe('KIRO FREE')
    expect(badge.attributes('data-kiro-overage-status')).toBe('DISABLED')
  })

  it('keeps account ID visible as the fixed leading data column', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()

    const columnKeys = wrapper.get('[data-test="data-table-columns"]').text().split(',')
    expect(columnKeys.slice(0, 3)).toEqual(['select', 'id', 'name'])
    expect(columnKeys.filter(key => key === 'id')).toHaveLength(1)
  })

  it('exposes usage windows as a sortable backend column and configures server-side multi-sort defaults', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()

    const columns = (wrapper.vm.$.setupState as any).cols as Array<{ key: string; sortable?: boolean }>
    const usageColumn = columns.find(column => column.key === 'usage_7d_remaining')
    expect(usageColumn).toMatchObject({
      key: 'usage_7d_remaining',
      sortable: true
    })

    const dataTable = wrapper.findComponent(DataTableStub)
    expect(dataTable.props('serverSideSort')).toBe(true)
    expect(dataTable.props('multiSort')).toBe(true)
    expect(dataTable.props('defaultSorts')).toEqual([{ key: 'id', order: 'desc' }])
    expect(dataTable.props('sortStorageKey')).toBe('account-table-sort-v4')
    expect(dataTable.props('clearableSort')).toBe(true)
  })

  it('writes multi-sort descriptors to list request sort CSV fields', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()

    await wrapper.get('[data-test="emit-sort-state"]').trigger('click')
    await flushPromises()

    expect(listAccounts).toHaveBeenCalledWith(
      1,
      20,
      expect.objectContaining({
        sort_by: 'status,id',
        sort_order: 'asc,desc'
      }),
      expect.anything()
    )
  })

  it('places account reset after the create account action', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()

    const actionBar = wrapper.get('[data-test="account-table-actions"]')
    const createButton = actionBar.get('[data-test="account-create-action"]')
    const resetButton = actionBar.get('[data-test="account-filter-reset"]')

    expect(createButton.element.compareDocumentPosition(resetButton.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('resets filters, page, pending search, and restores default id descending sort in one list request', async () => {
    vi.useFakeTimers()
    localStorage.setItem('account-table-sort-v4', JSON.stringify({ sorts: [{ key: 'status', order: 'asc' }] }))
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()

    await wrapper.get('[data-test="account-filter-non-default"]').trigger('click')
    await wrapper.get('[data-test="emit-sort-state"]').trigger('click')
    await flushPromises()
    listAccounts.mockClear()

    await wrapper.get('[data-test="account-filter-reset"]').trigger('click')
    await flushPromises()
    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()

    expect(listAccounts).toHaveBeenCalledTimes(1)
    expect(listAccounts).toHaveBeenLastCalledWith(
      1,
      20,
      { sort_by: 'id', sort_order: 'desc', include_scheduler_score: '0', lite: '1' },
      expect.anything()
    )
    expect(localStorage.getItem('account-table-sort-v4')).toBe(JSON.stringify({ sorts: [{ key: 'id', order: 'desc' }] }))
    expect((wrapper.findComponent(DataTableStub).vm as any).setSortState).toHaveBeenCalledWith([{ key: 'id', order: 'desc' }])
    expect((wrapper.findComponent(AccountTableFiltersStub).vm as any).resetPendingSearch).toHaveBeenCalled()
  })

  it('runs one account list request for a debounced account search and passes id search unchanged', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()
    vi.useFakeTimers()

    await wrapper.get('[data-test="account-filter-search"]').trigger('click')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(listAccounts).toHaveBeenCalledTimes(1)
    expect(listAccounts).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ search: 'id:42' }),
      expect.anything()
    )
  })

  it('mounts filtered operations in the top action bar and only shows table bulk actions after selection', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({
        extra: {
          openai_compact_supported: true,
          openai_compact_checked_at: '2026-04-30T00:00:00Z'
        }
      })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })

    const wrapper = mountAccountsView()

    await flushPromises()

    expect(getAllGroups).toHaveBeenCalledWith({ include_inactive: true })
    expect(wrapper.getComponent(AccountTableFiltersStub).props('groups').map(group => group.name)).toEqual(['Active Group', 'Inactive Group'])
    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes('data-groups')).toBe('Active Group,Inactive Group')

    const topActionBar = wrapper.get('[data-test="account-table-actions"]')
    const tableSlot = wrapper.get('[data-test="table-slot"]')
    expect(topActionBar.find('[data-test="bulk-operations-stub"]').exists()).toBe(true)
    expect(topActionBar.find('[data-test="bulk-actions-stub"]').exists()).toBe(false)
    expect(tableSlot.find('[data-test="bulk-actions-stub"]').exists()).toBe(false)
    expect(tableSlot.find('[data-test="bulk-operations-stub"]').exists()).toBe(false)
    expect(tableSlot.find('[data-test="progress-list-stub"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="account-page-top-progress"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="platform-type-badge"]').attributes()).toMatchObject({
      'data-platform': 'openai',
      'data-type': 'oauth',
      'data-compact-state': 'supported'
    })

    await wrapper.get('[data-test="select-row"] input').setValue(true)
    await flushPromises()

    expect(tableSlot.get('[data-test="bulk-actions-stub"]').attributes('data-selected')).toBe('10')
  })

  it('renders OpenAI plan badges with detected and parent fallbacks', async () => {
    listAccounts.mockResolvedValue({
      items: [
        makeAccount({ id: 10, credentials: { chatgpt_plan_type: 'chatgptprolite' } }),
        makeAccount({ id: 20, credentials: {}, parent_plan_type: 'plus' })
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })

    const wrapper = mountAccountsView()
    await flushPromises()

    expect(wrapper.findAll('[data-test="platform-type-badge"]').map(badge => badge.attributes('data-plan-type'))).toEqual([
      'prolite',
      'plus'
    ])
  })

  it('reloads backend OpenAI subscriptions, resets pagination, and selects returned rows', async () => {
    vi.useFakeTimers()
    listAccounts
      .mockResolvedValueOnce({
        items: [
          makeAccount({ id: 10, name: 'Free Account', credentials: { plan_type: 'free' } }),
          makeAccount({ id: 20, name: 'Pro Account', credentials: { plan_type: 'pro' } }),
          makeAccount({ id: 30, name: 'Legacy Pro Account', credentials: { plan_type: 'chatgptpro' } }),
          makeAccount({ id: 40, name: 'Team Account', credentials: { chatgpt_plan_type: 'team' } })
        ],
        total: 4,
        page: 1,
        page_size: 20,
        pages: 1
      })
      .mockResolvedValueOnce({
        items: [
          makeAccount({ id: 20, name: 'Pro Account', credentials: { plan_type: 'pro' } }),
          makeAccount({ id: 30, name: 'Legacy Pro Account', credentials: { plan_type: 'chatgptpro' } })
        ],
        total: 2,
        page: 1,
        page_size: 20,
        pages: 1
      })
    const wrapper = mountAccountsView()
    await flushPromises()
    expect(listAccounts).toHaveBeenCalledTimes(1)
    expect(wrapper.findAll('[data-test="data-row"]')).toHaveLength(4)

    await wrapper.get('[data-test="account-filter-openai-plan"]').trigger('click')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(listAccounts).toHaveBeenCalledTimes(2)
    expect(listAccounts).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ openai_plan_type: 'pro' }),
      expect.anything()
    )
    expect(wrapper.findAll('[data-test="data-row"]')).toHaveLength(2)
    await wrapper.get('[data-test="table-slot"] [type="checkbox"]').setValue(true)
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-actions-stub"]').attributes('data-selected')).toBe('20,30')
  })

  it('shows selected actions after selection, keeps current-page selection, and clears it when filters change', async () => {
    const currentPage = Array.from({ length: 20 }, (_, index) => makeAccount({
      id: index + 1,
      name: `account-${index + 1}`
    }))
    listAccounts.mockResolvedValue({
      items: currentPage,
      total: 45,
      page: 1,
      page_size: 20,
      pages: 3
    })
    const wrapper = mountAccountsView({ AccountBulkActionsBar })
    await flushPromises()

    expect(wrapper.find('[data-test="account-bulk-actions-bar"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bulk-select-all-results"]').exists()).toBe(false)

    await wrapper.get('[data-test="select-row"] input').setValue(true)
    await flushPromises()

    const bulkActions = wrapper.getComponent(AccountBulkActionsBar)
    expect(bulkActions.props('selectedIds')).toEqual([1])
    expect(bulkActions.find('[data-test="bulk-select-all-results"]').exists()).toBe(false)

    await bulkActions.get('[data-test="bulk-select-page"]').trigger('click')
    await flushPromises()

    expect(bulkActions.props('selectedIds')).toHaveLength(20)
    expect(listAccounts.mock.calls.some(call => call[1] === 1000)).toBe(false)

    await wrapper.get('[data-test="account-filter-non-default"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="account-bulk-actions-bar"]').exists()).toBe(false)
  })

  it('uses batch delete and retains only failed account IDs after a partial result', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount({ id: 10 }), makeAccount({ id: 20, name: 'OpenAI Compact 2' })],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    batchDelete.mockResolvedValue({
      total: 2,
      success: 1,
      failed: 1,
      success_ids: [10],
      failed_ids: [20]
    })
    const wrapper = mountAccountsView()
    await flushPromises()

    await wrapper.get('[data-test="select-row"] input').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="select-page"]').trigger('click')
    await wrapper.get('[data-test="bulk-delete-selected"]').trigger('click')
    await flushPromises()

    expect(batchDelete).toHaveBeenCalledWith([10, 20])
    expect(wrapper.get('[data-test="bulk-actions-stub"]').attributes('data-selected')).toBe('20')
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.partialSuccess')
  })

  it('renders import, export, and column settings as direct top-level account actions', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()

    const actionBar = wrapper.get('[data-test="account-table-actions"]')
    const importButton = actionBar.get('[data-test="account-data-import-action"]')
    const exportButton = actionBar.get('[data-test="account-data-export-action"]')
    const bulkOperations = actionBar.get('[data-test="bulk-operations-stub"]')
    const createButton = actionBar.get('[data-test="account-create-action"]')
    expect(importButton.text()).toContain('admin.accounts.dataImport')
    expect(exportButton.text()).toContain('admin.accounts.dataExport')
    expect(actionBar.get('[data-test="account-column-settings-toggle"]').text()).toContain('admin.accounts.viewColumns')
    expect(bulkOperations.element.compareDocumentPosition(importButton.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(importButton.element.compareDocumentPosition(exportButton.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(exportButton.element.compareDocumentPosition(createButton.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    await actionBar.get('[data-test="account-tools-toggle"]').trigger('click')
    await flushPromises()

    const toolsMenu = document.body.querySelector('[data-test="account-tools-menu"]')
    expect(toolsMenu).not.toBeNull()
    expect(toolsMenu?.textContent).not.toContain('admin.accounts.dataImport')
    expect(toolsMenu?.textContent).not.toContain('admin.accounts.dataExport')
    expect(toolsMenu?.textContent).not.toContain('admin.accounts.viewColumns')
  })

  it.each([
    { index: 0, modal: 'SyncFromCrsModal' },
    { index: 1, modal: 'ErrorPassthroughRulesModal' },
    { index: 2, modal: 'TLSFingerprintProfilesModal' }
  ])('opens $modal from the content-sized tools menu and closes the menu', async ({ index, modal }) => {
    const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.test === 'account-tools-menu') {
        expect(this.style.width).toBe('max-content')
        return { width: 208 } as DOMRect
      }
      return { top: 80, bottom: 112, left: 300, right: 420, width: 120 } as DOMRect
    })
    try {
      const wrapper = mountAccountsView()
      await flushPromises()
      await wrapper.get('[data-test="account-tools-toggle"]').trigger('click')
      await flushPromises()
      const menu = document.body.querySelector<HTMLElement>('[data-test="account-tools-menu"]')!
      expect(menu.style.width).toBe('max-content')
      expect(menu.style.left).toBe('212px')
      expect(menu.querySelectorAll('button')).toHaveLength(3)
      menu.querySelectorAll('button')[index]!.click()
      await flushPromises()
      expect(document.body.querySelector('[data-test="account-tools-menu"]')).toBeNull()
      expect(wrapper.findComponent({ name: modal }).props('show')).toBe(true)
      await wrapper.get('[data-test="account-tools-toggle"]').trigger('click')
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await flushPromises()
      expect(document.body.querySelector('[data-test="account-tools-menu"]')).toBeNull()
      await wrapper.get('[data-test="account-tools-toggle"]').trigger('click')
      document.body.click()
      await flushPromises()
      expect(document.body.querySelector('[data-test="account-tools-menu"]')).toBeNull()
    } finally { measure.mockRestore() }
  })

  it('toggles account table columns from a dedicated column settings dropdown', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()

    const actionBar = wrapper.get('[data-test="account-table-actions"]')
    expect(wrapper.get('[data-test="data-table-columns"]').text()).toContain('platform_type')

    await actionBar.get('[data-test="account-column-settings-toggle"]').trigger('click')
    await flushPromises()
    await actionBar.get('[data-test="account-column-toggle-platform_type"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="data-table-columns"]').text()).not.toContain('platform_type')
  })

  it('passes busy disabled state to top filtered operations and import/export while filtered target preview is resolving', async () => {
    let resolvePreview!: (value: { count: number; platforms: string[]; types: string[] }) => void
    previewBulkUpdateTargets.mockReturnValue(new Promise(resolve => {
      resolvePreview = resolve
    }))
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="edit-filtered"]').trigger('click')
    await flushPromises()

    const topOperations = wrapper.get('[data-test="account-table-actions"] [data-test="bulk-operations-stub"]')
    const importButton = wrapper.get('[data-test="account-data-import-action"]')
    const exportButton = wrapper.get('[data-test="account-data-export-action"]')
    expect(topOperations.attributes('data-disabled')).toBe('true')
    expect(wrapper.find('[data-test="table-slot"] [data-test="bulk-actions-stub"]').exists()).toBe(false)
    expect(importButton.attributes('disabled')).toBeDefined()
    expect(exportButton.attributes('disabled')).toBeDefined()

    resolvePreview({ count: 5, platforms: ['openai'], types: ['oauth'] })
    await flushPromises()

    expect(topOperations.attributes('data-disabled')).toBe('false')
    expect(wrapper.find('[data-test="table-slot"] [data-test="bulk-actions-stub"]').exists()).toBe(false)
  })

  it('keeps top filtered operations and table selected actions disabled while selected token refresh is running', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    let resolveRefreshCredentials!: (value: { account: ReturnType<typeof makeAccount> }) => void
    refreshCredentials.mockReturnValue(new Promise(resolve => {
      resolveRefreshCredentials = resolve
    }))
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()

    const tableSelectedActions = wrapper.get('[data-test="table-slot"] [data-test="bulk-actions-stub"]')
    const topOperations = wrapper.get('[data-test="account-table-actions"] [data-test="bulk-operations-stub"]')
    expect(tableSelectedActions.attributes('data-selected')).toBe('10')

    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()

    const optionsModal = wrapper.get('[data-test="bulk-operation-options-modal"]')
    expect(optionsModal.attributes()).toMatchObject({
      'data-action-label': 'admin.accounts.bulkActions.refreshToken',
      'data-scope-label': 'admin.accounts.bulkActions.selectedScopeLabel',
      'data-target-count': '1'
    })
    expect(refreshCredentials).not.toHaveBeenCalled()
    expect(batchRefresh).not.toHaveBeenCalled()

    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(10, { timeout: 120000 })
    expect(tableSelectedActions.attributes('data-disabled')).toBe('true')
    expect(topOperations.attributes('data-disabled')).toBe('true')

    resolveRefreshCredentials({ account: makeAccount({ credentials: { refreshed: true } }) })
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('[data-test="table-slot"] [data-test="bulk-actions-stub"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="account-table-actions"] [data-test="bulk-operations-stub"]').attributes('data-disabled')).toBe('false')
  })

  it.each([false, true])('renders progress and an inline result for selected token refresh with warning %s without a duplicate toast', async (withWarning) => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const warningMessage = 'Token refreshed, but project_id is temporarily unavailable'
    refreshCredentials.mockResolvedValue({
      account: makeAccount({ credentials: { refreshed: true } }),
      ...(withWarning ? { warning: 'missing_project_id_temporary', message: warningMessage } : {})
    })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-operation-options-modal"]').attributes('data-action-label')).toBe('admin.accounts.bulkActions.refreshToken')
    expect(refreshCredentials).not.toHaveBeenCalled()

    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(10, { timeout: 120000 })
    expect(batchRefresh).not.toHaveBeenCalled()
    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'refresh-token',
      status: 'success',
      processed: 1,
      total: 1,
      success: 1,
      failed: 0,
      message: 'admin.accounts.bulkActions.refreshTokenSuccess'
    }])
    expect(items[0].logs).toEqual(expect.arrayContaining([
      expect.objectContaining({
        accountId: 10,
        status: 'success',
        message: withWarning ? warningMessage : 'admin.accounts.bulkActions.logRefreshTokenSuccess'
      })
    ]))
    expect(wrapper.find('[data-test="table-slot"] [data-test="bulk-actions-stub"]').exists()).toBe(false)
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
  })

  it('hides the bulk operation progress when its dismiss button is clicked', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    refreshCredentials.mockResolvedValue({ account: makeAccount({ credentials: { refreshed: true } }) })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('[data-test="account-page-top-progress"]').exists()).toBe(true)
    await wrapper.get('[data-test="bulk-operation-dismiss"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="account-page-top-progress"]').exists()).toBe(false)
  })

  it('reset clears visible bulk progress, progress details, and the backend subscription filter', async () => {
    vi.useFakeTimers()
    const allAccountsResponse = {
      items: [
        makeAccount({ id: 10, name: 'Free Account', credentials: { plan_type: 'free' } }),
        makeAccount({ id: 20, name: 'Pro Account', credentials: { plan_type: 'pro' } })
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    }
    listAccounts
      .mockResolvedValueOnce(allAccountsResponse)
      .mockResolvedValueOnce({
        items: [makeAccount({ id: 20, name: 'Pro Account', credentials: { plan_type: 'pro' } })],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1
      })
      .mockResolvedValue(allAccountsResponse)
    refreshCredentials.mockResolvedValue({ account: makeAccount({ id: 20, credentials: { refreshed: true, plan_type: 'pro' } }) })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-filter-openai-plan"]').trigger('click')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(wrapper.findAll('[data-test="data-row"]')).toHaveLength(1)
    await wrapper.get('[data-test="table-slot"] [type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-view-details"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="account-page-top-progress"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="bulk-operation-details-modal"]').exists()).toBe(true)

    await wrapper.get('[data-test="account-filter-reset"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('[data-test="account-page-top-progress"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bulk-operation-details-modal"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-test="data-row"]')).toHaveLength(2)
  })

  it('reports reload failure after selected token refresh without rejecting the completed operation', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    refreshCredentials.mockResolvedValue({ account: makeAccount({ credentials: { refreshed: true } }) })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()
    listAccounts.mockRejectedValueOnce(new Error('reload failed'))

    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(10, { timeout: 120000 })
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.reloadFailed')
    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'refresh-token',
      status: 'success',
      processed: 1,
      total: 1,
      success: 1,
      failed: 0,
      message: 'admin.accounts.bulkActions.refreshTokenSuccess'
    }])
    consoleError.mockRestore()
  })

  it('keeps selected token refresh partial failures in progress and preserves selection', async () => {
    listAccounts.mockResolvedValue({
      items: [
        makeAccount({ id: 10 }),
        makeAccount({ id: 20, name: 'OpenAI Compact 2' })
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    refreshCredentials.mockImplementation((accountId: number) => {
      if (accountId === 20) {
        return Promise.reject({ response: { data: { error: 'upstream said no' } } })
      }
      return Promise.resolve({ account: makeAccount({ id: accountId, credentials: { refreshed: true } }) })
    })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    await checkboxes[0].setValue(true)
    await checkboxes[1].setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(refreshCredentials).toHaveBeenNthCalledWith(1, 10, { timeout: 120000 })
    expect(refreshCredentials).toHaveBeenNthCalledWith(2, 20, { timeout: 120000 })
    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'refresh-token',
      status: 'error',
      processed: 2,
      total: 2,
      success: 1,
      failed: 1,
      message: 'admin.accounts.bulkActions.partialSuccess'
    }])
    expect(items[0].logs).toEqual(expect.arrayContaining([
      expect.objectContaining({ accountId: 20, status: 'error', message: 'upstream said no' })
    ]))
    expect(items[0].logs).not.toEqual(expect.arrayContaining([
      expect.objectContaining({ accountId: 20, status: 'error', message: 'admin.accounts.bulkActions.refreshTokenFailed' })
    ]))

    await wrapper.get('[data-test="account-page-top-progress"] [data-test="bulk-operation-view-details"]').trigger('click')
    await flushPromises()

    const detailsModal = wrapper.get('[data-test="bulk-operation-details-modal"]')
    expect(detailsModal.text()).toContain('20:upstream said no')
    expect(detailsModal.text()).not.toContain('admin.accounts.bulkActions.refreshTokenFailed')
    expect(JSON.parse(detailsModal.attributes('data-item') || 'null')).toMatchObject({
      id: 'refresh-token',
      logs: expect.arrayContaining([
        expect.objectContaining({ accountId: 20, status: 'error', message: 'upstream said no' })
      ])
    })
    await wrapper.get('[data-test="bulk-operation-details-close"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="bulk-operation-details-modal"]').exists()).toBe(false)

    expect(wrapper.get('[data-test="table-slot"] [data-test="bulk-actions-stub"]').attributes('data-selected')).toBe('20')
    expect(wrapper.findAll<HTMLInputElement>('[data-test="select-row"] input[type="checkbox"]').map(input => input.element.checked)).toEqual([false, true])
    refreshCredentials.mockClear()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    expect(refreshCredentials).toHaveBeenCalledTimes(1)
    expect(refreshCredentials).toHaveBeenCalledWith(20, { timeout: 120000 })
    consoleError.mockRestore()
  })

  it('shows a success toast after single account token refresh succeeds', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    refreshCredentials.mockResolvedValueOnce({ account: makeAccount({ id: 10, credentials: { refreshed: true } }) })
    const wrapper = mountAccountsView()

    await flushPromises()
    await (wrapper.vm as any).handleRefresh(makeAccount({ id: 10 }))
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(10)
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.tokenRefreshed')
    expect(showError).not.toHaveBeenCalled()
  })

  it('shows response.data.error for single account token refresh failures', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    refreshCredentials.mockRejectedValueOnce({ response: { data: { error: 'single upstream said no' } } })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    await (wrapper.vm as any).handleRefresh(makeAccount({ id: 10 }))
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(10)
    expect(showError).toHaveBeenCalledWith('single upstream said no')
    consoleError.mockRestore()
  })

  it('force refreshes a paused error account usage window without reloading the account list', async () => {
    const account = makeAccount({ status: 'error', schedulable: false })
    listAccounts.mockResolvedValue({
      items: [account],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getUsage.mockResolvedValueOnce({ updated_at: '2026-05-20T00:00:00Z' })
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()
    await (wrapper.vm as any).handleRefreshUsageWindow(account)
    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(10, 'active', { force: true })
    expect(getById).toHaveBeenCalledWith(10)
    expect(listAccounts).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.refreshUsageWindowSuccessSingle')
  })

  it('shows an error toast and skips account reload when single usage window refresh returns an error payload', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getUsage.mockResolvedValueOnce({
      error: 'failed to refresh OpenAI Web usage',
      error_code: 'OPENAI_WEB_USAGE_REFRESH_FAILED'
    })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    await (wrapper.vm as any).handleRefreshUsageWindow(makeAccount({ id: 10, name: 'OpenAI Compact' }))
    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(10, 'active', { force: true })
    expect(showError).toHaveBeenCalledWith('failed to refresh OpenAI Web usage')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(getById).not.toHaveBeenCalled()
    consoleError.mockRestore()
  })

  it('shows an error toast and skips account reload when single usage window refresh rejects', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getUsage.mockRejectedValueOnce({ response: { data: { error: 'usage upstream rejected' } } })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    await (wrapper.vm as any).handleRefreshUsageWindow(makeAccount({ id: 10, name: 'OpenAI Compact' }))
    await flushPromises()

    expect(getUsage).toHaveBeenCalledWith(10, 'active', { force: true })
    expect(showError).toHaveBeenCalledWith('usage upstream rejected')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(getById).not.toHaveBeenCalled()
    consoleError.mockRestore()
  })

  it('uses a local-only bulk patch and performs one final reload when a token refresh changes a sorted field', async () => {
    localStorage.setItem('account-table-sort-v4', JSON.stringify({ sorts: [{ key: 'priority', order: 'asc' }] }))
    listAccounts.mockResolvedValue({
      items: [makeAccount({ id: 10, priority: 1 })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    refreshCredentials.mockResolvedValue({ account: makeAccount({ id: 10, priority: 99, credentials: { refreshed: true } }) })
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(10, { timeout: 120000 })
    expect(listAccounts).toHaveBeenCalledTimes(1)
  })

  it('does not replace an already open operation options target', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-refresh-token"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-operation-options-modal"]').attributes('data-action-label')).toBe('admin.accounts.bulkActions.refreshToken')

    await wrapper.get('[data-test="table-slot"] [data-test="bulk-set-privacy-selected"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-operation-options-modal"]').attributes('data-action-label')).toBe('admin.accounts.bulkActions.refreshToken')
    expect(setPrivacy).not.toHaveBeenCalled()
  })

  it('reloads once after selected privacy changes complete', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-set-privacy-selected"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(setPrivacy).toHaveBeenCalledWith(10)
    expect(listAccounts).toHaveBeenCalledTimes(1)
  })

  it('keeps filtered usage refresh completion in the progress result instead of showing a duplicate toast', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="refresh-usage-filtered"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-operation-options-modal"]').attributes()).toMatchObject({
      'data-action-label': 'admin.accounts.bulkActions.refreshUsageWindow',
      'data-scope-label': 'admin.accounts.bulkActions.filteredScopeLabel',
      'data-target-count': '2'
    })
    expect(getUsage).not.toHaveBeenCalled()

    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'refresh-usage-window',
      status: 'success',
      processed: 2,
      total: 2,
      success: 2,
      failed: 0,
      message: 'admin.accounts.bulkActions.refreshUsageWindowSuccess'
    }])
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
  })

  it('keeps selected privacy completion in the progress result instead of showing a duplicate toast', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-set-privacy-selected"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-operation-options-modal"]').attributes()).toMatchObject({
      'data-action-label': 'admin.accounts.bulkActions.setPrivacy',
      'data-scope-label': 'admin.accounts.bulkActions.selectedScopeLabel',
      'data-target-count': '1'
    })
    expect(setPrivacy).not.toHaveBeenCalled()

    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'set-privacy',
      status: 'success',
      processed: 1,
      total: 1,
      success: 1,
      failed: 0,
      message: 'admin.accounts.bulkActions.setPrivacySuccess'
    }])
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
  })

  it('keeps selected privacy partial failure details with backend error messages', async () => {
    listAccounts.mockResolvedValue({
      items: [
        makeAccount({ id: 10 }),
        makeAccount({ id: 20, name: 'OpenAI Compact 2' })
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    setPrivacy.mockImplementation((accountId: number) => {
      if (accountId === 20) {
        return Promise.reject({ response: { data: { error: 'privacy upstream failed' } } })
      }
      return Promise.resolve(makeAccount({ id: accountId, extra: { privacy_mode: 'privacy_set' } }))
    })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    await checkboxes[0].setValue(true)
    await checkboxes[1].setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-set-privacy-selected"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(setPrivacy).toHaveBeenNthCalledWith(1, 10)
    expect(setPrivacy).toHaveBeenNthCalledWith(2, 20)
    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'set-privacy',
      status: 'error',
      processed: 2,
      total: 2,
      success: 1,
      failed: 1,
      message: 'admin.accounts.bulkActions.partialSuccess'
    }])
    expect(items[0].logs).toEqual(expect.arrayContaining([
      expect.objectContaining({ accountId: 20, status: 'error', message: 'privacy upstream failed' })
    ]))

    await wrapper.get('[data-test="account-page-top-progress"] [data-test="bulk-operation-view-details"]').trigger('click')
    await flushPromises()

    const detailsModal = wrapper.get('[data-test="bulk-operation-details-modal"]')
    expect(detailsModal.text()).toContain('20:privacy upstream failed')
    expect(JSON.parse(detailsModal.attributes('data-item') || 'null')).toMatchObject({
      id: 'set-privacy',
      logs: expect.arrayContaining([
        expect.objectContaining({ accountId: 20, status: 'error', message: 'privacy upstream failed' })
      ])
    })
    consoleError.mockRestore()
  })

  it('keeps selected account metadata across pages for selected bulk edit', async () => {
    listAccounts
      .mockResolvedValueOnce({
        items: [makeAccount({ id: 10, platform: 'openai', type: 'oauth' })],
        total: 2,
        page: 1,
        page_size: 20,
        pages: 2
      })
      .mockResolvedValueOnce({
        items: [makeAccount({ id: 20, platform: 'gemini', type: 'apikey' })],
        total: 2,
        page: 2,
        page_size: 20,
        pages: 2
      })

    const wrapper = mountAccountsView({ AccountBulkActionsBar })

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    ;(wrapper.vm as any).handlePageChange(2)
    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)

    const selectedActions = wrapper.getComponent(AccountBulkActionsBar)
    expect(selectedActions.props('selectedIds')).toEqual([10, 20])
    expect(selectedActions.find('[data-test="bulk-edit-selected"]').exists()).toBe(false)
    await selectedActions.get('[data-test="selected-bulk-operations-menu"]').trigger('click')
    await selectedActions.get('[data-test="bulk-edit-selected"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes()).toMatchObject({
      'data-show': 'true',
      'data-target-mode': 'selected',
      'data-platforms': 'openai,gemini',
      'data-types': 'oauth,apikey'
    })
  })

  it.each([false, true])('resolves only unreliable selected identity without credentials (failure=%s)', async fail => {
    const excel = { id: 20, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' }
    listAccounts.mockResolvedValueOnce({ items: [makeAccount({ id: 10 })], total: 2, page: 1, page_size: 20, pages: 2 })
      .mockResolvedValueOnce({ items: [makeAccount({ id: 20, parent_account_id: 10 })], total: 2, page: 2, page_size: 20, pages: 2 })
    if (fail) resolveBulkUpdateTargets.mockRejectedValueOnce(new Error('identity unavailable'))
    else resolveBulkUpdateTargets.mockResolvedValueOnce({ items: [excel], total: 1 })
    const wrapper = mountAccountsView()
    await flushPromises()
    await wrapper.get('input[type=checkbox]').setValue(true)
    ;(wrapper.vm as any).handlePageChange(2)
    await flushPromises()
    await wrapper.get('input[type=checkbox]').setValue(true)
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-edit-selected"]').trigger('click')
    await flushPromises()
    expect(resolveBulkUpdateTargets).toHaveBeenCalledWith({ account_ids: [20] })
    expect(getById).not.toHaveBeenCalled()
    const modal = wrapper.getComponent(BulkEditAccountModalStub)
    expect(modal.props('target').accountIds).toEqual([10, 20])
    const metadata = modal.props('selectedAccounts')
    expect(metadata.map((a: any) => a.id)).toEqual([10, 20])
    expect(getAccountEditCapabilities(metadata).identity_complete).toBe(!fail)
    if (!fail) expect(metadata[1]).toMatchObject(excel)
    else expect(showError).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('reuses complete Excel metadata across pages without identity requests', async () => {
    const excel = { parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global' }
    listAccounts.mockResolvedValueOnce({ items: [makeAccount({ id: 10, ...excel })], total: 2, page: 1, page_size: 20, pages: 2 })
      .mockResolvedValueOnce({ items: [makeAccount({ id: 20, ...excel })], total: 2, page: 2, page_size: 20, pages: 2 })
    const wrapper = mountAccountsView()
    await flushPromises()
    await wrapper.get('input[type=checkbox]').setValue(true)
    ;(wrapper.vm as any).handlePageChange(2)
    await flushPromises()
    await wrapper.get('input[type=checkbox]').setValue(true)
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-edit-selected"]').trigger('click')
    await flushPromises()
    expect(getAccountEditCapabilities(wrapper.getComponent(BulkEditAccountModalStub).props('selectedAccounts')).all_excel).toBe(true)
    expect(resolveBulkUpdateTargets).not.toHaveBeenCalled()
    expect(getById).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('refreshes filtered capabilities and clears the draft after OPENAI_BULK_TARGET_INVALID', async () => {
    const parent = { id: 10, platform: 'openai', type: 'oauth' }
    const shadow = { ...parent, id: 11, parent_account_id: 10, upstream_protocol: 'default', quota_dimension: 'spark' }
    const anthropic = { id: 20, platform: 'anthropic', type: 'oauth' }
    const initial = { count: 2, platforms: ['openai'], types: ['oauth'], capabilities: getAccountEditCapabilities([parent, shadow]) }
    const changed = { count: 3, platforms: ['openai', 'anthropic'], types: ['oauth'], capabilities: getAccountEditCapabilities([parent, shadow, anthropic]) }
    let resolveCapabilities!: (value: typeof changed) => void
    previewBulkUpdateTargets.mockResolvedValueOnce(initial).mockImplementationOnce(() => new Promise<typeof changed>(resolve => {
      resolveCapabilities = resolve
    }))
    resolveBulkUpdateTargets.mockResolvedValue({ total: initial.count, items: [parent, shadow] })
    bulkUpdate.mockRejectedValueOnce({ reason: 'OPENAI_BULK_TARGET_INVALID', status: 400 })
    const wrapper = mountAccountsView({
      BulkEditAccountModal: false,
      BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
      ModelWhitelistSelector: true, ProxySelector: true, GroupSelector: true, Select: true
    })
    await flushPromises()
    await wrapper.get('[data-test="bulk-operations-stub"] [data-test="edit-filtered"]').trigger('click')
    await flushPromises()
    const filters = previewBulkUpdateTargets.mock.calls[0][0]
    const expectCatalogOnlyTargetResolution = (accountIds: number[]) => {
      expect(getBatchAvailableModels).toHaveBeenCalled()
      expect(resolveBulkUpdateTargets).toHaveBeenCalledTimes(getBatchAvailableModels.mock.calls.length)
      resolveBulkUpdateTargets.mock.calls.forEach(args => expect(args).toEqual([filters]))
      getBatchAvailableModels.mock.calls.forEach(args => expect(args).toEqual([accountIds]))
    }
    expectCatalogOnlyTargetResolution([10, 11])
    resolveBulkUpdateTargets.mockClear()
    getBatchAvailableModels.mockClear()

    expect(initial.capabilities.can_edit_long_context).toBe(true)
    await wrapper.get('#bulk-edit-openai-long-context-billing-enabled').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await wrapper.get('#bulk-edit-priority-enabled').setValue(true)
    await wrapper.get('#bulk-edit-priority').setValue(8)
    expect(resolveBulkUpdateTargets).not.toHaveBeenCalled()
    expect(getBatchAvailableModels).not.toHaveBeenCalled()
    await wrapper.get('#bulk-edit-account-form').trigger('submit')
    await flushPromises()
    expect(bulkUpdate).toHaveBeenCalledTimes(1)
    const submitted = bulkUpdate.mock.calls[0][0]
    expect(submitted).toMatchObject({ priority: 8, extra: { openai_long_context_billing_enabled: true } })
    expect(previewBulkUpdateTargets).toHaveBeenCalledTimes(2)
    expect(previewBulkUpdateTargets.mock.calls[1]).toEqual(previewBulkUpdateTargets.mock.calls[0])
    // Let the rejected-target catalog settle before applying the refreshed capabilities.
    expectCatalogOnlyTargetResolution([10, 11])
    resolveBulkUpdateTargets.mockClear()
    getBatchAvailableModels.mockClear()
    resolveBulkUpdateTargets.mockResolvedValue({ total: changed.count, items: [parent, shadow, anthropic] })
    resolveCapabilities(changed)
    await flushPromises()
    expectCatalogOnlyTargetResolution([10, 11])
    resolveBulkUpdateTargets.mockClear()
    getBatchAvailableModels.mockClear()

    expect(wrapper.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(false)
    expect(wrapper.get<HTMLInputElement>('#bulk-edit-priority-enabled').element.checked).toBe(false)
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.capabilitiesChanged')
    await wrapper.get('#bulk-edit-status-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit')
    await flushPromises()
    expect(bulkUpdate).toHaveBeenLastCalledWith({ filters: submitted.filters, status: 'active' })
    expect(previewBulkUpdateTargets).toHaveBeenCalledTimes(2)
    expect(resolveBulkUpdateTargets).not.toHaveBeenCalled()
    expect(getBatchAvailableModels).not.toHaveBeenCalled()
    expect(getById).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('uses all filtered target capabilities and refreshes them after rejection', async () => {
    const excel = { id: 10, platform: 'openai', type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global' }
    const capabilities = getAccountEditCapabilities([excel])
    previewBulkUpdateTargets.mockResolvedValueOnce({ count: 123, platforms: ['openai'], types: ['oauth'], capabilities })
    const wrapper = mountAccountsView()
    await flushPromises()
    await wrapper.get('[data-test="bulk-operations-stub"] [data-test="edit-filtered"]').trigger('click')
    await flushPromises()
    const modal = wrapper.getComponent(BulkEditAccountModalStub)
    expect(modal.props('target')).toMatchObject({ mode: 'filtered', previewCount: 123, capabilities })
    const refreshed = getAccountEditCapabilities([excel, { id: 20, platform: 'openai', type: 'oauth' }])
    previewBulkUpdateTargets.mockResolvedValueOnce({ count: 124, platforms: ['openai'], types: ['oauth'], capabilities: refreshed })
    modal.vm.$emit('refreshCapabilities')
    await flushPromises()
    expect(previewBulkUpdateTargets).toHaveBeenCalledTimes(2)
    expect(modal.props('target')).toMatchObject({ previewCount: 124, capabilities: refreshed })
    expect(resolveBulkUpdateTargets).not.toHaveBeenCalled()
    expect(getById).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('reports reload failure after bulk edit modal updates without rejecting', async () => {
    listAccounts.mockResolvedValue({
      items: [makeAccount()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-test="table-slot"] [data-test="bulk-edit-selected"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes('data-show')).toBe('true')
    listAccounts.mockRejectedValueOnce(new Error('reload failed'))

    await wrapper.get('[data-test="bulk-edit-emit-updated"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.reloadFailed')
    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes('data-show')).toBe('false')
    expect(wrapper.find('[data-test="table-slot"] [data-test="bulk-actions-stub"]').exists()).toBe(false)
    consoleError.mockRestore()
  })

  it('opens filtered bulk edit from its operations menu without using list pagination as target resolution', async () => {
    const wrapper = mountAccountsView({ AccountBulkOperationsPanel })

    await flushPromises()
    listAccounts.mockClear()

    const filteredOperations = wrapper.getComponent(AccountBulkOperationsPanel)
    expect(filteredOperations.find('[data-test="edit-filtered"]').exists()).toBe(false)
    await filteredOperations.get('[data-test="bulk-operations-menu"]').trigger('click')
    await filteredOperations.get('[data-test="edit-filtered"]').trigger('click')
    await flushPromises()

    expect(previewBulkUpdateTargets).toHaveBeenCalledTimes(1)
    expect(previewBulkUpdateTargets).toHaveBeenCalledWith({})
    expect(listAccounts).not.toHaveBeenCalledWith(1, 100, expect.anything())
    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes()).toMatchObject({
      'data-show': 'true',
      'data-target-mode': 'filtered',
      'data-preview-count': '5',
      'data-platforms': 'openai',
      'data-types': 'oauth'
    })
  })

  it('previews and confirms filtered account deletion with identical filters and preview binding fields', async () => {
    const wrapper = mountAccountsView({ AccountBulkOperationsPanel })
    const filters = {
      platform: 'openai',
      status: 'active',
      group: '1,2',
      group_exclude: '3',
      group_match: 'exact',
      search: 'target',
      has_refresh_token: 'yes',
      last_used_filter: 'range',
      last_used_start_date: '2026-08-01',
      last_used_end_date: '2026-08-21'
    }

    await flushPromises()
    Object.assign((wrapper.vm as any).params, filters)
    const filteredOperations = wrapper.getComponent(AccountBulkOperationsPanel)
    await filteredOperations.get('[data-test="bulk-operations-menu"]').trigger('click')
    await filteredOperations.get('[data-test="delete-filtered"]').trigger('click')
    await flushPromises()

    const previewFilters = { ...previewBatchDelete.mock.calls[0][0] }
    expect(previewFilters).toEqual(expect.objectContaining({
      ...filters,
      timezone: expect.any(String)
    }))
    expect(wrapper.get('[data-test="account-delete-filtered-count"]').text()).toBe('3')

    await wrapper.get('[data-test="account-delete-filtered-confirm"]').trigger('click')
    await flushPromises()

    expect(confirmBatchDelete).toHaveBeenCalledTimes(1)
    const confirmPayload = confirmBatchDelete.mock.calls[0][0]
    expect(confirmPayload).toMatchObject({
      filters_hash: 'delete-filters-hash',
      preview_token: 'delete-token',
      confirmed_hash: 'delete-confirmed-hash',
      confirmed_count: 3
    })
    expect(confirmPayload.filters).toEqual(previewFilters)
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkActions.deleteFilteredSuccess')
    expect(wrapper.find('[data-test="account-delete-filtered-dialog"]').exists()).toBe(false)
  })

  it('allows an empty filter preview but does not confirm when matched_count is zero', async () => {
    previewBatchDelete.mockResolvedValueOnce({
      filters_hash: 'empty-filters-hash',
      preview_token: 'empty-token',
      confirmed_hash: 'empty-confirmed-hash',
      confirmed_count: 0,
      account_ids: [],
      accounts: [],
      matched_count: 0,
      summary: { direct_count: 0, shadow_count: 0, missing_count: 0, platforms: [], types: [] },
      expires_at: '2026-08-21T12:00:00Z'
    })
    const wrapper = mountAccountsView({ AccountBulkOperationsPanel })

    await flushPromises()
    const filteredOperations = wrapper.getComponent(AccountBulkOperationsPanel)
    await filteredOperations.get('[data-test="bulk-operations-menu"]').trigger('click')
    await filteredOperations.get('[data-test="delete-filtered"]').trigger('click')
    await flushPromises()

    expect(previewBatchDelete).toHaveBeenCalledWith({})
    expect(wrapper.get('[data-test="account-delete-filtered-confirm"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="account-delete-filtered-confirm"]').trigger('click')
    expect(confirmBatchDelete).not.toHaveBeenCalled()
  })

  it('keeps delete success when the following list reload fails', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView({ AccountBulkOperationsPanel })

    await flushPromises()
    const filteredOperations = wrapper.getComponent(AccountBulkOperationsPanel)
    await filteredOperations.get('[data-test="bulk-operations-menu"]').trigger('click')
    await filteredOperations.get('[data-test="delete-filtered"]').trigger('click')
    await flushPromises()
    listAccounts.mockRejectedValueOnce(new Error('reload failed'))
    await wrapper.get('[data-test="account-delete-filtered-confirm"]').trigger('click')
    await flushPromises()

    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkActions.deleteFilteredSuccess')
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.reloadFailed')
    expect(wrapper.find('[data-test="account-delete-filtered-dialog"]').exists()).toBe(false)
    consoleError.mockRestore()
  })

  it('re-previews filtered deletion targets after a 409 conflict and keeps the dialog open', async () => {
    confirmBatchDelete.mockRejectedValueOnce({ status: 409, code: 'ACCOUNT_BATCH_DELETE_TARGET_CHANGED' })
    const wrapper = mountAccountsView({ AccountBulkOperationsPanel })

    await flushPromises()
    const filteredOperations = wrapper.getComponent(AccountBulkOperationsPanel)
    await filteredOperations.get('[data-test="bulk-operations-menu"]').trigger('click')
    await filteredOperations.get('[data-test="delete-filtered"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="account-delete-filtered-confirm"]').trigger('click')
    await flushPromises()

    expect(confirmBatchDelete).toHaveBeenCalledTimes(1)
    expect(previewBatchDelete).toHaveBeenCalledTimes(2)
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.deleteFilteredPreviewConflict')
    expect(wrapper.find('[data-test="account-delete-filtered-dialog"]').exists()).toBe(true)
  })

  it('does not open filtered bulk edit when backend preview has no targets', async () => {
    previewBulkUpdateTargets.mockResolvedValue({ count: 0, platforms: [], types: [] })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="edit-filtered"]').trigger('click')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.noFilteredTargets')
    expect(wrapper.get('[data-test="bulk-edit-modal"]').attributes('data-show')).toBe('false')
  })

  it('resolves filtered targets for batch test and opens the modal with filtered scope', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="test-filtered"]').trigger('click')
    await flushPromises()

    expect(resolveBulkUpdateTargets).toHaveBeenCalledTimes(1)
    expect(resolveBulkUpdateTargets).toHaveBeenCalledWith({})
    expect(wrapper.get('[data-test="batch-test-modal"]').attributes()).toMatchObject({
      'data-show': 'true',
      'data-account-ids': '10,20',
      'data-scope': 'filtered'
    })
  })

  it('force refreshes paused and error accounts resolved from filtered targets', async () => {
    resolveBulkUpdateTargets.mockResolvedValue({
      total: 2,
      items: [
        { id: 10, platform: 'openai', type: 'oauth', status: 'error', schedulable: true },
        { id: 20, platform: 'openai', type: 'oauth', status: 'active', schedulable: false }
      ]
    })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="refresh-usage-filtered"]').trigger('click')
    await flushPromises()

    expect(resolveBulkUpdateTargets).toHaveBeenCalledTimes(1)
    expect(getUsage).not.toHaveBeenCalled()
    expect(wrapper.get('[data-test="bulk-operation-options-modal"]').attributes()).toMatchObject({
      'data-action-label': 'admin.accounts.bulkActions.refreshUsageWindow',
      'data-scope-label': 'admin.accounts.bulkActions.filteredScopeLabel',
      'data-target-count': '2'
    })

    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(2)
    expect(getUsage).toHaveBeenNthCalledWith(1, 10, 'active', { force: true })
    expect(getUsage).toHaveBeenNthCalledWith(2, 20, 'active', { force: true })
    // Resolve resource identities first, then reload each row after its one usage refresh.
    expect(getById.mock.calls).toEqual([[10], [20], [10], [20]])
    expect(getById.mock.invocationCallOrder[0]).toBeLessThan(getUsage.mock.invocationCallOrder[0])
    expect(getById.mock.invocationCallOrder[1]).toBeLessThan(getUsage.mock.invocationCallOrder[0])
    expect(getById.mock.invocationCallOrder[2]).toBeGreaterThan(getUsage.mock.invocationCallOrder[0])
    expect(getById.mock.invocationCallOrder[3]).toBeGreaterThan(getUsage.mock.invocationCallOrder[1])
    expect(wrapper.get('[data-test="account-page-top-progress"]').find('[data-test="progress-list-stub"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="table-slot"]').find('[data-test="progress-list-stub"]').exists()).toBe(false)
  })

  it('updates filtered scheduling by sending filters directly without resolving target ids', async () => {
    bulkUpdate.mockResolvedValue({ success: 25, failed: 0, success_ids: [], failed_ids: [], results: [] })
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-filter-non-default"]').trigger('click')
    await flushPromises()
    resolveBulkUpdateTargets.mockClear()
    listAccounts.mockClear()

    await wrapper.get('[data-test="account-table-actions"] [data-test="enable-scheduling-filtered"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(resolveBulkUpdateTargets).not.toHaveBeenCalled()
    expect(bulkUpdate).toHaveBeenCalledTimes(1)
    expect(bulkUpdate).toHaveBeenCalledWith({
      filters: expect.objectContaining({
        ...nonDefaultAccountFilters,
        search: 'id:99',
        timezone: expect.any(String)
      }),
      schedulable: true
    })
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkSchedulableEnabled')
    expect(listAccounts).toHaveBeenCalled()
  })

  it('updates filtered scheduling off by sending filters directly without resolving target ids', async () => {
    bulkUpdate.mockResolvedValue({ success: 25, failed: 0, success_ids: [], failed_ids: [], results: [] })
    const wrapper = mountAccountsView()

    await flushPromises()
    resolveBulkUpdateTargets.mockClear()

    await wrapper.get('[data-test="account-table-actions"] [data-test="disable-scheduling-filtered"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(resolveBulkUpdateTargets).not.toHaveBeenCalled()
    expect(bulkUpdate).toHaveBeenCalledWith({ filters: {}, schedulable: false })
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkSchedulableDisabled')
  })

  it('limits concurrent filtered usage refresh requests to the confirmed concurrency', async () => {
    resolveBulkUpdateTargets.mockResolvedValue({
      total: 3,
      items: [
        { id: 10, platform: 'openai', type: 'oauth' },
        { id: 20, platform: 'openai', type: 'oauth' },
        { id: 30, platform: 'openai', type: 'oauth' }
      ]
    })
    const usageResolvers: Array<(value: { updated_at: string }) => void> = []
    getUsage.mockImplementation(() => new Promise(resolve => {
      usageResolvers.push(resolve)
    }))
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="refresh-usage-filtered"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(2)
    expect(getUsage).toHaveBeenNthCalledWith(1, 10, 'active', { force: true })
    expect(getUsage).toHaveBeenNthCalledWith(2, 20, 'active', { force: true })

    usageResolvers[0]({ updated_at: '2026-04-30T00:00:00Z' })
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(3)
    expect(getUsage).toHaveBeenNthCalledWith(3, 30, 'active', { force: true })

    usageResolvers[1]({ updated_at: '2026-04-30T00:00:00Z' })
    usageResolvers[2]({ updated_at: '2026-04-30T00:00:00Z' })
    await flushPromises()
    await flushPromises()

    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'refresh-usage-window',
      status: 'success',
      processed: 3,
      total: 3,
      success: 3,
      failed: 0
    }])
  })

  it('preserves out-of-order usage refresh logs and counts under concurrency', async () => {
    resolveBulkUpdateTargets.mockResolvedValue({
      total: 3,
      items: [
        { id: 10, platform: 'openai', type: 'oauth' },
        { id: 20, platform: 'openai', type: 'oauth' },
        { id: 30, platform: 'openai', type: 'oauth' }
      ]
    })
    const usageControls = new Map<number, {
      resolve: (value: { updated_at: string }) => void
      reject: (reason?: unknown) => void
    }>()
    getUsage.mockImplementation((accountId: number) => new Promise<{ updated_at: string }>((resolve, reject) => {
      usageControls.set(accountId, { resolve, reject })
    }))
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountAccountsView()

    await flushPromises()
    await wrapper.get('[data-test="account-table-actions"] [data-test="refresh-usage-filtered"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="bulk-operation-options-confirm"]').trigger('click')
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(2)
    expect(getUsage).toHaveBeenNthCalledWith(1, 10, 'active', { force: true })
    expect(getUsage).toHaveBeenNthCalledWith(2, 20, 'active', { force: true })

    usageControls.get(20)?.reject({ response: { data: { error: 'upstream said no' } } })
    await flushPromises()

    expect(getUsage).toHaveBeenCalledTimes(3)
    expect(getUsage).toHaveBeenNthCalledWith(3, 30, 'active', { force: true })

    usageControls.get(10)?.resolve({ updated_at: '2026-04-30T00:00:00Z' })
    await flushPromises()
    usageControls.get(30)?.resolve({ updated_at: '2026-04-30T00:00:00Z' })
    await flushPromises()
    await flushPromises()

    const progress = wrapper.get('[data-test="account-page-top-progress"] [data-test="progress-list-stub"]')
    const items = JSON.parse(progress.attributes('data-items') || '[]')
    expect(items).toMatchObject([{
      id: 'refresh-usage-window',
      status: 'error',
      processed: 3,
      total: 3,
      success: 2,
      failed: 1,
      message: 'admin.accounts.bulkActions.partialSuccess'
    }])
    expect(items[0].logs).toEqual([
      { accountId: 20, status: 'error', message: 'upstream said no' },
      { accountId: 10, status: 'success', message: 'admin.accounts.bulkActions.logRefreshUsageWindowSuccess' },
      { accountId: 30, status: 'success', message: 'admin.accounts.bulkActions.logRefreshUsageWindowSuccess' }
    ])

    consoleError.mockRestore()
  })

  it('exports current last-used filters with timezone when exporting filtered accounts', async () => {
    const wrapper = mountAccountsView()

    await flushPromises()
    Object.assign((wrapper.vm as any).params, {
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    })

    const exportButton = wrapper.findAll('button').find(button => button.text() === 'admin.accounts.dataExport')
    expect(exportButton).toBeTruthy()
    await exportButton!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="confirm-dialog-confirm"]').trigger('click')
    await flushPromises()

    expect(exportData).toHaveBeenCalledWith({
      includeProxies: true,
      filters: expect.objectContaining({
        last_used_filter: 'range',
        last_used_start_date: '2026-04-01',
        last_used_end_date: '2026-04-30',
        timezone: expect.any(String)
      })
    })
  })

  it('passes last-used range filters to list, filtered bulk preview, filtered resolution, and export', async () => {
    const wrapper = mountAccountsView()
    const lastUsedFilters = {
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    }

    await flushPromises()
    Object.assign((wrapper.vm as any).params, lastUsedFilters)

    listAccounts.mockClear()
    await (wrapper.vm as any).reload()
    await flushPromises()
    expect(listAccounts).toHaveBeenCalledWith(
      1,
      expect.any(Number),
      expect.objectContaining({
        ...lastUsedFilters,
        timezone: expect.any(String)
      }),
      expect.any(Object)
    )

    await wrapper.get('[data-test="account-table-actions"] [data-test="edit-filtered"]').trigger('click')
    await flushPromises()
    expect(previewBulkUpdateTargets).toHaveBeenLastCalledWith(expect.objectContaining({
      ...lastUsedFilters,
      timezone: expect.any(String)
    }))

    await wrapper.get('[data-test="account-table-actions"] [data-test="test-filtered"]').trigger('click')
    await flushPromises()
    expect(resolveBulkUpdateTargets).toHaveBeenLastCalledWith(expect.objectContaining({
      ...lastUsedFilters,
      timezone: expect.any(String)
    }))

    const exportButton = wrapper.findAll('button').find(button => button.text() === 'admin.accounts.dataExport')
    expect(exportButton).toBeTruthy()
    await exportButton!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="confirm-dialog-confirm"]').trigger('click')
    await flushPromises()
    expect(exportData).toHaveBeenLastCalledWith({
      includeProxies: true,
      filters: expect.objectContaining({
        ...lastUsedFilters,
        timezone: expect.any(String)
      })
    })
  })

  it('passes group include, exclude, and exact filters to list, filtered bulk resolution, and export', async () => {
    const wrapper = mountAccountsView()
    const groupFilters = {
      group: '1,2',
      group_exclude: '5',
      group_match: 'exact'
    }

    await flushPromises()
    Object.assign((wrapper.vm as any).params, groupFilters)

    listAccounts.mockClear()
    await (wrapper.vm as any).reload()
    await flushPromises()
    expect(listAccounts).toHaveBeenCalledWith(
      1,
      expect.any(Number),
      expect.objectContaining(groupFilters),
      expect.any(Object)
    )

    await wrapper.get('[data-test="account-table-actions"] [data-test="edit-filtered"]').trigger('click')
    await flushPromises()
    expect(previewBulkUpdateTargets).toHaveBeenLastCalledWith(expect.objectContaining(groupFilters))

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

  it('reloads instead of locally patching when an update changes the current sort field', async () => {
    localStorage.setItem('account-table-sort-v4', JSON.stringify({ sorts: [{ key: 'priority', order: 'asc' }] }))
    listAccounts.mockResolvedValue({
      items: [makeAccount({ id: 10, priority: 1 })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountAccountsView()

    await flushPromises()
    listAccounts.mockClear()

    await (wrapper.vm as any).handleAccountUpdated(makeAccount({ id: 10, priority: 99 }))
    await flushPromises()

    expect(listAccounts).toHaveBeenCalled()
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
