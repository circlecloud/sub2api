import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'

import AccountsView from '../AccountsView.vue'

vi.mock('@/stores/googleSettings', () => ({
  useGoogleSettingsStore: () => ({ settings: null, loadState: 'idle', catalogRevision: 0, load: vi.fn().mockResolvedValue(null) })
}))
import { getCapacity, refreshOpenAIQuota, resetOpenAIQuota } from '@/api/admin/accounts'
import OpenAIQuotaResetCell from '@/components/account/OpenAIQuotaResetCell.vue'
import OpenAIReferralCell from '@/components/account/OpenAIReferralCell.vue'
import AccountUsageCell from '@/components/account/AccountUsageCell.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { getOpenAISettings } from '@/api/admin/settings'
vi.mock('@/api/admin/accounts', async () => ({ ...await vi.importActual('@/api/admin/accounts'), getById: (...args: unknown[]) => getById(...args), getCapacity: vi.fn(), refreshOpenAIQuota: vi.fn(), resetOpenAIQuota: vi.fn() }))
vi.mock('@/api/admin/settings', async () => ({ ...await vi.importActual('@/api/admin/settings'), getOpenAISettings: vi.fn() }))
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import AccountGroupsEditModal from '@/components/account/AccountGroupsEditModal.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import Pagination from '@/components/common/Pagination.vue'
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import type { Account, IntelligenceModelStatus, IntelligenceStatus } from '@/types'

const {
  listAccounts,
  listWithEtag,
  getById,
  getBatchTodayStats,
  getBatchUsage,
  getUpstreamBillingProbeSettings,
  getAllProxies,
  getAllGroups,
  refreshCredentials,
  previewUpstreamGroup,
  updateAccount,
  setSchedulable,
  bulkUpdate,
  getAvailableModels,
  showError,
  showWarning
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getById: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getBatchUsage: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
  refreshCredentials: vi.fn(),
  previewUpstreamGroup: vi.fn(),
  updateAccount: vi.fn(),
  setSchedulable: vi.fn(),
  bulkUpdate: vi.fn(),
  getAvailableModels: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      getById,
      listWithEtag,
      getBatchTodayStats,
      getBatchUsage,
      getUpstreamBillingProbeSettings,
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn(),
      setSchedulable,
      bulkUpdate,
      getAvailableModels,
      refreshCredentials,
      previewUpstreamGroup,
      update: updateAccount
    },
    proxies: { getAll: getAllProxies, getAllWithCount: getAllProxies },
    groups: { getAll: getAllGroups },
    virtualGroups: { list: async () => [] }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showWarning, showSuccess: vi.fn(), showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key, locale: ref('en') }) }
})

const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] }, loading: Boolean },
  template: `
    <div>
      <template v-if="!loading"><div v-for="row in data" :key="row.id" :data-account-name="row.name">
        <slot name="cell-name" :row="row" :value="row.name" />
        <slot name="cell-schedulable" :row="row" />
        <slot name="cell-capacity" :row="row" />
        <slot name="cell-usage_7d_remaining" :row="row" />
        <slot name="cell-groups" :row="row" />
        <slot name="cell-usage" :row="row" />
        <slot name="cell-actions" :row="row" />
      </div></template>
    </div>
  `
})

const AccountGroupsCellStub = defineComponent({
  props: { groups: { type: Array, default: () => [] }, editable: Boolean },
  emits: ['edit'],
  template: '<button data-test="account-groups" :disabled="!editable" @click="$emit(\'edit\')">{{ groups.map(group => group.name).join(",") }}</button>'
})

const AccountGroupsEditModalStub = defineComponent({
  props: { show: Boolean, account: { type: Object, default: null } },
  emits: ['updated', 'close', 'retry'],
  template: '<div data-test="edit-account-groups">{{ show ? account?.name : "" }}</div>'
})

const EditAccountModalStub = defineComponent({
  props: { show: Boolean, account: { type: Object, default: null }, proxies: Array },
  template: '<div data-test="edit-account">{{ show ? account?.name : "" }}</div>'
})

const AccountTestModalStub = defineComponent({
  props: { show: Boolean, account: { type: Object, default: null } },
  template: '<div data-test="test-account">{{ show ? account?.name : "" }}</div>'
})

const AccountStatsModalStub = defineComponent({
  props: { show: Boolean, account: { type: Object, default: null } },
  template: '<div data-test="stats-account">{{ show ? account?.name : "" }}</div>'
})

function mountView(stubActionMenu = true, stubCapacity = true, stubUsage = true, stubTable = true, stubGroups = true) {
  return mount(AccountsView, {
    attachTo: document.body,
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        DataTable: stubTable ? DataTableStub : false,
        AccountTableActions: { template: `<div><button data-test="manual-refresh" @click="$emit('refresh')">refresh</button><button data-test="open-create" @click="$emit('create')">create</button><slot name="after" /></div>` },
        AccountTableFilters: true,
        AccountBulkActionsBar: true,
        Pagination: true,
        ConfirmDialog: true,
        AccountActionMenu: stubActionMenu,
        ImportDataModal: true,
        ReAuthAccountModal: true,
        AccountTestModal: AccountTestModalStub,
        AccountStatsModal: AccountStatsModalStub,
        ScheduledTestsPanel: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        ErrorPassthroughRulesModal: true,
        TLSFingerprintProfilesModal: true,
        CreateAccountModal: true,
        EditAccountModal: EditAccountModalStub,
        BulkEditAccountModal: true,
        PlatformTypeBadge: true,
        AccountCapacityCell: stubCapacity,
        TotpStepUpDialog: true,
        AccountStatusIndicator: true,
        AccountTodayStatsCell: true,
        AccountGroupsCell: stubGroups ? AccountGroupsCellStub : false,
        AccountGroupsEditModal: stubGroups ? AccountGroupsEditModalStub : false,
        AccountUsageCell: stubUsage,
        UpstreamBillingRateCell: true,
        HelpTooltip: stubTable,
        Icon: true,
        Teleport: stubActionMenu
      }
    }
  })
}

const listRow = {
  id: 42,
  name: 'compact row',
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  schedulable: true,
  concurrency: 2,
  priority: 1,
  group_ids: [7],
  extra: {},
  credentials: {}
}

const fullAccount = {
  ...listRow,
  groups: [{ id: 7, name: 'codex', platform: 'openai' }],
  account_groups: [{ account_id: 42, group_id: 7 }],
  credentials: { api_key: 'redacted' },
  extra: { detail_only: true }
}

const intelligenceModel = (patch: Partial<IntelligenceModelStatus> = {}): IntelligenceModelStatus => ({
  model: 'upstream-a', request_model: 'alias',
  blocked: true, cooldown_reason: 'intelligence_degraded', cooldown_until: '2099-01-01T00:00:00Z', history: [], ...patch,
})
const intelligenceStatus = (models = [intelligenceModel()]): IntelligenceStatus => ({
  engine: 'lm-detector', enabled: true, applicable: true, global_enabled: true, mode: 'enable', history_count: 5, models,
})
const intelligenceRow = (): Account => ({
  ...listRow, updated_at: '2026-11-01T00:00:00Z', current_concurrency: 0,
  proxy_pool_assignment: null, intelligence_status: intelligenceStatus(),
}) as Account

describe('admin AccountsView lite account list', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.mocked(getCapacity).mockReset().mockResolvedValue({})
    vi.mocked(refreshOpenAIQuota).mockReset()
    vi.mocked(resetOpenAIQuota).mockReset()
    vi.mocked(getOpenAISettings).mockReset().mockResolvedValue({   } as Awaited<ReturnType<typeof getOpenAISettings>>)
    listAccounts.mockReset().mockResolvedValue({ items: [listRow], total: 1, page: 1, page_size: 20, pages: 1 })
    listWithEtag.mockReset().mockResolvedValue({ notModified: true, etag: 'compact-etag', data: null })
    getById.mockReset().mockResolvedValue(fullAccount)
    getBatchTodayStats.mockReset().mockResolvedValue({ stats: {} })
    getBatchUsage.mockReset().mockResolvedValue({ usage: {}, errors: {} })
    getUpstreamBillingProbeSettings.mockReset().mockResolvedValue({ enabled: true })
    getAllProxies.mockReset().mockResolvedValue([])
    getAllGroups.mockReset().mockResolvedValue([{ id: 7, name: 'codex', platform: 'openai' }])
    refreshCredentials.mockReset()
    setSchedulable.mockReset()
    bulkUpdate.mockReset()
    getAvailableModels.mockReset().mockResolvedValue([])
    showError.mockReset()
    showWarning.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('loads proxies with account counts and passes them to create and edit modals', async () => {
    const proxies = [
      { id: 1, name: 'Unused proxy', account_count: 0 },
      { id: 2, name: 'Shared proxy', account_count: 7 }
    ]
    getAllProxies.mockResolvedValue(proxies)
    const wrapper = mountView()
    await flushPromises()

    expect(getAllProxies).toHaveBeenCalledTimes(1)
    expect(wrapper.findComponent({ name: 'CreateAccountModal' }).props('proxies')).toEqual(proxies)
    expect(wrapper.findComponent(EditAccountModalStub).props('proxies')).toEqual(proxies)
    wrapper.unmount()
  })

  it('reloads proxy account counts each time the create dialog opens and keeps them on failure', async () => {
    const initial = [{ id: 2, name: 'Shared proxy', account_count: 7 }]
    const refreshed = [{ id: 2, name: 'Shared proxy', account_count: 8 }]
    getAllProxies.mockResolvedValueOnce(initial).mockResolvedValueOnce(refreshed).mockRejectedValueOnce(new Error('offline'))
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const wrapper = mountView()
    await flushPromises()
    const createModal = () => wrapper.findComponent({ name: 'CreateAccountModal' })
    expect(createModal().props('proxies')).toEqual(initial)

    await wrapper.get('[data-test="open-create"]').trigger('click')
    await flushPromises()
    expect(getAllProxies).toHaveBeenCalledTimes(2)
    expect(createModal().props('proxies')).toEqual(refreshed)

    createModal().vm.$emit('close')
    await flushPromises()
    expect(getAllProxies).toHaveBeenCalledTimes(2)

    await wrapper.get('[data-test="open-create"]').trigger('click')
    await flushPromises()
    expect(getAllProxies).toHaveBeenCalledTimes(3)
    expect(createModal().props('proxies')).toEqual(refreshed)
    wrapper.unmount()
  })

  it('applies an older proxy response when a newer refresh fails, but never lets it overwrite a newer one', async () => {
    type ProxyList = Array<{ id: number; name: string; account_count: number }>
    const deferred = () => {
      let resolve!: (value: ProxyList) => void
      let reject!: (reason: Error) => void
      const promise = new Promise<ProxyList>((res, rej) => { resolve = res; reject = rej })
      return { promise, resolve, reject }
    }
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const createModal = (wrapper: ReturnType<typeof mountView>) => wrapper.findComponent({ name: 'CreateAccountModal' })

    // Mount request is slow; the dialog-open request fails first.
    const mountLoad = deferred()
    const openLoad = deferred()
    getAllProxies.mockReturnValueOnce(mountLoad.promise).mockReturnValueOnce(openLoad.promise)
    let wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-create"]').trigger('click')
    openLoad.reject(new Error('offline'))
    await flushPromises()
    mountLoad.resolve([{ id: 1, name: 'Shared proxy', account_count: 3 }])
    await flushPromises()
    expect(createModal(wrapper).props('proxies')).toEqual([{ id: 1, name: 'Shared proxy', account_count: 3 }])
    wrapper.unmount()

    // Mount request is slow; the dialog-open request succeeds first with newer counts.
    const slowMount = deferred()
    const fastOpen = deferred()
    getAllProxies.mockReset().mockReturnValueOnce(slowMount.promise).mockReturnValueOnce(fastOpen.promise)
    wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-create"]').trigger('click')
    fastOpen.resolve([{ id: 1, name: 'Shared proxy', account_count: 4 }])
    await flushPromises()
    slowMount.resolve([{ id: 1, name: 'Shared proxy', account_count: 3 }])
    await flushPromises()
    expect(createModal(wrapper).props('proxies')).toEqual([{ id: 1, name: 'Shared proxy', account_count: 4 }])
    wrapper.unmount()
  })

  it('refreshes proxy counts after creation while keeping the dialog open', async () => {
    const before = [{ id: 2, name: 'Shared proxy', account_count: 7 }]
    const after = [{ id: 2, name: 'Shared proxy', account_count: 9 }]
    getAllProxies.mockResolvedValueOnce(before).mockResolvedValueOnce(before).mockResolvedValueOnce(after)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="open-create"]').trigger('click')
    await flushPromises()
    const createModal = wrapper.findComponent({ name: 'CreateAccountModal' })
    expect(createModal.props('proxies')).toEqual(before)
    createModal.vm.$emit('created')
    await flushPromises()
    expect(getAllProxies).toHaveBeenCalledTimes(3)
    expect(createModal.props('proxies')).toEqual(after)
    expect(createModal.props('show')).toBe(true)
    wrapper.unmount()
  })

  it.each(['authorized', 'pending', 'scope_insufficient', 'revoked', 'unknown'])('keeps SIWC %s authorization separate from explicit scheduling', async status => {
    const account = { ...listRow, parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', schedulable: false, openai_siwc_eligibility: { version: 1, eligible: status === 'authorized' }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: status } }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    setSchedulable.mockImplementation(async (_id, schedulable) => ({ ...account, schedulable }))
    const wrapper = mountView()
    await flushPromises()
    const toggle = wrapper.get('[role="switch"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    expect(toggle.attributes('disabled') !== undefined).toBe(status !== 'authorized')
    expect(setSchedulable).not.toHaveBeenCalled()
    await toggle.trigger('click')
    await flushPromises()
    if (status === 'authorized') expect(setSchedulable).toHaveBeenCalledWith(account.id, true)
    else expect(setSchedulable).not.toHaveBeenCalled()
    wrapper.unmount()

    listAccounts.mockResolvedValue({ items: [{ ...account, schedulable: true }], total: 1, page: 1, page_size: 20, pages: 1 })
    const enabled = mountView()
    await flushPromises()
    expect(enabled.get('[role="switch"]').attributes('disabled')).toBeUndefined()
    await enabled.get('[role="switch"]').trigger('click')
    await flushPromises()
    expect(setSchedulable).toHaveBeenLastCalledWith(account.id, false)
    enabled.unmount()
  })

  it.each([
    undefined,
    { version: 2, eligible: true },
    { version: 1, eligible: false, reason: 'OPENAI_SIWC_REGISTRATION_INVALID' },
    { version: 1, eligible: false, reason: 'OPENAI_SIWC_IDENTITY_UNVERIFIED' },
    { version: 1, eligible: false, reason: 'OPENAI_SIWC_SCOPE_INSUFFICIENT' }
  ])('keeps enabling closed for an authorized SIWC account with eligibility %j', async eligibility => {
    const account = { ...listRow, parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', schedulable: false, openai_siwc_eligibility: eligibility, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.get('[role="switch"]').attributes()).toHaveProperty('disabled')
    await (wrapper.vm as any).handleToggleSchedulable(account)
    expect(setSchedulable).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([{}, { openai_compact_mode: 'force_on', openai_compact_supported: true }])('keeps SIWC compact capability independent of legacy options: %j', async extra => {
    const account = { ...listRow, parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', credentials: { oauth_flow: 'siwc' }, extra }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    await flushPromises()
    expect((wrapper.vm as any).getOpenAICompactState(account)).toBe('unknown')
    expect((wrapper.vm as any).getOpenAICompactState({ ...account, parent_openai_compact_supported: true })).toBe('supported')
    expect((wrapper.vm as any).getOpenAICompactState({ ...account, parent_openai_compact_supported: false })).toBe('unsupported')
    expect(wrapper.text()).not.toContain('admin.accounts.openai.compactSupported')
    wrapper.unmount()
  })

  it('sends every selected scheduling target to backend and retains rejected SIWC targets', async () => {
    const account = { ...listRow, parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', schedulable: false, openai_siwc_eligibility: { version: 1, eligible: true }, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'authorized' } }
    listAccounts.mockResolvedValue({ items: [account], total: 2, page: 1, page_size: 20, pages: 1 })
    bulkUpdate.mockResolvedValue({ success_ids: [42], failed_ids: [99], success: 1, failed: 1 })
    const wrapper = mountView()
    await flushPromises()
    const state = wrapper.vm as any
    state.setSelectedIds([42, 99])
    await state.handleBulkToggleSchedulable(true)
    await flushPromises()
    expect(bulkUpdate).toHaveBeenCalledWith([42, 99], { schedulable: true })
    expect(state.selIds).toEqual([99])
    expect(wrapper.get('[role="switch"]').attributes('aria-checked')).toBe('true')
    wrapper.unmount()
  })

  it('merges SIWC list projections into the open account details', async () => {
    const wrapper = mountView()
    await flushPromises()
    const state = wrapper.vm as any
    state.edAcc = { ...fullAccount, parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', notes: 'Saved notes', credentials: { oauth_flow: 'siwc', client_id: 'own-registration', model_mapping: { alias: 'slug' }, siwc_authorization_status: 'authorized' }, extra: { saved: true } }
    state.syncAccountRefs({ ...listRow, parent_account_id: 17, upstream_protocol: 'siwc', quota_dimension: 'global', current_concurrency: 3, credentials: { oauth_flow: 'siwc', siwc_authorization_status: 'revoked' } })
    expect(state.edAcc).toMatchObject({ notes: 'Saved notes', current_concurrency: 3, credentials: { client_id: 'own-registration', model_mapping: { alias: 'slug' }, siwc_authorization_status: 'revoked' }, extra: { saved: true } })
    wrapper.unmount()
  })

  it.each(['success', 'failure'])('ignores a late scheduled-test catalog %s after opening another account', async outcome => {
    let settle!: (value: unknown) => void
    let reject!: (reason: unknown) => void
    getAvailableModels.mockImplementationOnce(() => new Promise((resolve, fail) => { settle = resolve; reject = fail }))
    getAvailableModels.mockResolvedValueOnce([{ id: 'b-slug', display_name: 'B display' }])
    const wrapper = mountView()
    await flushPromises()
    const state = wrapper.vm as any
    const first = state.handleSchedule({ ...listRow, id: 1 })
    await state.handleSchedule({ ...listRow, id: 2 })
    expect(state.scheduleModelOptions).toEqual([{ value: 'b-slug', label: 'B display' }])
    if (outcome === 'success') settle([{ id: 'a-slug', display_name: 'A display' }])
    else reject(new Error('A unavailable'))
    await first
    await flushPromises()
    expect(state.scheduleModelOptions).toEqual([{ value: 'b-slug', label: 'B display' }])
    expect(state.scheduleAcc.id).toBe(2)
    expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('ignores a scheduled-test catalog response after the panel closes', async () => {
    let settle!: (value: unknown) => void
    getAvailableModels.mockImplementationOnce(() => new Promise(resolve => { settle = resolve }))
    const wrapper = mountView()
    await flushPromises()
    const state = wrapper.vm as any
    const pending = state.handleSchedule({ ...listRow, id: 1 })
    state.closeSchedulePanel()
    settle([{ id: 'late-slug' }])
    await pending
    await flushPromises()
    expect(state.scheduleModelOptions).toEqual([])
    expect(state.scheduleAcc).toBeNull()
    wrapper.unmount()
  })

  it('syncs the selected row without clearing notes missing from the upstream', async () => {
    const account = { ...listRow, type: 'apikey', notes: 'local notes' }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    previewUpstreamGroup.mockResolvedValueOnce({}).mockResolvedValueOnce({ name: 'New group' })
    updateAccount.mockReset().mockResolvedValue({ ...account, name: 'New group' })
    const wrapper = mountView()
    await flushPromises()
    const sync = wrapper.get('button[aria-label="admin.accounts.upstreamBilling.saveGroup"]')
    await sync.trigger('click')
    await flushPromises()
    expect(updateAccount).not.toHaveBeenCalled()
    await sync.trigger('click')
    await flushPromises()
    expect(previewUpstreamGroup).toHaveBeenLastCalledWith({ account_id: account.id })
    expect(updateAccount).toHaveBeenCalledWith(account.id, { name: 'New group' })
    expect(wrapper.find('[data-account-name="New group"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it.each([
    ['anthropic', 'oauth'], ['anthropic', 'setup-token'], ['gemini', 'oauth']
  ])('updates %s %s usage on auto-refresh without force or unrelated probes', async (platform, type) => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    vi.spyOn(window, 'matchMedia').mockImplementation(() => ({
      matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn()
    }) as unknown as MediaQueryList)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const account = { ...listRow, platform, type }
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getBatchUsage.mockResolvedValue({ usage: { '42': { five_hour: { utilization: 21 }, seven_day: { utilization: 31 } } }, errors: {} })
    const wrapper = mountView(true, true, false)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(getBatchUsage).toHaveBeenCalledTimes(1)
    expect(getBatchUsage).toHaveBeenCalledWith([42], false)

    const next = { ...account, extra: { session_window_utilization: 0.44, passive_usage_7d_utilization: 0.54 }, last_used_at: platform === 'gemini' ? '2026-11-16T10:00:00Z' : null }
    getBatchUsage.mockResolvedValue({ usage: { '42': { five_hour: { utilization: 44 }, seven_day: { utilization: 54 } } }, errors: {} })
    listWithEtag.mockResolvedValue({ notModified: false, etag: 'new', data: { items: [next], total: 1, pages: 1 } })
    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()
    expect(getBatchUsage).toHaveBeenCalledTimes(2)
    expect(getBatchUsage).toHaveBeenLastCalledWith([42], false)
    const cell = wrapper.findComponent({ name: 'AccountUsageCell' })
    expect(cell.props('account').last_used_at).toBe(next.last_used_at)
    expect(cell.props('batchedUsage').seven_day.utilization).toBe(54)
    cell.props('requestBatchedUsage')(cell.props('account'))
    await vi.advanceTimersByTimeAsync(1)
    expect(getBatchUsage).toHaveBeenCalledTimes(2)

    listWithEtag.mockResolvedValue({ notModified: false, etag: 'unrelated', data: { items: [{ ...next, updated_at: 'new', current_concurrency: 2, extra: { ...next.extra, unrelated: true } }], total: 1, pages: 1 } })
    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()
    expect(getBatchUsage).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it.each([{ groupIDs: [7] }, { groupIDs: [] }])('opens group-only editing from the group column with assigned IDs $groupIDs', async ({ groupIDs }) => {
    listAccounts.mockResolvedValue({ items: [{ ...listRow, group_ids: groupIDs }], total: 1, page: 1, page_size: 20, pages: 1 })
    getById.mockResolvedValue({ ...fullAccount, group_ids: groupIDs })
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="account-groups"]').trigger('click')
      await flushPromises()
      expect(getById).toHaveBeenCalledWith(42)
      expect(wrapper.get('[data-test="edit-account-groups"]').text()).toBe('compact row')
      expect(wrapper.get('[data-test="edit-account"]').text()).toBe('')
      const modal = wrapper.getComponent(AccountGroupsEditModalStub)
      expect(modal.props('account')).toMatchObject({ id: 42, group_ids: groupIDs, extra: { detail_only: true } })
      modal.vm.$emit('updated', { ...fullAccount, group_ids: [] })
      modal.vm.$emit('close')
      await flushPromises()
      expect(wrapper.get('[data-test="account-groups"]').text()).toBe('')
      expect(wrapper.get('[data-test="edit-account-groups"]').text()).toBe('')
    } finally { wrapper.unmount() }
  })

  it('updates only the edited row and reuses the page catalog across accounts and reopening', async () => {
    const inactiveGroup = { id: 8, name: 'paused group', platform: 'openai', status: 'inactive' }
    getAllGroups.mockResolvedValue([fullAccount.groups[0], inactiveGroup])
    const secondRow = { ...listRow, id: 43, name: 'second row' }
    const ungroupedAccount = { ...secondRow, group_ids: undefined }
    const details = new Map<number, object>([[42, fullAccount], [43, { ...fullAccount, ...secondRow }]])
    getById.mockImplementation(async (id: number) => details.get(id))
    updateAccount.mockReset().mockImplementation(async (id: number, payload: { group_ids: number[] }) => {
      const updated = payload.group_ids.length > 0
        ? { ...details.get(id), group_ids: payload.group_ids, groups: [inactiveGroup] }
        : { ...ungroupedAccount, id }
      details.set(id, updated)
      return updated
    })
    listAccounts.mockResolvedValue({ items: [listRow, secondRow], total: 2, pages: 1 })
    const wrapper = mountView(true, true, true, false, false)
    try {
      await flushPromises()
      const cells = wrapper.findAllComponents(AccountGroupsCell)
      const modal = wrapper.getComponent(AccountGroupsEditModal)
      const sibling = wrapper.findAllComponents(AccountCapacityCell)[1]!.props('account')
      const open = async (index: number) => {
        await cells[index]!.get('button').trigger('click')
        await flushPromises()
      }
      const save = async () => {
        await modal.get('[data-testid="account-groups-save"]').trigger('click')
        await flushPromises()
      }

      await open(0)
      await modal.get('input[value="7"]').setValue(false)
      await modal.get('input[value="8"]').setValue(true)
      await save()
      expect(updateAccount).toHaveBeenLastCalledWith(42, { group_ids: [8] })
      expect(cells.map(cell => cell.text())).toEqual(['paused group', 'codex'])
      expect(wrapper.findAllComponents(AccountCapacityCell)[1]!.props('account')).toBe(sibling)

      await open(1)
      expect((modal.get('input[value="7"]').element as HTMLInputElement).checked).toBe(true)
      await modal.get('input[value="7"]').setValue(false)
      updateAccount.mockRejectedValueOnce(new Error('update refused'))
      await save()
      expect(showError).toHaveBeenCalledWith('update refused')
      expect(modal.props('show')).toBe(true)
      expect(cells.map(cell => cell.text())).toEqual(['paused group', 'codex'])

      await save()
      expect(updateAccount).toHaveBeenLastCalledWith(43, { group_ids: [] })
      expect(cells.map(cell => cell.text())).toEqual(['paused group', '-'])
      await open(1)
      expect((modal.get('input[value="7"]').element as HTMLInputElement).checked).toBe(false)
      expect((modal.get('input[value="8"]').element as HTMLInputElement).checked).toBe(false)
      expect(getAllGroups).toHaveBeenCalledWith({ include_inactive: true })
      expect(getAllGroups).toHaveBeenCalledTimes(1)
      expect(listAccounts).toHaveBeenCalledTimes(1)
    } finally { wrapper.unmount() }
  })

  it('shows the page catalog and retries failures without waiting for proxies', async () => {
    getAllProxies.mockReturnValueOnce(new Promise(() => {}))
    let rejectCatalog!: (error: Error) => void
    getAllGroups.mockReturnValueOnce(new Promise((_, reject) => { rejectCatalog = reject }))
    const wrapper = mountView(true, true, true, true, false)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountGroupsCell)
      await cell.get('button').trigger('click')
      await flushPromises()
      const modal = wrapper.getComponent(AccountGroupsEditModal)
      expect(modal.get('[role="status"]').text()).toBe('common.loading')
      expect(getAllGroups).toHaveBeenCalledTimes(1)
      rejectCatalog(new Error('catalog unavailable'))
      await flushPromises()
      expect(modal.get('[role="alert"]').text()).toBe('catalog unavailable')
      const retry = modal.findAll('button').find(button => button.text() === 'common.tryAgain')!
      const firstRetry = retry.trigger('click')
      await retry.trigger('click')
      await firstRetry
      await flushPromises()
      expect(getAllGroups).toHaveBeenCalledTimes(2)
      expect(modal.get('input[value="7"]').exists()).toBe(true)
      expect(cell.text()).toBe('codex')
    } finally { wrapper.unmount() }
  })

  it('refills the previous page when the edit removes the last matching row on this page', async () => {
    vi.useFakeTimers()
    const firstPageRows = Array.from({ length: 20 }, (_, index) => ({ ...listRow, id: index + 100 }))
    let removed = false
    listAccounts.mockImplementation(async (page: number, _pageSize: number, filters: { group?: string }) => {
      if (filters.group !== '7') return { items: [listRow], total: 1, pages: 1 }
      return {
        items: page === 1 ? firstPageRows : [listRow],
        total: removed ? 20 : 21,
        pages: removed ? 1 : 2
      }
    })
    updateAccount.mockReset().mockImplementationOnce(async () => {
      removed = true
      return { ...listRow, group_ids: undefined }
    })
    const wrapper = mountView(true, true, true, true, false)
    try {
      await flushPromises()
      const filters = wrapper.getComponent(AccountTableFilters)
      filters.vm.$emit('update:filters', { group: '7', group_match: 'exact' })
      filters.vm.$emit('change')
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      const pagination = wrapper.getComponent(Pagination)
      expect(pagination.props('total')).toBe(21)
      pagination.vm.$emit('update:page', 2)
      await flushPromises()
      expect(pagination.props('page')).toBe(2)

      await wrapper.getComponent(AccountGroupsCell).get('button').trigger('click')
      await flushPromises()
      const modal = wrapper.getComponent(AccountGroupsEditModal)
      await modal.get('input[value="7"]').setValue(false)
      await modal.get('[data-testid="account-groups-save"]').trigger('click')
      await flushPromises()
      expect(pagination.props('page')).toBe(1)
      expect(pagination.props('total')).toBe(20)
      expect(wrapper.findAllComponents(AccountGroupsCell)).toHaveLength(20)
      expect(listAccounts).toHaveBeenLastCalledWith(1, 20, expect.objectContaining({ group: '7', group_match: 'exact' }), expect.anything())
    } finally { wrapper.unmount() }
  })

  it('keeps the confirmed groups if a debounced list load was already in flight', async () => {
    vi.useFakeTimers()
    const wrapper = mountView(true, true, true, true, false)
    try {
      await flushPromises()
      const stalePage = { items: [listRow], total: 1, pages: 1 }
      let finishList!: (value: typeof stalePage) => void
      listAccounts.mockReturnValueOnce(new Promise(resolve => { finishList = resolve }))
      wrapper.getComponent(AccountTableFilters).vm.$emit('change')
      const cell = wrapper.getComponent(AccountGroupsCell)
      await cell.get('button').trigger('click')
      await flushPromises()
      await vi.advanceTimersByTimeAsync(300)
      expect(listAccounts).toHaveBeenCalledTimes(2)
      const oldSignal = listAccounts.mock.lastCall?.[3]?.signal as AbortSignal

      const clearedRow = { ...listRow, group_ids: undefined }
      updateAccount.mockReset().mockResolvedValueOnce(clearedRow)
      listAccounts.mockResolvedValueOnce({ ...stalePage, items: [clearedRow] })
      const modal = wrapper.getComponent(AccountGroupsEditModal)
      await modal.get('input[value="7"]').setValue(false)
      await modal.get('[data-testid="account-groups-save"]').trigger('click')
      await flushPromises()
      expect(listAccounts).toHaveBeenCalledTimes(3)
      expect(oldSignal.aborted).toBe(true)
      expect(cell.text()).toBe('-')
      finishList(stalePage)
      await flushPromises()
      expect(cell.text()).toBe('-')
    } finally { wrapper.unmount() }
  })

  it('keeps a saved group change when an older auto-refresh response arrives', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = { ...listRow, current_concurrency: 0, proxy_pool_assignment: null }
    listAccounts.mockResolvedValue({ items: [row], total: 1, pages: 1 })
    const earlySnapshot = { notModified: false, data: { items: [row], total: 1, pages: 1 } }
    let finishList!: (value: typeof earlySnapshot) => void
    listWithEtag.mockReturnValueOnce(new Promise(resolve => { finishList = resolve }))
    updateAccount.mockReset().mockResolvedValue({ ...row, group_ids: undefined })
    const wrapper = mountView(true, true, true, true, false)
    try {
      await flushPromises()
      await vi.advanceTimersByTimeAsync(6000)
      expect(listWithEtag).toHaveBeenCalledTimes(1)
      const cell = wrapper.getComponent(AccountGroupsCell)
      await cell.get('button').trigger('click')
      await flushPromises()
      const modal = wrapper.getComponent(AccountGroupsEditModal)
      await modal.get('input[value="7"]').setValue(false)
      await modal.get('[data-testid="account-groups-save"]').trigger('click')
      await flushPromises()
      expect(cell.text()).toBe('-')
      finishList(earlySnapshot)
      await flushPromises()
      expect(cell.text()).toBe('-')

      listWithEtag.mockResolvedValueOnce(earlySnapshot)
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(cell.text()).toBe('codex')
      expect(listAccounts).toHaveBeenCalledTimes(1)
    } finally { wrapper.unmount() }
  })

  it('reports detail loading failures without opening group editing', async () => {
    getById.mockRejectedValueOnce(new Error('detail failed'))
    const wrapper = mountView()
    try {
      await flushPromises()
      await wrapper.get('[data-test="account-groups"]').trigger('click')
      await flushPromises()
      expect(showError).toHaveBeenCalledWith('detail failed')
      expect(wrapper.get('[data-test="edit-account-groups"]').text()).toBe('')
      expect(wrapper.get('[data-test="account-groups"]').text()).toBe('codex')
    } finally { wrapper.unmount() }
  })

  it('renders changed and zero capacity snapshots through the real table', async () => {
    const row = { ...listRow, platform: 'anthropic', max_sessions: 10, base_rpm: 60,
      current_concurrency: 2, active_sessions: 3, current_rpm: 12 }
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    const wrapper = mountView(true, false, true, false)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      const badgeValues = () => cell.findAll('.font-mono').map(node => node.text())
      expect(badgeValues()).toEqual(['2', '2', '3', '10', '12', '60'])
      const element = cell.element
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 1, active_sessions: 4, current_rpm: 25 })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      expect(badgeValues()).toEqual(['1', '2', '4', '10', '25', '60'])
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 0, active_sessions: 0, current_rpm: 0, proxy_pool_assignment: null })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      expect(badgeValues()).toEqual(['0', '2', '0', '10', '0', '60'])
      expect(cell.element).toBe(element)
      expect(listAccounts).toHaveBeenCalledTimes(1)
    } finally { wrapper.unmount() }
  })

  it('refreshes proxy snapshots through the real table', async () => {
    const assignment = (current: number) => ({
      desired_count: 1, assigned_count: 1, available_count: 1, effective_concurrency: 3, status: 'ready',
      proxy_concurrency_slots: [{ member_id: 9, current_concurrency: current, max_concurrency: 3, address: '192.0.2.9' }]
    })
    listAccounts.mockResolvedValue({ items: [{ ...listRow, current_concurrency: 2, proxy_pool_assignment: assignment(2) }], total: 1 })
    const wrapper = mountView(true, false, true, false)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      const element = cell.element
      const proxyValues = () => cell.get('[data-testid="proxy-concurrency-slots"]').findAll('.font-mono').map(node => node.text())
      expect(proxyValues()).toEqual(['2', '3'])
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 0, proxy_pool_assignment: assignment(0) })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      expect(proxyValues()).toEqual(['0', '3'])
      expect(vi.mocked(getCapacity).mock.calls.at(-1)![1]!.aborted).toBe(false)
      await flushPromises()
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 1, proxy_pool_assignment: null })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      expect(cell.find('[data-testid="proxy-concurrency-slots"]').exists()).toBe(false)
      expect(cell.element).toBe(element)
      expect(listAccounts).toHaveBeenCalledTimes(1)
      expect(listWithEtag).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it.each([true, false])('keeps clicked capacity over an older list response, sessions included=%s', async includeSessions => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = { ...listRow, platform: 'anthropic', base_rpm: 60, max_sessions: 10,
      current_rpm: 12, current_concurrency: 2, active_sessions: 3 }
    const sibling = { ...row, id: 43 }
    listAccounts.mockResolvedValue({ items: [row, sibling], total: 2 })
    let finishList!: (value: unknown) => void
    listWithEtag.mockImplementationOnce(() => new Promise(resolve => { finishList = resolve }))
    const wrapper = mountView(true, false, true, false)
    try {
      await flushPromises()
      await vi.advanceTimersByTimeAsync(6000)
      expect(listWithEtag).toHaveBeenCalledTimes(1)
      const cells = wrapper.findAllComponents(AccountCapacityCell)
      const cell = cells[0]!
      const element = cell.element
      const values = () => cell.findAll('.font-mono').map(node => node.text())
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 0, current_rpm: 25,
        ...(includeSessions ? { active_sessions: 0 } : {}) })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      expect(values()).toEqual(['0', '2', includeSessions ? '0' : '3', '10', '25', '60'])
      // A second partial response must retain fields committed by the first.
      vi.mocked(getCapacity).mockResolvedValue({ current_rpm: 0 })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      const nextRow = { ...row, active_sessions: 8, updated_at: '2026-09-30T00:00:00Z',
        name: 'updated metadata', extra: { unrelated_usage: 7 } }
      const nextSibling = { ...sibling, current_concurrency: 1, current_rpm: 31, active_sessions: 9 }
      finishList({ notModified: false, data: { items: [nextRow, nextSibling], total: 2 } })
      await flushPromises()
      expect(values()).toEqual(['0', '2', includeSessions ? '0' : '8', '10', '0', '60'])
      expect(cell.props('account').name).toBe('updated metadata')
      expect(cell.props('account').extra).toEqual({ unrelated_usage: 7 })
      expect(cells[1]!.findAll('.font-mono').map(node => node.text())).toEqual(['1', '2', '9', '10', '31', '60'])
      // Protection belongs to the old request only, not to future polling.
      listWithEtag.mockResolvedValue({ notModified: false, data: { items: [nextRow, nextSibling], total: 2 } })
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(values()).toEqual(['2', '2', '8', '10', '12', '60'])
      expect(cell.element).toBe(element)
    } finally { wrapper.unmount() }
  })

  it.each(['omitted', 'null', 'zero'] as const)('merges %s proxy capacity independently of an older list response', async result => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const assignment = (current: number) => ({ desired_count: 1, assigned_count: 1, available_count: 1,
      effective_concurrency: 3, status: 'ready', proxy_concurrency_slots: [{ member_id: 9, current_concurrency: current, max_concurrency: 3 }] })
    const row = { ...listRow, current_concurrency: 2, proxy_pool_assignment: assignment(2) }
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    let finishList!: (value: unknown) => void
    listWithEtag.mockImplementationOnce(() => new Promise(resolve => { finishList = resolve }))
    const wrapper = mountView(true, false, true, false)
    try {
      await flushPromises()
      await vi.advanceTimersByTimeAsync(6000)
      const cell = wrapper.getComponent(AccountCapacityCell)
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 0,
        ...(result === 'omitted' ? {} : { proxy_pool_assignment: result === 'null' ? null : assignment(0) }) })
      await cell.get('[data-testid="capacity-refresh"]').trigger('click')
      await flushPromises()
      finishList({ notModified: false, data: { items: [{ ...row, proxy_pool_assignment: assignment(1) }], total: 1 } })
      await flushPromises()
      expect(cell.get('[data-testid="account-concurrency-row"]').find('.font-mono').text()).toBe('0')
      const slots = cell.find('[data-testid="proxy-concurrency-slots"]')
      if (result === 'null') expect(slots.exists()).toBe(false)
      else expect(slots.findAll('.font-mono').map(node => node.text())).toEqual([result === 'zero' ? '0' : '1', '3'])
    } finally { wrapper.unmount() }
  })

  it('discards an old ETag response after changing the page scope', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    listAccounts.mockResolvedValue({ items: [listRow], total: 40, pages: 2 })
    let finishList!: (value: unknown) => void
    listWithEtag.mockImplementationOnce(() => new Promise(resolve => { finishList = resolve }))
    const wrapper = mountView(true, false, true, false)
    try {
      await flushPromises()
      await vi.advanceTimersByTimeAsync(6000)
      listAccounts.mockResolvedValue({ items: [{ ...listRow, id: 43, current_concurrency: 1 }], total: 40, pages: 2 })
      wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      expect(cell.props('account').id).toBe(43)
      finishList({ notModified: false, etag: 'old-page', data: { items: [listRow], total: 1, pages: 1 } })
      await flushPromises()
      expect(wrapper.getComponent(AccountCapacityCell).props('account').id).toBe(43)
      expect(cell.get('[data-testid="account-concurrency-row"]').find('.font-mono').text()).toBe('1')
      expect(wrapper.getComponent(Pagination).props('total')).toBe(40)
      await vi.advanceTimersByTimeAsync(6000)
      expect(listWithEtag).toHaveBeenLastCalledWith(2, 20, expect.anything(), { etag: null })
    } finally { wrapper.unmount() }
  })

  it('renders RPM-only ETag changes without replacing the capacity component', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = { ...listRow, platform: 'anthropic', base_rpm: 60, current_concurrency: 0,
      proxy_pool_assignment: null, current_rpm: 12 }
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    const wrapper = mountView(true, false, true, false)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      const element = cell.element
      const rpm = () => cell.findAll('.font-mono').at(-2)!.text()
      expect(rpm()).toBe('12')
      for (const current_rpm of [25, 0]) {
        listWithEtag.mockResolvedValue({ notModified: false, data: { items: [{ ...row, current_rpm }], total: 1 } })
        await vi.advanceTimersByTimeAsync(6000)
        await flushPromises()
        expect(listWithEtag).toHaveBeenCalled()
        expect(rpm()).toBe(String(current_rpm))
        expect(cell.element).toBe(element)
      }
    } finally { wrapper.unmount() }
  })

  it.each([
    { field: 'blocked', patch: { blocked: false }, recoverable: false },
    { field: 'cooldown_reason', patch: { cooldown_reason: undefined }, recoverable: false },
    { field: 'cooldown_until', patch: { cooldown_until: '2099-01-02T00:00:00Z' }, recoverable: true },
    { field: 'request_model', patch: { request_model: 'new-alias' }, recoverable: true },
    { field: 'upstream_model', patch: { model: 'upstream-b' }, recoverable: true },
    { field: 'require_compact', patch: { require_compact: true }, recoverable: true },
  ] satisfies Array<{ field: string; patch: Partial<IntelligenceModelStatus>; recoverable: boolean }>)('applies same-updated_at intelligence $field changes to rows and their recovery menu', async ({ patch, recoverable }) => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = intelligenceRow()
    const nextModel = intelligenceModel(patch)
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    const wrapper = mountView(false)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      const previous = cell.props('account')
      const element = cell.element
      listWithEtag.mockResolvedValue({ notModified: false, data: { items: [{ ...row, intelligence_status: intelligenceStatus([nextModel]) }], total: 1 } })
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(cell.props('account')).not.toBe(previous)
      expect(cell.props('account').updated_at).toBe(previous.updated_at)
      expect(cell.props('account').intelligence_status?.models[0]).toEqual(nextModel)
      expect(cell.element).toBe(element)
      await wrapper.findAll('button').find(button => button.text() === 'common.more')!.trigger('click')
      const menu = wrapper.getComponent(AccountActionMenu)
      expect(menu.props('account')).toBe(cell.props('account'))
      expect(document.body.querySelector('.action-menu-content')?.textContent?.includes('admin.accounts.recoverState')).toBe(recoverable)
    } finally { wrapper.unmount() }
  })

  it('reflects revoked and restored intelligence snapshots without an account timestamp change', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = intelligenceRow()
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    const wrapper = mountView(false)
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      for (const state of [
        { status: undefined, recoverable: false },
        { status: intelligenceStatus(), recoverable: true },
        { status: intelligenceStatus([intelligenceModel({ blocked: false, cooldown_reason: undefined, cooldown_until: undefined })]), recoverable: false },
        { status: intelligenceStatus(), recoverable: true },
      ]) {
        listWithEtag.mockResolvedValue({ notModified: false, data: { items: [{ ...row, intelligence_status: state.status }], total: 1 } })
        await vi.advanceTimersByTimeAsync(6000)
        await flushPromises()
        expect(cell.props('account').updated_at).toBe(row.updated_at)
        expect(cell.props('account').intelligence_status).toEqual(state.status)
        await wrapper.findAll('button').find(button => button.text() === 'common.more')!.trigger('click')
        expect(document.body.querySelector('.action-menu-content')?.textContent?.includes('admin.accounts.recoverState')).toBe(state.recoverable)
        wrapper.getComponent(AccountActionMenu).vm.$emit('close')
        await flushPromises()
      }
    } finally { wrapper.unmount() }
  })

  it('retains the row for history-only updates and equivalent model ordering', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = { ...intelligenceRow(), intelligence_status: intelligenceStatus([intelligenceModel(), intelligenceModel({ model: 'upstream-b' })]) }
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    const wrapper = mountView()
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      const previous = cell.props('account')
      const history: IntelligenceModelStatus['history'] = [{ engine: 'lm-detector', checked_at: '2026-11-02T00:00:00Z', request_model: 'alias', round_id: "round", upstream_model: "upstream", policy: { applied: false }, source: {}, execution: {  completed_samples: 3, total_samples: 3, requests: 3, status: 'completed' }, analysis: { status: "scored", calibrated: true, valid_samples: 3, probability: null }, comparison: { status: 'mismatch' } }]
      const models = row.intelligence_status.models.map(model => ({ ...model, history }))
      for (const nextModels of [models, [...models].reverse()]) {
        listWithEtag.mockResolvedValue({ notModified: false, data: { items: [{ ...row, intelligence_status: intelligenceStatus(nextModels) }], total: 1 } })
        await vi.advanceTimersByTimeAsync(6000)
        await flushPromises()
        expect(cell.props('account')).toBe(previous)
        expect(cell.props('account').intelligence_status?.models[0]?.history).toEqual([])
      }
    } finally { wrapper.unmount() }
  })

  it('updates an already-open recovery menu when an in-flight automatic refresh revokes blocking', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const row = intelligenceRow()
    listAccounts.mockResolvedValue({ items: [row], total: 1 })
    let finishList!: (value: unknown) => void
    listWithEtag.mockImplementationOnce(() => new Promise(resolve => { finishList = resolve }))
    const wrapper = mountView(false)
    try {
      await flushPromises()
      await vi.advanceTimersByTimeAsync(6000)
      expect(listWithEtag).toHaveBeenCalledTimes(1)
      await wrapper.findAll('button').find(button => button.text() === 'common.more')!.trigger('click')
      const menu = wrapper.getComponent(AccountActionMenu)
      expect(document.body.querySelector('.action-menu-content')?.textContent).toContain('admin.accounts.recoverState')
      finishList({ notModified: false, data: { items: [{ ...row, intelligence_status: intelligenceStatus([intelligenceModel({ blocked: false, cooldown_reason: undefined, cooldown_until: undefined })]) }], total: 1 } })
      await flushPromises()
      expect(menu.props('show')).toBe(true)
      expect(menu.props('account')?.intelligence_status?.models[0]?.blocked).toBe(false)
      expect(document.body.querySelector('.action-menu-content')?.textContent).not.toContain('admin.accounts.recoverState')
    } finally { wrapper.unmount() }
  })

  it('synchronizes terminal intelligence state only to the currently-open same-account menu', async () => {
    const row = intelligenceRow()
    const unblocked = intelligenceStatus([intelligenceModel({ blocked: false, cooldown_reason: undefined, cooldown_until: undefined })])
    const sibling = { ...row, id: 43, name: 'sibling', intelligence_status: unblocked }
    listAccounts.mockResolvedValue({ items: [row, sibling], total: 2 })
    const wrapper = mountView(false)
    try {
      await flushPromises()
      const [cell] = wrapper.findAllComponents(AccountCapacityCell)
      const scope = cell!.props('snapshotScope')
      const previous = cell!.props('account').intelligence_status
      await wrapper.findAll('button').filter(button => button.text() === 'common.more')[0]!.trigger('click')
      const menu = wrapper.getComponent(AccountActionMenu)
      expect(document.body.querySelector('.action-menu-content')?.textContent).toContain('admin.accounts.recoverState')
      cell!.vm.$emit('intelligence-terminal', row.id, { ...row, intelligence_status: unblocked }, scope, previous)
      await flushPromises()
      expect(menu.props('account')?.intelligence_status?.models[0]?.blocked).toBe(false)
      expect(document.body.querySelector('.action-menu-content')?.textContent).not.toContain('admin.accounts.recoverState')
      const current = cell!.props('account').intelligence_status
      cell!.vm.$emit('intelligence-terminal', row.id, row, scope, previous)
      cell!.vm.$emit('intelligence-terminal', row.id, row, (scope || 0) + 1, current)
      await flushPromises()
      expect(menu.props('account')?.intelligence_status?.models[0]?.blocked).toBe(false)
      menu.vm.$emit('close')
      await flushPromises()
      await wrapper.findAll('button').filter(button => button.text() === 'common.more')[1]!.trigger('click')
      const selectedSibling = menu.props('account')
      cell!.vm.$emit('intelligence-terminal', row.id, row, scope, current)
      await flushPromises()
      expect(cell!.props('account').intelligence_status?.models[0]?.blocked).toBe(true)
      expect(menu.props('show')).toBe(true)
      expect(menu.props('account')).toBe(selectedSibling)
      expect(menu.props('account')?.id).toBe(sibling.id)
      expect(document.body.querySelector('.action-menu-content')?.textContent).not.toContain('admin.accounts.recoverState')
    } finally { wrapper.unmount() }
  })

  it('refreshes capacity and IP for only the clicked row', async () => {
    listAccounts.mockResolvedValue({ items: [listRow, { ...listRow, id: 43 }], total: 2, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView(true, false)
    try {
      await flushPromises()
      const listCalls = listAccounts.mock.calls.length
      vi.mocked(getCapacity).mockResolvedValue({ current_concurrency: 1, proxy_pool_assignment: {
        desired_count: 1, assigned_count: 1, available_count: 1, effective_concurrency: 3, status: 'ready',
        proxy_concurrency_slots: [{ member_id: 9, current_concurrency: 2, max_concurrency: 3, address: '192.0.2.9' }]
      } })
      await wrapper.findAll('[data-testid="capacity-refresh"]')[0]!.trigger('click')
      await flushPromises()
      const cells = wrapper.findAllComponents(AccountCapacityCell)
      expect(getCapacity).toHaveBeenCalledWith(42, expect.any(AbortSignal))
      expect(getById).not.toHaveBeenCalled()
      expect(cells[0]!.props('account').name).toBe(listRow.name)
      expect(cells[0]!.props('account').credentials).toEqual(listRow.credentials)
      expect(cells[0]!.props('account').extra).toEqual(listRow.extra)
      expect(cells[0]!.props('account').current_concurrency).toBe(1)
      expect(cells[0]!.props('account').proxy_pool_assignment?.proxy_concurrency_slots?.[0]?.address).toBe('192.0.2.9')
      expect(cells[1]!.props('account').current_concurrency).toBeUndefined()
      expect(listAccounts).toHaveBeenCalledTimes(listCalls)
      expect(listWithEtag).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })
  it('clears the Excel local assignment when a capacity snapshot explicitly returns null', async () => {
    listAccounts.mockResolvedValue({ items: [{ ...listRow, parent_account_id: 7, upstream_protocol: 'excel', proxy_id: 9,
      proxy_pool_assignment: { desired_count: 1, assigned_count: 1, available_count: 1, effective_concurrency: 3, status: 'ready',
        proxy_concurrency_slots: [{ member_id: 9, current_concurrency: 2, max_concurrency: 3 }] } }], total: 1 })
    const wrapper = mountView()
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      expect(cell.props('account').proxy_pool_assignment?.assigned_count).toBe(1)
      cell.vm.$emit('merge-capacity', 42, { proxy_pool_assignment: null }, cell.props('snapshotScope'))
      await flushPromises()
      expect(cell.props('account').proxy_pool_assignment).toBeNull()
      cell.vm.$emit('merge-capacity', 42, { current_concurrency: 2 }, cell.props('snapshotScope'))
      await flushPromises()
      expect(cell.props('account').proxy_pool_assignment).toBeNull()
      expect(cell.props('account').proxy_id).toBe(9)
    } finally { wrapper.unmount() }
  })

  it('rejects stale capacity scope and ignores account metadata in a runtime snapshot', async () => {
    const wrapper = mountView()
    try {
      await flushPromises()
      const cell = wrapper.getComponent(AccountCapacityCell)
      const scope = cell.props('snapshotScope')
      cell.vm.$emit('merge-capacity', 42, { current_concurrency: 1, name: 'wrong', extra: { injected: true } }, scope)
      await flushPromises()
      expect(cell.props('account').name).toBe(listRow.name)
      expect(cell.props('account').extra).toEqual({})
      expect(cell.props('account').current_concurrency).toBe(1)
      listAccounts.mockImplementation(() => new Promise(() => {}))
      wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
      await flushPromises()
      cell.vm.$emit('merge-capacity', 42, { current_concurrency: 9 }, scope)
      await flushPromises()
      expect(cell.props('account').current_concurrency).toBe(1)
    } finally { wrapper.unmount() }
  })

  const creditSnapshot = (count: number) => ({ available_count: count, credits: Array.from({ length: count }, () => ({ expires_at: '2099-01-01T00:00:00Z' })) })
  const quotaFamily = () => {
    const extra = { codex_reset_credit_snapshot: creditSnapshot(2), codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance: '100' }, fetched_at: 1 } }
    return [
      { ...listRow, extra },
      { ...listRow, id: 43, name: 'excel-a', parent_account_id: 42, upstream_protocol: 'excel', credentials: { model_mapping: { own: 'excel' } }, extra: { ...extra, routing: 'child-only' } },
      { ...listRow, id: 44, name: 'excel-b', parent_account_id: 42, upstream_protocol: 'excel', extra },
      { ...listRow, id: 45, name: 'spark', parent_account_id: 42, quota_dimension: 'spark', upstream_protocol: 'default', extra },
      { ...listRow, id: 46, name: 'unrelated', extra }
    ]
  }

  it.each([true, false])('mother reset updates its own row, account DTO=%s', async withAccount => {
    const family = quotaFamily()
    listAccounts.mockResolvedValue({ items: family, total: family.length, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView(true, true, false)
    try {
      await flushPromises()
      const cells = () => wrapper.findAllComponents(OpenAIQuotaResetCell)
      expect(cells()).toHaveLength(family.length)
      const beforeList = listAccounts.mock.calls.length
      vi.mocked(refreshOpenAIQuota).mockResolvedValue({ fetched_at: 1, cache_persisted: true, credits_cache_persisted: true, rate_limit_reset_credits: creditSnapshot(2), credits: { has_credits: true, unlimited: false, balance: '100' } })
      await cells()[1]!.get('[data-testid="quota-query"]').trigger('click')
      await flushPromises()
      const referral = cells()[1]!.getComponent(OpenAIReferralCell)
      await referral.get('[data-testid="referral-open"]').trigger('click')
      await referral.get('[data-testid="codex-credits"]').trigger('click')
      await flushPromises()
      getById.mockClear()
      const projected = family.map(row => row.id === 42 ? { ...row, extra: { ...row.extra, codex_reset_credit_snapshot: creditSnapshot(0), codex_credits_snapshot: { credits: { has_credits: true, unlimited: false, balance: '90' }, fetched_at: 2 } } } : row)
      vi.mocked(resetOpenAIQuota).mockResolvedValue({ code: 'success', windows_reset: 1, cache_refreshed: true, account_state_recovered: withAccount, quota: { fetched_at: 2, rate_limit_reset_credits: creditSnapshot(0) }, ...(withAccount ? { account: projected[0] } : { warning_code: 'account_state_refresh_failed' }) } as Awaited<ReturnType<typeof resetOpenAIQuota>>)
      await cells()[0]!.get('[data-testid="quota-reset"]').trigger('click')
      cells()[0]!.getComponent(ConfirmDialog).vm.$emit('confirm')
      await flushPromises()
      expect(resetOpenAIQuota).toHaveBeenCalledWith(42)
      expect(cells()[0]!.get('[data-testid="quota-query"]').text()).toContain('count0')
      for (const index of [1, 2, 3, 4]) expect(cells()[index]!.get('[data-testid="quota-query"]').text()).toContain('count2')
      const excel = wrapper.findAllComponents(AccountUsageCell)[1]!.props('account')
      expect(excel.name).toBe('excel-a')
      expect(excel.upstream_protocol).toBe('excel')
      expect(excel.credentials).toEqual(family[1]!.credentials)
      expect(excel.extra?.routing).toBe('child-only')
      expect(excel.extra?.codex_credits_snapshot?.credits?.balance).toBe('100')
      expect(referral.get('[data-testid="codex-credits-value"]').text()).toContain('100')
      expect(listAccounts).toHaveBeenCalledTimes(beforeList)
      expect(getById).not.toHaveBeenCalled()
      expect(cells()[0]!.emitted('account-updated')?.length ?? 0).toBe(withAccount ? 1 : 0)
    } finally { wrapper.unmount() }
  })

  it('queries and updates only the current Excel card', async () => {
    const family = quotaFamily()
    listAccounts.mockResolvedValue({ items: family, total: family.length, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView(true, true, false)
    try {
      await flushPromises()
      const cells = wrapper.findAllComponents(OpenAIQuotaResetCell)
      const calls = { list: listAccounts.mock.calls.length }
      vi.mocked(refreshOpenAIQuota).mockResolvedValue({ fetched_at: 2, cache_persisted: true, credits_cache_persisted: true, rate_limit_reset_credits: creditSnapshot(1), credits: { has_credits: true, unlimited: false, balance: '80' } })
      await cells[1]!.get('[data-testid="quota-query"]').trigger('click')
      await flushPromises()
      expect(refreshOpenAIQuota).toHaveBeenCalledTimes(1)
      expect(refreshOpenAIQuota).toHaveBeenCalledWith(43)
      expect(cells[1]!.get('[data-testid="quota-query"]').text()).toContain('count1')
      for (const index of [0, 2, 3, 4]) expect(cells[index]!.get('[data-testid="quota-query"]').text()).toContain('count2')
      expect(listAccounts).toHaveBeenCalledTimes(calls.list)
      expect(resetOpenAIQuota).not.toHaveBeenCalled()
      expect(getById).not.toHaveBeenCalled()
    } finally { wrapper.unmount() }
  })

  it('keeps a live Excel query and warning when reset-credit persistence fails', async () => {
    const family = quotaFamily()
    listAccounts.mockResolvedValue({ items: family, total: family.length, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView(true, true, false)
    try {
      await flushPromises()
      const cells = wrapper.findAllComponents(OpenAIQuotaResetCell)
      vi.mocked(refreshOpenAIQuota).mockResolvedValue({ fetched_at: 2, cache_persisted: false, credits_cache_persisted: true, rate_limit_reset_credits: { available_count: 7 }, credits: { has_credits: true, unlimited: false, balance: '70' } })
      await cells[1]!.get('[data-testid="quota-query"]').trigger('click')
      await flushPromises()
      expect(cells[1]!.get('[data-testid="quota-query"]').text()).toContain('count7')
      expect(cells[0]!.get('[data-testid="quota-query"]').text()).toContain('count2')
      expect(cells[1]!.props('account').extra?.codex_reset_credit_snapshot?.available_count).toBe(2)
      expect(cells[0]!.props('account').extra?.codex_credits_snapshot?.credits?.balance).toBe('100')
      expect(cells[1]!.text()).toContain('admin.accounts.openaiQuotaReset.refreshCachePersistFailed')
      const usage = wrapper.findAllComponents(AccountUsageCell)[0]!
      usage.vm.$emit('account-updated', { ...usage.props('account'), extra: { ...usage.props('account').extra, codex_reset_credit_snapshot: creditSnapshot(1) } })
      await flushPromises()
      expect(cells[1]!.get('[data-testid="quota-query"]').text()).toContain('count7')
    } finally { wrapper.unmount() }
  })

  it('keeps an Excel live result when mother reset cache refresh fails', async () => {
    const family = quotaFamily()
    listAccounts.mockResolvedValue({ items: family, total: family.length, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView(true, true, false)
    try {
      await flushPromises()
      const cells = wrapper.findAllComponents(OpenAIQuotaResetCell)
      vi.mocked(refreshOpenAIQuota).mockResolvedValue({ fetched_at: 2, cache_persisted: false, rate_limit_reset_credits: { available_count: 7 } })
      await cells[1]!.get('[data-testid="quota-query"]').trigger('click')
      await flushPromises()
      vi.mocked(resetOpenAIQuota).mockResolvedValue({ code: 'success', windows_reset: 1, cache_refreshed: false, account_state_recovered: true, warning_code: 'reset_credit_cache_refresh_failed', account: { ...family[0], extra: { codex_reset_credit_snapshot: creditSnapshot(1) } } } as Awaited<ReturnType<typeof resetOpenAIQuota>>)
      await cells[0]!.get('[data-testid="quota-reset"]').trigger('click')
      cells[0]!.getComponent(ConfirmDialog).vm.$emit('confirm')
      await flushPromises()
      expect(cells[1]!.get('[data-testid="quota-query"]').text()).toContain('count7')
      expect(cells[0]!.get('[data-testid="quota-query"]').text()).not.toMatch(/count\d/)
    } finally { wrapper.unmount() }
  })

  it('keeps lite=1 on the initial list request', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(listAccounts).toHaveBeenCalledWith(
      1,
      20,
      expect.objectContaining({ lite: '1' }),
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
    wrapper.unmount()
  })

  it('keeps existing rows mounted and busy while a manual list refresh is pending', async () => {
    const wrapper = mountView()
    await flushPromises()
    const row = wrapper.get('[data-account-name="compact row"]').element
    let finish: (value: unknown) => void = () => {}
    listAccounts.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await wrapper.get('[data-test="manual-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(false)
    expect(wrapper.get('[data-account-name="compact row"]').element).toBe(row)
    expect(wrapper.find('[aria-busy="true"]').attributes()).toHaveProperty('inert')
    finish({ items: [{ ...listRow, name: 'updated row' }], total: 1, page: 1, page_size: 20, pages: 1 })
    await flushPromises()
    expect(wrapper.get('[data-account-name="updated row"]').element).toBe(row)
    expect(wrapper.find('[aria-busy="true"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('still shows initial loading when no rows are available', async () => {
    let finish: (value: unknown) => void = () => {}
    listAccounts.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(true)
    finish({ items: [listRow], total: 1, page: 1, page_size: 20, pages: 1 })
    await flushPromises()
    wrapper.unmount()
  })

  it('maps group_ids through the group catalog for the table cell', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-test="account-groups"]').text()).toBe('codex')
    wrapper.unmount()
  })

  it('keeps the action menu open during internal scrolling but closes it on table scrolling', async () => {
    const wrapper = mountView(false)
    await flushPromises()

    const trigger = wrapper.findAll('button').find(button => button.text() === 'common.more')!
    await trigger.trigger('click')
    const menu = new DOMWrapper(document.body.querySelector('.action-menu-content')!)
    menu.element.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(wrapper.findComponent(AccountActionMenu).props('show')).toBe(true)

    menu.get('button').element.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(wrapper.findComponent(AccountActionMenu).props('show')).toBe(true)

    wrapper.getComponent(DataTableStub).element.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(wrapper.findComponent(AccountActionMenu).props('show')).toBe(false)
    wrapper.unmount()
  })

  it('keeps lite=1 on automatic ETag refreshes', async () => {
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    const wrapper = mountView()
    await flushPromises()

    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()

    expect(listWithEtag).toHaveBeenCalledWith(
      1,
      20,
      expect.objectContaining({ lite: '1' }),
      expect.objectContaining({ etag: null })
    )
    wrapper.unmount()
  })

  it('loads the full account by id before opening edit, test, and stats actions', async () => {
    const wrapper = mountView()
    await flushPromises()

    const editButton = wrapper.findAll('button').find(button => button.text().includes('common.edit'))
    expect(editButton).toBeTruthy()
    await editButton!.trigger('click')
    await flushPromises()
    expect(getById).toHaveBeenCalledWith(42)
    expect(wrapper.get('[data-test="edit-account"]').text()).toBe('compact row')

    const menu = wrapper.findComponent(AccountActionMenu)
    menu.vm.$emit('test', listRow)
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-test="test-account"]').text()).toBe('compact row')

    menu.vm.$emit('stats', listRow)
    await flushPromises()
    expect(getById).toHaveBeenCalledTimes(3)
    expect(wrapper.get('[data-test="stats-account"]').text()).toBe('compact row')
    wrapper.unmount()
  })

  it('shows the warning and patches the account after a partial Antigravity refresh', async () => {
    refreshCredentials.mockResolvedValue({
      account: { ...fullAccount, name: 'refreshed account' },
      message: 'Token refreshed, but project_id is temporarily unavailable',
      warning: 'missing_project_id_temporary'
    })
    const wrapper = mountView(false)
    await flushPromises()

    wrapper.findComponent(AccountActionMenu).vm.$emit('refresh-token', listRow)
    await flushPromises()

    expect(refreshCredentials).toHaveBeenCalledWith(42)
    expect(wrapper.get('[data-account-name]').attributes('data-account-name')).toBe('refreshed account')
    expect(showWarning).toHaveBeenCalledWith('Token refreshed, but project_id is temporarily unavailable')
    wrapper.unmount()
  })

  it('shows an error and keeps the modal closed when detail loading fails', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    getById.mockRejectedValueOnce(new Error('detail failed'))
    const wrapper = mountView()
    await flushPromises()

    const editButton = wrapper.findAll('button').find(button => button.text().includes('common.edit'))
    await editButton!.trigger('click')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('detail failed')
    expect(wrapper.get('[data-test="edit-account"]').text()).toBe('')
    consoleError.mockRestore()
    wrapper.unmount()
  })
})
