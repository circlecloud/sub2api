import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

import AccountsView from '../AccountsView.vue'

vi.mock('@/stores/googleSettings', () => ({
  useGoogleSettingsStore: () => ({ settings: null, loadState: 'idle', catalogRevision: 0, load: vi.fn().mockResolvedValue(null) })
}))

vi.mock('@/api/admin/settings', async () => ({
  ...await vi.importActual('@/api/admin/settings'),
  getOpenAISettings: vi.fn().mockResolvedValue({  })
}))

const {
  listAccounts,
  listWithEtag,
  refreshCredentials,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  getAllProxies,
  getAllGroups,
  showError
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  refreshCredentials: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag,
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      batchDelete: vi.fn(),
      batchClearError: vi.fn(),
      refreshCredentials,
      bulkUpdate: vi.fn()
    },
    proxies: {
      getAllWithCount: getAllProxies
    },
    groups: {
      getAll: getAllGroups
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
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
      locale: ref('en')
    })
  }
})

const makeAccounts = (count: number) => Array.from({ length: count }, (_, index) => ({
  id: index + 1,
  name: `account-${index + 1}`,
  platform: 'grok',
  type: 'oauth',
  status: 'active',
  schedulable: true,
  created_at: '2026-07-23T00:00:00Z',
  updated_at: '2026-07-23T00:00:00Z'
}))

const AccountBulkActionsBarStub = {
  props: ['selectedIds'],
  emits: ['select-page', 'clear-selected', 'refresh-selected'],
  template: `
    <div>
      <span data-test="selected-count">{{ selectedIds.length }}</span>
      <button data-test="select-page" @click="$emit('select-page')">select page</button>
      <button data-test="clear" @click="$emit('clear-selected')">clear</button>
      <button data-test="refresh-token" @click="$emit('refresh-selected')">refresh token</button>
    </div>
  `
}

const AccountTableFiltersStub = {
  emits: ['change'],
  template: '<button data-test="change-filter" @click="$emit(\'change\')">change filter</button>'
}

const mountView = () => mount(AccountsView, {
  global: {
    stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      TablePageLayout: {
        template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
      },
      DataTable: {
        props: ['data'],
        template: '<div data-test="data-table"><div v-for="row in data" :key="row.id"><slot name="cell-select" :row="row" /></div></div>'
      },
      Pagination: true,
      ConfirmDialog: true,
      AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /></div>' },
      AccountTableFilters: AccountTableFiltersStub,
      AccountBulkActionsBar: AccountBulkActionsBarStub,
      AccountBulkOperationsPanel: true,
      AccountBulkOperationProgressList: true,
      AccountBulkOperationDetailsModal: true,
      AccountBulkReauthOptionsModal: true,
      AccountBulkReauthAuthorizationModal: true,
      AccountBatchTestModal: true,
      AccountBulkOperationOptionsModal: {
        props: ['show'],
        emits: ['confirm'],
        template: '<button v-if="show" data-test="confirm-refresh" @click="$emit(\'confirm\', { concurrency: 1 })">confirm</button>'
      },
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

describe('admin AccountsView selection and token refresh retries', () => {
  beforeEach(() => {
    localStorage.clear()
    listAccounts.mockReset()
    listWithEtag.mockReset()
    refreshCredentials.mockReset()
    getBatchTodayStats.mockReset()
    getUpstreamBillingProbeSettings.mockReset()
    getAllProxies.mockReset()
    getAllGroups.mockReset()
    showError.mockReset()

    listWithEtag.mockResolvedValue({
      notModified: true,
      etag: null,
      data: null
    })
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: true, interval_minutes: 30 })
    getAllProxies.mockResolvedValue([])
    getAllGroups.mockResolvedValue([])
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each([
    { name: 'keeps only failed accounts selected', failedIds: [2], error: new Error('no refresh token available'), expectedIds: [2] },
    { name: 'clears the selection after every account succeeds', failedIds: [], error: null, expectedIds: [] },
    { name: 'keeps every failed account selected even without error details', failedIds: [1, 2, 3], error: {}, expectedIds: [1, 2, 3] },
    { name: 'keeps only the known failed account when its error details are missing', failedIds: [2], error: {}, expectedIds: [2] },
  ])('$name after token refresh completion', async ({ failedIds, error, expectedIds }) => {
    listAccounts.mockResolvedValue({ items: makeAccounts(3), total: 3, page: 1, page_size: 20, pages: 1 })
    refreshCredentials.mockImplementation(async (id: number) => {
      if (failedIds.includes(id)) throw error
      return { account: makeAccounts(3)[id - 1] }
    })
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="select-page"]').trigger('click')
    await wrapper.get('[data-test="refresh-token"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-test="confirm-refresh"]').trigger('click')
    await flushPromises()

    expect(refreshCredentials.mock.calls.map(call => call[0])).toEqual([1, 2, 3])
    for (const id of [1, 2, 3]) {
      expect(refreshCredentials).toHaveBeenCalledWith(id, { timeout: 120000 })
    }
    expect(listAccounts).toHaveBeenCalledTimes(failedIds.length === 3 ? 1 : 2)
    expect(wrapper.getComponent(AccountBulkActionsBarStub).props('selectedIds')).toEqual(expectedIds)
    expect(wrapper.findAll<HTMLInputElement>('[data-test="data-table"] input').map(input => input.element.checked))
      .toEqual([1, 2, 3].map(id => expectedIds.includes(id)))
    if (failedIds.length > 0) {
      expect((wrapper.vm as any).progressItems[0]).toMatchObject({
        status: 'error',
        failed: failedIds.length,
        message: 'admin.accounts.bulkActions.partialSuccess'
      })
      refreshCredentials.mockClear()
      await wrapper.get('[data-test="refresh-token"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-test="confirm-refresh"]').trigger('click')
      await flushPromises()
      expect(refreshCredentials.mock.calls.map(call => call[0])).toEqual(expectedIds)
      expect(wrapper.getComponent(AccountBulkActionsBarStub).props('selectedIds')).toEqual(expectedIds)
    }
    wrapper.unmount()
  })

  it('selects the current page without fetching all results and clears selection when filters change', async () => {
    listAccounts.mockResolvedValue({
      items: makeAccounts(20), total: 45, page: 1, page_size: 20, pages: 3
    })
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="select-page"]').trigger('click')
    expect(wrapper.getComponent(AccountBulkActionsBarStub).props('selectedIds')).toEqual(makeAccounts(20).map(account => account.id))
    expect(listAccounts).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-test="change-filter"]').trigger('click')
    expect(wrapper.get('[data-test="selected-count"]').text()).toBe('0')
    wrapper.unmount()
  })
})
