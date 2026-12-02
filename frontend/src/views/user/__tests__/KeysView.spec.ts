import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'

import type { ApiKey, Group } from '@/types'
import { keysAPI } from '@/api'
import KeysView from '../KeysView.vue'
import {
  buildKeyRoutingPayload,
  filterCompatibleRouteIds,
  filterRouteCompatibleGroups,
  getKeyRouteGroupIds,
  mergeKeyRouteGroups,
} from '../keysViewRouting'

const {
  listKeys,
  updateKey,
  getKeyById,
  getPublicSettings,
  getDashboardApiKeysUsage,
  getAvailableGroups,
  getGroupModels,
  getUserGroupRates,
  showError,
  showSuccess,
  copyToClipboard,
  isCurrentStep,
  nextStep,
} = vi.hoisted(() => ({
  listKeys: vi.fn(),
  updateKey: vi.fn(),
  getKeyById: vi.fn(),
  getPublicSettings: vi.fn(),
  getDashboardApiKeysUsage: vi.fn(),
  getAvailableGroups: vi.fn(),
  getGroupModels: vi.fn(),
  getUserGroupRates: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  copyToClipboard: vi.fn(),
  isCurrentStep: vi.fn(),
  nextStep: vi.fn(),
}))

const messages: Record<string, string> = {
  'common.actions': 'Actions',
  'common.name': 'Name',
  'common.refresh': 'Refresh',
  'common.status': 'Status',
  'keys.apiKey': 'API Key',
  'keys.allGroups': 'All Groups',
  'keys.allStatus': 'All Status',
  'keys.columnSettings': 'Column Settings',
  'keys.createKey': 'Create API Key',
  'keys.created': 'Created',
  'keys.expiresAt': 'Expires',
  'keys.group': 'Group',
  'keys.addGroup': 'Add Group',
  'keys.groupRouteQueue': 'Group Route Queue',
  'keys.groupRouteQueueHint': 'Group Route Queue Hint',
  'keys.id': 'ID',
  'keys.currentConcurrency': 'Current Concurrency',
  'keys.concurrencyLimitBadge': 'Concurrency limit {count}',
  'keys.rpmLimitBadge': 'RPM limit {count}',
  'keys.lastUsedAt': 'Last Used',
  'keys.lastUsedIP': 'Last Used IP',
  'keys.rateLimitColumn': 'Rate Limit',
  'keys.searchPlaceholder': 'Search name or key...',
  'keys.status.active': 'Active',
  'keys.status.expired': 'Expired',
  'keys.status.inactive': 'Inactive',
  'keys.status.quota_exhausted': 'Quota exhausted',
  'keys.usage': 'Usage',
}

vi.mock('@/api', () => ({
  keysAPI: {
    list: listKeys,
    create: vi.fn(),
    update: updateKey,
    getById: getKeyById,
    delete: vi.fn(),
    toggleStatus: vi.fn(),
  },
  authAPI: {
    getPublicSettings,
  },
  usageAPI: {
    getDashboardApiKeysUsage,
  },
  userGroupsAPI: {
    getAvailable: getAvailableGroups,
    getModels: getGroupModels,
    getUserGroupRates,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({
    isCurrentStep,
    nextStep,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard,
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => (messages[key] ?? key).replace(/\{(\w+)\}/g, (match, name: string) => String(params?.[name] ?? match)),
    }),
  }
})

const createApiKey = (): ApiKey => ({
  id: 1,
  user_id: 1,
  key: 'sk-test-key',
  name: 'test-key',
  group_id: null,
  status: 'active',
  ip_whitelist: [],
  ip_blacklist: [],
  last_used_at: null,
  last_used_ip: null,
  quota: 0,
  quota_used: 0,
  expires_at: null,
  created_at: '2026-06-27T00:00:00Z',
  updated_at: '2026-06-27T00:00:00Z',
  current_concurrency: 3,
  concurrency_limit: 0,
  rpm_limit: 0,
  rate_limit_5h: 0,
  rate_limit_1d: 0,
  rate_limit_7d: 0,
  usage_5h: 0,
  usage_1d: 0,
  usage_7d: 0,
  window_5h_start: null,
  window_1d_start: null,
  window_7d_start: null,
  reset_5h_at: null,
  reset_1d_at: null,
  reset_7d_at: null,
})

const baseGroup = (overrides: Partial<Group>): Group => ({
  id: 1,
  name: 'standard',
  description: null,
  platform: 'anthropic',
  rate_multiplier: 1,
  is_exclusive: false,
  status: 'active',
  subscription_type: 'standard',
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides
})

const baseKey = (overrides: Partial<ApiKey>): ApiKey => ({
  ...createApiKey(),
  key: 'sk-test',
  name: 'test',
  group_id: 1,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides
})

const AppLayoutStub = {
  template: '<div><slot /></div>',
}

const BaseDialogStub = {
  name: 'BaseDialog',
  props: ['show', 'title', 'closeOnEscape', 'showCloseButton'],
  emits: ['close'],
  template: '<div v-if="show" role="dialog"><button v-if="showCloseButton !== false" data-test="close-dialog" @click="$emit(\'close\')">Close</button><slot /><slot name="footer" /></div>',
}

const TablePageLayoutStub = {
  template: `
    <div>
      <slot name="filters" />
      <slot name="actions" />
      <slot name="table" />
      <slot name="pagination" />
    </div>
  `,
}

const DataTableStub = {
  name: 'DataTable',
  props: { columns: Array, data: Array, selectedKeys: Array, selectable: Boolean, loading: Boolean },
  emits: ['sort', 'update:selectedKeys'],
  template: `
    <div>
      <div data-test="columns">{{ columns.map((col) => col.key).join(',') }}</div>
      <div data-test="columns-meta">{{ JSON.stringify(columns.map((col) => ({ key: col.key, sortable: !!col.sortable }))) }}</div>
      <button data-test="sort-current-concurrency" @click="$emit('sort', 'current_concurrency', 'asc')">
        Sort Current Concurrency
      </button>
      <div v-for="row in data" :key="row.id">
        <div
          v-if="columns.some((col) => col.key === 'id')"
          data-test="key-id"
        >
          <slot name="cell-id" :value="row.id" :row="row" />
        </div>
        <slot name="cell-name" :value="row.name" :row="row" />
        <slot name="cell-group" :row="row" />
        <slot name="cell-actions" :row="row" />
        <div data-test="current-concurrency">
          <slot name="cell-current_concurrency" :value="row.current_concurrency" :row="row" />
        </div>
        <div data-test="usage">
          <slot name="cell-usage" :row="row" />
        </div>
        <div
          v-if="columns.some((col) => col.key === 'last_used_ip')"
          data-test="last-used-ip"
        >
          <slot name="cell-last_used_ip" :value="row.last_used_ip" :row="row" />
        </div>
      </div>
      <slot name="empty" />
    </div>
  `,
}

const SelectStub = {
  name: 'Select',
  props: ['modelValue', 'options'],
  emits: ['update:modelValue'],
  template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"></select>',
}

const SearchInputStub = {
  name: 'SearchInput',
  props: ['modelValue'],
  emits: ['update:modelValue', 'search'],
  template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

const PaginationStub = {
  name: 'Pagination',
  props: ['page', 'total', 'pageSize'],
  emits: ['update:page', 'update:pageSize'],
  template: `
    <div>
      <button data-test="page-size-50" @click="$emit('update:pageSize', 50)">50</button>
      <button data-test="page-2" @click="$emit('update:page', 2)">Page 2</button>
    </div>
  `,
}

const IconStub = {
  props: ['name'],
  template: '<span data-test="icon">{{ name }}</span>',
}

const mountView = async () => {
  const wrapper = mount(KeysView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        Pagination: PaginationStub,
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        EmptyState: true,
        Select: SelectStub,
        SearchInput: SearchInputStub,
        Icon: IconStub,
        ModelIcon: true,
        UseKeyModal: true,
        BulkEditKeysModal: true,
        EndpointPopover: true,
        GroupBadge: { name: 'GroupBadge', props: ['name', 'unavailable'], template: '<span>{{ name }}</span>' },
        VueDraggable: { name: 'VueDraggable', props: ['modelValue', 'disabled'], emits: ['update:modelValue'], template: '<div><slot /></div>' },
        Teleport: true,
      },
    },
  })
  await flushPromises()
  await nextTick()
  return wrapper
}

const visibleColumnKeys = (wrapper: VueWrapper) =>
  wrapper.get('[data-test="columns"]').text().split(',').filter(Boolean)

const visibleColumnMeta = (wrapper: VueWrapper): Array<{ key: string; sortable: boolean }> =>
  JSON.parse(wrapper.get('[data-test="columns-meta"]').text())

const getButtonByText = (wrapper: VueWrapper, text: string) => {
  const button = wrapper.findAll('button').find((item) => item.text().includes(text))
  if (!button) {
    throw new Error(`Button not found: ${text}`)
  }
  return button
}

const expectOrderedSelectionUI = (wrapper: VueWrapper) => {
  expect(wrapper.findComponent({ name: 'OrderedKeyGroupPicker' }).exists()).toBe(true)
  expect(wrapper.find('[data-tour="key-form-group"]').exists()).toBe(false)
  expect(wrapper.find('[data-testid="key-group-default"]').exists()).toBe(false)
  expect(wrapper.text()).not.toMatch(/默认计费|default billing|keys\.defaultBillingGroup/i)
}

const expectUnfilteredProviders = (wrapper: VueWrapper, name = 'key-provider') => {
  const buttons = wrapper.findAll(`button[name="${name}"]`)
  expect(buttons).toHaveLength(4)
  expect(buttons.every((button) => button.attributes('aria-pressed') === 'false')).toBe(true)
  expect(wrapper.findComponent({ name: 'OrderedKeyGroupPicker' }).props('provider')).toBeNull()
}

describe('user KeysView column settings', () => {
  beforeEach(() => {
    localStorage.clear()

    listKeys.mockReset()
    updateKey.mockReset()
    getKeyById.mockReset()
    vi.mocked(keysAPI.delete).mockReset()
    vi.mocked(keysAPI.create).mockReset()
    getPublicSettings.mockReset()
    getDashboardApiKeysUsage.mockReset()
    getAvailableGroups.mockReset()
    getGroupModels.mockReset().mockImplementation(async (id: number) => ({ group_id: id, models: [`available-model-${id}`] }))
    getUserGroupRates.mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    copyToClipboard.mockReset()
    isCurrentStep.mockReset()
    nextStep.mockReset()

    listKeys.mockResolvedValue({
      items: [createApiKey()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    getPublicSettings.mockResolvedValue({})
    getDashboardApiKeysUsage.mockResolvedValue({ stats: {} })
    getAvailableGroups.mockResolvedValue([])
    getUserGroupRates.mockResolvedValue({})
    isCurrentStep.mockReturnValue(false)
  })

  it.each([
    { initialStatus: 'quota_exhausted', status: 'active', formStatus: 'active' },
    { initialStatus: 'inactive', status: 'inactive', formStatus: 'inactive' },
    { initialStatus: 'active', status: 'active', formStatus: 'inactive' },
  ] as const)('syncs quota reset from $initialStatus to $status with form status $formStatus', async ({ initialStatus, status, formStatus }) => {
    const key: ApiKey = {
      ...createApiKey(), group_id: 1, quota: 10, quota_used: 10,
      status: initialStatus,
    }
    listKeys.mockResolvedValueOnce({ items: [key], total: 1, page: 1, page_size: 20, pages: 1 })
    updateKey.mockResolvedValue({ ...key, status, quota_used: 0 })
    const wrapper = await mountView()
    await getButtonByText(wrapper, 'common.edit').trigger('click')
    await wrapper.get('[data-tour="key-form-name"]').setValue('Unsaved name')
    const statusSelect = wrapper.findAllComponents({ name: 'Select' })
      .find((select) => select.props('options').length === 2 &&
        select.props('options')[0].value === 'active')!
    statusSelect.vm.$emit('update:modelValue', 'inactive')
    await wrapper.get('button[title="keys.resetQuotaUsed"]').trigger('click')
    const confirmation = wrapper.findAllComponents({ name: 'ConfirmDialog' })
      .find((dialog) => dialog.props('title') === 'keys.resetQuotaTitle')!
    confirmation.vm.$emit('confirm')
    await flushPromises()

    expect(updateKey).toHaveBeenNthCalledWith(1, key.id, { reset_quota: true })
    expect(wrapper.findComponent({ name: 'DataTable' }).props('data')[0])
      .toMatchObject({ status, quota_used: 0 })
    expect(statusSelect.props('modelValue')).toBe(formStatus)
    expect((wrapper.get('[data-tour="key-form-name"]').element as HTMLInputElement).value)
      .toBe('Unsaved name')

    await wrapper.get('#key-form').trigger('submit')
    await flushPromises()
    expect(updateKey).toHaveBeenNthCalledWith(2, key.id, expect.objectContaining({ name: 'Unsaved name', status: formStatus }))
    wrapper.unmount()
  })

  it('uses the default API key columns with low-frequency columns hidden', async () => {
    const wrapper = await mountView()

    expect(visibleColumnKeys(wrapper)).toEqual([
      'name',
      'key',
      'group',
      'current_concurrency',
      'usage',
      'expires_at',
      'status',
      'created_at',
      'actions',
    ])
    expect(visibleColumnKeys(wrapper)).not.toContain('rate_limit')
    expect(visibleColumnKeys(wrapper)).not.toContain('last_used_at')
    expect(visibleColumnKeys(wrapper)).not.toContain('last_used_ip')
    expect(visibleColumnKeys(wrapper)).not.toContain('id')
  })

  it('opens bulk editing with only selected visible keys', async () => {
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    expect(table.props('selectable')).toBe(true)
    table.vm.$emit('update:selectedKeys', [1, 99])
    await nextTick()
    await wrapper.get('[data-test="bulk-edit-keys"]').trigger('click')
    const modal = wrapper.findComponent({ name: 'BulkEditKeysModal' })
    expect(modal.props('show')).toBe(true)
    expect(modal.props('selectedKeys').map((key: ApiKey) => key.id)).toEqual([1])
    wrapper.unmount()
  })

  it.each(['filter', 'page size', 'sort'])('clears selection on %s changes', async (change) => {
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1])
    await nextTick()
    if (change === 'filter') {
      wrapper.findComponent({ name: 'SearchInput' }).vm.$emit('search')
    } else if (change === 'page size') {
      await wrapper.get('[data-test="page-size-50"]').trigger('click')
    } else {
      table.vm.$emit('sort', 'created_at', 'asc')
    }
    await flushPromises()
    expect(table.props('selectedKeys')).toEqual([])
    expect(wrapper.find('[data-test="bulk-edit-keys"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('removes successful keys from the selection and refreshes the table', async () => {
    listKeys.mockResolvedValue({
      items: [createApiKey(), { ...createApiKey(), id: 2, name: 'Second' }],
      total: 2, pages: 1
    })
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1, 2])
    await nextTick()
    await wrapper.get('[data-test="bulk-edit-keys"]').trigger('click')
    wrapper.findComponent({ name: 'BulkEditKeysModal' }).vm.$emit('updated', [1])
    await flushPromises()
    expect(listKeys).toHaveBeenCalledTimes(2)
    expect(table.props('selectedKeys')).toEqual([2])
    wrapper.unmount()
  })

  it('drops keys that are no longer visible after a refresh', async () => {
    const wrapper = await mountView()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1])
    await nextTick()
    listKeys.mockResolvedValue({ items: [], total: 0, pages: 0 })
    await wrapper.get('button[title="Refresh"]').trigger('click')
    await flushPromises()
    expect(table.props('selectedKeys')).toEqual([])
    wrapper.unmount()
  })

  it('shows a hidden column when toggled and persists the preference', async () => {
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await getButtonByText(wrapper, 'Rate Limit').trigger('click')
    await nextTick()

    expect(visibleColumnKeys(wrapper)).toContain('rate_limit')
    expect(localStorage.getItem('api-key-hidden-columns')).toBe(
      JSON.stringify(['id', 'last_used_at', 'last_used_ip'])
    )
    expect(localStorage.getItem('api-key-column-settings-version')).toBe('3')
  })

  it('shows the API key ID column when toggled', async () => {
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await getButtonByText(wrapper, 'ID').trigger('click')
    await nextTick()

    expect(visibleColumnKeys(wrapper)).toContain('id')
    expect(wrapper.get('[data-test="key-id"]').text()).toBe('#1')
    expect(visibleColumnMeta(wrapper).find((column) => column.key === 'id')?.sortable).toBe(true)
  })

  it('shows the last used IP column when toggled', async () => {
    listKeys.mockResolvedValueOnce({
      items: [{ ...createApiKey(), last_used_ip: '203.0.113.10' }],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await getButtonByText(wrapper, 'Last Used IP').trigger('click')
    await nextTick()

    expect(visibleColumnKeys(wrapper)).toContain('last_used_ip')
    expect(wrapper.get('[data-test="last-used-ip"]').text()).toBe('203.0.113.10')
  })

  it('restores column preferences from localStorage on mount', async () => {
    localStorage.setItem('api-key-hidden-columns', JSON.stringify(['group', 'created_at']))
    localStorage.setItem('api-key-column-settings-version', '1')

    const wrapper = await mountView()

    expect(visibleColumnKeys(wrapper)).toEqual([
      'name',
      'key',
      'current_concurrency',
      'usage',
      'rate_limit',
      'expires_at',
      'status',
      'last_used_at',
      'actions',
    ])
    expect(localStorage.getItem('api-key-hidden-columns')).toBe(
      JSON.stringify(['group', 'created_at', 'last_used_ip', 'id'])
    )
    expect(localStorage.getItem('api-key-column-settings-version')).toBe('3')
  })

  it('does not include always-visible columns in the toggleable menu', async () => {
    const wrapper = await mountView()

    await wrapper.get('button[title="Column Settings"]').trigger('click')
    await nextTick()

    const columnMenuText = wrapper.text()
    expect(columnMenuText).toContain('API Key')
    expect(columnMenuText).toContain('ID')
    expect(columnMenuText).toContain('Current Concurrency')
    expect(columnMenuText).toContain('Rate Limit')
    expect(columnMenuText).toContain('Last Used IP')
    expect(columnMenuText).not.toContain('Name')
    expect(columnMenuText).not.toContain('Actions')
  })

  it('renders the current concurrency value', async () => {
    const wrapper = await mountView()

    expect(wrapper.get('[data-test="current-concurrency"]').text()).toBe('3')
  })

  it('marks current concurrency as sortable', async () => {
    const wrapper = await mountView()

    const currentConcurrencyColumn = visibleColumnMeta(wrapper).find(
      (column) => column.key === 'current_concurrency'
    )
    expect(currentConcurrencyColumn?.sortable).toBe(true)
  })

  it('builds a cross-platform queue from filtered candidates without duplicates', async () => {
    getAvailableGroups.mockResolvedValue([
      baseGroup({ id: 1, name: 'Anthropic', platform: 'anthropic' }),
      baseGroup({ id: 2, name: 'OpenAI', platform: 'openai' }),
      baseGroup({ id: 3, name: 'Gemini', platform: 'gemini' }),
    ])
    const wrapper = await mountView()
    await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
    for (const [provider, id] of [['anthropic', 1], ['openai', 2], ['other', 3]] as const) {
      await wrapper.get(`button[name="key-provider"][value="${provider}"]`).trigger('click')
      await wrapper.get(`[data-testid="key-group-add"][data-group-id="${id}"]`).trigger('click')
    }
    expect(wrapper.get('[data-testid="key-group-selected"]').findAll('[data-group-id]').map((row) => Number(row.attributes('data-group-id')))).toEqual([1, 2, 3])
    expect(wrapper.findAll('[data-testid="key-group-add"]')).toHaveLength(0)
    expect(wrapper.find('[data-tour="key-form-provider"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it.each([
    { key: 'current_concurrency', order: 'asc' },
    { key: 'group', order: 'asc' },
    { key: 'group', order: 'desc' },
  ] as const)('keeps filters and resets pagination and selection when sorting $key $order', async ({ key, order }) => {
    getAvailableGroups.mockResolvedValue([{ id: 42, name: 'OpenAI' }])
    const wrapper = await mountView()

    await wrapper.get('[data-test="page-size-50"]').trigger('click')
    await flushPromises()

    await wrapper.findComponent({ name: 'SearchInput' }).vm.$emit('update:modelValue', 'target')
    await wrapper.findComponent({ name: 'SearchInput' }).vm.$emit('search')
    await flushPromises()

    const selects = wrapper.findAllComponents({ name: 'Select' })
    await selects[0].vm.$emit('update:modelValue', 42)
    await flushPromises()
    await selects[1].vm.$emit('update:modelValue', 'active')
    await flushPromises()

    await wrapper.get('[data-test="page-2"]').trigger('click')
    await flushPromises()
    const table = wrapper.findComponent({ name: 'DataTable' })
    table.vm.$emit('update:selectedKeys', [1])
    await nextTick()
    expect(table.props('selectedKeys')).toEqual([1])
    expect(visibleColumnMeta(wrapper).find((column) => column.key === key)?.sortable).toBe(true)
    listKeys.mockClear()

    table.vm.$emit('sort', key, order)
    await flushPromises()

    expect(table.props('selectedKeys')).toEqual([])
    expect(listKeys).toHaveBeenLastCalledWith(
      1,
      50,
      {
        search: 'target',
        status: 'active',
        group_id: 42,
        sort_by: key,
        sort_order: order,
      },
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
  })

  describe('provider filtering and routing forms', () => {
    const platforms: Group['platform'][] = ['anthropic', 'openai', 'kimi', 'zhipu', 'deepseek', 'minimax', 'gemini', 'grok', 'antigravity', 'composite', 'opencode_go', 'typesafe', 'kiro', 'command_code', 'cline']
    const availableGroups = platforms.map((platform, index) => baseGroup({
      id: index + 1, name: `Shared group ${index + 1}`, platform
    }))
    const picker = (wrapper: VueWrapper) => wrapper.findComponent({ name: 'OrderedKeyGroupPicker' })
    const candidateIds = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="key-group-add"]').map((row) => Number(row.attributes('data-group-id')))
    const chooseProvider = (wrapper: VueWrapper, value: string) => wrapper.get(`button[name="key-provider"][value="${value}"]`).trigger('click')
    const openCreate = async () => {
      const wrapper = await mountView()
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      return wrapper
    }

    beforeEach(() => {
      getAvailableGroups.mockResolvedValue(availableGroups)
    })

    it('defaults model restrictions off, selects all on enable and requires a remaining selection for submission', async () => {
      const wrapper = await openCreate()
      const toggle = wrapper.get('[data-testid="key-model-allowlist-toggle"]')
      expect(toggle.attributes('aria-checked')).toBe('false')
      await wrapper.get('[data-tour="key-form-name"]').setValue('Restricted key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('button[aria-pressed][data-testid="key-group-model-tag"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="key-model-selection-toolbar"]').exists()).toBe(false)
      await toggle.trigger('click')
      expect(toggle.attributes('aria-checked')).toBe('true')
      expect(wrapper.get<HTMLButtonElement>('button[aria-pressed][data-testid="key-group-model-tag"]').attributes('aria-pressed')).toBe('true')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      await wrapper.get('button[aria-pressed][data-testid="key-group-model-tag"]').trigger('click')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
      await wrapper.get('#key-form').trigger('submit')
      expect(showError).toHaveBeenCalledWith('keys.modelAllowlistRequired')
      expect(keysAPI.create).not.toHaveBeenCalled()
      await wrapper.get('button[aria-pressed][data-testid="key-group-model-tag"]').trigger('click')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      vi.mocked(keysAPI.create).mockResolvedValue(createApiKey())
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(vi.mocked(keysAPI.create).mock.calls[0][9]).toEqual({ enabled: true, models: ['available-model-1'] })
      wrapper.unmount()
    })

    it('creates an allowlist with the exact prefixed public model ID', async () => {
      getGroupModels.mockImplementation(async (id: number) => ({ group_id: id, models: [' foo ', ' models/foo '] }))
      const wrapper = await openCreate()
      await wrapper.get('[data-tour="key-form-name"]').setValue('Prefixed model key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      expect(wrapper.get<HTMLButtonElement>('button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="models/foo"]').attributes('aria-pressed')).toBe('true')
      await wrapper.get('button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="foo"]').trigger('click')
      expect(wrapper.get<HTMLButtonElement>('button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="foo"]').attributes('aria-pressed')).toBe('false')
      vi.mocked(keysAPI.create).mockResolvedValue(createApiKey())
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(vi.mocked(keysAPI.create).mock.calls[0][9]).toEqual({ enabled: true, models: ['models/foo'] })
      wrapper.unmount()
    })

    it.each(['foo', 'models/foo'])('restores and saves the exact %s public model ID without selecting the other', async (selected) => {
      const other = selected === 'foo' ? 'models/foo' : 'foo'
      const key = baseKey({ model_allowlist: { enabled: true, models: [selected] } })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      getGroupModels.mockImplementation(async (id: number) => ({ group_id: id, models: ['foo', 'models/foo'] }))
      updateKey.mockResolvedValue(key)
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(wrapper.get<HTMLButtonElement>(`button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="${selected}"]`).attributes('aria-pressed')).toBe('true')
      expect(wrapper.get<HTMLButtonElement>(`button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="${other}"]`).attributes('aria-pressed')).toBe('false')
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: true, models: [selected] })
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ model_allowlist: { enabled: true, models: [selected] } }))
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(wrapper.get<HTMLButtonElement>(`button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="${selected}"]`).attributes('aria-pressed')).toBe('true')
      expect(wrapper.get<HTMLButtonElement>(`button[aria-pressed][data-testid="key-group-model-tag"][data-model-id="${other}"]`).attributes('aria-pressed')).toBe('false')
      wrapper.unmount()
    })

    it('submits retained model choices with restrictions disabled and resets the next create draft', async () => {
      const wrapper = await openCreate()
      await wrapper.get('[data-tour="key-form-name"]').setValue('Unrestricted key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      expect(wrapper.find('button[aria-pressed][data-testid="key-group-model-tag"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="key-model-selection-toolbar"]').exists()).toBe(false)
      vi.mocked(keysAPI.create).mockResolvedValue(createApiKey())
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(vi.mocked(keysAPI.create).mock.calls[0][9]).toEqual({ enabled: false, models: ['available-model-1'] })
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: false, models: [] })
      wrapper.unmount()
    })

    it('restores model restrictions after refresh and keeps choices through group changes and preview errors', async () => {
      const key = baseKey({ model_allowlist: { enabled: true, models: ['available-model-1', 'historical-model'] } })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      getGroupModels.mockRejectedValueOnce(new Error('Inventory unavailable'))
      const wrapper = await mountView()
      expect(wrapper.get('[data-testid="key-model-allowlist-badge"]').exists()).toBe(true)
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(wrapper.get('[data-testid="key-model-allowlist-toggle"]').attributes('aria-checked')).toBe('true')
      expect(wrapper.get('[data-testid="key-model-unavailable"]').text()).toContain('available-model-1')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
      await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
      await flushPromises()
      expect(picker(wrapper).props('modelAllowlist')).toEqual(key.model_allowlist)
      expect(wrapper.get('[data-testid="key-model-unavailable"]').text()).toContain('historical-model')
      updateKey.mockResolvedValue(key)
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({
        group_id: 2, billing_group_ids: [2], model_allowlist: key.model_allowlist
      }))
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(picker(wrapper).props('modelAllowlist')).toEqual(key.model_allowlist)
      expect(wrapper.get<HTMLButtonElement>('button[aria-pressed][data-testid="key-group-model-tag"]').attributes('aria-pressed')).toBe('true')
      wrapper.unmount()
    })

    it('keeps edit choices isolated on cancellation and submits an explicit disabled configuration', async () => {
      const key = baseKey({ model_allowlist: { enabled: true, models: ['available-model-1'] } })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="key-model-clear"]').trigger('click')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
      expect(key.model_allowlist).toEqual({ enabled: true, models: ['available-model-1'] })
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(wrapper.get<HTMLButtonElement>('button[aria-pressed][data-testid="key-group-model-tag"]').attributes('aria-pressed')).toBe('true')
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      updateKey.mockResolvedValue({ ...key, model_allowlist: { enabled: false, models: ['available-model-1'] } })
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ model_allowlist: { enabled: false, models: ['available-model-1'] } }))
      expect(key.model_allowlist?.enabled).toBe(true)
      wrapper.unmount()
    })

    it('classifies all configured platforms and retains the complete table filter', async () => {
      const wrapper = await openCreate()
      expectOrderedSelectionUI(wrapper)
      expectUnfilteredProviders(wrapper)
      expect(candidateIds(wrapper)).toEqual(availableGroups.map((group) => group.id))
      await chooseProvider(wrapper, 'anthropic')
      expect(candidateIds(wrapper)).toEqual([1])
      await chooseProvider(wrapper, 'openai')
      expect(candidateIds(wrapper)).toEqual([2])
      await chooseProvider(wrapper, 'domestic')
      expect(candidateIds(wrapper)).toEqual([3, 4, 5, 6])
      await chooseProvider(wrapper, 'other')
      expect(candidateIds(wrapper)).toEqual([7, 8, 9, 10, 11, 12, 13, 14, 15])
      expect(wrapper.findAllComponents({ name: 'Select' })[0].props('options')).toHaveLength(17)
      wrapper.unmount()
    })

    it.each(['create', 'edit', 'quick'])('opens %s unfiltered and restores all candidates when toggling a provider off', async (entry) => {
      const key = baseKey({ group_id: 1, multi_group_routing_enabled: true, group_route: { group_ids: [1, 2, 99] } })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      const wrapper = await mountView()
      if (entry === 'create') {
        await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      } else if (entry === 'edit') {
        await getButtonByText(wrapper, 'common.edit').trigger('click')
      } else {
        await wrapper.get('[data-testid="key-group-trigger-1"]').trigger('click')
      }
      const providerName = entry === 'quick' ? 'quick-key-provider' : 'key-provider'
      expectUnfilteredProviders(wrapper, providerName)
      const initialIds = entry === 'create' ? [] : [1, 2, 99]
      expect(candidateIds(wrapper)).toEqual(availableGroups.filter((group) => !initialIds.includes(group.id)).map((group) => group.id))
      if (entry === 'create') {
        await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
        await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
      }
      const selected = entry === 'create' ? [1, 2] : initialIds
      const domestic = wrapper.get(`button[name="${providerName}"][value="domestic"]`)
      await domestic.trigger('click')
      expect(domestic.attributes('aria-pressed')).toBe('true')
      expect(candidateIds(wrapper)).toEqual([3, 4, 5, 6])
      expect(picker(wrapper).props('modelValue')).toEqual(selected)
      await wrapper.get('[data-testid="key-group-search"]').setValue('Shared group 4')
      expect(candidateIds(wrapper)).toEqual([4])
      await domestic.trigger('click')
      expectUnfilteredProviders(wrapper, providerName)
      expect(candidateIds(wrapper)).toEqual([4])
      await wrapper.get('[data-testid="key-group-search"]').setValue('')
      expect(candidateIds(wrapper)).toEqual(availableGroups.filter((group) => !selected.includes(group.id)).map((group) => group.id))
      expect(picker(wrapper).props('modelValue')).toEqual(selected)
      expect(keysAPI.create).not.toHaveBeenCalled()
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it.each(['create', 'edit', 'quick'])('previews the entire selected queue below the %s picker independently of candidate filters', async (entry) => {
      const key = baseKey({ group_id: 1, multi_group_routing_enabled: true, group_route: { group_ids: [1, 2, 99] } })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      const wrapper = await mountView()
      expect(getGroupModels).not.toHaveBeenCalled()
      if (entry === 'create') {
        await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
        expect(wrapper.find('[data-testid="key-group-model-preview"]').exists()).toBe(false)
        await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
        await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
      } else if (entry === 'edit') {
        await getButtonByText(wrapper, 'common.edit').trigger('click')
      } else {
        await wrapper.get('[data-testid="key-group-trigger-1"]').trigger('click')
      }
      await flushPromises()
      const ids = entry === 'create' ? [1, 2] : [1, 2, 99]
      const modelIds = () => wrapper.findAll('[data-testid="key-group-model-card"]').map((card) => Number(card.attributes('data-group-id')))
      expect(modelIds()).toEqual(ids)
      expect(getGroupModels.mock.calls.map((call) => call[0])).toEqual([1, 2])
      const providerName = entry === 'quick' ? 'quick-key-provider' : 'key-provider'
      await wrapper.get(`button[name="${providerName}"][value="other"]`).trigger('click')
      await wrapper.get('[data-testid="key-group-search"]').setValue('no matching candidates')
      expect(candidateIds(wrapper)).toEqual([])
      expect(modelIds()).toEqual(ids)
      expect(wrapper.findAll('[data-testid="key-group-model-tag"]').map((tag) => tag.text())).toEqual(['available-model-1', 'available-model-2'])
      await wrapper.findAll('[data-testid="key-group-move-up"]')[1].trigger('click')
      expect(modelIds()).toEqual(entry === 'create' ? [2, 1] : [2, 1, 99])
      expect(getGroupModels).toHaveBeenCalledTimes(2)
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      expect(wrapper.find('[data-testid="key-group-model-preview"]').exists()).toBe(false)
      expect(updateKey).not.toHaveBeenCalled()
      expect(keysAPI.create).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('isolates late model responses when closing a quick editor and opening another key with the same group', async () => {
      const firstKey = baseKey({ id: 1, group_id: 1 })
      const secondKey = baseKey({ id: 2, group_id: 1 })
      listKeys.mockResolvedValue({ items: [firstKey, secondKey], total: 2, pages: 1 })
      let finishFirst!: (value: { group_id: number; models: string[] }) => void
      let finishSecond!: (value: { group_id: number; models: string[] }) => void
      getGroupModels.mockReturnValueOnce(new Promise((resolve) => { finishFirst = resolve }))
        .mockReturnValueOnce(new Promise((resolve) => { finishSecond = resolve }))
      const wrapper = await mountView()
      await wrapper.get('[data-testid="key-group-trigger-1"]').trigger('click')
      const firstSignal = getGroupModels.mock.calls[0][1].signal as AbortSignal
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      expect(firstSignal.aborted).toBe(true)
      await wrapper.get('[data-testid="key-group-trigger-2"]').trigger('click')
      finishSecond({ group_id: 1, models: ['second-key-model'] })
      await flushPromises()
      finishFirst({ group_id: 1, models: ['late-first-key-model'] })
      await flushPromises()
      expect(wrapper.findAll('[data-testid="key-group-model-tag"]').map((tag) => tag.text())).toEqual(['second-key-model'])
      expect(getGroupModels).toHaveBeenCalledTimes(2)
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('keeps model failures local and submits the original routing fields', async () => {
      getGroupModels.mockRejectedValueOnce(new Error('Inventory unavailable'))
      const wrapper = await openCreate()
      await wrapper.get('[data-tour="key-form-name"]').setValue('Routed without preview')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await flushPromises()
      expect(wrapper.get('[data-testid="key-group-model-preview"]').text()).toContain('keys.groupModelsError')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      expect(showError).not.toHaveBeenCalled()
      vi.mocked(keysAPI.create).mockResolvedValue(createApiKey())
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(vi.mocked(keysAPI.create).mock.calls[0].slice(0, 2)).toEqual(['Routed without preview', 1])
      expect(vi.mocked(keysAPI.create).mock.calls[0][8]).toEqual({ multi_group_routing_enabled: true, billing_group_ids: [1] })
      wrapper.unmount()
    })

    it('retains the selected queue across provider and search filters and appends new choices', async () => {
      const wrapper = await openCreate()
      await wrapper.get('[data-tour="key-form-name"]').setValue('My key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await chooseProvider(wrapper, 'domestic')
      expect(picker(wrapper).props('modelValue')).toEqual([1])
      expect(candidateIds(wrapper)).toEqual([3, 4, 5, 6])
      await wrapper.get('[data-testid="key-group-search"]').setValue('no match')
      expect(candidateIds(wrapper)).toEqual([])
      expect(wrapper.get('[data-testid="key-group-selected"]').text()).toContain('Shared group 1')
      await wrapper.get('[data-testid="key-group-search"]').setValue('')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="5"]').trigger('click')
      vi.mocked(keysAPI.create).mockResolvedValue({ ...createApiKey(), group_id: 1 })
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(keysAPI.create).toHaveBeenCalledOnce()
      expect(vi.mocked(keysAPI.create).mock.calls[0].slice(0, 2)).toEqual(['My key', 1])
      expect(vi.mocked(keysAPI.create).mock.calls[0][8]).toEqual({ multi_group_routing_enabled: true, billing_group_ids: [1, 5] })
      wrapper.unmount()
    })

    it('starts unfiltered with a single available category and disables empty categories', async () => {
      getAvailableGroups.mockResolvedValue([availableGroups[5]])
      const wrapper = await openCreate()
      expectUnfilteredProviders(wrapper)
      expect(wrapper.get('[data-tour="key-form-provider"]').text()).toContain('keys.providerHints.all')
      expect(wrapper.get<HTMLButtonElement>('button[value="anthropic"]').element.disabled).toBe(true)
      expect(candidateIds(wrapper)).toEqual([6])
      wrapper.unmount()
    })

    it('requires selection and shows the empty state when no groups are available', async () => {
      getAvailableGroups.mockResolvedValue([])
      const wrapper = await openCreate()
      expect(wrapper.get('[data-tour="key-form-provider"]').text()).toContain('common.noGroupsAvailable')
      expect(candidateIds(wrapper)).toEqual([])
      expect(wrapper.findAll<HTMLButtonElement>('button[name="key-provider"]').every((input) => input.element.disabled)).toBe(true)
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
      await wrapper.get('#key-form').trigger('submit')
      expect(showError).toHaveBeenCalledWith('keys.groupRequired')
      expect(keysAPI.create).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it.each(['create', 'edit'])('requires a group after clearing the %s queue', async (entry) => {
      listKeys.mockResolvedValue({ items: [baseKey({ group_id: 1 })], total: 1, pages: 1 })
      const wrapper = await mountView()
      if (entry === 'create') {
        await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
        await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      } else {
        await getButtonByText(wrapper, 'common.edit').trigger('click')
      }
      await wrapper.get('[data-testid="key-group-remove"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([])
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
      await wrapper.get('#key-form').trigger('submit')
      expect(showError).toHaveBeenCalledWith('keys.groupRequired')
      expect(keysAPI.create).not.toHaveBeenCalled()
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('stays unfiltered when groups arrive after opening', async () => {
      let resolveGroups!: (value: Group[]) => void
      getAvailableGroups.mockReturnValue(new Promise((resolve) => { resolveGroups = resolve }))
      const wrapper = await openCreate()
      expectUnfilteredProviders(wrapper)
      resolveGroups([availableGroups[1], availableGroups[2]])
      await flushPromises()
      expectUnfilteredProviders(wrapper)
      expect(candidateIds(wrapper)).toEqual([2, 3])
      wrapper.unmount()
    })

    it.each([1, 2])('creates an ordered route with %s group(s) and routing enabled', async (count) => {
      const wrapper = await openCreate()
      await wrapper.get('[data-tour="key-form-name"]').setValue('Routed key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      if (count === 2) {
        await chooseProvider(wrapper, 'openai')
        await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
        await wrapper.findAll('[data-testid="key-group-move-up"]')[1].trigger('click')
      }
      await chooseProvider(wrapper, 'other')
      const ids = count === 2 ? [2, 1] : [1]
      expect(picker(wrapper).props('modelValue')).toEqual(ids)
      expectOrderedSelectionUI(wrapper)
      vi.mocked(keysAPI.create).mockResolvedValue({ ...createApiKey(), group_id: ids[0] })
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      const args = vi.mocked(keysAPI.create).mock.calls[0]
      expect(args.slice(0, 2)).toEqual(['Routed key', ids[0]])
      expect(args[8]).toEqual({ multi_group_routing_enabled: true, billing_group_ids: ids })
      wrapper.unmount()
    })

    it('resets create drafts and opens a historical single key in the same ordered picker', async () => {
      const key = baseKey({ group_id: 2, group: availableGroups[1], multi_group_routing_enabled: false })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      const wrapper = await openCreate()
      await chooseProvider(wrapper, 'domestic')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="5"]').trigger('click')
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      expectUnfilteredProviders(wrapper)
      expect(candidateIds(wrapper)).toEqual(availableGroups.map((group) => group.id))
      expect(picker(wrapper).props('modelValue')).toEqual([])
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expectOrderedSelectionUI(wrapper)
      expectUnfilteredProviders(wrapper)
      expect(picker(wrapper).props('modelValue')).toEqual([2])
      expect(candidateIds(wrapper)).toEqual(availableGroups.filter((group) => group.id !== 2).map((group) => group.id))
      await chooseProvider(wrapper, 'domestic')
      expect(candidateIds(wrapper)).toEqual([3, 4, 5, 6])
      expect(picker(wrapper).props('modelValue')).toEqual([2])
      expect(wrapper.get('[data-testid="key-group-selected"]').text()).toContain('Shared group 2')
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      expect(updateKey).not.toHaveBeenCalled()
      expect(key.multi_group_routing_enabled).toBe(false)
      wrapper.unmount()
    })

    it('saves a historical single key as a one-group ordered route only after explicit submission', async () => {
      const key = baseKey({ group_id: 2, multi_group_routing_enabled: false })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      updateKey.mockResolvedValue({ ...key, multi_group_routing_enabled: true, group_route: { group_ids: [2] } })
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([2])
      expect(updateKey).not.toHaveBeenCalled()
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2] }))
      wrapper.unmount()
    })

    it('uses isolated edit queues, retains unknown ids, and submits reordered routes', async () => {
      const key = baseKey({ group_id: 1, multi_group_routing_enabled: true, group_route: { group_ids: [1, 2, 99] } })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await wrapper.findAll('[data-testid="key-group-move-down"]')[0].trigger('click')
      await wrapper.findAll('[data-testid="key-group-remove"]')[1].trigger('click')
      expect(key.group_route?.group_ids).toEqual([1, 2, 99])
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(wrapper.findComponent({ name: 'OrderedKeyGroupPicker' }).props('modelValue')).toEqual([1, 2, 99])
      await wrapper.findAll('[data-testid="key-group-move-up"]')[1].trigger('click')
      updateKey.mockResolvedValue(key)
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2, 1, 99] }))
      expect(key.group_route?.group_ids).toEqual([1, 2, 99])
      wrapper.unmount()
    })

    it('filters source-only subscriptions from candidates and counts while retaining historical selections', async () => {
      const source = baseGroup({ id: 20, platform: 'anthropic', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [21] } } })
      const target = baseGroup({ id: 21, platform: 'openai' })
      getAvailableGroups.mockResolvedValue([source, target])
      const key = baseKey({ group_id: 20, group: source })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      const wrapper = await openCreate()
      expectUnfilteredProviders(wrapper)
      expect(wrapper.get<HTMLButtonElement>('button[value="anthropic"]').element.disabled).toBe(true)
      expect(candidateIds(wrapper)).toEqual([21])
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expectUnfilteredProviders(wrapper)
      expect(picker(wrapper).props('modelValue')).toEqual([20])
      expect(wrapper.get('[data-testid="key-group-selected"]').text()).toContain(source.name)
      expect(wrapper.get('[data-testid="key-group-model-preview"]').text()).toContain('keys.groupModelsUnavailable')
      expect(getGroupModels).not.toHaveBeenCalled()
      expect(candidateIds(wrapper)).toEqual([21])
      const selectedRow = wrapper.get('[data-testid="key-group-selected"] [data-group-id="20"]')
      expect(selectedRow.getComponent({ name: 'GroupBadge' }).props('unavailable')).toBe(true)
      expect(selectedRow.get('[title="keys.unavailableGroup"]').exists()).toBe(true)
      expect(selectedRow.get('.sr-only').text()).toBe('keys.unavailableGroup')
      expect(selectedRow.find('p.text-amber-600').exists()).toBe(false)
      await chooseProvider(wrapper, 'openai')
      expect(candidateIds(wrapper)).toEqual([21])
      expect(picker(wrapper).props('modelValue')).toEqual([20])
      wrapper.unmount()
    })
  })
  it('locks the full form while saving and keeps duplicate submissions on the same key', async () => {
    const first = baseKey({ id: 1, name: 'First' })
    const second = baseKey({ id: 2, name: 'Second', group_id: 2 })
    listKeys.mockResolvedValue({ items: [first, second], total: 2, pages: 1 })
    getAvailableGroups.mockResolvedValue([baseGroup({ id: 1 }), baseGroup({ id: 2, platform: 'openai' })])
    let finish!: (key: ApiKey) => void
    updateKey.mockReturnValue(new Promise((resolve) => { finish = resolve }))
    const wrapper = await mountView()
    await getButtonByText(wrapper, 'common.edit').trigger('click')
    await wrapper.get('#key-form').trigger('submit')
    await wrapper.get('#key-form').trigger('submit')
    const dialog = wrapper.findAllComponents(BaseDialogStub).find((item) => item.props('show'))!
    dialog.vm.$emit('close')
    await wrapper.findAll('button').filter((button) => button.text().includes('common.edit'))[1].trigger('click')
    await nextTick()
    expect(updateKey).toHaveBeenCalledOnce()
    expect(updateKey.mock.calls[0][0]).toBe(1)
    expect(dialog.props('closeOnEscape')).toBe(false)
    expect(dialog.props('showCloseButton')).toBe(false)
    expect(wrapper.get('#key-form > fieldset').attributes('disabled')).toBeDefined()
    expect(wrapper.findComponent({ name: 'OrderedKeyGroupPicker' }).props('disabled')).toBe(true)
    for (const section of ['request', 'quota']) {
      const toggle = wrapper.get<HTMLButtonElement>(`[data-testid="key-${section}-limits-toggle"]`)
      expect(toggle.element.disabled).toBe(true)
      toggle.element.dispatchEvent(new MouseEvent('click'))
      expect(toggle.attributes('aria-checked')).toBe('false')
    }
    expect(wrapper.get<HTMLInputElement>('[data-tour="key-form-name"]').element.value).toBe('First')
    finish(first)
    await flushPromises()
    expect(wrapper.find('#key-form').exists()).toBe(false)
    wrapper.unmount()
  })

  describe('independent request and quota limit sections', () => {
    const fields = {
      concurrency_limit: 'key-concurrency-limit',
      rpm_limit: 'key-rpm-limit',
      quota: 'key-total-quota',
      rate_limit_5h: 'key-quota-limit-5h',
      rate_limit_1d: 'key-quota-limit-1d',
      rate_limit_7d: 'key-quota-limit-7d',
    } as const
    type LimitField = keyof typeof fields
    const input = (wrapper: VueWrapper, field: LimitField) => wrapper.get<HTMLInputElement>(`[data-testid="${fields[field]}"]`)
    const toggle = (wrapper: VueWrapper, section: 'request' | 'quota') => wrapper.get<HTMLButtonElement>(`[data-testid="key-${section}-limits-toggle"]`)
    const defaults = () => baseKey({
      concurrency_limit: 4, rpm_limit: 120, quota: 100.5, quota_used: 42,
      rate_limit_5h: 10, rate_limit_1d: 30, rate_limit_7d: 60,
      usage_5h: 1.5, usage_1d: 3.5, usage_7d: 7.5,
    })
    const openEdit = async (overrides: Partial<ApiKey> = {}) => {
      const key = { ...defaults(), ...overrides }
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      updateKey.mockResolvedValue(key)
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      return { wrapper, key }
    }
    const assertUsageNotSubmitted = (payload: Record<string, unknown>) => {
      for (const field of ['quota_used', 'usage_5h', 'usage_1d', 'usage_7d', 'reset_quota', 'reset_rate_limit_usage']) {
        expect(payload).not.toHaveProperty(field)
      }
    }

    beforeEach(() => {
      getAvailableGroups.mockResolvedValue([baseGroup({ id: 1 })])
    })

    it('creates both sections collapsed in request-then-quota order and expands them independently', async () => {
      const wrapper = await mountView()
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      const sections = wrapper.findAll('#key-form > fieldset > section')
      expect(sections.map((section) => section.attributes('data-testid'))).toEqual(['key-request-limits', 'key-quota-limits'])
      expect(sections.map((section) => section.get('h4').text())).toEqual(['keys.requestLimits', 'keys.quotaLimit'])
      expect(toggle(wrapper, 'request').attributes()).toMatchObject({ role: 'switch', 'aria-checked': 'false', 'aria-controls': 'key-request-limits-content' })
      expect(toggle(wrapper, 'quota').attributes()).toMatchObject({ role: 'switch', 'aria-checked': 'false', 'aria-controls': 'key-quota-limits-content' })
      expect(wrapper.find('[data-testid="key-request-limits-content"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="key-quota-limits-content"]').exists()).toBe(false)
      expect(wrapper.findAll('#key-form input[type="number"]')).toHaveLength(0)
      await toggle(wrapper, 'request').trigger('click')
      const requests = wrapper.get('[data-testid="key-request-limits-content"]')
      expect(requests.findAll('input').map((item) => item.attributes('data-testid'))).toEqual(['key-concurrency-limit', 'key-rpm-limit'])
      expect(requests.findAll('input').every((item) => item.attributes('required') !== undefined)).toBe(true)
      expect(wrapper.find('[data-testid="key-quota-limits-content"]').exists()).toBe(false)
      await toggle(wrapper, 'quota').trigger('click')
      const quota = wrapper.get('[data-testid="key-quota-limits-content"]')
      expect(quota.findAll('input').map((item) => item.attributes('data-testid'))).toEqual(['key-total-quota', 'key-quota-limit-5h', 'key-quota-limit-1d', 'key-quota-limit-7d'])
      expect(quota.findAll('input').every((item) => item.attributes('required') === undefined)).toBe(true)
      await toggle(wrapper, 'request').trigger('click')
      expect(wrapper.find('[data-testid="key-request-limits-content"]').exists()).toBe(false)
      expect(wrapper.findAll('#key-form input[type="number"][required]')).toHaveLength(0)
      expect(wrapper.find('[data-testid="key-quota-limits-content"]').exists()).toBe(true)
      expect(keysAPI.create).not.toHaveBeenCalled()
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it.each([
      { values: {}, requests: false, quota: false },
      { values: { concurrency_limit: 3 }, requests: true, quota: false },
      { values: { rpm_limit: 60 }, requests: true, quota: false },
      { values: { quota: 20 }, requests: false, quota: true },
      { values: { rate_limit_5h: 2.5 }, requests: false, quota: true },
      { values: { rate_limit_1d: 5 }, requests: false, quota: true },
      { values: { rate_limit_7d: 10 }, requests: false, quota: true },
      { values: { quota: 20, rpm_limit: 60 }, requests: true, quota: true },
    ])('derives section switches from loaded positive configuration: $values', async ({ values, requests, quota }) => {
      const { wrapper } = await openEdit({ concurrency_limit: 0, rpm_limit: 0, quota: 0, rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ...values })
      expect(toggle(wrapper, 'request').attributes('aria-checked')).toBe(String(requests))
      expect(toggle(wrapper, 'quota').attributes('aria-checked')).toBe(String(quota))
      expect(wrapper.find('[data-testid="key-request-limits-content"]').exists()).toBe(requests)
      expect(wrapper.find('[data-testid="key-quota-limits-content"]').exists()).toBe(quota)
      expect(getKeyById).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('keeps every draft value when each section is collapsed and expanded again', async () => {
      const { wrapper, key } = await openEdit()
      const edited = { concurrency_limit: 7, rpm_limit: 90, quota: 110.75, rate_limit_5h: 15.25, rate_limit_1d: 31, rate_limit_7d: 99.5 }
      for (const field of Object.keys(edited) as LimitField[]) await input(wrapper, field).setValue(String(edited[field]))
      await toggle(wrapper, 'request').trigger('click')
      expect(input(wrapper, 'quota').element.value).toBe('110.75')
      await toggle(wrapper, 'quota').trigger('click')
      expect(wrapper.findAll('#key-form input[type="number"]')).toHaveLength(0)
      await toggle(wrapper, 'request').trigger('click')
      expect(toggle(wrapper, 'quota').attributes('aria-checked')).toBe('false')
      await toggle(wrapper, 'quota').trigger('click')
      for (const field of Object.keys(edited) as LimitField[]) expect(input(wrapper, field).element.value).toBe(String(edited[field]))
      expect(updateKey).not.toHaveBeenCalled()
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining(edited))
      assertUsageNotSubmitted(updateKey.mock.calls[0][1])
      expect(key.quota_used).toBe(42)
      expect(key.usage_5h).toBe(1.5)
      wrapper.unmount()
    })

    it.each(['request', 'quota'] as const)('clears only %s configuration on save while preserving the other class and all usage', async (section) => {
      const { wrapper, key } = await openEdit()
      const original = { ...key }
      const quotaArea = wrapper.get('[data-testid="key-quota-limits"]')
      expect(quotaArea.find('button[title="keys.resetQuotaUsed"]').exists()).toBe(true)
      expect(quotaArea.text()).toContain('keys.resetRateLimitUsage')
      expect(wrapper.get('[data-testid="key-request-limits"]').text()).not.toContain('keys.resetRateLimitUsage')
      await toggle(wrapper, section).trigger('click')
      const other = section === 'request' ? 'quota' : 'request'
      expect(toggle(wrapper, other).attributes('aria-checked')).toBe('true')
      expect(wrapper.find(`[data-testid="key-${other}-limits-content"]`).exists()).toBe(true)
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      const expected = section === 'request'
        ? { concurrency_limit: 0, rpm_limit: 0, quota: 100.5, rate_limit_5h: 10, rate_limit_1d: 30, rate_limit_7d: 60 }
        : { concurrency_limit: 4, rpm_limit: 120, quota: 0, rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0 }
      expect(updateKey).toHaveBeenCalledOnce()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining(expected))
      assertUsageNotSubmitted(updateKey.mock.calls[0][1])
      expect(key).toEqual(original)
      wrapper.unmount()
    })

    it.each([
      { section: 'request' as const, field: 'concurrency_limit' as const, value: '-1' },
      { section: 'request' as const, field: 'rpm_limit' as const, value: '1.5' },
      { section: 'quota' as const, field: 'quota' as const, value: '-1' },
      { section: 'quota' as const, field: 'rate_limit_5h' as const, value: '-0.01' },
      { section: 'quota' as const, field: 'rate_limit_1d' as const, value: '-1' },
      { section: 'quota' as const, field: 'rate_limit_7d' as const, value: '-1' },
    ])('validates $field only while $section is enabled and retains its invalid draft', async ({ section, field, value }) => {
      const { wrapper, key } = await openEdit()
      await input(wrapper, field).setValue(value)
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
      await wrapper.get('#key-form').trigger('submit')
      expect(updateKey).not.toHaveBeenCalled()
      expect(showError).toHaveBeenLastCalledWith(section === 'request' ? 'keys.requestLimitsInvalid' : 'keys.quotaLimitsInvalid')
      await toggle(wrapper, section).trigger('click')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      await toggle(wrapper, section).trigger('click')
      expect(input(wrapper, field).element.value).toBe(value)
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
      await toggle(wrapper, section).trigger('click')
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledOnce()
      const expected = section === 'request'
        ? { concurrency_limit: 0, rpm_limit: 0, quota: 100.5, rate_limit_5h: 10, rate_limit_1d: 30, rate_limit_7d: 60 }
        : { concurrency_limit: 4, rpm_limit: 120, quota: 0, rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0 }
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining(expected))
      assertUsageNotSubmitted(updateKey.mock.calls[0][1])
      wrapper.unmount()
    })

    it.each(['quota', 'rate_limit_5h', 'rate_limit_1d', 'rate_limit_7d'] as const)('rejects nonfinite and nonnumeric $field drafts while its section is enabled', async (field) => {
      const { wrapper } = await openEdit()
      const draft = (wrapper.vm as unknown as { formData: Record<string, unknown> }).formData
      for (const invalid of [Number.POSITIVE_INFINITY, Number.NaN, 'invalid']) {
        draft[field] = invalid
        await nextTick()
        expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
        await wrapper.get('#key-form').trigger('submit')
        expect(showError).toHaveBeenLastCalledWith('keys.quotaLimitsInvalid')
        expect(updateKey).not.toHaveBeenCalled()
      }
      await toggle(wrapper, 'quota').trigger('click')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      wrapper.unmount()
    })

    it('accepts decimal monetary amounts and treats zero or empty amounts as unlimited independently', async () => {
      const { wrapper, key } = await openEdit()
      await input(wrapper, 'concurrency_limit').setValue('0')
      await input(wrapper, 'quota').setValue('')
      await input(wrapper, 'rate_limit_5h').setValue('0')
      await input(wrapper, 'rate_limit_1d').setValue('0.01')
      await input(wrapper, 'rate_limit_7d').setValue('12.34')
      expect(toggle(wrapper, 'request').attributes('aria-checked')).toBe('true')
      expect(toggle(wrapper, 'quota').attributes('aria-checked')).toBe('true')
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({
        concurrency_limit: 0, rpm_limit: 120, quota: 0, rate_limit_5h: 0, rate_limit_1d: 0.01, rate_limit_7d: 12.34
      }))
      assertUsageNotSubmitted(updateKey.mock.calls[0][1])
      wrapper.unmount()
    })

    it('accepts fine-grained positive amounts in native browser validation and the saved payload', async () => {
      const { wrapper, key } = await openEdit()
      const amounts = { quota: 0.001, rate_limit_5h: 0.0001, rate_limit_1d: 0.00001, rate_limit_7d: 0.000001 }
      for (const field of Object.keys(amounts) as (keyof typeof amounts)[]) {
        const amount = input(wrapper, field)
        await amount.setValue(String(amounts[field]))
        expect(amount.attributes('step')).toBe('any')
        expect(amount.element.validity.stepMismatch).toBe(false)
        expect(amount.element.checkValidity()).toBe(true)
      }
      expect(wrapper.get<HTMLFormElement>('#key-form').element.checkValidity()).toBe(true)
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ ...amounts, concurrency_limit: 4, rpm_limit: 120 }))
      assertUsageNotSubmitted(updateKey.mock.calls[0][1])
      wrapper.unmount()
    })

    it('creates zero configuration for disabled sections and restores closed defaults on the next draft', async () => {
      const wrapper = await mountView()
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      await wrapper.get('[data-tour="key-form-name"]').setValue('Unrestricted key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await toggle(wrapper, 'request').trigger('click')
      await input(wrapper, 'concurrency_limit').setValue('5')
      await input(wrapper, 'rpm_limit').setValue('90')
      await toggle(wrapper, 'request').trigger('click')
      await toggle(wrapper, 'quota').trigger('click')
      await input(wrapper, 'quota').setValue('25')
      await input(wrapper, 'rate_limit_5h').setValue('10')
      await toggle(wrapper, 'quota').trigger('click')
      vi.mocked(keysAPI.create).mockResolvedValue(createApiKey())
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      const args = vi.mocked(keysAPI.create).mock.calls[0]
      expect(args[5]).toBe(0)
      expect(args[7]).toEqual({ rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0 })
      expect(args[10]).toEqual({ concurrency_limit: 0, rpm_limit: 0 })
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      expect(toggle(wrapper, 'request').attributes('aria-checked')).toBe('false')
      expect(toggle(wrapper, 'quota').attributes('aria-checked')).toBe('false')
      await toggle(wrapper, 'request').trigger('click')
      await toggle(wrapper, 'quota').trigger('click')
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('0')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('0')
      expect(input(wrapper, 'quota').element.value).toBe('')
      expect(input(wrapper, 'rate_limit_5h').element.value).toBe('')
      wrapper.unmount()
    })

    it('retains independent switch states and draft amounts after a failed save', async () => {
      const { wrapper } = await openEdit()
      updateKey.mockRejectedValueOnce({ response: { data: { detail: 'Limits rejected' } } })
      await input(wrapper, 'quota').setValue('56.78')
      await toggle(wrapper, 'request').trigger('click')
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(toggle(wrapper, 'request').attributes('aria-checked')).toBe('false')
      expect(toggle(wrapper, 'quota').attributes('aria-checked')).toBe('true')
      expect(input(wrapper, 'quota').element.value).toBe('56.78')
      await toggle(wrapper, 'request').trigger('click')
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('4')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('120')
      expect(showError).toHaveBeenCalledWith('Limits rejected')
      wrapper.unmount()
    })
  })

  describe('Key request limits', () => {
    const group = baseGroup({ id: 1, name: 'Available group' })
    const input = (wrapper: VueWrapper, field: 'concurrency_limit' | 'rpm_limit') =>
      wrapper.get<HTMLInputElement>(`[data-testid="key-${field.replace('_', '-')}"]`)
    const openCreate = async () => {
      const wrapper = await mountView()
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      await wrapper.get('[data-tour="key-form-name"]').setValue('Limited key')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="1"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="key-request-limits-toggle"]').trigger('click')
      return wrapper
    }

    beforeEach(() => {
      getAvailableGroups.mockResolvedValue([group])
    })

    it.each([0, 3, 2147483647])('creates a Key with explicit concurrency and RPM limits of %s', async (limit) => {
      const wrapper = await openCreate()
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('0')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('0')
      expect(input(wrapper, 'concurrency_limit').attributes()).toMatchObject({ min: '0', max: '2147483647', step: '1', required: '' })
      await input(wrapper, 'concurrency_limit').setValue(String(limit))
      await input(wrapper, 'rpm_limit').setValue(String(limit))
      expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeUndefined()
      vi.mocked(keysAPI.create).mockResolvedValue(createApiKey())
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(vi.mocked(keysAPI.create).mock.calls[0][10]).toEqual({ concurrency_limit: limit, rpm_limit: limit })
      expect(getKeyById).not.toHaveBeenCalled()
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      expect(wrapper.get('[data-testid="key-request-limits-toggle"]').attributes('aria-checked')).toBe('false')
      expect(wrapper.find('[data-testid="key-concurrency-limit"]').exists()).toBe(false)
      await wrapper.get('[data-testid="key-request-limits-toggle"]').trigger('click')
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('0')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('0')
      wrapper.unmount()
    })

    it.each(['concurrency_limit', 'rpm_limit'] as const)('rejects invalid %s input before creating or updating', async (field) => {
      const wrapper = await openCreate()
      for (const invalid of ['-1', '0.5', '2147483648', '9007199254740993', '1e309', 'not-a-number', '']) {
        await input(wrapper, field).setValue(invalid)
        expect(input(wrapper, field).attributes('aria-invalid')).toBe('true')
        expect(wrapper.get('[data-tour="key-form-submit"]').attributes('disabled')).toBeDefined()
        await wrapper.get('#key-form').trigger('submit')
        expect(showError).toHaveBeenLastCalledWith('keys.requestLimitsInvalid')
        expect(keysAPI.create).not.toHaveBeenCalled()
        expect(updateKey).not.toHaveBeenCalled()
      }
      await input(wrapper, field).setValue('0')
      expect(input(wrapper, field).attributes('aria-invalid')).toBe('false')
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      const key = baseKey({ concurrency_limit: 4, rpm_limit: 80 })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      await wrapper.get('button[title="Refresh"]').trigger('click')
      await flushPromises()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await input(wrapper, field).setValue('1.25')
      await wrapper.get('#key-form').trigger('submit')
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('loads configured limits into the complete edit form and submits explicit zeroes to clear them', async () => {
      const key = baseKey({ concurrency_limit: 4, rpm_limit: 90 })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      updateKey.mockResolvedValue({ ...key, concurrency_limit: 0, rpm_limit: 0 })
      const wrapper = await mountView()
      expect(wrapper.get('[data-testid="key-concurrency-limit-badge"]').text()).toBe('Concurrency limit 4')
      expect(wrapper.get('[data-testid="key-rpm-limit-badge"]').text()).toBe('RPM limit 90')
      expect(wrapper.get('[data-test="current-concurrency"]').text()).toBe('3')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('4')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('90')
      expect(getKeyById).not.toHaveBeenCalled()
      await input(wrapper, 'concurrency_limit').setValue('0')
      await input(wrapper, 'rpm_limit').setValue('0')
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(key.id, expect.objectContaining({ concurrency_limit: 0, rpm_limit: 0 }))
      expect(key.concurrency_limit).toBe(4)
      expect(key.rpm_limit).toBe(90)
      wrapper.unmount()
    })

    it.each(['concurrency_limit', 'rpm_limit'] as const)('fetches complete details before editing when %s was omitted', async (field) => {
      const complete = baseKey({ concurrency_limit: 8, rpm_limit: 120 })
      const shallow = { ...complete, [field]: undefined }
      listKeys.mockResolvedValue({ items: [shallow], total: 1, pages: 1 })
      let finish!: (value: ApiKey) => void
      getKeyById.mockReturnValue(new Promise<ApiKey>((resolve) => { finish = resolve }))
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(getKeyById).toHaveBeenCalledWith(complete.id)
      expect(wrapper.find('#key-form').exists()).toBe(false)
      await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
      await wrapper.get('[data-testid="key-group-trigger-1"]').trigger('click')
      expect(wrapper.find('#key-form').exists()).toBe(false)
      expect(wrapper.find('[data-testid="key-quick-group-dialog"]').exists()).toBe(false)
      finish(complete)
      await flushPromises()
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('8')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('120')
      updateKey.mockResolvedValue(complete)
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(complete.id, expect.objectContaining({ concurrency_limit: 8, rpm_limit: 120 }))
      wrapper.unmount()
    })

    it.each(['failure', 'missing', 'null', 'invalid', 'wrong-key'])('keeps editing closed when full-detail loading returns %s', async (result) => {
      const key = baseKey({ concurrency_limit: undefined, rpm_limit: undefined })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      if (result === 'failure') getKeyById.mockRejectedValue(new Error('offline'))
      else getKeyById.mockResolvedValue({ ...key,
        concurrency_limit: result === 'missing' ? undefined : result === 'null' ? null : result === 'invalid' ? -1 : 1,
        rpm_limit: 15, id: result === 'wrong-key' ? 999 : key.id
      })
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(wrapper.find('#key-form').exists()).toBe(false)
      expect(showError).toHaveBeenCalledWith('keys.failedToLoad')
      expect(updateKey).not.toHaveBeenCalled()
      expect(keysAPI.create).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it.each(['delete', 'use'])('keeps another Key as the %s target when an earlier detail request completes', async (action) => {
      const first = baseKey({ id: 1, name: 'First', concurrency_limit: undefined, rpm_limit: undefined })
      const second = baseKey({ id: 2, name: 'Second', key: 'sk-second', concurrency_limit: 2, rpm_limit: 30 })
      listKeys.mockResolvedValue({ items: [first, second], total: 2, pages: 1 })
      let finish!: (value: ApiKey) => void
      getKeyById.mockReturnValue(new Promise<ApiKey>((resolve) => { finish = resolve }))
      vi.mocked(keysAPI.delete).mockResolvedValue({ message: 'ok' })
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(getKeyById).toHaveBeenCalledWith(first.id)
      const actionText = action === 'delete' ? 'common.delete' : 'keys.useKey'
      await wrapper.findAll('button').filter((button) => button.text().includes(actionText))[1].trigger('click')
      finish({ ...first, concurrency_limit: 8, rpm_limit: 120 })
      await flushPromises()
      expect(wrapper.find('#key-form').exists()).toBe(false)
      if (action === 'delete') {
        const confirmation = wrapper.findAllComponents({ name: 'ConfirmDialog' }).find((dialog) => dialog.props('title') === 'keys.deleteKey')!
        expect(confirmation.props('show')).toBe(true)
        confirmation.vm.$emit('confirm')
        await flushPromises()
        expect(keysAPI.delete).toHaveBeenCalledOnce()
        expect(keysAPI.delete).toHaveBeenCalledWith(second.id)
      } else {
        const useModal = wrapper.findComponent({ name: 'UseKeyModal' })
        expect(useModal.props('show')).toBe(true)
        expect(useModal.props('apiKey')).toBe(second.key)
        expect(keysAPI.delete).not.toHaveBeenCalled()
      }
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('discards pending details even after the newer Key dialog has been closed', async () => {
      const first = baseKey({ id: 1, concurrency_limit: undefined, rpm_limit: undefined })
      const second = baseKey({ id: 2, key: 'sk-second' })
      listKeys.mockResolvedValue({ items: [first, second], total: 2, pages: 1 })
      let finish!: (value: ApiKey) => void
      getKeyById.mockReturnValue(new Promise<ApiKey>((resolve) => { finish = resolve }))
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await wrapper.findAll('button').filter((button) => button.text().includes('keys.useKey'))[1].trigger('click')
      const useModal = wrapper.findComponent({ name: 'UseKeyModal' })
      useModal.vm.$emit('close')
      await nextTick()
      expect(useModal.props('show')).toBe(false)
      finish({ ...first, concurrency_limit: 8, rpm_limit: 120 })
      await flushPromises()
      expect(wrapper.find('#key-form').exists()).toBe(false)
      expect(updateKey).not.toHaveBeenCalled()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await flushPromises()
      expect(wrapper.find('#key-form').exists()).toBe(true)
      wrapper.unmount()
    })

    it('ignores a detail failure after another Key becomes the delete target', async () => {
      const first = baseKey({ id: 1, concurrency_limit: undefined, rpm_limit: undefined })
      const second = baseKey({ id: 2 })
      listKeys.mockResolvedValue({ items: [first, second], total: 2, pages: 1 })
      let fail!: (reason: Error) => void
      getKeyById.mockReturnValue(new Promise<ApiKey>((_resolve, reject) => { fail = reject }))
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await wrapper.findAll('button').filter((button) => button.text().includes('common.delete'))[1].trigger('click')
      fail(new Error('late failure'))
      await flushPromises()
      expect(wrapper.find('#key-form').exists()).toBe(false)
      expect(showError).not.toHaveBeenCalled()
      const confirmation = wrapper.findAllComponents({ name: 'ConfirmDialog' }).find((dialog) => dialog.props('title') === 'keys.deleteKey')!
      expect(confirmation.props('show')).toBe(true)
      wrapper.unmount()
    })

    it('ignores a detail-load failure after the view unmounts', async () => {
      const key = baseKey({ concurrency_limit: undefined, rpm_limit: undefined })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      let fail!: (reason: Error) => void
      getKeyById.mockReturnValue(new Promise<ApiKey>((_resolve, reject) => { fail = reject }))
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      wrapper.unmount()
      fail(new Error('late failure'))
      await flushPromises()
      expect(showError).not.toHaveBeenCalled()
      expect(updateKey).not.toHaveBeenCalled()
    })

    it('keeps configured limits and edits intact after a save error or cancellation', async () => {
      const key = baseKey({ concurrency_limit: 6, rpm_limit: 40 })
      listKeys.mockResolvedValue({ items: [key], total: 1, pages: 1 })
      updateKey.mockRejectedValueOnce({ response: { data: { detail: 'Save rejected' } } }).mockResolvedValue(key)
      const wrapper = await mountView()
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      await input(wrapper, 'concurrency_limit').setValue('2')
      await input(wrapper, 'rpm_limit').setValue('0')
      await wrapper.get('#key-form').trigger('submit')
      await flushPromises()
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('2')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('0')
      expect(showError).toHaveBeenCalledWith('Save rejected')
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await getButtonByText(wrapper, 'common.edit').trigger('click')
      expect(input(wrapper, 'concurrency_limit').element.value).toBe('6')
      expect(input(wrapper, 'rpm_limit').element.value).toBe('40')
      wrapper.unmount()
    })

    it('omits unlimited and unknown badges while preserving existing current-concurrency statistics', async () => {
      listKeys.mockResolvedValue({ items: [baseKey({ concurrency_limit: 0, rpm_limit: undefined })], total: 1, pages: 1 })
      const wrapper = await mountView()
      expect(wrapper.find('[data-testid="key-concurrency-limit-badge"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="key-rpm-limit-badge"]').exists()).toBe(false)
      expect(wrapper.get('[data-test="current-concurrency"]').text()).toBe('3')
      expect(listKeys).toHaveBeenCalledOnce()
      expect(getKeyById).not.toHaveBeenCalled()
      wrapper.unmount()
    })
  })

  describe('quick group routing', () => {
    const groups = [
      baseGroup({ id: 1, name: 'Claude', platform: 'anthropic' }),
      baseGroup({ id: 2, name: 'GPT', platform: 'openai', subscription_type: 'subscription' }),
      baseGroup({ id: 3, name: 'Kimi', platform: 'kimi' }),
      baseGroup({ id: 4, name: 'Unavailable Gemini', platform: 'gemini', status: 'inactive' })
    ]
    const singleKey = baseKey({ id: 1, name: 'Single', group: groups[0], multi_group_routing_enabled: false })
    const multiKey = baseKey({ id: 2, name: 'Multi', group_id: 2, group: groups[1], multi_group_routing_enabled: true, group_route: { group_ids: [2, 1, 99], groups: [groups[1], groups[0]] }, model_allowlist: { enabled: true, models: ['retained-model'] } })
    const picker = (wrapper: VueWrapper) => wrapper.findComponent({ name: 'OrderedKeyGroupPicker' })
    const provider = (wrapper: VueWrapper, value: string) => wrapper.get(`button[name="quick-key-provider"][value="${value}"]`).trigger('click')
    const openQuick = async (id = 1) => {
      const wrapper = await mountView()
      await wrapper.get(`[data-testid="key-group-trigger-${id}"]`).trigger('click')
      return wrapper
    }

    beforeEach(() => {
      let rows = [singleKey, multiKey]
      getAvailableGroups.mockResolvedValue(groups)
      listKeys.mockResolvedValue({ items: rows, total: rows.length, pages: 1 })
      updateKey.mockImplementation(async (id: number, routing: Record<string, unknown>) => {
        const updated = {
          ...rows.find((key) => key.id === id), ...routing,
          group: groups.find((group) => group.id === routing.group_id),
          group_route: routing.multi_group_routing_enabled ? { group_ids: routing.billing_group_ids } : null
        }
        rows = rows.map((key) => key.id === id ? updated as ApiKey : key)
        listKeys.mockResolvedValue({ items: rows, total: rows.length, pages: 1 })
        return updated
      })
    })

    it('clones model choices with the routing draft and discards cancelled edits across Keys', async () => {
      const wrapper = await openQuick(2)
      await flushPromises()
      expect(picker(wrapper).props('modelAllowlist')).toEqual(multiKey.model_allowlist)
      expect(picker(wrapper).props('modelAllowlist')).not.toBe(multiKey.model_allowlist)
      expect(picker(wrapper).props('modelAllowlist').models).not.toBe(multiKey.model_allowlist!.models)
      await wrapper.get('[data-testid="key-model-unavailable-option"]').trigger('click')
      await wrapper.get('button[data-testid="key-group-model-tag"][data-model-id="available-model-2"]').trigger('click')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="3"]').trigger('click')
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: true, models: ['available-model-2'] })
      expect(multiKey.model_allowlist).toEqual({ enabled: true, models: ['retained-model'] })
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      expect(updateKey).not.toHaveBeenCalled()
      await wrapper.get('[data-testid="key-group-trigger-1"]').trigger('click')
      await flushPromises()
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: false, models: [] })
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: true, models: ['available-model-1'] })
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      await wrapper.get('[data-testid="key-group-trigger-2"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([2, 1, 99])
      expect(picker(wrapper).props('modelAllowlist')).toEqual(multiKey.model_allowlist)
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('saves routing and exact public model IDs in one request without changing request limits', async () => {
      const limitedKey = { ...singleKey, concurrency_limit: 4, rpm_limit: 60 }
      listKeys.mockResolvedValue({ items: [limitedKey, multiKey], total: 2, pages: 1 })
      getGroupModels.mockImplementation(async (id: number) => ({ group_id: id, models: ['Foo', 'models/Foo', 'foo', 'Foo-thinking', 'provider/*'] }))
      const wrapper = await openQuick()
      await flushPromises()
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      await wrapper.get('[data-testid="key-model-clear"]').trigger('click')
      await wrapper.get('[data-testid="key-model-search"]').setValue('models/foo')
      await wrapper.get('button[data-testid="key-group-model-tag"][data-model-id="models/Foo"]').trigger('click')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledOnce()
      expect(updateKey).toHaveBeenCalledWith(singleKey.id, {
        group_id: 1, multi_group_routing_enabled: true, billing_group_ids: [1, 2],
        model_allowlist: { enabled: true, models: ['models/Foo'] }
      })
      expect(updateKey.mock.calls[0][1]).not.toHaveProperty('concurrency_limit')
      expect(updateKey.mock.calls[0][1]).not.toHaveProperty('rpm_limit')
      expect(getKeyById).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('requires a concrete model for an enabled quick draft and retains disabled selections', async () => {
      const wrapper = await openQuick()
      await flushPromises()
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      await wrapper.get('[data-testid="key-model-clear"]').trigger('click')
      const save = wrapper.get<HTMLButtonElement>('[data-testid="key-quick-group-save"]')
      expect(save.element.disabled).toBe(true)
      save.element.dispatchEvent(new MouseEvent('click'))
      await nextTick()
      expect(updateKey).not.toHaveBeenCalled()
      expect(wrapper.text()).toContain('keys.modelAllowlistRequired')
      await wrapper.get('button[data-testid="key-group-model-tag"]').trigger('click')
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      expect(save.element.disabled).toBe(false)
      await save.trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(singleKey.id, expect.objectContaining({
        model_allowlist: { enabled: false, models: ['available-model-1'] }
      }))
      wrapper.unmount()
    })

    it.each([{ models: [] }, { models: ['*'] }, { models: ['provider/*'] }, { models: ['   '] }])('rejects an enabled invalid model draft $models before requesting an update', async ({ models }) => {
      const wrapper = await openQuick()
      picker(wrapper).vm.$emit('update:modelAllowlist', { enabled: true, models })
      await nextTick()
      const save = wrapper.get<HTMLButtonElement>('[data-testid="key-quick-group-save"]')
      expect(save.element.disabled).toBe(true)
      save.element.dispatchEvent(new MouseEvent('click'))
      await nextTick()
      expect(updateKey).not.toHaveBeenCalled()
      expect(wrapper.text()).toContain('keys.modelAllowlistRequired')
      wrapper.unmount()
    })

    it('preserves both model and route drafts after errors and retries the same payload', async () => {
      updateKey.mockRejectedValueOnce({ response: { data: { detail: 'Models rejected' } } })
      const wrapper = await openQuick()
      await flushPromises()
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="3"]').trigger('click')
      await flushPromises()
      await wrapper.get('button[data-testid="key-group-model-tag"][data-model-id="available-model-3"]').trigger('click')
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toBe('Models rejected')
      expect(picker(wrapper).props('modelValue')).toEqual([1, 3])
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: true, models: ['available-model-1', 'available-model-3'] })
      expect(singleKey.model_allowlist).toBeUndefined()
      expect(picker(wrapper).props('disabled')).toBe(false)
      const firstPayload = structuredClone(updateKey.mock.calls[0][1])
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledTimes(2)
      expect(updateKey.mock.calls[1][1]).toEqual(firstPayload)
      expect(showError).toHaveBeenCalledWith('Models rejected')
      wrapper.unmount()
    })

    it('opens historical single keys directly in the same ordered picker', async () => {
      const wrapper = await openQuick()
      expect(wrapper.find('[data-testid="key-quick-group-dialog"]').exists()).toBe(true)
      expect(wrapper.find('#key-form').exists()).toBe(false)
      expectOrderedSelectionUI(wrapper)
      expect(picker(wrapper).props('modelValue')).toEqual([1])
      expectUnfilteredProviders(wrapper, 'quick-key-provider')
      expect(wrapper.findAll('[data-testid="key-group-add"]').map((row) => Number(row.attributes('data-group-id')))).toEqual([2, 3])
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('appends locally, cancels without changing a historical single key, and opens another route', async () => {
      const wrapper = await openQuick()
      await provider(wrapper, 'openai')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([1, 2])
      expect(singleKey.group_id).toBe(1)
      await wrapper.get('[data-test="close-dialog"]').trigger('click')
      expect(updateKey).not.toHaveBeenCalled()
      expect(singleKey.multi_group_routing_enabled).toBe(false)
      const rows = wrapper.findComponent({ name: 'DataTable' }).props('data') as ApiKey[]
      expect(rows.find((key) => key.id === 1)?.multi_group_routing_enabled).toBe(false)
      await wrapper.get('[data-testid="key-group-trigger-2"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([2, 1, 99])
      expectUnfilteredProviders(wrapper, 'quick-key-provider')
      wrapper.unmount()
    })

    it('explicitly saves a historical single key as a complete one-group route', async () => {
      const wrapper = await openQuick()
      expect(updateKey).not.toHaveBeenCalled()
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(1, { group_id: 1, multi_group_routing_enabled: true, billing_group_ids: [1], model_allowlist: { enabled: false, models: [] } })
      wrapper.unmount()
    })

    it('saves the full reordered queue and global model allowlist together and refreshes the row', async () => {
      const wrapper = await openQuick(2)
      expect(wrapper.get('[data-testid="key-model-allowlist-toggle"]').attributes('aria-checked')).toBe('true')
      await provider(wrapper, 'domestic')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="3"]').trigger('click')
      picker(wrapper).findComponent({ name: 'VueDraggable' }).vm.$emit('update:modelValue', [{ id: 3 }, { id: 2 }, { id: 1 }, { id: 99 }])
      await nextTick()
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledOnce()
      expect(updateKey).toHaveBeenCalledWith(2, { group_id: 3, multi_group_routing_enabled: true, billing_group_ids: [3, 2, 1, 99], model_allowlist: multiKey.model_allowlist })
      expect(wrapper.find('[data-testid="key-quick-group-dialog"]').exists()).toBe(false)
      const rows = wrapper.findComponent({ name: 'DataTable' }).props('data') as ApiKey[]
      expect(rows.find((key) => key.id === 2)?.group_id).toBe(3)
      expect(rows.find((key) => key.id === 2)?.model_allowlist).toEqual(multiKey.model_allowlist)
      expect(rows.find((key) => key.id === 1)?.group_id).toBe(1)
      expect(multiKey.group_route?.group_ids).toEqual([2, 1, 99])
      wrapper.unmount()
    })

    it('keeps routing enabled when the queue is reduced to one group', async () => {
      const wrapper = await openQuick(2)
      await wrapper.findAll('[data-testid="key-group-remove"]')[2].trigger('click')
      await wrapper.findAll('[data-testid="key-group-remove"]')[1].trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([2])
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(2, { group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2], model_allowlist: multiKey.model_allowlist })
      wrapper.unmount()
    })

    it('appends to historical one-group routes and submits the reordered first group', async () => {
      const wrapper = await openQuick()
      await provider(wrapper, 'openai')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([1, 2])
      await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledWith(1, { group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2], model_allowlist: { enabled: false, models: [] } })
      wrapper.unmount()
    })

    it('allows an empty draft while requiring a group before saving', async () => {
      const wrapper = await openQuick()
      await wrapper.get('[data-testid="key-group-remove"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([])
      expect(wrapper.get('[data-testid="key-group-required"]').text()).toBe('keys.groupRequired')
      expect(wrapper.get('[data-testid="key-quick-group-save"]').attributes('disabled')).toBeDefined()
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      expect(updateKey).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('preserves failed drafts and retries the same routing fields', async () => {
      updateKey.mockRejectedValueOnce({ response: { data: { detail: 'Route rejected' } } })
      const wrapper = await openQuick()
      await provider(wrapper, 'domestic')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="3"]').trigger('click')
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toBe('Route rejected')
      expect(picker(wrapper).props('modelValue')).toEqual([1, 3])
      expect(picker(wrapper).props('disabled')).toBe(false)
      await wrapper.get('[data-testid="key-quick-group-save"]').trigger('click')
      await flushPromises()
      expect(updateKey).toHaveBeenCalledTimes(2)
      expect(updateKey).toHaveBeenLastCalledWith(1, { group_id: 1, multi_group_routing_enabled: true, billing_group_ids: [1, 3], model_allowlist: { enabled: false, models: [] } })
      expect(showError).toHaveBeenCalledWith('Route rejected')
      wrapper.unmount()
    })

    it('locks pending edits, closes and key switching, and prevents duplicate requests', async () => {
      let finish!: (key: ApiKey) => void
      updateKey.mockReturnValueOnce(new Promise((resolve) => { finish = resolve }))
      const wrapper = await openQuick()
      await flushPromises()
      await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
      await provider(wrapper, 'domestic')
      await wrapper.get('[data-testid="key-group-add"][data-group-id="3"]').trigger('click')
      const save = wrapper.get('[data-testid="key-quick-group-save"]')
      await save.trigger('click')
      save.element.dispatchEvent(new MouseEvent('click'))
      const dialog = wrapper.findAllComponents(BaseDialogStub).find((item) => item.props('show'))!
      dialog.vm.$emit('close')
      await wrapper.get('[data-testid="key-group-trigger-2"]').trigger('click')
      await nextTick()
      expect(updateKey).toHaveBeenCalledOnce()
      expect(picker(wrapper).props('modelValue')).toEqual([1, 3])
      expect(picker(wrapper).props('disabled')).toBe(true)
      expect(dialog.props('closeOnEscape')).toBe(false)
      expect(dialog.props('showCloseButton')).toBe(false)
      expect(wrapper.findAll<HTMLButtonElement>('button[name="quick-key-provider"]').every((input) => input.element.disabled)).toBe(true)
      expect(wrapper.get<HTMLInputElement>('[data-testid="key-model-search"]').element.disabled).toBe(true)
      expect(wrapper.get<HTMLInputElement>('[data-testid="key-model-only-selected"]').element.disabled).toBe(true)
      expect(wrapper.get<HTMLButtonElement>('[data-testid="key-model-allowlist-toggle"]').element.disabled).toBe(true)
      expect(wrapper.findAll<HTMLButtonElement>('button[data-testid="key-group-model-tag"]').every((button) => button.element.disabled)).toBe(true)
      expect(picker(wrapper).props('modelAllowlist')).toEqual({ enabled: true, models: ['available-model-1'] })
      finish({ ...singleKey, multi_group_routing_enabled: true, group_route: { group_ids: [1, 3] } })
      await flushPromises()
      expect(wrapper.find('[data-testid="key-quick-group-dialog"]').exists()).toBe(false)
      await wrapper.get('[data-testid="key-group-trigger-2"]').trigger('click')
      expect(picker(wrapper).props('modelValue')).toEqual([2, 1, 99])
      wrapper.unmount()
    })

    it('keeps unavailable snapshots removable without offering source-only subscriptions', async () => {
      const source = baseGroup({ id: 10, name: 'Subscription source', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [2] } } })
      getAvailableGroups.mockResolvedValue([...groups, source])
      listKeys.mockResolvedValue({ items: [{ ...multiKey, group_id: 10, group: source, group_route: { group_ids: [10, 4, 99], groups: [source, groups[3]] } }], total: 1, pages: 1 })
      const wrapper = await openQuick(2)
      expect(picker(wrapper).props('modelValue')).toEqual([10, 4, 99])
      const selected = wrapper.get('[data-testid="key-group-selected"]')
      expect(selected.text()).toContain('Subscription source')
      expect(selected.text()).toContain('Unavailable Gemini')
      expect(selected.text()).toContain('keys.unknownGroup')
      await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
      expect(wrapper.find('[data-testid="key-group-add"][data-group-id="10"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="key-group-add"][data-group-id="4"]').exists()).toBe(false)
      await provider(wrapper, 'openai')
      expect(wrapper.findAll('[data-testid="key-group-add"]').map((row) => Number(row.attributes('data-group-id')))).toEqual([2])
      wrapper.unmount()
    })
  })

  describe('usage stats loading', () => {
    it('renders the key list without waiting for slow usage stats', async () => {
      let resolveUsage!: (value: { stats: Record<string, unknown> }) => void
      getDashboardApiKeysUsage.mockReturnValue(new Promise((resolve) => { resolveUsage = resolve }))
      const wrapper = await mountView()

      const table = wrapper.findComponent({ name: 'DataTable' })
      expect(table.props('loading')).toBe(false)
      expect(table.props('data')).toHaveLength(1)
      expect(wrapper.find('[data-test="usage-pending"]').exists()).toBe(true)

      resolveUsage({
        stats: { 1: { api_key_id: 1, today_actual_cost: 0.5, total_actual_cost: 12.25 } },
      })
      await flushPromises()
      expect(wrapper.find('[data-test="usage-pending"]').exists()).toBe(false)
      expect(wrapper.get('[data-test="usage"]').text()).toContain('$12.2500')
    })

    it('stops showing usage placeholders when the usage request fails', async () => {
      const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
      getDashboardApiKeysUsage.mockRejectedValue(new Error('timeout'))
      const wrapper = await mountView()

      expect(wrapper.find('[data-test="usage-pending"]').exists()).toBe(false)
      const usage = () => wrapper.get('[data-test="usage"]').text()
      expect(usage()).not.toContain('$')
      expect(usage()).toContain('—')

      getDashboardApiKeysUsage.mockResolvedValueOnce({
        stats: { 1: { api_key_id: 1, today_actual_cost: 0, total_actual_cost: 12 } },
      })
      await wrapper.get('button[title="Refresh"]').trigger('click')
      await flushPromises()
      expect(usage()).toContain('$0.0000')
      expect(usage()).toContain('$12.0000')

      await wrapper.get('button[title="Refresh"]').trigger('click')
      await flushPromises()
      expect(usage()).not.toContain('$')
      consoleError.mockRestore()
    })
  })
})

describe('KeysView routing helpers', () => {
  it.each([true, false])('builds only routing fields for multi-group mode %s', (multiGroup) => {
    expect(buildKeyRoutingPayload(multiGroup, [2, 1, 2, 99])).toEqual({
      group_id: 2, multi_group_routing_enabled: multiGroup, billing_group_ids: multiGroup ? [2, 1, 99] : []
    })
  })

  it('represents empty drafts without inventing a group', () => {
    expect(buildKeyRoutingPayload(true, [])).toEqual({ group_id: null, multi_group_routing_enabled: true, billing_group_ids: [] })
    expect(buildKeyRoutingPayload(false, [])).toEqual({ group_id: null, multi_group_routing_enabled: false, billing_group_ids: [] })
  })

  it('copies and deduplicates complete routes and falls back to the primary group', () => {
    const key = baseKey({ multi_group_routing_enabled: true, group_route: { group_ids: [2, 99, 1, 2] } })
    const ids = getKeyRouteGroupIds(key)
    expect(ids).toEqual([2, 99, 1])
    ids.splice(0, 1)
    expect(key.group_route?.group_ids).toEqual([2, 99, 1, 2])
    expect(getKeyRouteGroupIds(baseKey({ multi_group_routing_enabled: true }))).toEqual([1])
    expect(getKeyRouteGroupIds(baseKey({ multi_group_routing_enabled: false, group_route: key.group_route }))).toEqual([1])
  })

  it('merges selected snapshots with current available group metadata', () => {
    const key = baseKey({ group: baseGroup({ id: 1, name: 'Primary' }), group_route: { group_ids: [1, 99], groups: [baseGroup({ id: 1, name: 'Snapshot' }), baseGroup({ id: 99, name: 'Old group' })] } })
    const merged = mergeKeyRouteGroups(key, [baseGroup({ id: 1, name: 'Current' })])
    expect(merged.map((group) => [group.id, group.name])).toEqual([[1, 'Current'], [99, 'Old group']])
  })

  it('allows mixed-platform and billing-type candidates in configured order', () => {
    const groups = [baseGroup({ id: 1, platform: 'openai' }), baseGroup({ id: 2, platform: 'kiro', subscription_type: 'subscription' }), baseGroup({ id: 3, platform: 'gemini' })]
    expect(filterRouteCompatibleGroups([1, 3], groups).map((group) => group.id)).toEqual([1, 2, 3])
  })

  it('preserves route order and unknown IDs while removing duplicates', () => {
    expect(filterCompatibleRouteIds([2, 1, 2, 99, 3, 99], [baseGroup({ id: 1 }), baseGroup({ id: 2 })])).toEqual([2, 1, 99, 3])
  })
})
