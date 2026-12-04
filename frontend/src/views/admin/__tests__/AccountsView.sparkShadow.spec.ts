import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

import AccountsView from '../AccountsView.vue'

vi.mock('@/stores/googleSettings', () => ({
  useGoogleSettingsStore: () => ({ settings: null, loadState: 'idle', catalogRevision: 0, load: vi.fn().mockResolvedValue(null) })
}))
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import ReAuthAccountModal from '@/components/admin/account/ReAuthAccountModal.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import accountAPI from '@/api/admin/accounts'
import { apiClient } from '@/api/client'
import BulkEditAccountModal from '@/components/account/BulkEditAccountModal.vue'
import CreateAccountModal from '@/components/account/CreateAccountModal.vue'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import Pagination from '@/components/common/Pagination.vue'
import type { Account, AccountListItem } from '@/types'

// 外审 F2:AccountActionMenu emit 'create-spark-shadow',但 AccountsView 此前未监听,
// 导致按钮点击无效。本测试通过真实组件引用 emit 该事件,断言父页面接线调用 API。
const {
  listAccounts,
  getById,
  listWithEtag,
  getBatchTodayStats,
  getAllProxies,
  getAllProxiesWithCount,
  getAllGroups,
  createAccount,
  duplicateAccount,
  createSparkShadow,
  createExcelShadow,
  revertProxyFallback,
  recoverState,
  bulkUpdate,
  batchDelete,
  showSuccess,
  showError
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  getById: vi.fn(),
  listWithEtag: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getAllProxies: vi.fn(),
  getAllProxiesWithCount: vi.fn(),
  getAllGroups: vi.fn(),
  createAccount: vi.fn(),
  duplicateAccount: vi.fn(),
  createSparkShadow: vi.fn(),
  createExcelShadow: vi.fn(),
  revertProxyFallback: vi.fn(),
  recoverState: vi.fn(),
  bulkUpdate: vi.fn(),
  batchDelete: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      getById,
      listWithEtag,
      getBatchTodayStats,
      create: createAccount,
      duplicate: duplicateAccount,
      getUpstreamBillingProbeSettings: async () => ({ enabled: true, interval_minutes: 30 }),
      createSparkShadow,
      createExcelShadow,
      revertProxyFallback,
      recoverState,
      bulkUpdate,
      batchDelete,
      checkMixedChannelRisk: async () => ({ has_risk: false }),
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn()
    },
    proxies: { getAll: getAllProxies, getAllWithCount: getAllProxiesWithCount },
    groups: { getAll: getAllGroups }
  }
}))

vi.mock('@/api/admin/settings', () => ({
  getOpenAISettings: async () => ({  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showSuccess, showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token' })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key, te: () => false, locale: ref('en') })
  }
})

const resetAccountsViewMocks = () => {
  getById.mockReset()
  recoverState.mockReset().mockResolvedValue({})
  for (const fn of [listAccounts, listWithEtag, getBatchTodayStats, getAllProxies, getAllProxiesWithCount, getAllGroups, createAccount, duplicateAccount, createSparkShadow, createExcelShadow, revertProxyFallback, bulkUpdate, batchDelete, showSuccess, showError]) {
    fn.mockReset()
  }
  listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
  listWithEtag.mockResolvedValue({ notModified: true, etag: null, data: null })
  getBatchTodayStats.mockResolvedValue({ stats: {} })
  getAllProxies.mockResolvedValue([])
  getAllProxiesWithCount.mockResolvedValue([])
  getAllGroups.mockResolvedValue([])
  createAccount.mockResolvedValue({ id: 997, name: 'SIWC (Copy)' })
  duplicateAccount.mockResolvedValue({ id: 998, name: 'parent-acc (Copy)' })
  createSparkShadow.mockResolvedValue({ id: 999, name: 'parent-acc (Spark)' })
  createExcelShadow.mockResolvedValue({ id: 1000, name: 'parent-acc (Excel)', parent_account_id: 42, quota_dimension: 'global', upstream_protocol: 'excel' })
  revertProxyFallback.mockResolvedValue({ message: 'ok' })
  bulkUpdate.mockResolvedValue({ success: 2, failed: 0, results: [] })
}

const mountView = (realConfirmDialog = false) =>
  mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
        },
        DataTable: true,
        Pagination: true,
        ConfirmDialog: !realConfirmDialog,
        Teleport: true,
        AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /><slot name="afterCreate" /></div>' },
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

const excelWrappers: ReturnType<typeof mountView>[] = []
afterEach(() => {
  for (const wrapper of excelWrappers.splice(0)) wrapper.unmount()
})

const openExcelDialog = async (realConfirmDialog = false, name = 'parent-acc') => {
  const wrapper = mountView(realConfirmDialog)
  excelWrappers.push(wrapper)
  await flushPromises()
  const callsBeforeCreate = listAccounts.mock.calls.length
  const menu = wrapper.getComponent(AccountActionMenu)
  menu.vm.$emit('create-excel-shadow', { id: 42, name })
  await flushPromises()
  const dialog = wrapper.findAllComponents(ConfirmDialog)
    .find(candidate => candidate.props('title') === 'admin.accounts.createExcelShadow')!
  expect(dialog.props('show')).toBe(true)
  const submit = async () => {
    if (realConfirmDialog) await dialog.get('button[aria-busy]').trigger('click')
    else dialog.vm.$emit('confirm')
    await flushPromises()
  }
  return { menu, dialog, callsBeforeCreate, submit }
}

describe('admin AccountsView — 外审 F2:spark 影子创建接线', () => {
  beforeEach(() => {
    localStorage.clear()
    resetAccountsViewMocks()
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('updates one Excel shadow after ordinary recovery and preserves its sibling', async () => {
    const shadow = { id: 99, name: 'excel', platform: 'openai', type: 'oauth', status: 'active',
      parent_account_id: 42, upstream_protocol: 'excel', quota_dimension: 'global',
      rate_limit_reset_at: '2099-01-01T00:00:00Z' }
    const sibling = { ...shadow, id: 100, name: 'excel sibling' }
    const result = (items: unknown[]) => ({ items, total: 2, page: 1, page_size: 20, pages: 1 })
    listAccounts.mockResolvedValue(result([shadow, sibling]))
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const initialCalls = listAccounts.mock.calls.length
    recoverState.mockResolvedValue({ ...shadow, rate_limit_reset_at: null })
    wrapper.getComponent(AccountActionMenu).vm.$emit('recover-state', shadow)
    await flushPromises()
    expect(recoverState).toHaveBeenCalledWith(99)
    expect(listAccounts).toHaveBeenCalledTimes(initialCalls)
    expect(wrapper.findComponent({ name: 'DataTable' }).props('data')).toEqual(expect.arrayContaining([
      expect.objectContaining({ id: 99, rate_limit_reset_at: null }),
      expect.objectContaining({ id: 100, rate_limit_reset_at: sibling.rate_limit_reset_at }),
    ]))
  })

  it.each([42, 99])('refreshes parent and shadow server states after reauthorizing account %s', async (id) => {
    const parent = { id: 42, name: 'parent', platform: 'openai', type: 'web', status: 'error', error_message: 'expired' }
    const shadow = { ...parent, id: 99, parent_account_id: 42, upstream_protocol: 'excel' }
    const result = (items: unknown[]) => ({ items, total: 2, page: 1, page_size: 20, pages: 1 })
    listAccounts.mockResolvedValue(result([parent, shadow]))
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const refreshed = [{ ...parent, status: 'active', error_message: '' }, { ...shadow, status: 'disabled', error_message: '' }]
    listAccounts.mockResolvedValue(result(refreshed))
    const callsBefore = listAccounts.mock.calls.length
    const updated = id === parent.id ? refreshed[0] : refreshed[1]
    wrapper.getComponent(ReAuthAccountModal).vm.$emit('reauthorized', { ...updated, status: 'active' })
    await flushPromises()
    if (id === parent.id) {
      expect(recoverState).not.toHaveBeenCalled()
    } else {
      expect(recoverState).toHaveBeenCalledWith(id)
      expect(recoverState.mock.invocationCallOrder[0]).toBeLessThan(listAccounts.mock.invocationCallOrder.at(-1)!)
    }
    expect(listAccounts).toHaveBeenCalledTimes(callsBefore + 1)
    expect(wrapper.getComponent({ name: 'DataTable' }).props('data')).toEqual(refreshed)
  })

  it.each(['disabled', 'inactive'])('does not recover an originally %s account after authorization', async (status) => {
    const account = { id: 42, platform: 'openai', type: 'web', status }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    wrapper.getComponent(AccountActionMenu).vm.$emit('reauth', account)
    await flushPromises()
    wrapper.getComponent(ReAuthAccountModal).vm.$emit('reauthorized', account)
    await flushPromises()
    expect(recoverState).not.toHaveBeenCalled()
    expect(wrapper.getComponent({ name: 'DataTable' }).props('data')).toEqual([account])
  })

  it('reports recovery failure and refreshes the Excel shadow error state', async () => {
    const account = { id: 42, platform: 'openai', type: 'web', status: 'error', parent_account_id: 9, upstream_protocol: 'excel' }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    recoverState.mockRejectedValueOnce(new Error('recovery failed'))
    const callsBefore = listAccounts.mock.calls.length
    wrapper.getComponent(ReAuthAccountModal).vm.$emit('reauthorized', account)
    await flushPromises()
    expect(recoverState).toHaveBeenCalledWith(42)
    expect(showError).toHaveBeenCalled()
    expect(listAccounts).toHaveBeenCalledTimes(callsBefore + 1)
    expect(wrapper.getComponent({ name: 'DataTable' }).props('data')).toEqual([account])
  })

  it('retains the existing update event behavior for other platforms', async () => {
    const account = { id: 42, name: 'account', platform: 'anthropic', type: 'oauth', status: 'error' }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const callsBefore = listAccounts.mock.calls.length
    const updated = { ...account, status: 'active' }
    wrapper.getComponent(ReAuthAccountModal).vm.$emit('reauthorized', updated)
    await flushPromises()
    expect(listAccounts).toHaveBeenCalledTimes(callsBefore)
    expect(wrapper.getComponent({ name: 'DataTable' }).props('data')).toEqual([expect.objectContaining(updated)])
  })

  it('preserves filters and pagination when reauthorization changes filter membership', async () => {
    listAccounts.mockResolvedValue({ items: [], total: 60, page: 1, page_size: 20, pages: 3 })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const filters = wrapper.getComponent(AccountTableFilters)
    filters.vm.$emit('update:filters', { status: 'error', shadow_type: 'excel', search: 'parent' })
    filters.vm.$emit('change')
    await flushPromises()
    wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
    await flushPromises()
    const before = listAccounts.mock.calls.at(-1)!
    listAccounts.mockResolvedValue({ items: [], total: 59, page: 2, page_size: 20, pages: 3 })
    wrapper.getComponent(ReAuthAccountModal).vm.$emit('reauthorized', { id: 42, platform: 'openai', type: 'web', status: 'active' })
    await flushPromises()
    const after = listAccounts.mock.calls.at(-1)!
    expect(after.slice(0, 3)).toEqual(before.slice(0, 3))
    expect(after[0]).toBe(2)
    expect(after[2]).toMatchObject({ status: 'error', shadow_type: 'excel', search: 'parent' })
    expect(wrapper.getComponent({ name: 'DataTable' }).props('data')).toEqual([])
  })

  it('uses the confirmed Web account snapshot when the post-authorization list request fails', async () => {
    const parent = { id: 42, platform: 'openai', type: 'web', status: 'error', error_message: 'expired' }
    const shadow = { ...parent, id: 99, parent_account_id: 42, upstream_protocol: 'excel' }
    listAccounts.mockResolvedValue({ items: [parent, shadow], total: 2, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    listAccounts.mockRejectedValueOnce(new Error('list unavailable'))
    const recovered = { ...parent, status: 'active', error_message: '' }
    wrapper.getComponent(ReAuthAccountModal).vm.$emit('reauthorized', recovered)
    await flushPromises()
    expect(recoverState).not.toHaveBeenCalled()
    expect(wrapper.getComponent({ name: 'DataTable' }).props('data')).toEqual([expect.objectContaining(recovered), shadow])
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkActions.reloadFailed')
  })

  it.each(['web', 'oauth'])('Excel重新授权打开%s母账号授权页面', async (type) => {
    const parent = { id: 42, name: 'parent', platform: 'openai', type, credentials: { client_id: 'app_fnr0pYvVwwFDocDumLG3H2Bp' } }
    getById.mockResolvedValue(parent)
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    wrapper.getComponent(AccountActionMenu).vm.$emit('reauth', { id: 99, platform: 'openai', type: 'oauth', parent_account_id: 42, upstream_protocol: 'excel', quota_dimension: 'global' })
    await flushPromises()
    expect(getById).toHaveBeenCalledWith(42)
    const modal = wrapper.getComponent(ReAuthAccountModal)
    expect(modal.props('account')).toEqual(parent)
    expect(modal.props('show')).toBe(true)
  })

  it.each([99, 100])('快速点击同母Excel影子%s复用在途母账号请求', async (secondShadowId) => {
    const parent = { id: 42, platform: 'openai', type: 'web', credentials: {} }
    let resolveParent!: (value: typeof parent) => void
    getById.mockReturnValue(new Promise<typeof parent>(resolve => { resolveParent = resolve }))
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const menu = wrapper.getComponent(AccountActionMenu)
    const shadow = { id: 99, platform: 'openai', type: 'oauth', parent_account_id: 42, upstream_protocol: 'excel' }
    menu.vm.$emit('reauth', shadow)
    menu.vm.$emit('reauth', { ...shadow, id: secondShadowId })
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(1)
    resolveParent(parent)
    await flushPromises()
    const modal = wrapper.getComponent(ReAuthAccountModal)
    expect(modal.props('show')).toBe(true)
    expect(modal.props('account')).toEqual(parent)
    expect(showError).not.toHaveBeenCalled()
  })

  it.each(['resolve', 'reject'])('不同母账号快速切换后旧请求%s不覆盖最新授权页面', async (outcome) => {
    const firstParent = { id: 42, platform: 'openai', type: 'web', credentials: {} }
    const latestParent = { id: 43, platform: 'openai', type: 'oauth', credentials: {} }
    let resolveFirst!: (value: typeof firstParent) => void
    let rejectFirst!: (reason: Error) => void
    let resolveLatest!: (value: typeof latestParent) => void
    getById.mockImplementation((id: number) => id === 42
      ? new Promise<typeof firstParent>((resolve, reject) => { resolveFirst = resolve; rejectFirst = reject })
      : new Promise<typeof latestParent>(resolve => { resolveLatest = resolve }))
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const menu = wrapper.getComponent(AccountActionMenu)
    const shadow = { id: 99, platform: 'openai', type: 'oauth', parent_account_id: 42, upstream_protocol: 'excel' }
    menu.vm.$emit('reauth', shadow)
    menu.vm.$emit('reauth', { ...shadow, id: 100, parent_account_id: 43 })
    resolveLatest(latestParent)
    await flushPromises()
    expect(wrapper.getComponent(ReAuthAccountModal).props('account')).toEqual(latestParent)
    if (outcome === 'resolve') resolveFirst(firstParent)
    else rejectFirst(new Error('stale parent unavailable'))
    await flushPromises()
    const modal = wrapper.getComponent(ReAuthAccountModal)
    expect(modal.props('show')).toBe(true)
    expect(modal.props('account')).toEqual(latestParent)
    expect(showError).not.toHaveBeenCalled()
  })

  it('Excel母账号加载失败时提示错误且保持重新授权关闭', async () => {
    getById.mockRejectedValue(new Error('parent unavailable'))
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    wrapper.getComponent(AccountActionMenu).vm.$emit('reauth', { id: 99, platform: 'openai', type: 'oauth', parent_account_id: 42, upstream_protocol: 'excel' })
    await flushPromises()
    expect(wrapper.getComponent(ReAuthAccountModal).props('show')).toBe(false)
    expect(showError).toHaveBeenCalled()
  })

  it('SIWC 精简列表复制读取完整详情并保留配置进入授权创建流程', async () => {
    const account = {
      id: 42,
      name: '自定义账号 (A) / SIWC',
      notes: '复制配置备注',
      platform: 'openai',
      type: 'oauth',
      credentials: {
        oauth_flow: 'siwc',
        access_token: 'source-access-token',
        refresh_token: 'source-refresh-token',
        siwc_registration_id: 'source-registration',
        siwc_authorization_status: 'authorized'
      },
      extra: { source_only: true },
      schedulable: true,
      proxy_id: 8,
      proxy_pool_config: { count: 3, concurrency: 4 },
      concurrency: 7,
      load_factor: 0,
      priority: 0,
      rate_multiplier: 0,
      group_ids: [9, 10],
      expires_at: 1900000000,
      auto_pause_on_expired: false
    } as Account
    const listAccount = { ...account, credentials: { oauth_flow: 'siwc' } }
    delete listAccount.proxy_pool_config
    expect(listAccount).not.toHaveProperty('proxy_pool_config')
    getById.mockResolvedValue({ ...account, name: '详情中的账号名' })
    listAccounts.mockResolvedValue({ items: [listAccount], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const listCallsBefore = listAccounts.mock.calls.length

    wrapper.getComponent(AccountActionMenu).vm.$emit('duplicate', listAccount)
    await flushPromises()

    expect(getById).toHaveBeenCalledTimes(1)
    expect(getById).toHaveBeenCalledWith(account.id)
    const modal = wrapper.getComponent(CreateAccountModal)
    expect(modal.props('show')).toBe(true)
    const config = modal.props('siwcCopyConfig')
    expect(config).toEqual({
      name: '自定义账号 (A) / SIWC (common.copy)',
      notes: account.notes,
      platform: 'openai',
      type: 'oauth',
      credentials: { oauth_flow: 'siwc' },
      schedulable: false,
      proxy_id: 8,
      proxy_pool_config: { count: 3, concurrency: 4 },
      concurrency: 7,
      load_factor: 0,
      priority: 0,
      rate_multiplier: 0,
      group_ids: [9, 10],
      expires_at: 1900000000,
      auto_pause_on_expired: false
    })
    expect(config?.group_ids).not.toBe(account.group_ids)
    expect(createAccount).not.toHaveBeenCalled()
    expect(duplicateAccount).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
    expect(listAccounts).toHaveBeenCalledTimes(listCallsBefore)
  })

  it.each(['close', 'create'])('SIWC 复制后 %s 会清空复制配置，普通新增保持独立', async (action) => {
    getById.mockResolvedValue({ id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const listCallsBefore = listAccounts.mock.calls.length
    wrapper.getComponent(AccountActionMenu).vm.$emit('duplicate', {
      id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' }
    })
    await flushPromises()
    const modal = wrapper.getComponent(CreateAccountModal)
    expect(modal.props('siwcCopyConfig')?.name).toBe('SIWC source (common.copy)')

    if (action === 'close') {
      modal.vm.$emit('close')
      await flushPromises()
      expect(modal.props('show')).toBe(false)
      expect(modal.props('siwcCopyConfig')).toBeNull()
    }
    wrapper.getComponent(AccountTableActions).vm.$emit('create')
    await flushPromises()

    expect(modal.props('show')).toBe(true)
    expect(modal.props('siwcCopyConfig')).toBeNull()
    expect(createAccount).not.toHaveBeenCalled()
    expect(duplicateAccount).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(listAccounts).toHaveBeenCalledTimes(listCallsBefore)
  })

  it('SIWC 授权创建成功后清空复制配置并刷新列表一次', async () => {
    getById.mockResolvedValue({ id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    wrapper.getComponent(AccountActionMenu).vm.$emit('duplicate', {
      id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' }
    })
    await flushPromises()
    const listCallsBefore = listAccounts.mock.calls.length
    const modal = wrapper.getComponent(CreateAccountModal)
    expect(modal.props('siwcCopyConfig')?.name).toBe('SIWC source (common.copy)')

    modal.vm.$emit('created')
    await flushPromises()

    expect(modal.props('siwcCopyConfig')).toBeNull()
    expect(listAccounts).toHaveBeenCalledTimes(listCallsBefore + 1)
    expect(createAccount).not.toHaveBeenCalled()
    expect(duplicateAccount).not.toHaveBeenCalled()
    modal.vm.$emit('close')
    await flushPromises()
    expect(modal.props('show')).toBe(false)
    expect(listAccounts).toHaveBeenCalledTimes(listCallsBefore + 1)
  })

  it('SIWC 详情读取失败保持弹窗关闭并允许重新复制', async () => {
    const account = { id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } }
    getById.mockRejectedValueOnce(new Error('detail unavailable')).mockResolvedValueOnce(account)
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    try {
      await flushPromises()
      const menu = wrapper.getComponent(AccountActionMenu)
      const modal = wrapper.getComponent(CreateAccountModal)
      menu.vm.$emit('duplicate', account)
      await flushPromises()
      expect(getById).toHaveBeenCalledWith(account.id)
      expect(modal.props('show')).toBe(false)
      expect(modal.props('siwcCopyConfig')).toBeNull()
      expect(showError).toHaveBeenCalledWith('detail unavailable')
      expect(createAccount).not.toHaveBeenCalled()
      expect(duplicateAccount).not.toHaveBeenCalled()
      expect(showSuccess).not.toHaveBeenCalled()

      menu.vm.$emit('duplicate', account)
      await flushPromises()
      expect(getById).toHaveBeenCalledTimes(2)
      expect(modal.props('show')).toBe(true)
      expect(modal.props('siwcCopyConfig')?.name).toBe('SIWC source (common.copy)')
    } finally {
      consoleError.mockRestore()
    }
  })

  it.each(['id', 'flow'])('SIWC 详情的 %s 身份变化时保持复制创建关闭', async (changed) => {
    const account = { id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } }
    getById.mockResolvedValue({ ...account, id: changed === 'id' ? 99 : account.id, credentials: { oauth_flow: changed === 'flow' ? 'openai' : 'siwc' } })
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    wrapper.getComponent(AccountActionMenu).vm.$emit('duplicate', account)
    await flushPromises()

    const modal = wrapper.getComponent(CreateAccountModal)
    expect(getById).toHaveBeenCalledWith(account.id)
    expect(modal.props('show')).toBe(false)
    expect(modal.props('siwcCopyConfig')).toBeNull()
    expect(showError).toHaveBeenCalledTimes(1)
    expect(createAccount).not.toHaveBeenCalled()
    expect(duplicateAccount).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
  })

  it.each([
    ['close', 'resolve'], ['close', 'reject'],
    ['create', 'resolve'], ['create', 'reject'],
    ['duplicate', 'resolve'], ['duplicate', 'reject'],
    ['unmount', 'resolve'], ['unmount', 'reject']
  ])('SIWC 详情读取在 %s 后的迟到 %s 保持当前表单状态', async (action, outcome) => {
    const account = { id: 42, name: 'SIWC source', platform: 'openai', type: 'oauth', credentials: { oauth_flow: 'siwc' } }
    const latestAccount = { ...account, id: 43, name: 'Latest SIWC', proxy_pool_config: { count: 5, concurrency: 6 } }
    let resolveDetail!: (value: typeof account) => void
    let rejectDetail!: (reason: Error) => void
    getById.mockImplementationOnce(() => new Promise<typeof account>((resolve, reject) => {
      resolveDetail = resolve
      rejectDetail = reject
    })).mockResolvedValueOnce(latestAccount)
    const wrapper = mountView()
    excelWrappers.push(wrapper)
    await flushPromises()
    const view = wrapper.vm as unknown as { showCreate: boolean; siwcCopyConfig: unknown }
    const menu = wrapper.getComponent(AccountActionMenu)
    const modal = wrapper.getComponent(CreateAccountModal)
    menu.vm.$emit('duplicate', account)
    menu.vm.$emit('duplicate', account)
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(1)
    expect(view.showCreate).toBe(false)
    expect(view.siwcCopyConfig).toBeNull()

    if (action === 'close') modal.vm.$emit('close')
    else if (action === 'create') wrapper.getComponent(AccountTableActions).vm.$emit('create')
    else if (action === 'duplicate') menu.vm.$emit('duplicate', latestAccount)
    else wrapper.unmount()
    await flushPromises()
    const expectedShow = action === 'create' || action === 'duplicate'
    const expectedConfig = view.siwcCopyConfig
    expect(view.showCreate).toBe(expectedShow)
    if (action === 'duplicate') expect(modal.props('siwcCopyConfig')).toMatchObject({ name: 'Latest SIWC (common.copy)', proxy_pool_config: latestAccount.proxy_pool_config })
    else expect(expectedConfig).toBeNull()

    if (outcome === 'resolve') resolveDetail(account)
    else rejectDetail(new Error('stale detail unavailable'))
    await flushPromises()

    expect(view.showCreate).toBe(expectedShow)
    expect(view.siwcCopyConfig).toBe(expectedConfig)
    expect(createAccount).not.toHaveBeenCalled()
    expect(duplicateAccount).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
  })

  it.each(['anthropic', 'openai', 'gemini'])('AccountActionMenu 的 duplicate 事件复制 %s 账号并刷新列表', async (platform) => {
    const wrapper = mountView()
    await flushPromises()

    wrapper.findComponent(AccountActionMenu).vm.$emit('duplicate', { id: 42, name: 'parent-acc', platform, type: 'oauth', credentials: {} })
    await flushPromises()

    expect(duplicateAccount).toHaveBeenCalledTimes(1)
    expect(duplicateAccount).toHaveBeenCalledWith(42)
    expect(getById).not.toHaveBeenCalled()
    expect(createAccount).not.toHaveBeenCalled()
    expect(wrapper.getComponent(CreateAccountModal).props('show')).toBe(false)
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.duplicateSuccess')
    expect(listAccounts.mock.calls.length).toBeGreaterThan(1)
    wrapper.unmount()
  })

  it('同一账号复制请求未完成时忽略重复点击', async () => {
    let resolveDuplicate!: (account: { id: number; name: string }) => void
    duplicateAccount.mockImplementationOnce(() => new Promise(resolve => { resolveDuplicate = resolve }))
    const wrapper = mountView()
    await flushPromises()

    const menu = wrapper.findComponent(AccountActionMenu)
    menu.vm.$emit('duplicate', { id: 42, name: 'parent-acc' })
    menu.vm.$emit('duplicate', { id: 42, name: 'parent-acc' })
    await flushPromises()

    expect(duplicateAccount).toHaveBeenCalledTimes(1)
    resolveDuplicate({ id: 998, name: 'parent-acc (Copy)' })
    await flushPromises()
    wrapper.unmount()
  })

  it('复制失败时显示后端错误', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    duplicateAccount.mockRejectedValueOnce(new Error('duplicate failed'))
    const wrapper = mountView()
    await flushPromises()

    wrapper.findComponent(AccountActionMenu).vm.$emit('duplicate', { id: 42, name: 'parent-acc' })
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('duplicate failed')
    consoleError.mockRestore()
    wrapper.unmount()
  })

  it('AccountActionMenu 的 create-spark-shadow 事件触发 createSparkShadow API + 成功提示', async () => {
    const wrapper = mountView()
    await flushPromises()

    const menu = wrapper.findComponent(AccountActionMenu)
    expect(menu.exists()).toBe(true)

    menu.vm.$emit('create-spark-shadow', { id: 42, name: 'parent-acc' })
    await flushPromises()

    // 不再用原生 confirm,改用应用内 ConfirmDialog:先弹出,点确认才调 API
    const dialog = wrapper.findAllComponents(ConfirmDialog).find(d => d.props('show'))
    expect(dialog).toBeTruthy()
    dialog?.vm.$emit('confirm')
    await flushPromises()

    expect(createSparkShadow).toHaveBeenCalledTimes(1)
    expect(createSparkShadow).toHaveBeenCalledWith(42, { name: 'parent-acc (Spark)' })
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.createSparkShadowSuccess')
    wrapper.unmount()
  })

  it('Excel创建先确认再调用API，成功提示并刷新列表', async () => {
    const { dialog, callsBeforeCreate, submit } = await openExcelDialog()
    expect(dialog.props('message')).toContain('admin.accounts.createExcelShadowConfirm')
    expect(dialog.text()).not.toContain('admin.accounts.excelIndependentProxyHint')
    expect(dialog.text()).not.toContain('admin.accounts.openai.testMode')
    expect(createExcelShadow).not.toHaveBeenCalled()
    await submit()

    expect(createExcelShadow).toHaveBeenCalledTimes(1)
    expect(createExcelShadow).toHaveBeenCalledWith(42, { name: 'parent-acc (Excel)', proxy_id: 0 })
    expect(createSparkShadow).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.createExcelShadowSuccess')
    expect(dialog.props('show')).toBe(false)
    expect(listAccounts.mock.calls.length).toBeGreaterThan(callsBeforeCreate)
  })

  it('取消Excel创建后不调用API或刷新列表', async () => {
    const { dialog, callsBeforeCreate } = await openExcelDialog()
    dialog.vm.$emit('cancel')
    await flushPromises()
    expect(dialog.props('show')).toBe(false)
    expect(createExcelShadow).not.toHaveBeenCalled()
    expect(createSparkShadow).not.toHaveBeenCalled()
    expect(listAccounts).toHaveBeenCalledTimes(callsBeforeCreate)
  })

  it.each([
    ...[
      { status: 400, reason: 'EXCEL_SHADOW_INVALID_PARENT', message: 'shadow requires an OpenAI OAuth parent account' },
      { status: 400, reason: 'EXCEL_SHADOW_PARENT_IS_SHADOW', message: 'shadow parent must be a real account, not another shadow' },
      { status: 409, reason: 'EXCEL_SHADOW_ALREADY_EXISTS', message: 'parent account already has a shadow account' },
    ].map(error => ({ error: { ...error, code: error.status, metadata: undefined }, expected: error.message })),
    { error: { status: 409, code: 409, reason: 'EXCEL_SHADOW_ALREADY_EXISTS', message: '' }, expected: 'EXCEL_SHADOW_ALREADY_EXISTS' },
    { error: { status: 0, code: 'ERR_NETWORK', message: 'Network error. Please check your connection.' }, expected: 'Network error. Please check your connection.' },
    { error: {}, expected: 'admin.accounts.createExcelShadowFailed' },
    { error: null, expected: 'admin.accounts.createExcelShadowFailed' },
  ])('Excel创建失败展示规范化或回退错误且保留确认框：$expected', async ({ error, expected }) => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    createExcelShadow.mockRejectedValueOnce(error)
    const { dialog, callsBeforeCreate, submit } = await openExcelDialog()
    await submit()
    expect(showError).toHaveBeenCalledWith(expected)
    expect(showSuccess).not.toHaveBeenCalled()
    expect(dialog.props('show')).toBe(true)
    expect(listAccounts).toHaveBeenCalledTimes(callsBeforeCreate)
    consoleError.mockRestore()
  })

  it('用户取消确认时不调用 API', async () => {
    const wrapper = mountView()
    await flushPromises()

    wrapper.findComponent(AccountActionMenu).vm.$emit('create-spark-shadow', { id: 42, name: 'parent-acc' })
    await flushPromises()

    // 弹出 ConfirmDialog 后点取消,不应调用 API
    const dialog = wrapper.findAllComponents(ConfirmDialog).find(d => d.props('show'))
    expect(dialog).toBeTruthy()
    dialog?.vm.$emit('cancel')
    await flushPromises()

    expect(createSparkShadow).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('admin AccountsView — Excel独立代理创建', () => {
  beforeEach(() => { localStorage.clear(); resetAccountsViewMocks() })
  const proxyList = [{ id: 9, name: 'pool', protocol: 'pool' }, { id: 11, name: 'fixed', protocol: 'http' }]
  const selector = (dialog: Awaited<ReturnType<typeof openExcelDialog>>['dialog']) => dialog.getComponent({ name: 'ProxySelector' })

  it.each([null, 11, 9])('creates once using the local proxy selection %s', async proxyId => {
    getAllProxiesWithCount.mockResolvedValue(proxyList)
    getAllProxies.mockResolvedValue(proxyList)
    const { menu, dialog, submit } = await openExcelDialog(true)
    menu.vm.$emit('create-excel-shadow', { id: 42, name: 'parent-acc', proxy_id: 11, proxy_pool_config: { count: 8, concurrency: 8 } })
    await flushPromises()
    expect(selector(dialog).props('modelValue')).toBeNull()
    selector(dialog).vm.$emit('update:modelValue', proxyId)
    await flushPromises()
    if (proxyId === 9) {
      expect((dialog.get('[data-testid="excel-create-pool-count"]').element as HTMLInputElement).value).toBe('1')
      expect((dialog.get('[data-testid="excel-create-pool-concurrency"]').element as HTMLInputElement).value).toBe('0')
    }
    await submit()
    expect(createExcelShadow).toHaveBeenCalledTimes(1)
    expect(createExcelShadow).toHaveBeenCalledWith(42, { name: 'parent-acc (Excel)', proxy_id: proxyId ?? 0,
      ...(proxyId === 9 ? { proxy_pool_config: { count: 1, concurrency: 0 } } : {}) })
  })

  it('preserves failed pool drafts, clamps values, and resets drafts when reopened', async () => {
    getAllProxiesWithCount.mockResolvedValue(proxyList)
    getAllProxies.mockResolvedValue(proxyList)
    createExcelShadow.mockRejectedValueOnce(new Error('retry'))
    const { menu, dialog, submit } = await openExcelDialog(true)
    selector(dialog).vm.$emit('update:modelValue', 9)
    await flushPromises()
    await dialog.get('[data-testid="excel-create-pool-count"]').setValue(0)
    await dialog.get('[data-testid="excel-create-pool-concurrency"]').setValue(999)
    await submit()
    expect(dialog.props('show')).toBe(true)
    expect(selector(dialog).props('modelValue')).toBe(9)
    expect((dialog.get('[data-testid="excel-create-pool-count"]').element as HTMLInputElement).value).toBe('0')
    expect((dialog.get('[data-testid="excel-create-pool-concurrency"]').element as HTMLInputElement).value).toBe('256')
    await submit()
    expect(createExcelShadow).toHaveBeenNthCalledWith(2, 42, { name: 'parent-acc (Excel)', proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 256 } })
    menu.vm.$emit('create-excel-shadow', { id: 42, name: 'parent-acc', proxy_id: 11 })
    await flushPromises()
    expect(selector(dialog).props('modelValue')).toBeNull()
    selector(dialog).vm.$emit('update:modelValue', 9)
    await flushPromises()
    expect((dialog.get('[data-testid="excel-create-pool-count"]').element as HTMLInputElement).value).toBe('1')
    selector(dialog).vm.$emit('update:modelValue', 11)
    await flushPromises()
    await submit()
    expect(createExcelShadow).toHaveBeenLastCalledWith(42, { name: 'parent-acc (Excel)', proxy_id: 11 })
  })
})

describe('admin AccountsView — Excel创建并发与真实确认框', () => {
  const deferred = () => {
    let resolve!: () => void
    let reject!: (error: unknown) => void
    const promise = new Promise<void>((resolvePromise, rejectPromise) => {
      resolve = resolvePromise
      reject = rejectPromise
    })
    return { promise, resolve, reject }
  }

  beforeEach(() => {
    localStorage.clear()
    resetAccountsViewMocks()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('同一渲染周期双击确认只发一次请求，pending持续禁用且不接受重复事件', async () => {
    const request = deferred()
    createExcelShadow.mockReturnValueOnce(request.promise)
    const { dialog } = await openExcelDialog(true, 'parent-a')
    const confirm = dialog.get<HTMLButtonElement>('button[aria-busy]')

    // 两次真实点击之间不让 Vue 刷新 loading，验证父组件同步防重入。
    confirm.element.click()
    confirm.element.click()
    expect(createExcelShadow).toHaveBeenCalledTimes(1)
    await flushPromises()

    expect(dialog.props('loading')).toBe(true)
    expect(dialog.props('disabled')).toBe(true)
    // 查询本次渲染的按钮，避免持有弹窗更新前的 DOM 引用。
    const pendingConfirm = dialog.get<HTMLButtonElement>('button[aria-busy]')
    expect(pendingConfirm.element.disabled).toBe(true)
    expect(pendingConfirm.attributes('aria-busy')).toBe('true')
    pendingConfirm.element.click()
    dialog.vm.$emit('confirm')
    await flushPromises()
    expect(createExcelShadow).toHaveBeenCalledTimes(1)

    request.resolve()
    await flushPromises()
    expect(dialog.props('show')).toBe(false)
    expect(dialog.props('loading')).toBe(false)
    expect(showSuccess).toHaveBeenCalledTimes(1)
    expect(showError).not.toHaveBeenCalled()
  })

  it('失败后释放loading并保留目标，允许重试且重试期间仍防重复', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const first = deferred()
    const retry = deferred()
    createExcelShadow.mockReturnValueOnce(first.promise).mockReturnValueOnce(retry.promise)
    const { dialog, submit } = await openExcelDialog(true, 'parent-a')
    await submit()
    expect(dialog.props('loading')).toBe(true)

    first.reject({ status: 409, message: 'parent already has a shadow' })
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('parent already has a shadow')
    expect(dialog.props('show')).toBe(true)
    expect(dialog.props('loading')).toBe(false)
    expect(dialog.props('disabled')).toBe(false)
    expect(dialog.find('button[aria-label="Close modal"]').exists()).toBe(true)
    const retryConfirm = dialog.get<HTMLButtonElement>('button[aria-busy]')
    expect(retryConfirm.element.disabled).toBe(false)
    expect(retryConfirm.attributes('aria-busy')).toBe('false')
    expect(dialog.get<HTMLButtonElement>('.modal-footer button').element.disabled).toBe(false)

    retryConfirm.element.click()
    retryConfirm.element.click()
    await flushPromises()
    expect(createExcelShadow).toHaveBeenCalledTimes(2)
    expect(createExcelShadow).toHaveBeenNthCalledWith(2, 42, { name: 'parent-a (Excel)', proxy_id: 0 })
    expect(dialog.props('loading')).toBe(true)
    retry.resolve()
    await flushPromises()
    expect(dialog.props('show')).toBe(false)
    expect(dialog.props('loading')).toBe(false)
    expect(showSuccess).toHaveBeenCalledTimes(1)
  })

  it.each(['cancel', 'escape', 'overlay', 'cancel-event'])(
    'pending沿用ConfirmDialog关闭锁定约定：%s', async (action) => {
      const request = deferred()
      createExcelShadow.mockReturnValueOnce(request.promise)
      const { dialog, submit } = await openExcelDialog(true, 'parent-a')
      await submit()
      expect(dialog.get<HTMLButtonElement>('.modal-footer button').element.disabled).toBe(true)
      expect(dialog.find('button[aria-label="Close modal"]').exists()).toBe(false)

      if (action === 'cancel') {
        dialog.get<HTMLButtonElement>('.modal-footer button').element.click()
      } else if (action === 'escape') {
        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      } else if (action === 'overlay') {
        await dialog.get('.modal-overlay').trigger('click')
      } else {
        // 即使绕过子组件直接发事件，父级也保持同一关闭约定。
        dialog.vm.$emit('cancel')
      }
      await flushPromises()
      expect(dialog.props('show')).toBe(true)
      expect(dialog.props('loading')).toBe(true)
      expect(createExcelShadow).toHaveBeenCalledTimes(1)
      request.resolve()
      await flushPromises()
      expect(dialog.props('show')).toBe(false)
    },
  )

  it('A请求未完成时切换、取消再打开B，A成功不清理B的目标或弹窗', async () => {
    const requestA = deferred()
    createExcelShadow.mockReturnValueOnce(requestA.promise)
    const { menu, dialog, submit } = await openExcelDialog(true, 'parent-a')
    await submit()

    menu.vm.$emit('create-excel-shadow', { id: 43, name: 'parent-b' })
    await flushPromises()
    expect(dialog.props('loading')).toBe(false)
    await dialog.get('.modal-footer button').trigger('click')
    expect(dialog.props('show')).toBe(false)
    menu.vm.$emit('create-excel-shadow', { id: 43, name: 'parent-b' })
    await flushPromises()

    requestA.resolve()
    await flushPromises()
    expect(dialog.props('show')).toBe(true)
    expect(dialog.props('loading')).toBe(false)
    await submit()
    expect(createExcelShadow).toHaveBeenNthCalledWith(2, 43, { name: 'parent-b (Excel)', proxy_id: 0 })
    expect(dialog.props('show')).toBe(false)
  })

  it.each(['success', 'failure'])('A异步%s不释放B的pending或关闭B弹窗', async (outcome) => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const requestA = deferred()
    const requestB = deferred()
    createExcelShadow.mockReturnValueOnce(requestA.promise).mockReturnValueOnce(requestB.promise)
    const { menu, dialog, submit } = await openExcelDialog(true, 'parent-a')
    await submit()
    menu.vm.$emit('create-excel-shadow', { id: 43, name: 'parent-b' })
    await flushPromises()
    await submit()
    expect(createExcelShadow).toHaveBeenCalledTimes(2)

    if (outcome === 'success') requestA.resolve()
    else requestA.reject(new Error('A failed'))
    await flushPromises()
    expect(dialog.props('show')).toBe(true)
    expect(dialog.props('loading')).toBe(true)
    expect(dialog.get<HTMLButtonElement>('button[aria-busy]').element.disabled).toBe(true)
    dialog.vm.$emit('confirm')
    await flushPromises()
    expect(createExcelShadow).toHaveBeenCalledTimes(2)

    requestB.resolve()
    await flushPromises()
    expect(dialog.props('show')).toBe(false)
    expect(dialog.props('loading')).toBe(false)
  })

  it('同账号的新弹窗会话复用pending锁，旧请求完成不关闭新会话', async () => {
    const request = deferred()
    createExcelShadow.mockReturnValueOnce(request.promise)
    const { menu, dialog, submit } = await openExcelDialog(true, 'parent-a')
    await submit()
    menu.vm.$emit('create-excel-shadow', { id: 43, name: 'parent-b' })
    await flushPromises()
    await dialog.get('.modal-footer button').trigger('click')
    menu.vm.$emit('create-excel-shadow', { id: 42, name: 'parent-a' })
    await flushPromises()
    expect(dialog.props('loading')).toBe(true)
    dialog.vm.$emit('confirm')
    expect(createExcelShadow).toHaveBeenCalledTimes(1)

    request.resolve()
    await flushPromises()
    expect(dialog.props('show')).toBe(true)
    expect(dialog.props('loading')).toBe(false)
    await dialog.get('.modal-footer button').trigger('click')
    expect(dialog.props('show')).toBe(false)
  })
})

describe('admin accounts API — 影子协议契约', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('createExcelShadow通过默认导出复用shadow端点并固定Excel类型', async () => {
    const shadow = { id: 1000, parent_account_id: 42, quota_dimension: 'global', upstream_protocol: 'excel' }
    const post = vi.spyOn(apiClient, 'post').mockResolvedValueOnce({ data: shadow })
    const result = await accountAPI.createExcelShadow(42, { name: 'parent (Excel)', group_ids: [3], shadow_type: 'spark' })
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/admin/accounts/42/shadow', { name: 'parent (Excel)', group_ids: [3], shadow_type: 'excel' })
    expect(result).toBe(shadow)
  })

  it('createSparkShadow保留省略shadow_type的原有载荷', async () => {
    const shadow = { id: 999, parent_account_id: 42, quota_dimension: 'spark', upstream_protocol: 'default' }
    const post = vi.spyOn(apiClient, 'post').mockResolvedValueOnce({ data: shadow })
    const result = await accountAPI.createSparkShadow(42, { name: 'parent (Spark)' })
    expect(post).toHaveBeenCalledWith('/admin/accounts/42/shadow', { name: 'parent (Spark)' })
    expect(result).toBe(shadow)
  })
})

// 账号行展示
const mountViewWithRow = (realBulkEdit = false) =>
  mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
        },
        // 使用能透传 row 数据的自定义 DataTable stub，以便渲染 cell 插槽
        DataTable: {
          name: 'DataTableStub',
          props: ['data', 'columns', 'loading'],
          template: `<div>
            <div data-testid="select-page"><slot name="header-select" /></div>
            <div v-for="(row, idx) in (data || [])" :key="idx" :data-account-id="row.id">
              <slot name="cell-select" :row="row" />
              <slot name="cell-name" :row="row" :value="row.name" />
              <slot name="cell-platform_type" :row="row" />
              <slot name="cell-proxy" :row="row" :value="row.proxy" />
            </div>
          </div>`
        },
        Pagination: true,
        ConfirmDialog: true,
        AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /><slot name="afterCreate" /></div>' },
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
        BulkEditAccountModal: !realBulkEdit,
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ProxySelector: true,
        GroupSelector: true,
        Select: true,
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

describe('admin AccountsView — shadow filters and selected creation', () => {
  beforeEach(() => { localStorage.clear(); resetAccountsViewMocks() })

  it('resets pagination when switching Excel to Spark and omits the category after reset', async () => {
    vi.useFakeTimers()
    listAccounts.mockResolvedValue({ items: [], total: 60, page: 1, page_size: 20, pages: 3 })
    const wrapper = mountViewWithRow()
    try {
      await flushPromises()
      const filters = wrapper.getComponent(AccountTableFilters)
      filters.vm.$emit('update:filters', { shadow_type: 'excel' })
      filters.vm.$emit('change')
      await vi.advanceTimersByTimeAsync(500)
      await flushPromises()
      expect(listAccounts).toHaveBeenLastCalledWith(1, expect.any(Number), expect.objectContaining({ shadow_type: 'excel' }), expect.anything())
      wrapper.getComponent(Pagination).vm.$emit('update:page', 3)
      await flushPromises()
      expect(listAccounts).toHaveBeenLastCalledWith(3, expect.any(Number), expect.objectContaining({ shadow_type: 'excel' }), expect.anything())
      filters.vm.$emit('update:filters', { shadow_type: 'spark' })
      filters.vm.$emit('change')
      await vi.advanceTimersByTimeAsync(500)
      await flushPromises()
      expect(listAccounts).toHaveBeenLastCalledWith(1, expect.any(Number), expect.objectContaining({ shadow_type: 'spark' }), expect.anything())
      await wrapper.get('[data-test="account-filter-reset"]').trigger('click')
      await flushPromises()
      expect(listAccounts.mock.calls.at(-1)?.[0]).toBe(1)
      expect(listAccounts.mock.calls.at(-1)?.[2]).not.toHaveProperty('shadow_type')
    } finally { wrapper.unmount(); vi.useRealTimers() }
  })

  it.each([null, 11, 9])('uses the shared Excel proxy confirmation for selected accounts: %s', async proxyId => {
    const proxies = [{ id: 9, name: 'pool', protocol: 'pool' }, { id: 11, name: 'fixed', protocol: 'http' }]
    getAllProxies.mockResolvedValue(proxies)
    getAllProxiesWithCount.mockResolvedValue(proxies)
    listAccounts.mockResolvedValue({ items: [{ id: 42, name: 'parent', platform: 'openai', type: 'oauth', parent_account_id: null, credentials: {} }], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView(true)
    try {
      await flushPromises()
      const bar = wrapper.getComponent(AccountBulkActionsBar)
      bar.vm.$emit('select-page')
      bar.vm.$emit('create-excel-shadow')
      await flushPromises()
      const dialog = wrapper.findAllComponents(ConfirmDialog).find(component => component.props('title') === 'admin.accounts.createExcelShadow')!
      dialog.getComponent({ name: 'ProxySelector' }).vm.$emit('update:modelValue', proxyId)
      await flushPromises()
      if (proxyId === 9) {
        await dialog.get('[data-testid="excel-create-pool-count"]').setValue(0)
        await dialog.get('[data-testid="excel-create-pool-concurrency"]').setValue(999)
      }
      const before = listAccounts.mock.calls.length
      dialog.vm.$emit('confirm')
      dialog.vm.$emit('confirm')
      bar.vm.$emit('create-spark-shadow')
      await flushPromises()
      expect(createExcelShadow).toHaveBeenCalledTimes(1)
      expect(createExcelShadow).toHaveBeenCalledWith(42, { name: 'parent (Excel)', proxy_id: proxyId ?? 0, ...(proxyId === 9 ? { proxy_pool_config: { count: 0, concurrency: 256 } } : {}) })
      expect(createSparkShadow).not.toHaveBeenCalled()
      expect(listAccounts.mock.calls.length).toBe(before + 1)
    } finally { wrapper.unmount() }
  })

  it.each(['spark', 'excel'] as const)('freezes cross-page selection and refreshes once after selected %s creation', async kind => {
    const parent = { id: 1, name: 'parent', platform: 'openai', type: 'oauth', parent_account_id: null, credentials: {} }
    const web = { ...parent, id: 2, name: 'web', type: 'web' }
    listAccounts.mockResolvedValue({ items: [parent], total: 2, page: 1, page_size: 1, pages: 2 })
    const wrapper = mountViewWithRow()
    try {
      await flushPromises()
      const bar = wrapper.getComponent(AccountBulkActionsBar)
      bar.vm.$emit('select-page')
      listAccounts.mockResolvedValue({ items: [web], total: 2, page: 2, page_size: 1, pages: 2 })
      wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
      await flushPromises()
      bar.vm.$emit('select-page')
      bar.vm.$emit('select-page')
      bar.vm.$emit(`create-${kind}-shadow`)
      await flushPromises()
      expect(bar.props('disabled')).toBe(true)
      const dialog = wrapper.findAllComponents(ConfirmDialog).find(component => component.props('title') === `admin.accounts.create${kind === 'spark' ? 'Spark' : 'Excel'}Shadow`)!
      expect(dialog.props('show')).toBe(true)
      expect(dialog.props('message')).toBe('admin.accounts.bulkShadow.confirm')
      expect(createSparkShadow).not.toHaveBeenCalled()
      expect(createExcelShadow).not.toHaveBeenCalled()
      bar.vm.$emit('clear-selected')
      const before = listAccounts.mock.calls.length
      dialog.vm.$emit('confirm')
      dialog.vm.$emit('confirm')
      await flushPromises()
      if (kind === 'spark') {
        expect(createSparkShadow).toHaveBeenCalledTimes(1)
        expect(createSparkShadow).toHaveBeenCalledWith(1, { name: 'parent (Spark)' })
      } else {
        expect(createExcelShadow).toHaveBeenCalledTimes(2)
        expect(createExcelShadow).toHaveBeenCalledWith(1, { name: 'parent (Excel)', proxy_id: 0 })
        expect(createExcelShadow).toHaveBeenCalledWith(2, { name: 'web (Excel)', proxy_id: 0 })
      }
      expect(listAccounts.mock.calls.length).toBe(before + 1)
      expect(dialog.props('show')).toBe(false)
    } finally { wrapper.unmount() }
  })
})

describe('admin AccountsView — 选择元数据与真实批量编辑集成', () => {
  beforeEach(() => {
    localStorage.clear()
    resetAccountsViewMocks()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  const parent = { id: 1, name: 'parent', platform: 'openai', type: 'oauth', parent_account_id: null } satisfies Partial<AccountListItem>
  const excel = { id: 2, name: 'parent (Excel)', platform: 'openai', type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global' } satisfies Partial<AccountListItem>

  it.each(['row', 'page', 'failed-current-page', 'failed-cross-page'])(
    '真实选择Excel混选保留身份并限制批量提交：%s', async (selection) => {
      const crossPage = selection === 'failed-cross-page'
      listAccounts.mockResolvedValue({ items: crossPage ? [excel] : [parent, excel], total: 2, page: 1, page_size: crossPage ? 1 : 20, pages: crossPage ? 2 : 1 })
      const wrapper = mountViewWithRow(true)
      await flushPromises()

      if (selection === 'page') {
        await wrapper.get('[data-testid="select-page"] input').setValue(true)
      } else {
        await wrapper.get('[data-account-id="2"] input[type="checkbox"]').setValue(true)
        if (crossPage) {
          listAccounts.mockResolvedValue({ items: [parent], total: 2, page: 2, page_size: 1, pages: 2 })
          wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
          await flushPromises()
        }
        await wrapper.get('[data-account-id="1"] input[type="checkbox"]').setValue(true)
      }

      const actions = wrapper.getComponent(AccountBulkActionsBar)
      if (selection.startsWith('failed-')) {
        vi.stubGlobal('confirm', vi.fn(() => true))
        const reloadResult = { items: crossPage ? [parent] : [parent, excel], total: 2, page: crossPage ? 2 : 1, page_size: crossPage ? 1 : 20, pages: crossPage ? 2 : 1 }
        let finishReload!: (value: typeof reloadResult) => void
        listAccounts.mockImplementationOnce(() => new Promise<typeof reloadResult>(resolve => { finishReload = resolve }))
        batchDelete.mockResolvedValueOnce({ success: 0, failed: 2, failed_ids: [1, 2] })
        actions.vm.$emit('delete')
        await flushPromises()
        expect(batchDelete).toHaveBeenCalledWith(expect.arrayContaining([1, 2]))
        expect(wrapper.getComponent(BulkEditAccountModal).props('selectedAccounts')).toEqual(expect.arrayContaining([
          expect.objectContaining({ id: 2, parent_account_id: 1, upstream_protocol: 'excel' }),
        ]))
        finishReload(reloadResult)
        await flushPromises()
      }

      actions.vm.$emit('edit-selected')
      await flushPromises()
      const modal = wrapper.getComponent(BulkEditAccountModal)
      expect(modal.props('show')).toBe(true)
      expect(modal.props('selectedAccounts')).toEqual(expect.arrayContaining([
        expect.objectContaining({ id: 2, parent_account_id: 1, upstream_protocol: 'excel' }),
        expect.objectContaining({ id: 1, parent_account_id: null }),
      ]))
      expect(modal.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(false)
      for (const [field, value] of [['concurrency', 5], ['load-factor', 3], ['rate-multiplier', 0]] as const) {
        expect(modal.get(`#bulk-edit-${field}-enabled`).element.matches(':disabled')).toBe(false)
        await modal.get(`#bulk-edit-${field}-enabled`).setValue(true)
        await modal.get(`#bulk-edit-${field}`).setValue(value)
      }
      expect(modal.get('[data-testid="bulk-shadow-extra-settings"]').element.matches(':disabled')).toBe(true)
      expect(modal.get('[data-testid="bulk-shadow-credential-settings"]').element.matches(':disabled')).toBe(true)
      expect(modal.get('#bulk-edit-groups-enabled').element.matches(':disabled')).toBe(false)
      expect(modal.get('#bulk-edit-status-enabled').element.matches(':disabled')).toBe(false)
      expect(modal.get('#bulk-edit-priority-enabled').element.matches(':disabled')).toBe(false)
      await modal.get('#bulk-edit-priority-enabled').setValue(true)
      await modal.get('#bulk-edit-priority').setValue(7)
      await modal.get('#bulk-edit-groups-enabled').setValue(true)
      await modal.get('#bulk-edit-status-enabled').setValue(true)
      await modal.get('form').trigger('submit')
      await flushPromises()
      expect(bulkUpdate).toHaveBeenCalledTimes(1)
      expect(bulkUpdate).toHaveBeenCalledWith(expect.arrayContaining([1, 2]), { group_ids: [], status: 'active', priority: 7, concurrency: 5, load_factor: 3, rate_multiplier: 0 })
      wrapper.unmount()
    },
  )

  it('真实页面选择Spark缺省协议保留四项资源编辑但禁用凭据代理继承项', async () => {
    listAccounts.mockResolvedValue({ items: [parent, { ...excel, name: 'parent (Spark)', quota_dimension: 'spark', upstream_protocol: undefined }], total: 2, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountViewWithRow(true)
    await flushPromises()
    wrapper.getComponent(AccountBulkActionsBar).vm.$emit('select-page')
    await flushPromises()
    wrapper.getComponent(AccountBulkActionsBar).vm.$emit('edit-selected')
    await flushPromises()
    const modal = wrapper.getComponent(BulkEditAccountModal)
    expect(modal.props('selectedAccounts')).toEqual(expect.arrayContaining([expect.objectContaining({ id: 2, parent_account_id: 1, upstream_protocol: undefined })]))
    expect(modal.get('#bulk-edit-proxy-enabled').element.matches(':disabled')).toBe(true)
    expect(modal.get('[data-testid="bulk-shadow-extra-settings"]').element.matches(':disabled')).toBe(true)
    expect(modal.get('[data-testid="bulk-shadow-credential-settings"]').element.matches(':disabled')).toBe(true)
    for (const field of ['concurrency', 'load-factor', 'priority', 'rate-multiplier']) {
      expect(modal.get(`#bulk-edit-${field}-enabled`).element.matches(':disabled')).toBe(false)
    }
    await modal.get('#bulk-edit-concurrency-enabled').setValue(true)
    await modal.get('#bulk-edit-concurrency').setValue(5)
    await modal.get('form').trigger('submit')
    await flushPromises()
    expect(bulkUpdate).toHaveBeenCalledWith([1, 2], { concurrency: 5 })
    wrapper.unmount()
  })
})

describe('admin AccountsView — 账号行展示', () => {
  beforeEach(() => {
    localStorage.clear()
    resetAccountsViewMocks()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it.each(['web', 'oauth'] as const)('%s 列表行传递真实套餐、隐私及父账号回退值', async (type) => {
    const items = [
      { id: 201, name: 'direct', platform: 'openai', type, credentials: { plan_type: 'free', chatgpt_plan_type: 'team' }, extra: { privacy_mode: 'training_off' }, parent_plan_type: 'plus', parent_privacy_mode: 'training_set_failed' },
      { id: 202, name: 'legacy', platform: 'openai', type, credentials: { chatgpt_plan_type: 'free' }, extra: { privacy_mode: 'training_off' } },
      { id: 203, name: 'inherited', platform: 'openai', type, parent_plan_type: 'free', parent_privacy_mode: 'training_off' },
      { id: 204, name: 'missing', platform: 'openai', type },
      { id: 205, name: 'unknown', platform: 'openai', type, extra: { privacy_mode: 'unknown' } }
    ]
    listAccounts.mockResolvedValue({ items, total: items.length, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountViewWithRow()
    try {
      await flushPromises()
      for (const id of [201, 202, 203]) {
        const badge = wrapper.get(`[data-account-id="${id}"]`).getComponent(PlatformTypeBadge)
        expect(badge.props()).toMatchObject({ type, planType: 'free', privacyMode: 'training_off' })
      }
      const missing = wrapper.get('[data-account-id="204"]').getComponent(PlatformTypeBadge)
      expect(missing.props('planType')).toBeUndefined()
      expect(missing.props('privacyMode')).toBeUndefined()
      const unknown = wrapper.get('[data-account-id="205"]').getComponent(PlatformTypeBadge)
      expect(unknown.props('planType')).toBeUndefined()
      expect(unknown.props('privacyMode')).toBe('unknown')
    } finally {
      wrapper.unmount()
    }
  })

  it('影子行 email 单元格显示 parent_email，PlatformTypeBadge 接收 parent_plan_type/parent_privacy_mode', async () => {
    const shadowAccount = {
      id: 100,
      name: '影子账号',
      platform: 'openai',
      type: 'oauth',
      parent_account_id: 1,
      parent_email: 'parent@example.com',
      parent_plan_type: 'plus',
      parent_privacy_mode: 'false',
      parent_subscription_expires_at: '2027-01-01T00:00:00Z',
      parent_chatgpt_account_id: 'chatgpt-abc123',
    }

    listAccounts.mockResolvedValue({ items: [shadowAccount], total: 1, page: 1, page_size: 20, pages: 1 })

    const wrapper = mountViewWithRow()
    await flushPromises()

    // 1. email 单元格通过 OR 兜底渲染 parent_email
    expect(wrapper.text()).toContain('parent@example.com')

    // 2. PlatformTypeBadge 收到 parent_plan_type 和 parent_privacy_mode
    const badge = wrapper.findComponent(PlatformTypeBadge)
    expect(badge.exists()).toBe(true)
    expect(badge.props('planType')).toBe('plus')
    expect(badge.props('privacyMode')).toBe('false')
    expect(badge.props('subscriptionExpiresAt')).toBe('2027-01-01T00:00:00Z')

    wrapper.unmount()
  })

  it('Excel影子展示协议徽标与母账号信息并保留父账号信息回退', async () => {
    listAccounts.mockResolvedValue({
      items: [{
        id: 1000, name: 'parent (Excel)', platform: 'openai', type: 'oauth',
        parent_account_id: 42, quota_dimension: 'global', upstream_protocol: 'excel',
        parent_email: 'parent@example.com', parent_plan_type: 'plus', parent_privacy_mode: 'false',
        parent_subscription_expires_at: '2027-01-01T00:00:00Z',
      }],
      total: 1, page: 1, page_size: 20, pages: 1,
    })
    const wrapper = mountViewWithRow()
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.parentAccount: #42')
    expect(wrapper.text()).not.toContain('admin.accounts.shadowInheritedSettings')
    expect(wrapper.text()).toContain('parent@example.com')
    const badge = wrapper.findComponent(PlatformTypeBadge)
    expect(badge.props('upstreamProtocol')).toBe('excel')
    expect(badge.props('planType')).toBe('plus')
    expect(badge.props('privacyMode')).toBe('false')
    expect(badge.props('subscriptionExpiresAt')).toBe('2027-01-01T00:00:00Z')
    expect(badge.attributes('upstream_protocol')).toBeUndefined()
    wrapper.unmount()
  })

  it.each([undefined, 'default'] as const)('Spark和普通账号在协议为%s时不传递Excel协议也不展示资源继承说明', async (upstream_protocol) => {
    listAccounts.mockResolvedValue({
      items: [
        { id: 1, name: 'parent', platform: 'openai', type: 'oauth', quota_dimension: 'global', upstream_protocol },
        { id: 2, name: 'parent (Spark)', platform: 'openai', type: 'oauth', parent_account_id: 1, quota_dimension: 'spark', upstream_protocol },
      ],
      total: 2, page: 1, page_size: 20, pages: 1,
    })
    const wrapper = mountViewWithRow()
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.accounts.excelShadow')
    expect(wrapper.text()).not.toContain('admin.accounts.shadowInheritedSettings')
    expect(
      wrapper.findAllComponents(PlatformTypeBadge).map((badge) => badge.props('upstreamProtocol'))
    ).not.toContain('excel')
    expect(wrapper.text()).toContain('admin.accounts.parentAccount: #1')
    wrapper.unmount()
  })

  it('仅将具有安全 base_url 的 API Key 账号名称链接到站点主页', async () => {
    listAccounts.mockResolvedValue({
      items: [
        { id: 101, name: 'relay-account', platform: 'openai', type: 'apikey', credentials: { base_url: 'https://relay.example.com/api/v1/' } },
        { id: 102, name: 'oauth-account', platform: 'openai', type: 'oauth', credentials: { base_url: 'https://oauth.example.com/v1' } },
        { id: 103, name: 'invalid-url', platform: 'openai', type: 'apikey', credentials: { base_url: 'javascript:alert(1)' } },
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountViewWithRow()
    await flushPromises()

    const links = wrapper.findAll('a')
    expect(links).toHaveLength(1)
    const [link] = links
    expect(link.text()).toBe('relay-account')
    expect(link.attributes()).toMatchObject({
      href: 'https://relay.example.com',
      target: '_blank',
      rel: 'noopener noreferrer',
    })
    expect(link.classes()).toEqual(expect.arrayContaining([
      'border-dotted',
      'text-gray-900',
      'dark:text-white',
    ]))
    expect(link.classes()).not.toContain('text-primary-600')
    const tooltip = wrapper.findComponent(HelpTooltip)
    expect(tooltip.props('content')).toBe('https://relay.example.com')
    expect(tooltip.props('widthClass')).toBe('w-max max-w-sm break-all')
    expect(tooltip.classes()).toEqual(expect.arrayContaining(['inline-flex', 'items-center', 'align-middle', '-ml-1']))
    expect(wrapper.text()).toContain('oauth-account')
    expect(wrapper.text()).toContain('invalid-url')

    wrapper.unmount()
  })

  it('代理列展示当前代理与回退状态，并可恢复原代理', async () => {
    localStorage.setItem('account-hidden-columns', '[]')
    localStorage.setItem('account-hidden-columns-version', 'scheduler-score-hidden-by-default')
    const accountWithFallback = {
      id: 101,
      name: '回退账号',
      platform: 'openai',
      type: 'oauth',
      proxy: {
        id: 9,
        name: 'Pool Fallback',
        protocol: 'pool',
        country_code: 'US',
        status: 'active'
      },
      proxy_fallback_origin_id: 7,
      proxy_fallback_origin_name: 'Primary Pool'
    }
    listAccounts.mockResolvedValue({ items: [accountWithFallback], total: 1, page: 1, page_size: 20, pages: 1 })

    const wrapper = mountViewWithRow()
    await flushPromises()

    const dataTable = wrapper.findComponent({ name: 'DataTableStub' })
    expect(dataTable.props('columns')).toEqual(expect.arrayContaining([
      expect.objectContaining({ key: 'proxy' })
    ]))
    expect(getAllProxiesWithCount).toHaveBeenCalledTimes(1)
    expect(getAllProxies).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Pool Fallback')
    expect(wrapper.text()).toContain('(US)')
    expect(wrapper.text()).toContain('admin.accounts.fallbackActive')

    const revertButton = wrapper.findAll('button').find(button => button.text() === 'admin.accounts.revertProxy')
    expect(revertButton).toBeDefined()
    const listCallCount = listAccounts.mock.calls.length
    await revertButton!.trigger('click')
    await flushPromises()

    expect(revertProxyFallback).toHaveBeenCalledTimes(1)
    expect(revertProxyFallback).toHaveBeenCalledWith(101)
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.revertProxySuccess')
    expect(listAccounts.mock.calls.length).toBeGreaterThan(listCallCount)
    wrapper.unmount()
  })

  it('prefers persisted Grok JWT tier over lagging billing/quota snapshots', async () => {
    const grokAccounts = [
      {
        id: 201,
        name: 'oauth-tier',
        platform: 'grok',
        type: 'oauth',
        credentials: { subscription_tier: 'FREE', plan_type: 'legacy' },
        extra: {
          grok_billing_snapshot: { plan: 'SuperGrok' },
          subscription_tier: 'BASIC',
        },
      },
      {
        id: 202,
        name: 'billing-tier',
        platform: 'grok',
        type: 'oauth',
        credentials: {},
        extra: {
          grok_billing_snapshot: { plan: 'SuperGrok Heavy' },
          subscription_tier: 'BASIC',
        },
      },
      {
        id: 203,
        name: 'quota-tier',
        platform: 'grok',
        type: 'oauth',
        credentials: { subscription_tier: 'FREE' },
        extra: {
          grok_quota_snapshot: { subscription_tier: 'SuperGrok' },
          subscription_tier: 'BASIC',
        },
      },
      {
        id: 204,
        name: 'extra-tier',
        platform: 'grok',
        type: 'oauth',
        credentials: { plan_type: 'SuperGrok' },
        extra: { subscription_tier: 'BASIC' },
      },
      {
        id: 205,
        name: 'legacy-tier',
        platform: 'grok',
        type: 'oauth',
        credentials: { plan_type: 'SuperGrok' },
      },
      {
        id: 206,
        name: 'supergrokpro-responses-quota',
        platform: 'grok',
        type: 'oauth',
        credentials: { subscription_tier: 'SuperGrokPro' },
        extra: {
          grok_billing_snapshot: { plan: 'SuperGrok' },
          grok_usage_snapshot: {
            model: 'grok-4.5',
            last_headers_seen_at: new Date().toISOString(),
            requests: { limit: 8300 },
            tokens: { limit: 53_000_000 },
          },
          grok_quota_snapshot: {
            model: 'grok-4.6',
            last_headers_seen_at: new Date().toISOString(),
            requests: { limit: 8300 },
            tokens: { limit: 53_000_000 },
          },
        },
      },
      {
        id: 207,
        name: 'supergrokpro-other-model-quota',
        platform: 'grok',
        type: 'oauth',
        credentials: { subscription_tier: 'SuperGrokPro' },
        extra: {
          grok_billing_snapshot: { plan: 'SuperGrok' },
          grok_usage_snapshot: {
            model: 'grok-4.6',
            last_headers_seen_at: new Date().toISOString(),
            requests: { limit: 8300 },
            tokens: { limit: 53_000_000 },
          },
        },
      },
      {
        id: 208,
        name: 'usage-over-legacy-quota',
        platform: 'grok',
        type: 'oauth',
        credentials: {},
        extra: {
          grok_usage_snapshot: { subscription_tier: 'SuperGrok' },
          grok_quota_snapshot: { subscription_tier: 'Free' },
        },
      },
      {
        id: 209,
        name: 'legacy-quota-alias',
        platform: 'grok',
        type: 'oauth',
        credentials: {},
        extra: { grok_quota_snapshot: { subscription_tier: 'SuperGrok' } },
      },
    ]

    listAccounts.mockResolvedValue({
      items: grokAccounts,
      total: grokAccounts.length,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountViewWithRow()
    await flushPromises()

    const badges = wrapper.findAllComponents(PlatformTypeBadge)
    expect(badges.map((badge) => badge.props('planType'))).toEqual([
      'FREE',
      'SuperGrok Heavy',
      'FREE',
      'BASIC',
      'SuperGrok',
      'SuperGrok Heavy',
      'SuperGrok',
      'SuperGrok',
      'SuperGrok',
    ])

    wrapper.unmount()
  })

  it('skips malformed Grok plan fields and safely uses the next valid fallback', async () => {
    const grokAccounts = [
      {
        id: 210,
        name: 'legacy-fallback',
        platform: 'grok',
        type: 'oauth',
        credentials: {},
        extra: {
          grok_usage_snapshot: { subscription_tier: { name: 'SuperGrok Heavy' } },
          grok_quota_snapshot: { subscription_tier: 'SuperGrok' },
        },
      },
      {
        id: 211,
        name: 'credential-plan-fallback',
        platform: 'grok',
        type: 'oauth',
        credentials: { subscription_tier: 0, plan_type: 'SuperGrok Heavy' },
        extra: {
          grok_billing_snapshot: { plan: {} },
          grok_usage_snapshot: { subscription_tier: 1 },
          grok_quota_snapshot: { subscription_tier: [] },
          subscription_tier: '   ',
        },
      },
      {
        id: 212,
        name: 'no-valid-plan',
        platform: 'grok',
        type: 'oauth',
        credentials: { subscription_tier: {}, plan_type: 2 },
        parent_plan_type: [],
        extra: {
          grok_billing_snapshot: { plan: [] },
          grok_usage_snapshot: { subscription_tier: 1 },
          grok_quota_snapshot: { subscription_tier: {} },
          subscription_tier: null,
        },
      },
    ]

    listAccounts.mockResolvedValue({
      items: grokAccounts,
      total: grokAccounts.length,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountViewWithRow()
    await flushPromises()

    expect(wrapper.findAllComponents(PlatformTypeBadge).map((badge) => badge.props('planType'))).toEqual([
      'SuperGrok',
      'SuperGrok Heavy',
      undefined,
    ])
    wrapper.unmount()
  })

  it('周期刷新同步父凭据异常与恢复，并保留影子自身状态', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const credentialStatus = { source_account_id: 42, resolved: true, needs_reauth: false, usable: true, expires_at: '2027-01-01T00:00:00Z' }
    const shadow = {
      id: 214, name: 'excel', platform: 'openai', type: 'oauth',
      parent_account_id: 42, upstream_protocol: 'excel', status: 'active', schedulable: true,
      updated_at: '2026-11-07T00:00:00Z', parent_credential_status: credentialStatus,
    }
    const page = (account: typeof shadow) => ({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    listAccounts.mockResolvedValue(page(shadow))
    listWithEtag
      .mockResolvedValueOnce({ notModified: false, etag: 'parent-unavailable', data: page({ ...shadow, parent_credential_status: { ...credentialStatus, usable: false } }) })
      .mockResolvedValueOnce({ notModified: false, etag: 'parent-recovered', data: page(shadow) })
    const wrapper = mountViewWithRow()
    try {
      await flushPromises()
      const currentRow = () => wrapper.getComponent({ name: 'DataTableStub' }).props('data')[0]
      expect(currentRow().parent_credential_status).toEqual(credentialStatus)
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(currentRow().parent_credential_status.usable).toBe(false)
      expect(currentRow().parent_credential_status.needs_reauth).toBe(false)
      expect(currentRow()).toMatchObject({ status: 'active', schedulable: true, updated_at: shadow.updated_at })
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(listWithEtag).toHaveBeenCalledTimes(2)
      expect(currentRow().parent_credential_status).toEqual(credentialStatus)
      expect(currentRow()).toMatchObject({ status: 'active', schedulable: true, updated_at: shadow.updated_at })
    } finally {
      wrapper.unmount()
    }
  })

  it('replaces a Grok row when auto refresh returns a changed canonical usage snapshot', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))

    const initialAccount = {
      id: 213,
      name: 'refresh-tier',
      platform: 'grok',
      type: 'oauth',
      extra: { grok_usage_snapshot: { subscription_tier: 'Free', status_code: 200 } },
    }
    const refreshedAccount = {
      ...initialAccount,
      extra: { grok_usage_snapshot: { subscription_tier: 'SuperGrok', status_code: 200 } },
    }
    listAccounts.mockResolvedValue({ items: [initialAccount], total: 1, page: 1, page_size: 20, pages: 1 })
    listWithEtag.mockResolvedValueOnce({
      notModified: false,
      etag: 'grok-snapshot-2',
      data: { items: [refreshedAccount], total: 1, page: 1, page_size: 20, pages: 1 },
    })

    const wrapper = mountViewWithRow()
    await flushPromises()
    expect(wrapper.findComponent(PlatformTypeBadge).props('planType')).toBe('Free')

    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()

    expect(listWithEtag).toHaveBeenCalledTimes(1)
    expect(wrapper.findComponent(PlatformTypeBadge).props('planType')).toBe('SuperGrok')
    wrapper.unmount()
  })
})
