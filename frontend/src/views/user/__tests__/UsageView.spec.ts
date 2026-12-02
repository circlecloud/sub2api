import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import UsageView from '../UsageView.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import Pagination from '@/components/common/Pagination.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import UsageTable from '@/components/admin/usage/UsageTable.vue'
import { getConfiguredTablePageSizeOptions } from '@/utils/tablePreferences'

const originalInnerWidthDescriptor = Object.getOwnPropertyDescriptor(window, 'innerWidth')

function restoreWindowDescriptor(property: 'innerWidth', descriptor?: PropertyDescriptor) {
  if (descriptor) {
    Object.defineProperty(window, property, descriptor)
    return
  }
  delete (window as any)[property]
}

const {
  query,
  getStats,
  getDashboardModels,
  getDashboardSnapshotV2,
  listMyErrorRequests,
  getSummary,
  getSummaryAPIKeys,
  list,
  getAvailable,
  getMySubscriptions,
  showError,
  showWarning,
  showSuccess,
  showInfo,
} = vi.hoisted(() => ({
  query: vi.fn(),
  getStats: vi.fn(),
  getDashboardModels: vi.fn(),
  getDashboardSnapshotV2: vi.fn(),
  listMyErrorRequests: vi.fn(),
  getSummary: vi.fn(),
  getSummaryAPIKeys: vi.fn(),
  list: vi.fn(),
  getAvailable: vi.fn(),
  getMySubscriptions: vi.fn().mockResolvedValue([]),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showSuccess: vi.fn(),
  showInfo: vi.fn(),
}))

const { aoaToSheet, bookAppendSheet, writeWorkbook, saveAs } = vi.hoisted(() => ({
  aoaToSheet: vi.fn((rows: unknown[][]) => {
    const sheet: Record<string, any> = { __rows: rows }
    rows.forEach((row, rowIndex) => row.forEach((value, columnIndex) => {
      const column = String.fromCharCode(65 + columnIndex)
      sheet[`${column}${rowIndex + 1}`] = { v: value }
    }))
    return sheet
  }),
  bookAppendSheet: vi.fn(),
  writeWorkbook: vi.fn(() => new Uint8Array([1, 2, 3])),
  saveAs: vi.fn(),
}))

vi.mock('xlsx-js-style', () => ({
  utils: {
    aoa_to_sheet: aoaToSheet,
    book_new: vi.fn(() => ({})),
    book_append_sheet: bookAppendSheet,
  },
  write: writeWorkbook,
}))

vi.mock('file-saver', () => ({ saveAs }))

const messages: Record<string, string> = {
  'usage.billingSource': 'Billing source',
  'usage.allDeductionSources': 'All',
  'usage.balanceSource': 'Balance',
  'usage.subscriptionSourceOption': '{name}',
  'admin.dashboard.timeRange': 'Time range',
  'admin.dashboard.granularity': 'Granularity',
  'admin.dashboard.day': 'Day',
  'admin.dashboard.hour': 'Hour',
  'admin.dashboard.requestGroup': 'Request Group',
  'admin.dashboard.billingGroup': 'Billing Group',
  'admin.users.columnSettings': 'Columns',
  'admin.usage.group': 'Group',
  'admin.usage.billingType': 'Payment source',
  'admin.usage.billingMode': 'Billing mode',
  'admin.usage.allTypes': 'All types',
  'admin.usage.allBillingTypes': 'All billing types',
  'admin.usage.billingTypeBalance': 'Balance',
  'admin.usage.billingTypeSubscription': 'Subscription',
  'admin.usage.allBillingModes': 'All billing modes',
  'admin.usage.billingModeToken': 'Token',
  'admin.usage.billingModePerRequest': 'Per request',
  'admin.usage.billingModeImage': 'Image',
  'admin.usage.inputCost': 'Input Cost',
  'admin.usage.outputCost': 'Output Cost',
  'admin.usage.cacheCreationCost': 'Cache Creation Cost',
  'admin.usage.cacheReadCost': 'Cache Read Cost',
  'admin.usage.inputTokens': 'Input Tokens',
  'admin.usage.outputTokens': 'Output Tokens',
  'admin.usage.cacheCreationTokens': 'Cache Creation Tokens',
  'admin.usage.cacheReadTokens': 'Cache Read Tokens',
  'admin.usage.cacheCreation5mTokens': 'Cache Creation 5m Tokens',
  'admin.usage.cacheCreation1hTokens': 'Cache Creation 1h Tokens',
  'admin.usage.allGroups': 'All groups',
  'admin.usage.allModels': 'All models',
  'usage.inputTokenPrice': 'Input price',
  'usage.outputTokenPrice': 'Output price',
  'usage.perMillionTokens': '/ 1M tokens',
  'usage.serviceTier': 'Service tier',
  'usage.serviceTierPriority': 'Fast',
  'usage.serviceTierFlex': 'Flex',
  'usage.serviceTierStandard': 'Standard',
  'usage.rate': 'Rate',
  'usage.upstreamUsage': 'Upstream usage',
  'usage.upstreamUsageQuantity': 'Quantity',
  'usage.upstreamUsageRate': 'Rate',
  'usage.upstreamUsageUSDPerUnit': 'USD / unit',
  'usage.upstreamUsageSource': 'Source',
  'usage.upstreamUsageUnits.kiro_credit': 'Credits',
  'usage.upstreamUsageSources.metering_event': 'Kiro',
  'usage.upstreamUsageSources.kiro_metering_event': 'Kiro',
  'usage.upstreamUsageSources.usage_limits_delta': 'Kiro',
  'usage.upstreamUsageSources.kiro_usage_limits_delta': 'Kiro',
  'usage.original': 'Original',
  'usage.billed': 'Billed',
  'usage.routing': 'Routing',
  'usage.groupRoute': 'Group route',
  'usage.currentGroup': 'Current group',
  'usage.groupRouteOrder': 'Group order',
  'usage.multiGroupRoutingEnabled': 'Multi-group routing',
  'usage.allApiKeys': 'All API Keys',
  'usage.errors.allKeys': 'All API Keys',
  'usage.tabs.usage': 'Usage records',
  'usage.tabs.errors': 'Error records',
  'usage.apiKeyFilter': 'API Key',
  'usage.model': 'Model',
  'usage.reasoningEffort': 'Reasoning Effort',
  'usage.endpoint': 'Endpoint',
  'usage.inbound': 'Inbound',
  'usage.upstream': 'Upstream',
  'usage.type': 'Type',
  'usage.tokens': 'Tokens',
  'usage.imageUnit': '张',
  'usage.fileCountUnit': '个',
  'usage.cacheRead': 'Cache Read',
  'usage.cacheWrite': 'Cache Write',
  'usage.tokenDetails': 'Token Breakdown',
  'usage.cacheDetails': 'Cache Breakdown',
  'usage.outputTextTokens': 'Output Text Tokens',
  'usage.imageOutputTokens': 'Output Image Tokens',
  'usage.outputImageCount': 'Output Image Count',
  'usage.inputImageCount': 'Input Image Count',
  'usage.inputFileCount': 'Input File Count',
  'usage.totalTokens': 'Total Tokens',
  'usage.cost': 'Cost',
  'usage.firstToken': 'First Latency',
  'usage.latencyFirstToken': 'First Latency',
  'usage.duration': 'Duration',
  'usage.time': 'Time',
  'usage.userAgent': 'User Agent',
  'usage.costDetails': 'Cost Breakdown',
  'usage.userBilled': 'Billed',
  'usage.imageCount': 'Image count',
  'usage.imageBillingSize': 'Billing size',
  'usage.imageInputSize': 'Input size',
  'usage.imageOutputSize': 'Output size',
  'usage.imageSizeSource': 'Size source',
  'usage.imageSizeBreakdown': 'Size breakdown',
  'usage.imageSizeSourceOutput': 'Upstream output',
  'usage.imageSizeSourceInput': 'Request input',
  'usage.imageSizeSourceDefault': 'Default billing tier',
  'usage.imageSizeSourceLegacy': 'Legacy record',
  'usage.imageSizeSourceMissing': 'Not recorded',
  'usage.imageSizeNotRecorded': 'not recorded',
  'usage.imageSizeLegacyUnstandardized': 'legacy unstandardized',
  'usage.imageSizeUnknown': 'unknown',
  'usage.imageUnitPrice': 'Per-image price',
  'usage.imageTotalPrice': 'Image total price',
  'usage.imageOutputCost': 'Image Output Cost',
  'usage.imageOutputTokenPrice': 'Image output token price',
  'usage.unitPrice': 'Unit price',
  'usage.ws': 'WS',
  'usage.stream': 'Stream',
  'usage.sync': 'Sync',
  'usage.compactionFilter': 'Request Kind',
  'usage.allCompactionTypes': 'All Requests',
  'usage.compactionOnly': 'Compaction Only',
  'usage.unknown': 'Unknown',
  'usage.imageExecutionPaid': 'Paid',
  'usage.imageExecutionFree': 'Free',
  'usage.imageExecutionApi': 'API',
  'usage.exportColumns.time': 'Time',
  'usage.exportColumns.apiKeyName': 'API Key Name',
  'usage.exportColumns.model': 'Model',
  'usage.exportColumns.reasoningEffort': 'Reasoning Effort',
  'usage.exportColumns.inboundEndpoint': 'Inbound Endpoint',
  'usage.exportColumns.type': 'Type',
  'usage.exportColumns.billingMode': 'Billing Mode',
  'usage.exportColumns.multiGroupRouting': 'Multi-Group Routing',
  'usage.exportColumns.unavailableReason': 'Unavailable Reason',
  'usage.exportColumns.inputTokens': 'Input Tokens',
  'usage.exportColumns.outputTokens': 'Output Tokens',
  'usage.exportColumns.thinkingTokens': 'Thinking Tokens',
  'usage.exportColumns.cacheReadTokens': 'Cache Read Tokens',
  'usage.exportColumns.cacheCreationTokens': 'Cache Creation Tokens',
  'usage.exportColumns.rateMultiplier': 'Rate Multiplier',
  'usage.exportColumns.upstreamUsageQuantity': 'Upstream Usage Quantity',
  'usage.exportColumns.upstreamUsageUnit': 'Upstream Usage Unit',
  'usage.exportColumns.upstreamUsageUSDPerUnit': 'Upstream Usage USD Per Unit',
  'usage.exportColumns.upstreamUsageSource': 'Upstream Usage Source',
  'usage.exportColumns.billedCost': 'Billed Cost',
  'usage.exportColumns.originalCost': 'Original Cost',
  'usage.exportColumns.firstTokenMs': 'First Latency',
  'usage.exportColumns.durationMs': 'Duration (ms)',
  'usage.noRecords': 'No records',
  'usage.exporting': 'Exporting',
  'usage.exportCsv': 'Export CSV',
  'usage.failedToLoad': 'Failed to load',
  'usage.noDataToExport': 'No data',
  'usage.preparingExport': 'Preparing export',
  'usage.exportSuccess': 'Export success',
  'usage.exportFailed': 'Export failed',
  'usage.exportRateLimited': 'Rate limited',
  'usage.metric.label': 'Metric',
  'usage.metric.tokens': 'Token Usage',
  'usage.metric.requests': 'Requests',
  'usage.metric.actualCost': 'Actual Spend',
  'usage.export.menu': 'Export',
  'usage.export.detail': 'Export Details (CSV)',
  'usage.export.summary': 'Export Summary',
  'usage.export.summaryTitle': 'Export Usage Summary',
  'usage.export.groupSource': 'Group dimension',
  'usage.export.groupByApiKey': 'Group by API key',
  'usage.export.truncated': 'Summary truncated',
  'usage.export.total': 'Total',
  'usage.export.summarySheet': 'Usage Summary',
  'usage.export.summaryColumns.bucket': 'Date/Time',
  'usage.export.summaryColumns.groupName': 'Group Name',
  'usage.export.summaryColumns.apiKey': 'API Key',
  'usage.export.summaryColumns.modelName': 'Model Name',
  'usage.export.summaryColumns.requests': 'Requests',
  'usage.export.summaryColumns.tokens': 'Token Usage',
  'usage.export.summaryColumns.actualCost': 'Spend Amount (USD)',
  'common.refresh': 'Refresh',
  'common.cancel': 'Cancel',
  'common.confirm': 'Confirm',
  'common.reset': 'Reset',
}

vi.mock('@/api/subscriptions', () => ({ default: { getMySubscriptions } }))

vi.mock('@/api', () => ({
  usageAPI: {
    query,
    getStats,
    getDashboardModels,
    getDashboardSnapshotV2,
    listMyErrorRequests,
    getSummary,
    getSummaryAPIKeys,
  },
  keysAPI: {
    list,
  },
  userGroupsAPI: {
    getAvailable,
  },
}))

const appStoreState = vi.hoisted(() => ({
  cachedPublicSettings: { allow_user_view_error_requests: true } as Record<string, unknown>,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError, showWarning, showSuccess, showInfo,
    get cachedPublicSettings() {
      return appStoreState.cachedPublicSettings
    },
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => Object.entries(params ?? {}).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, String(value)), messages[key] ?? key),
    }),
  }
})

const simpleStub = { template: '<div><slot /></div>' }
const ModelDistributionChartStub = {
  props: ['metric', 'showMetricToggle'],
  emits: ['update:metric'],
  template: '<button data-testid="model-distribution" :data-metric="metric" :data-toggle="showMetricToggle" @click="$emit(\'update:metric\', \'requests\')" />',
}
const GroupDistributionChartStub = {
  props: ['metric', 'showMetricToggle', 'enableBreakdown', 'breakdownMode', 'source', 'showSourceToggle', 'loading', 'groupStats', 'filters'],
  emits: ['update:metric', 'update:source'],
  template: '<button data-testid="group-distribution" :data-metric="metric" :data-toggle="showMetricToggle" :data-breakdown="breakdownMode" @click="$emit(\'update:metric\', \'actual_cost\')" />',
}
const EndpointDistributionChartStub = {
  props: ['metric', 'showMetricToggle'],
  emits: ['update:metric'],
  template: '<button data-testid="endpoint-distribution" :data-metric="metric" :data-toggle="showMetricToggle" @click="$emit(\'update:metric\', \'requests\')" />',
}
const TokenUsageTrendStub = {
  props: ['metric'],
  emits: ['update:metric'],
  template: '<button data-testid="usage-trend" :data-metric="metric" @click="$emit(\'update:metric\', \'actual_cost\')" />',
}
const GroupBadgeStub = {
  props: ['name', 'platform'],
  template: '<span data-testid="group-badge" :data-platform="platform" :class="platform === \'openai\' ? \'bg-emerald-100 text-emerald-700\' : platform === \'anthropic\' ? \'bg-orange-100 text-orange-700\' : \'bg-gray-100 text-gray-700\'"><span data-testid="platform-icon">icon</span>{{ name }}</span>',
}
const DataTableStub = {
  props: ['columns', 'data'],
  template: `
    <div>
      <div data-test="usage-columns">{{ columns.map((column) => column.label).join('|') }}</div>
      <div v-for="row in data" :key="row.request_id">
        <div v-for="column in columns" :key="column.key">
          <slot :name="'cell-' + column.key" :row="row" :value="row[column.key]">
            {{ row[column.key] }}
          </slot>
        </div>
      </div>
    </div>
  `,
}
const PaginationStub = {
  props: {
    page: Number,
    total: Number,
    pageSize: Number,
    pageSizeStorageKey: String,
    pageSizeOptions: {
      type: Array,
      default: () => getConfiguredTablePageSizeOptions(),
    },
  },
  template: '<div data-test="usage-pagination" :data-options="pageSizeOptions.join(\',\')"></div>',
}

const usageLog = {
  id: 1,
  request_id: 'req-user-export',
  actual_cost: 0.092883,
  total_cost: 0.092883,
  rate_multiplier: 1,
  service_tier: 'priority',
  input_cost: 0.020285,
  output_cost: 0.00303,
  cache_creation_cost: 0.000001,
  cache_read_cost: 0.069568,
  input_tokens: 4057,
  output_tokens: 101,
  thinking_tokens: 15,
  cache_creation_tokens: 4,
  cache_read_tokens: 278272,
  cache_creation_5m_tokens: 0,
  cache_creation_1h_tokens: 0,
  image_count: 0,
  image_size: null,
  first_token_ms: 12,
  duration_ms: 345,
  created_at: '2026-03-08T00:00:00Z',
  model: 'gpt-5.4',
  reasoning_effort: null,
  ip_address: '203.0.113.10',
  api_key: { name: 'demo-key' },
  billing_mode: 'token',
  request_type: 'sync',
  stream: false,
  native_compaction_v2: false,
}

function mountUsageView(interactiveSelect = false, interactivePagination = false) {
  return mount(UsageView, {
    global: {
      stubs: {
        AppLayout: simpleStub,
        Pagination: interactivePagination ? false : PaginationStub,
        Select: !interactiveSelect,
        DateRangePicker: true,
        Icon: true,
        Teleport: true,
        DataTable: DataTableStub,
        EmptyState: true,
        GroupBadge: GroupBadgeStub,
        UsageStatsCards: { name: 'UsageStatsCards', props: ['stats'], template: '<div />' },
        UserErrorRequestsTable: { name: 'UserErrorRequestsTable', props: ['rows', 'total', 'loading'], template: '<div />' },
        ModelDistributionChart: ModelDistributionChartStub,
        GroupDistributionChart: GroupDistributionChartStub,
        EndpointDistributionChart: EndpointDistributionChartStub,
        TokenUsageTrend: TokenUsageTrendStub,
      },
    },
  })
}

describe('user UsageView', () => {
  it('filters by historical subscription source independently of consumption and propagates it to stats and exports', async () => {
    getMySubscriptions.mockResolvedValue([
      { id: 5, group_id: 10, status: 'expired', group: { name: 'Source A' } },
      { id: 6, group_id: 10, status: 'revoked', group: { name: 'Source A' } },
    ])
    const wrapper = mountUsageView(true)
    await flushPromises()
    const state = (wrapper.vm as any).$?.setupState
    const sourceSelect = wrapper.findAllComponents(Select).find(select =>
      select.props('options').some((option: SelectOption) => option.value === 'balance')
    )!
    async function chooseSource(label: string) {
      await sourceSelect.get('button.select-trigger').trigger('click')
      await sourceSelect.findAll('[role="option"]').find(option => option.text() === label)!.trigger('click')
      await flushPromises()
    }
    expect(state.billingSourceOptions).toContainEqual({ value: 10, label: 'Source A' })
    expect(state.billingSourceOptions.filter((option: SelectOption) => option.value === 10)).toHaveLength(1)
    state.filters.group_id = 20
    state.pagination.page = 3
    await chooseSource('Source A')
    expect(query).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, group_id: 20, billing_type: 1, subscription_group_id: 10 }), expect.anything())
    expect(getStats).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 20, billing_type: 1, subscription_group_id: 10 }))
    expect(getDashboardSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 20, billing_type: 1, subscription_group_id: 10 }))
    expect(state.buildUsageListParams(1, 100)).toMatchObject({ group_id: 20, billing_type: 1, subscription_group_id: 10 })
    await state.exportSummary()
    expect(getSummary).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 20, billing_type: 1, subscription_group_id: 10 }))
    await chooseSource('Balance')
    expect(query.mock.calls.at(-1)?.[0]).toMatchObject({ group_id: 20, billing_type: 0 })
    expect(query.mock.calls.at(-1)?.[0]).not.toHaveProperty('subscription_group_id')
    await chooseSource('All')
    expect(query.mock.calls.at(-1)?.[0]).not.toHaveProperty('billing_type')
    expect(query.mock.calls.at(-1)?.[0]).not.toHaveProperty('subscription_group_id')
    const columns = wrapper.findComponent(UsageTable).props('columns').map(column => column.key)
    expect(columns[columns.indexOf('billing_mode') + 1]).toBe('billing_source')
    wrapper.unmount()
  })

  beforeEach(() => {
    localStorage.clear()
    delete window.__APP_CONFIG__
    query.mockReset()
    getStats.mockReset()
    getDashboardModels.mockReset()
    getDashboardSnapshotV2.mockReset()
    listMyErrorRequests.mockReset()
    getSummary.mockReset()
    getSummaryAPIKeys.mockReset()
    aoaToSheet.mockClear()
    bookAppendSheet.mockClear()
    writeWorkbook.mockClear()
    saveAs.mockClear()
    list.mockReset()
    getAvailable.mockReset()
    getMySubscriptions.mockReset().mockResolvedValue([])
    showError.mockReset()
    showWarning.mockReset()
    showSuccess.mockReset()
    showInfo.mockReset()

    query.mockResolvedValue({ items: [usageLog], total: 1, pages: 1 })
    getStats.mockResolvedValue({
      total_requests: 1,
      total_input_tokens: 10,
      total_output_tokens: 20,
      total_cache_tokens: 0,
      total_tokens: 30,
      total_cost: 0.1,
      total_actual_cost: 0.08,
      average_duration_ms: 12,
      endpoints: [],
      upstream_endpoints: [],
      endpoint_paths: [],
    })
    getDashboardModels.mockResolvedValue({
      models: [{ model: 'gpt-5.4', requests: 1, input_tokens: 10, output_tokens: 20, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 30, cost: 0.1, actual_cost: 0.08 }],
      start_date: '2026-03-08',
      end_date: '2026-03-08',
    })
    getDashboardSnapshotV2.mockResolvedValue({
      generated_at: '2026-03-08T00:00:00Z',
      start_date: '2026-03-08',
      end_date: '2026-03-08',
      granularity: 'hour',
      trend: [],
      groups: [],
    })
    listMyErrorRequests.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    getSummary.mockResolvedValue({
      items: [],
      total: { requests: 0, total_tokens: 0, actual_cost: 0 },
      start_date: '2026-03-08',
      end_date: '2026-03-08',
      timezone: 'UTC',
      granularity: 'hour',
      group_by_api_key: false,
      truncated: false,
    })
    getSummaryAPIKeys.mockResolvedValue({
      items: [],
      total: { requests: 0, total_tokens: 0, actual_cost: 0 },
      truncated: false,
    })
    list.mockResolvedValue({ items: [{ id: 1, name: 'demo-key' }], total: 1, page: 1, page_size: 100, pages: 1 })
    getAvailable.mockResolvedValue([{ id: 1, name: 'default' }])

    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      top: 20,
      left: 20,
      right: 120,
      bottom: 40,
      width: 100,
      height: 20,
      toJSON: () => ({}),
    } as DOMRect)

    ;(globalThis as any).ResizeObserver = class {
      observe() {}
      disconnect() {}
    }
  })

  afterEach(() => {
    vi.restoreAllMocks()
    restoreWindowDescriptor('innerWidth', originalInnerWidthDescriptor)
    localStorage.clear()
    delete window.__APP_CONFIG__
    vi.unstubAllGlobals()
  })

  it('invalidates the summary when the key changes and recovers on refresh', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    const cards = () => wrapper.findComponent({ name: 'UsageStatsCards' })
    expect(cards().props('stats').total_actual_cost).toBe(0.08)

    let rejectStats!: (error: Error) => void
    getStats.mockReturnValueOnce(new Promise((_, reject) => { rejectStats = reject }))
    const select = wrapper.findAllComponents(Select).find((item) =>
      item.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    select.vm.$emit('update:modelValue', 1)
    select.vm.$emit('change', 1)
    await flushPromises()
    expect(cards().exists()).toBe(false)

    rejectStats(new Error('timeout'))
    await flushPromises()
    expect(wrapper.text()).toContain('usage.statsUnavailable')
    getStats.mockResolvedValueOnce({ total_actual_cost: 0 })
    await wrapper.findAll('button').find((button) => button.text() === 'Refresh')!.trigger('click')
    await flushPromises()
    expect(cards().props('stats').total_actual_cost).toBe(0)
    wrapper.unmount()
  })

  it('only accepts the current error page response and loading state', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    let resolveFirst!: (result: unknown) => void
    let rejectSecond!: (error: Error) => void
    let resolveLatest!: (result: unknown) => void
    listMyErrorRequests
      .mockReturnValueOnce(new Promise((resolve) => { resolveFirst = resolve }))
      .mockReturnValueOnce(new Promise((_, reject) => { rejectSecond = reject }))
      .mockReturnValueOnce(new Promise((resolve) => { resolveLatest = resolve }))
    await wrapper.findAll('button').find((button) => button.text() === 'Error records')!.trigger('click')
    const table = wrapper.getComponent({ name: 'UserErrorRequestsTable' })
    table.vm.$emit('update:page', 2)
    table.vm.$emit('update:page', 3)
    rejectSecond(new Error('obsolete request'))
    await flushPromises()
    expect(table.props('loading')).toBe(true)
    expect(showError).not.toHaveBeenCalled()

    resolveLatest({ items: [{ id: 3 }], total: 55 })
    await flushPromises()
    resolveFirst({ items: [{ id: 1 }], total: 10 })
    await flushPromises()
    expect(table.props()).toMatchObject({ rows: [{ id: 3 }], total: 55, loading: false })
    wrapper.unmount()
  })

  it('loads logs, stats, model stats, and snapshot on first render', async () => {
    const wrapper = mountUsageView()
    await flushPromises()

    expect(wrapper.findComponent(UsageTable).props('columns').map((column: { key: string }) => column.key)).toContain('latency')
    expect(query).toHaveBeenCalled()
    expect(getStats).toHaveBeenCalled()
    expect(getDashboardModels).toHaveBeenCalled()
    expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
    expect(getDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({
      include_trend: true,
      include_model_stats: false,
      include_group_stats: true,
      group_source: 'request',
    }))
    expect(list).toHaveBeenCalledTimes(1)
    expect(list).toHaveBeenCalledWith(1, 100)
    expect(getAvailable).toHaveBeenCalled()
    expect(wrapper.text()).toContain('First Latency')
  })

  it('切换分组来源只重新加载分组并沿用当前过滤条件', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    state.filters = { ...state.filters, api_key_id: 3, group_id: 7, subscription_group_id: 12, billing_type: 1, model: 'gpt-5' }
    state.applyFilters()
    await flushPromises()
    expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
    expect(getDashboardSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ group_source: 'request', include_trend: true, include_group_stats: true }))
    const originalFilters = { ...state.filters }
    const chart = wrapper.findComponent(GroupDistributionChartStub)
    expect(chart.props('source')).toBe('request')
    expect(chart.props('showSourceToggle')).toBe(true)
    getDashboardSnapshotV2.mockClear()
    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()

    chart.vm.$emit('update:source', 'billing')
    await flushPromises()

    expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
    expect(getDashboardSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({
      api_key_id: 3, group_id: 7, subscription_group_id: 12, billing_type: 1, model: 'gpt-5',
      start_date: state.startDate, end_date: state.endDate, granularity: state.granularity,
      group_source: 'billing', include_trend: false, include_model_stats: false, include_group_stats: true,
    }))
    expect(query).not.toHaveBeenCalled()
    expect(getStats).not.toHaveBeenCalled()
    expect(getDashboardModels).not.toHaveBeenCalled()
    expect(state.filters).toEqual(originalFilters)
    expect(chart.props('metric')).toBe('tokens')
    await wrapper.get('[data-testid="group-distribution"]').trigger('click')
    expect(chart.props('source')).toBe('billing')
    expect(chart.props('metric')).toBe('actual_cost')
    expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
    getDashboardSnapshotV2.mockClear()
    state.refreshData()
    await flushPromises()
    expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
    expect(getDashboardSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ group_source: 'billing', include_trend: true, include_group_stats: true }))
    wrapper.unmount()
  })

  it.each(['resolve', 'reject'] as const)('快切换来源时隔离全页与分组旧请求 %s 及 loading', async (outcome) => {
    getDashboardSnapshotV2.mockResolvedValueOnce({ groups: [{ group_id: 1, group_name: 'previous' }] })
    const wrapper = mountUsageView()
    await flushPromises()
    let resolveOld!: (value: unknown) => void
    let rejectOld!: (reason: unknown) => void
    let resolveGroup!: (value: unknown) => void
    let rejectGroup!: (reason: unknown) => void
    let resolveCurrent!: (value: unknown) => void
    getDashboardSnapshotV2
      .mockReturnValueOnce(new Promise((resolve, reject) => { resolveOld = resolve; rejectOld = reject }))
      .mockReturnValueOnce(new Promise((resolve, reject) => { resolveGroup = resolve; rejectGroup = reject }))
      .mockReturnValueOnce(new Promise((resolve) => { resolveCurrent = resolve }))
    const chart = wrapper.findComponent(GroupDistributionChartStub)
    ;(wrapper.vm as any).$.setupState.refreshData()
    chart.vm.$emit('update:source', 'billing')
    await nextTick()
    chart.vm.$emit('update:source', 'request')
    await nextTick()
    if (outcome === 'resolve') resolveOld({ groups: [{ group_id: 99, group_name: 'stale' }] })
    else rejectOld(new Error('stale snapshot'))
    await flushPromises()
    expect(chart.props('loading')).toBe(true)
    expect(chart.props('groupStats')).toEqual([{ group_id: 1, group_name: 'previous' }])
    resolveCurrent({ groups: [{ group_id: 7, group_name: 'current' }] })
    await flushPromises()
    if (outcome === 'resolve') resolveGroup({ groups: [{ group_id: 98, group_name: 'stale group' }] })
    else rejectGroup(new Error('stale group'))
    await flushPromises()
    expect(chart.props('groupStats')).toEqual([{ group_id: 7, group_name: 'current' }])
    expect(chart.props('loading')).toBe(false)
    expect(getDashboardSnapshotV2.mock.calls.at(-1)?.[0].group_source).toBe('request')
    wrapper.unmount()
  })

  it('includes API keys after the first page in both record filters and queries by the selected key', async () => {
    const firstPageKeys = Array.from({ length: 100 }, (_, index) => ({
      id: index + 1,
      name: `key-${index + 1}`,
    }))
    const laterKey = { id: 101, name: 'key-from-second-page' }
    list
      .mockResolvedValueOnce({ items: firstPageKeys, total: 101, page: 1, page_size: 100, pages: 2 })
      .mockResolvedValueOnce({ items: [laterKey], total: 101, page: 2, page_size: 100, pages: 2 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list.mock.calls).toEqual([[1, 100], [2, 100]])
    const usageKeySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(usageKeySelect.props('options')).toHaveLength(102)
    expect(usageKeySelect.props('options')).toContainEqual({ value: laterKey.id, label: laterKey.name })

    query.mockClear()
    usageKeySelect.vm.$emit('update:modelValue', laterKey.id)
    usageKeySelect.vm.$emit('change', laterKey.id)
    await flushPromises()

    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ api_key_id: laterKey.id, page: 1 }),
      expect.anything()
    )

    await wrapper.findAll('button').find((button) => button.text() === 'Error records')!.trigger('click')
    await flushPromises()

    const errorKeySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(errorKeySelect.props('options')).toHaveLength(102)
    expect(errorKeySelect.props('options')).toContainEqual({ value: laterKey.id, label: laterKey.name })

    listMyErrorRequests.mockClear()
    errorKeySelect.vm.$emit('update:modelValue', laterKey.id)
    errorKeySelect.vm.$emit('change', laterKey.id)
    await flushPromises()

    expect(listMyErrorRequests).toHaveBeenCalledWith(
      expect.objectContaining({ api_key_id: laterKey.id, page: 1 })
    )
    expect(list).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('does not request another API key page when the user has no keys', async () => {
    list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 100, pages: 0 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list.mock.calls).toEqual([[1, 100]])
    const keySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(keySelect.props('options')).toEqual([{ value: null, label: 'All API Keys' }])
    expect(getAvailable).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('stops loading API keys when a later page is empty despite an outdated page count', async () => {
    const firstPageKeys = Array.from({ length: 100 }, (_, index) => ({
      id: index + 1,
      name: `key-${index + 1}`,
    }))
    list
      .mockResolvedValueOnce({ items: firstPageKeys, total: 201, page: 1, page_size: 100, pages: 3 })
      .mockResolvedValueOnce({ items: [], total: 201, page: 2, page_size: 100, pages: 3 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list.mock.calls).toEqual([[1, 100], [2, 100]])
    const keySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(keySelect.props('options')).toHaveLength(101)
    expect(keySelect.props('options')).toContainEqual({ value: 100, label: 'key-100' })
    wrapper.unmount()
  })

  it('propagates and resets the native compaction filter across page requests', async () => {
    const wrapper = mountUsageView()
    await flushPromises()

    expect((wrapper.vm as any).compactionOptions).toEqual([
      { value: null, label: 'All Requests' },
      { value: true, label: 'Compaction Only' },
    ])

    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()
    getDashboardSnapshotV2.mockClear()

    ;(wrapper.vm as any).filters.native_compaction_v2 = true
    ;(wrapper.vm as any).applyFilters()
    await flushPromises()

    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: true }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getDashboardModels).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))

    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()
    getDashboardSnapshotV2.mockClear()

    ;(wrapper.vm as any).resetFilters()
    await flushPromises()

    expect((wrapper.vm as any).filters.native_compaction_v2).toBeNull()
    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: null }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getDashboardModels).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
  })

  it('keeps all four chart metrics independent and defaults each to tokens', async () => {
    const wrapper = mountUsageView()
    await flushPromises()

    const modelChart = wrapper.get('[data-testid="model-distribution"]')
    const groupChart = wrapper.get('[data-testid="group-distribution"]')
    const endpointChart = wrapper.get('[data-testid="endpoint-distribution"]')
    const trendChart = wrapper.get('[data-testid="usage-trend"]')

    expect(wrapper.text()).not.toContain('Metric:')
    expect(modelChart.attributes('data-metric')).toBe('tokens')
    expect(modelChart.attributes('data-toggle')).toBe('true')
    expect(groupChart.attributes('data-metric')).toBe('tokens')
    expect(groupChart.attributes('data-toggle')).toBe('true')
    expect(groupChart.attributes('data-breakdown')).toBe('api_keys')
    expect(endpointChart.attributes('data-metric')).toBe('tokens')
    expect(endpointChart.attributes('data-toggle')).toBe('true')
    expect(trendChart.attributes('data-metric')).toBe('tokens')

    await modelChart.trigger('click')
    expect(modelChart.attributes('data-metric')).toBe('requests')
    expect(groupChart.attributes('data-metric')).toBe('tokens')
    expect(endpointChart.attributes('data-metric')).toBe('tokens')
    expect(trendChart.attributes('data-metric')).toBe('tokens')

    await groupChart.trigger('click')
    expect(modelChart.attributes('data-metric')).toBe('requests')
    expect(groupChart.attributes('data-metric')).toBe('actual_cost')
    expect(endpointChart.attributes('data-metric')).toBe('tokens')
    expect(trendChart.attributes('data-metric')).toBe('tokens')

    await endpointChart.trigger('click')
    await trendChart.trigger('click')
    expect(modelChart.attributes('data-metric')).toBe('requests')
    expect(groupChart.attributes('data-metric')).toBe('actual_cost')
    expect(endpointChart.attributes('data-metric')).toBe('requests')
    expect(trendChart.attributes('data-metric')).toBe('actual_cost')
  })

  it.each(['request', 'billing'] as const)('defaults summary export to the %s chart source and allows an independent selection', async (chartSource) => {
    const wrapper = mountUsageView(true)
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    const chart = wrapper.findComponent(GroupDistributionChartStub)
    chart.vm.$emit('update:source', chartSource)
    await flushPromises()
    state.granularity = 'hour'
    state.filters = { ...state.filters, api_key_id: 3, group_id: 7, model: 'gpt-5', billing_type: 1, subscription_group_id: 12 }
    state.openSummaryExport()
    await nextTick()

    const sourceSelect = wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'summary-export-group-source')!
    expect(wrapper.text()).toContain('Group dimension')
    expect(sourceSelect.props('modelValue')).toBe(chartSource)
    expect(sourceSelect.props('options')).toEqual([
      { value: 'request', label: 'Request Group' },
      { value: 'billing', label: 'Billing Group' },
    ])
    expect(state.summaryExportGranularity).toBe('hour')
    expect(state.summaryExportGroupByAPIKey).toBe(false)
    getDashboardSnapshotV2.mockClear()
    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()

    const exportSource = chartSource === 'billing' ? 'request' : 'billing'
    await sourceSelect.get('button.select-trigger').trigger('click')
    await sourceSelect.findAll('[role="option"]').find(option => option.text() === (exportSource === 'billing' ? 'Billing Group' : 'Request Group'))!.trigger('click')
    expect(sourceSelect.props('modelValue')).toBe(exportSource)
    expect(chart.props('source')).toBe(chartSource)
    expect(getDashboardSnapshotV2).not.toHaveBeenCalled()
    expect(query).not.toHaveBeenCalled()
    expect(getStats).not.toHaveBeenCalled()
    expect(getDashboardModels).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="summary-export-confirm"]').trigger('click')
    await flushPromises()
    expect(getSummary).toHaveBeenCalledWith(expect.objectContaining({
      group_source: exportSource,
      granularity: 'hour',
      group_by_api_key: false,
      api_key_id: 3,
      group_id: 7,
      model: 'gpt-5',
      billing_type: 1,
      subscription_group_id: 12,
      start_date: state.startDate,
      end_date: state.endDate,
    }))
    expect(chart.props('source')).toBe(chartSource)
    expect(state.showSummaryExportDialog).toBe(false)
    state.openSummaryExport()
    await nextTick()
    expect(state.summaryExportGroupSource).toBe(chartSource)
    expect(wrapper.findAllComponents(Select).find(select => select.attributes('data-testid') === 'summary-export-group-source')!.props('modelValue')).toBe(chartSource)
    wrapper.unmount()
  })

  it.each([
    { groupSource: 'request', groupByAPIKey: false },
    { groupSource: 'request', groupByAPIKey: true },
    { groupSource: 'billing', groupByAPIKey: false },
    { groupSource: 'billing', groupByAPIKey: true },
  ] as const)('exports $groupSource summary XLSX with fixed columns, totals, and group_by_api_key=$groupByAPIKey', async ({ groupSource, groupByAPIKey }) => {
    getSummary.mockResolvedValueOnce({
      items: [{
        bucket: '2026-08-01 12:00',
        group_id: 7,
        group_name: 'primary',
        ...(groupByAPIKey ? { api_key_id: 3, api_key_name: 'key-a' } : {}),
        model: 'gpt-5',
        requests: 4,
        total_tokens: 1234567890123.4,
        actual_cost: 1234567890123.45,
      }],
      total: { requests: 9, total_tokens: 2500000000000.6, actual_cost: 2345678901234.5 },
      start_date: '2026-08-01',
      end_date: '2026-08-01',
      timezone: 'UTC',
      granularity: 'hour',
      group_by_api_key: groupByAPIKey,
      truncated: false,
    })
    const wrapper = mountUsageView()
    await flushPromises()
    const setupState = (wrapper.vm as any).$?.setupState
    setupState.startDate = '2026-08-01'
    setupState.endDate = '2026-08-01'
    setupState.summaryExportGranularity = 'hour'
    setupState.summaryExportGroupByAPIKey = groupByAPIKey
    setupState.summaryExportGroupSource = groupSource

    await setupState.exportSummary()

    expect(getSummary).toHaveBeenCalledWith(expect.objectContaining({
      granularity: 'hour',
      group_by_api_key: groupByAPIKey,
      group_source: groupSource,
    }))
    expect(getSummary.mock.calls.at(-1)?.[0]).not.toHaveProperty('metric')
    const rows = aoaToSheet.mock.calls.at(-1)?.[0]
    const sheet = aoaToSheet.mock.results.at(-1)?.value as Record<string, any>
    const requestsColumn = groupByAPIKey ? 'E' : 'D'
    const tokensColumn = groupByAPIKey ? 'F' : 'E'
    const costColumn = groupByAPIKey ? 'G' : 'F'
    expect(rows[0]).toEqual([
      'Date/Time',
      groupSource === 'billing' ? 'Billing Group' : 'Request Group',
      ...(groupByAPIKey ? ['API Key'] : []),
      'Model Name',
      'Requests',
      'Token Usage',
      'Spend Amount (USD)',
    ])
    expect(rows[1]).toEqual([
      '2026-08-01 12:00',
      'primary',
      ...(groupByAPIKey ? ['key-a'] : []),
      'gpt-5',
      4,
      1234567890123,
      1234567890123.45,
    ])
    expect(rows[2]).toEqual([
      'Total',
      '-',
      ...(groupByAPIKey ? ['-'] : []),
      '-',
      9,
      2500000000001,
      2345678901234.5,
    ])
    expect(sheet[`${requestsColumn}2`]).toMatchObject({ v: 4, z: '#,##0' })
    expect(sheet[`${tokensColumn}2`]).toMatchObject({ v: 1234567890123, z: '#,##0' })
    expect(sheet[`${costColumn}2`]).toMatchObject({ v: 1234567890123.45, z: '#,##0.00' })
    expect(sheet[`${requestsColumn}3`]).toMatchObject({ v: 9, z: '#,##0' })
    expect(sheet[`${tokensColumn}3`]).toMatchObject({ v: 2500000000001, z: '#,##0' })
    expect(sheet[`${costColumn}3`]).toMatchObject({ v: 2345678901234.5, z: '#,##0.00' })
    expect(sheet['!cols'][tokensColumn.charCodeAt(0) - 65].wch).toBeGreaterThanOrEqual('2,500,000,000,001'.length + 2)
    expect(sheet['!cols'][costColumn.charCodeAt(0) - 65].wch).toBeGreaterThanOrEqual('2,345,678,901,234.50'.length + 2)
    expect(saveAs).toHaveBeenCalledOnce()
    expect(saveAs).toHaveBeenCalledWith(
      expect.any(Blob),
      `usage_summary_hour_${groupSource}_${groupByAPIKey ? 'api-keys' : 'groups'}_2026-08-01_to_2026-08-01.xlsx`,
    )
    expect(bookAppendSheet).toHaveBeenCalledWith(expect.anything(), sheet, 'Usage Summary')
    expect(writeWorkbook).toHaveBeenCalledWith(expect.anything(), { bookType: 'xlsx', type: 'array', cellStyles: true })
    wrapper.unmount()
  })

  it.each(['request', 'billing'] as const)('refuses to export a truncated %s summary', async (groupSource) => {
    getSummary.mockResolvedValueOnce({
      items: [],
      total: { requests: 9, total_tokens: 2500, actual_cost: 1.5 },
      start_date: '2026-08-01',
      end_date: '2026-08-01',
      timezone: 'UTC',
      granularity: 'day',
      group_by_api_key: false,
      truncated: true,
    })
    const wrapper = mountUsageView()
    await flushPromises()

    const state = (wrapper.vm as any).$?.setupState
    state.summaryExportGroupSource = groupSource
    await state.exportSummary()

    expect(getSummary).toHaveBeenCalledWith(expect.objectContaining({ group_source: groupSource }))
    expect(showWarning).toHaveBeenCalledWith('Summary truncated')
    expect(aoaToSheet).not.toHaveBeenCalled()
    expect(saveAs).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('exports csv with current filters and requested image quality only', async () => {
    query.mockResolvedValue({
      items: [usageLog, {
        ...usageLog,
        request_id: 'req-user-image-mapped',
        model: 'gpt-image-1',
        reasoning_effort: 'high',
        upstream_reasoning_effort: 'medium',
        billing_mode: 'image',
        image_count: 1,
      }],
      total: 2,
      pages: 1,
    })
    const wrapper = mountUsageView()
    await flushPromises()
    ;(wrapper.vm as any).filters.native_compaction_v2 = true

    let exportedBlob: Blob | null = null
    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn((blob: Blob | MediaSource) => {
      exportedBlob = blob as Blob
      return 'blob:usage-export'
    }) as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    await (wrapper.vm as any).exportToCSV()

    expect(exportedBlob).not.toBeNull()
    expect(query).toHaveBeenCalledWith(expect.objectContaining({
      page_size: 1000,
      sort_by: 'created_at',
      sort_order: 'desc',
      native_compaction_v2: true,
    }))
    expect(clickSpy).toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalled()
    expect(csvContent.startsWith('\uFEFF')).toBe(true)
    const csvLines = csvContent.slice(1).split('\n')
    expect(csvLines[0].split(',')).toEqual([
      'Time',
      'API Key Name',
      'Model',
      'Reasoning Effort',
      'Inbound Endpoint',
      'IP Address',
      'Type',
      'Billing Mode',
      'Group route',
      'Multi-Group Routing',
      'Unavailable Reason',
      'Input Tokens',
      'Output Tokens',
      'Thinking Tokens',
      'Cache Read Tokens',
      'Cache Creation Tokens',
      'Output Image Count',
      'Input Image Count',
      'Input File Count',
      'Rate Multiplier',
      'Upstream Usage Quantity',
      'Upstream Usage Unit',
      'Upstream Usage USD Per Unit',
      'Upstream Usage Source',
      'Billed Cost',
      'Original Cost',
      'First Latency',
      'Duration (ms)',
    ])
    expect(csvLines[1].split(',')).toEqual([
      '2026-03-08T00:00:00Z',
      'demo-key',
      'gpt-5.4',
      '-',
      '',
      '203.0.113.10',
      'Sync',
      'Token',
      '',
      'N',
      '',
      '4057',
      '101',
      '15',
      '278272',
      '4',
      '0',
      '',
      '',
      '1',
      '',
      '',
      '',
      '',
      '0.09288300',
      '0.09288300',
      '12',
      '345',
    ])
    const imageCells = csvLines[2].split(',')
    const headers = csvLines[0].split(',')
    expect(imageCells[headers.indexOf('Model')]).toBe('gpt-image-1')
    expect(imageCells[headers.indexOf('Reasoning Effort')]).toBe('High')
    expect(imageCells[headers.indexOf('Billing Mode')]).toBe('Image')
    expect(csvContent).not.toContain('Medium')
    expect(csvContent).toContain('IP Address')
    expect(csvContent).toContain('203.0.113.10')
    expect(csvContent).toContain('Billed Cost')
    expect(csvContent).toContain('Original Cost')
    expect(csvContent).not.toContain('Upstream Endpoint')
    expect(csvContent).not.toContain('account_cost')
    expect(csvContent).not.toContain('account_rate_multiplier')

    window.URL.createObjectURL = originalCreateObjectURL
    window.URL.revokeObjectURL = originalRevokeObjectURL
    vi.unstubAllGlobals()
    clickSpy.mockRestore()
  })

  it('keeps formula-injection protection for dangerous exported values', async () => {
    query.mockResolvedValue({
      items: [{ ...usageLog, api_key: { name: '-1+1' } }],
      total: 1,
      pages: 1,
    })
    const wrapper = mountUsageView()
    await flushPromises()

    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    try {
      await (wrapper.vm as any).exportToCSV()
      expect(csvContent).toContain(',"\'-1+1",gpt-5.4,')
      expect(csvContent).not.toContain(',-1+1,')
      expect(showSuccess).toHaveBeenCalled()
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      vi.unstubAllGlobals()
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it.each(['=1+1', '+1+1', '-1+1', '@SUM(A1)', '\tformula', '\rformula'])(
    'escapes dangerous CSV prefix %j while preserving the missing-value placeholder', async (value) => {
      query.mockResolvedValue({ items: [{ ...usageLog, api_key: { name: value } }], total: 1, pages: 1 })
      const wrapper = mountUsageView()
      await flushPromises()
      let csvContent = ''
      const OriginalBlob = globalThis.Blob
      vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
        csvContent = parts.map(String).join('')
        return new OriginalBlob(parts, options)
      }))
      const originalCreateObjectURL = window.URL.createObjectURL
      const originalRevokeObjectURL = window.URL.revokeObjectURL
      window.URL.createObjectURL = vi.fn(() => 'blob:usage-export')
      window.URL.revokeObjectURL = vi.fn()
      const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
      try {
        await (wrapper.vm as any).exportToCSV()
        const cells = csvContent.slice(1).split('\n')[1].split(',')
        expect(cells[1]).toBe(`"'${value}"`)
        expect(cells[3]).toBe('-')
      } finally {
        window.URL.createObjectURL = originalCreateObjectURL
        window.URL.revokeObjectURL = originalRevokeObjectURL
        vi.unstubAllGlobals()
        clickSpy.mockRestore()
        wrapper.unmount()
      }
    }
  )

  it('keeps the initial filters, sort, and filename while exporting multiple pages', async () => {
    const pageResponse = { items: [usageLog], total: 1001, pages: 2 }
    query.mockResolvedValue(pageResponse)
    const wrapper = mountUsageView()
    await flushPromises()

    const datePicker = wrapper.findComponent(DateRangePicker)
    datePicker.vm.$emit('change', { startDate: '2026-03-01', endDate: '2026-03-08', preset: null })
    await flushPromises()

    let resolveFirstPage!: (value: typeof pageResponse) => void
    const firstPage = new Promise<typeof pageResponse>((resolve) => { resolveFirstPage = resolve })
    query.mockClear()
    query.mockImplementation((params, options) =>
      !options && params.page === 1 ? firstPage : Promise.resolve(pageResponse)
    )
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export')
    window.URL.revokeObjectURL = vi.fn()
    let filename = ''
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function () {
      filename = this.download
    })

    try {
      await wrapper.findAll('button').find((button) => button.text() === 'Export')!.trigger('click')
      expect(query).not.toHaveBeenCalled()
      await wrapper.findAll('button').find((button) => button.text() === 'Export Details (CSV)')!.trigger('click')
      const initialParams = { ...query.mock.calls[0][0] }
      expect(initialParams).toMatchObject({
        page: 1, page_size: 1000, start_date: '2026-03-01', end_date: '2026-03-08',
        sort_by: 'created_at', sort_order: 'desc',
      })

      const keySelect = wrapper.findAllComponents(Select).find((select) =>
        select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
      )!
      keySelect.vm.$emit('update:modelValue', 1)
      keySelect.vm.$emit('change', 1)
      datePicker.vm.$emit('change', { startDate: '2026-04-01', endDate: '2026-04-08', preset: null })
      wrapper.findComponent(UsageTable).vm.$emit('sort', 'actual_cost', 'asc')
      await flushPromises()
      expect(query).toHaveBeenCalledWith(expect.objectContaining({
        api_key_id: 1, start_date: '2026-04-01', end_date: '2026-04-08',
        sort_by: 'actual_cost', sort_order: 'asc',
      }), expect.anything())

      resolveFirstPage(pageResponse)
      await flushPromises()

      const exportCalls = query.mock.calls.filter((call) => call.length === 1)
      expect.soft(exportCalls).toEqual([[initialParams], [{ ...initialParams, page: 2 }]])
      expect.soft(filename).toBe('usage_2026-03-01_to_2026-03-08.csv')
      expect(showSuccess).toHaveBeenCalledWith('Export success')
      expect(showError).not.toHaveBeenCalled()
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('waits for Retry-After and retries the same page when export is rate limited', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    query.mockClear()
    query.mockRejectedValueOnce({ status: 429, code: 'RATE_LIMITED', retry_after_seconds: 2 })
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    vi.useFakeTimers()

    try {
      const exporting = (wrapper.vm as any).exportToCSV()
      await vi.advanceTimersByTimeAsync(1999)
      expect(query).toHaveBeenCalledTimes(1)
      expect(showInfo).toHaveBeenCalledWith('Rate limited')

      await vi.advanceTimersByTimeAsync(1)
      await exporting
      expect(query).toHaveBeenCalledTimes(2)
      expect(query.mock.calls[1]).toEqual(query.mock.calls[0])
      expect(clickSpy).toHaveBeenCalled()
      expect(showSuccess).toHaveBeenCalledWith('Export success')
      expect(showError).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('fails the export after repeated rate limiting', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    query.mockClear()
    query.mockRejectedValue({ status: 429, code: 'RATE_LIMITED', retry_after_seconds: 1 })
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.useFakeTimers()

    try {
      const exporting = (wrapper.vm as any).exportToCSV()
      await vi.advanceTimersByTimeAsync(3000)
      await exporting
      expect(query).toHaveBeenCalledTimes(4)
      expect(clickSpy).not.toHaveBeenCalled()
      expect(showError).toHaveBeenCalledWith('Export failed')
      expect((wrapper.vm as any).exporting).toBe(false)
    } finally {
      vi.useRealTimers()
      vi.mocked(console.error).mockRestore()
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('shows fast service tier and unit prices in user tooltip', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-1',
          actual_cost: 0.092883,
          total_cost: 0.092883,
          rate_multiplier: 0.031,
          service_tier: 'priority',
          input_cost: 0.020285,
          output_cost: 0.00303,
          cache_creation_cost: 0,
          cache_read_cost: 0.069568,
          input_tokens: 4057,
          output_tokens: 101,
          thinking_tokens: 0,
          cache_creation_tokens: 0,
          first_token_ms: null,
          duration_ms: 1,
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()

    await flushPromises()
    await nextTick()

    const setupState = (wrapper.getComponent(UsageTable).vm as any).$?.setupState
    setupState.tooltipData = {
      request_id: 'req-user-1',
      actual_cost: 0.092883,
      total_cost: 0.092883,
      rate_multiplier: 0.031,
      service_tier: 'priority',
      input_cost: 0.020285,
      output_cost: 0.00303,
      cache_creation_cost: 0,
      cache_read_cost: 0.069568,
      upstream_usage_quantity: 0.021287865,
      upstream_usage_unit: 'kiro_credit',
      upstream_usage_usd_per_unit: 0.04,
      upstream_usage_source: 'metering_event',
      input_tokens: 4057,
      output_tokens: 101,
      thinking_tokens: 0,
      image_count: 0,
    }
    setupState.tooltipVisible = true
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Upstream usage')
    expect(text).toContain('Quantity0.021288')
    expect(text).toContain('Rate$0.04/Credits')
    expect(text).toContain('SourceKiro')
    expect(text).toContain('Service tier')
    expect(text).toContain('Fast')
    expect(text).toContain('Rate')
    expect(text).toContain('0.031x')
    expect(text).toContain('Billed')
    expect(text).toContain('$0.092883')
    expect(text).toContain('$5.0000 / 1M tokens')
    expect(text).toContain('$30.0000 / 1M tokens')
  })

  it('flips cost tooltip inside the mobile viewport when the info icon is near the right edge', async () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 320 })
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('fixed')) return { left: 0, top: 0, right: 260, bottom: 200, width: 260, height: 200 } as DOMRect
      return { left: 300, top: 20, right: 316, bottom: 36, width: 16, height: 16 } as DOMRect
    })

    const row = {
      ...usageLog,
      request_id: 'req-user-mobile-tooltip',
      actual_cost: 0.02,
      total_cost: 0.02,
      input_cost: 0.01,
      output_cost: 0.01,
      input_tokens: 100,
      output_tokens: 200,
      thinking_tokens: 0,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_cost: 0,
      cache_read_cost: 0,
    }
    query.mockResolvedValue({ items: [row], total: 1, pages: 1 })

    const wrapper = mountUsageView()
    await flushPromises()

    const target = document.createElement('div')
    vi.spyOn(target, 'getBoundingClientRect').mockReturnValue({
      x: 300,
      y: 20,
      top: 20,
      left: 300,
      right: 316,
      bottom: 36,
      width: 16,
      height: 16,
      toJSON: () => ({}),
    } as DOMRect)

    const setupState = (wrapper.getComponent(UsageTable).vm as any).$?.setupState
    setupState.showTooltip({ currentTarget: target } as MouseEvent, row)
    await nextTick()
    await nextTick()

    const tooltip = wrapper.findAll('div').find((node) => node.classes().includes('fixed') && node.classes().includes('z-[9999]'))!
    const style = tooltip.attributes('style') ?? ''
    const left = Number(style.match(/left:\s*([\d.]+)px/)?.[1])
    const top = Number(style.match(/top:\s*([\d.]+)px/)?.[1])
    expect(left).toBe(300 - 8 - 260)
    expect(left + 260).toBe(300 - 8)
    expect(left).toBeGreaterThanOrEqual(8)
    expect(left + 260).toBeLessThanOrEqual(320 - 8)
    expect(top).toBe(8)
    expect(top + 200).toBeLessThanOrEqual(window.innerHeight - 8)
    expect(tooltip.find('.absolute.left-full').exists()).toBe(true)
  })

  it('shows composite image request type label and removes route text from token column', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-image-1',
          request_type: 'stream',
          model: 'gpt-image-2',
          actual_cost: 0.02,
          total_cost: 0.02,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 0,
          output_tokens: 0,
          thinking_tokens: 0,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          image_output_tokens: 1756,
          cache_creation_5m_tokens: 0,
          cache_creation_1h_tokens: 0,
          image_count: 2,
          image_input_count: 10,
          file_input_count: 3,
          image_size: '2K',
          billing_mode: 'image',
          upstream_endpoint: '/v1/responses',
          first_token_ms: 321,
          duration_ms: 120,
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()

    await flushPromises()
    await nextTick()

    expect(wrapper.find('[data-testid="usage-type-badge-primary"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="usage-type-badge-secondary"]').exists()).toBe(false)

    const text = wrapper.text()
    expect(text.indexOf('3个')).toBeLessThan(text.indexOf('10张'))
    expect(text.indexOf('10张')).toBeLessThan(text.indexOf('2张'))
    expect(wrapper.find('[data-testid="usage-input-file-count"] svg').exists()).toBe(true)
    expect(text).toContain('(2K)')
    expect(text).toContain('1,756')
    expect(text).not.toContain('Responses')
  })

  it('shows output image count in the token tooltip for image rows', async () => {
    const row = {
      ...usageLog,
      request_id: 'req-user-image-output-count',
      request_type: 'sync',
      model: 'gpt-image-2',
      actual_cost: 0.02,
      total_cost: 0.02,
      input_cost: 0,
      output_cost: 0,
      cache_creation_cost: 0,
      cache_read_cost: 0,
      input_tokens: 160,
      output_tokens: 1756,
      thinking_tokens: 0,
      cache_creation_tokens: 0,
      cache_read_tokens: 32,
      image_output_tokens: 1756,
      image_count: 2,
      image_size: '2K',
      billing_mode: 'image',
      upstream_endpoint: '/v1/responses',
      first_token_ms: 321,
      duration_ms: 120,
    }
    query.mockResolvedValue({ items: [row], total: 1, pages: 1 })

    const wrapper = mountUsageView()
    await flushPromises()

    const target = document.createElement('div')
    vi.spyOn(target, 'getBoundingClientRect').mockReturnValue({
      x: 20,
      y: 20,
      top: 20,
      left: 20,
      right: 36,
      bottom: 36,
      width: 16,
      height: 16,
      toJSON: () => ({}),
    } as DOMRect)
    const tokenCell = wrapper.getComponent({ name: 'UsageTokenCell' })
    vi.spyOn(tokenCell.get('[data-testid="usage-token-details-trigger"]').element, 'getBoundingClientRect').mockReturnValue(target.getBoundingClientRect())
    await tokenCell.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Output Image Count')
    expect(text).toContain('Output Image Count2')
    expect(text).toContain('Output Image Tokens')
    expect(text).not.toContain('usage.imageOutputTokens')
  })

  it('places image output tokens on the cache row when no thinking tokens are present', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-image-cache',
          request_type: 'sync',
          model: 'gpt-image-2',
          actual_cost: 0.02,
          total_cost: 0.02,
          rate_multiplier: 1,
          service_tier: null,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 160,
          output_tokens: 1756,
          thinking_tokens: 0,
          cache_creation_tokens: 0,
          cache_read_tokens: 32,
          image_output_tokens: 1756,
          cache_creation_5m_tokens: 0,
          cache_creation_1h_tokens: 0,
          image_count: 1,
          image_size: '2K',
          billing_mode: 'image',
          upstream_endpoint: '/v1/responses',
          reasoning_effort: null,
          first_token_ms: 321,
          duration_ms: 120,
          created_at: '2026-03-08T00:00:00Z',
          api_key: { name: 'demo-key' },
        },
      ],
      total: 1,
      pages: 1,
    })
    list.mockResolvedValue({ items: [] })

    const wrapper = mountUsageView()
    await flushPromises()

    const cacheLine = wrapper.get('[data-testid="usage-token-cache-line"]')
    expect(cacheLine.text()).toContain('32')
    expect(cacheLine.get('[data-testid="usage-image-output-tokens"]').text()).toContain('1,756')
    expect(wrapper.findAll('[data-testid="usage-image-output-tokens"]')).toHaveLength(1)
  })

  it('renders thinking and image output tokens in the same cache row exactly once', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-image-cache-thinking',
          request_type: 'sync',
          model: 'gpt-image-2',
          actual_cost: 0.02,
          total_cost: 0.02,
          rate_multiplier: 1,
          service_tier: null,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 160,
          output_tokens: 1756,
          thinking_tokens: 15,
          cache_creation_tokens: 8,
          cache_read_tokens: 32,
          image_output_tokens: 1756,
          cache_creation_5m_tokens: 0,
          cache_creation_1h_tokens: 0,
          image_count: 1,
          image_size: '2K',
          billing_mode: 'image',
          upstream_endpoint: '/v1/responses',
          reasoning_effort: null,
          first_token_ms: 321,
          duration_ms: 120,
          created_at: '2026-03-08T00:00:00Z',
          api_key: { name: 'demo-key' },
        },
      ],
      total: 1,
      pages: 1,
    })
    list.mockResolvedValue({ items: [] })

    const wrapper = mountUsageView()
    await flushPromises()

    const cacheLine = wrapper.get('[data-testid="usage-token-cache-line"]')
    const input = wrapper.get('[data-testid="usage-input-tokens"]')
    const output = wrapper.get('[data-testid="usage-output-tokens"]')
    const thinking = cacheLine.get('[data-testid="usage-thinking-tokens"]')
    const cacheRead = cacheLine.get('[data-testid="usage-cache-read-tokens"]')
    const cacheCreation = cacheLine.get('[data-testid="usage-cache-creation-tokens"]')
    const imageOutput = cacheLine.get('[data-testid="usage-image-output-tokens"]')

    expect(cacheLine.text()).toContain('32')
    expect(thinking.text()).toContain('15')
    expect(imageOutput.text()).toContain('1,756')
    expect(input.element.compareDocumentPosition(output.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(output.element.compareDocumentPosition(cacheRead.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(cacheRead.element.compareDocumentPosition(thinking.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(thinking.element.compareDocumentPosition(cacheCreation.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(cacheCreation.element.compareDocumentPosition(imageOutput.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(imageOutput.element).toBe(cacheLine.element.lastElementChild)
    expect(wrapper.findAll('[data-testid="usage-thinking-tokens"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="usage-image-output-tokens"]')).toHaveLength(1)
  })

  it('shows only the group column for user usage rows with routing metadata', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-routing-1',
          model: 'gpt-5.4',
          actual_cost: 0,
          total_cost: 0,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 0,
          output_tokens: 0,
          thinking_tokens: 0,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          image_output_tokens: 0,
          image_count: 0,
          image_size: null,
          first_token_ms: null,
          duration_ms: 0,
          group: { id: 2, name: 'Default OpenAI', platform: 'openai', subscription_type: 'standard', rate_multiplier: 1 },
          current_group: { id: 3, name: 'Pro Group', platform: 'anthropic', subscription_type: 'standard', rate_multiplier: 2 },
          group_ids: [2, 3, 5],
          multi_group_routing_enabled: true,
          current_group_unavailable_reason: 'group 2 unavailable',
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()
    await flushPromises()

    const columns = wrapper.get('[data-test="usage-columns"]').text().split('|')
    expect(columns).toContain('Group')
    expect(columns).not.toContain('Group route')
    expect(wrapper.get('[data-testid="group-badge"]').text()).toContain('Default OpenAI')
    expect(wrapper.findAll('[data-testid="group-badge"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="usage-group-route-badge"]').exists()).toBe(false)

    await wrapper.get('[data-testid="usage-column-settings"]').trigger('click')
    expect(wrapper.get('[data-testid="usage-column-toggle-group"]').text()).toContain('Group')
    expect(wrapper.find('[data-testid="usage-column-toggle-routing"]').exists()).toBe(false)
  })

  it('exports csv with input and output unit price columns', async () => {
    const exportedLogs = [
      {
        ...usageLog,
        thinking_tokens: 15,
        image_output_tokens: 0,
        image_count: 2,
        image_input_count: 10,
        file_input_count: 3,
        current_group: { id: 3, name: 'Pro Group' },
        group_ids: [2, 3, 5],
        multi_group_routing_enabled: true,
        upstream_usage_quantity: 0.021287865,
        upstream_usage_unit: 'kiro_credit',
        upstream_usage_usd_per_unit: 0.04,
        upstream_usage_source: 'metering_event',
      },
    ]

    query.mockResolvedValue({
      items: exportedLogs,
      total: 1,
      pages: 1,
    })

    let exportedBlob: Blob | null = null
    let exportedCsv = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts?: BlobPart[], options?: BlobPropertyBag) => {
      exportedCsv = (parts || []).map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn((blob: Blob | MediaSource) => {
      exportedBlob = blob as Blob
      return 'blob:usage-export'
    }) as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    try {
      const wrapper = mountUsageView()

      await flushPromises()

      await (wrapper.vm as any).exportToCSV()

      expect(exportedBlob).not.toBeNull()
      const hasSortedExportQuery = query.mock.calls.some((call) => {
        const params = call[0] as Record<string, unknown> | undefined
        const config = call[1]
        return (
          params?.page_size === 1000 &&
          params?.sort_by === 'created_at' &&
          params?.sort_order === 'desc' &&
          config === undefined
        )
      })
      expect(hasSortedExportQuery).toBe(true)
      expect(clickSpy).toHaveBeenCalled()
      expect(showSuccess).toHaveBeenCalled()

      const [headerLine, dataLine] = exportedCsv.split('\n')
      const headers = headerLine.split(',')
      const data = dataLine.split(',')
      expect(headers[headers.indexOf('Output Tokens') + 1]).toBe('Thinking Tokens')
      expect(data[headers.indexOf('Thinking Tokens')]).toBe('15')
      const outputImageCountIndex = headers.indexOf('Output Image Count')
      expect(headers.slice(outputImageCountIndex, outputImageCountIndex + 3)).toEqual([
        'Output Image Count',
        'Input Image Count',
        'Input File Count',
      ])
      expect(data.slice(outputImageCountIndex, outputImageCountIndex + 3)).toEqual(['2', '10', '3'])
      expect(headerLine).toContain('Group route')
      expect(headerLine).not.toContain('Current Group')
      expect(dataLine).toContain('#2 > Pro Group > #5')
      expect(dataLine).toContain('0.021288')
      expect(dataLine).toContain('Credits')
      expect(dataLine).toContain('0.04')
      expect(dataLine).toContain('Kiro')
      expect(dataLine).not.toContain('Current group')
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      clickSpy.mockRestore()
    }
  })

  it.each([
    {
      name: 'configured default',
      config: { table_default_page_size: 35, table_page_size_options: [50, 10, 50] },
      stored: null,
      expectedPageSize: 50,
      expectedOptions: [10, 50],
    },
    {
      name: 'configured persisted value',
      config: { table_default_page_size: 20, table_page_size_options: [20, 100, 1000] },
      stored: '1000',
      expectedPageSize: 1000,
      expectedOptions: [20, 100, 1000],
    },
  ])('uses the $name usage log page size and options', async ({ config, stored, expectedPageSize, expectedOptions }) => {
    window.__APP_CONFIG__ = config as any
    localStorage.setItem('table-page-size', '1000')
    if (stored !== null) localStorage.setItem('user-usage-page-size', stored)
    query.mockResolvedValue({ items: [usageLog], total: 120, pages: 6 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ page: 1, page_size: expectedPageSize }),
      expect.any(Object)
    )
    expect(wrapper.getComponent(PaginationStub).props('pageSizeOptions')).toEqual(expectedOptions)
    expect(wrapper.getComponent(PaginationStub).props('pageSizeStorageKey')).toBe('user-usage-page-size')
    expect(localStorage.getItem('table-page-size')).toBe('1000')
    wrapper.unmount()
  })

  it('persists user usage page size independently and restores it on remount', async () => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 20,
      table_page_size_options: [20, 50, 100, 1000],
    } as any
    localStorage.setItem('table-page-size', '1000')
    localStorage.setItem('admin-usage-page-size', '100')
    query.mockResolvedValue({ items: [usageLog], total: 500, pages: 25 })
    const wrapper = mountUsageView(false, true)
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    const pagination = wrapper.getComponent(Pagination)
    expect(query).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 20 }), expect.anything())
    expect(pagination.props('pageSizeStorageKey')).toBe('user-usage-page-size')
    state.pagination.page = 4
    state.filters = { ...state.filters, group_id: 7, model: 'gpt-5' }
    query.mockClear()
    const setItem = vi.spyOn(Storage.prototype, 'setItem')

    pagination.findComponent(Select).vm.$emit('update:modelValue', 50)
    await flushPromises()

    expect(query).toHaveBeenCalledOnce()
    expect(query).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 50, group_id: 7, model: 'gpt-5' }), expect.anything())
    expect(setItem).toHaveBeenCalledOnce()
    expect(setItem).toHaveBeenCalledWith('user-usage-page-size', '50')
    expect(localStorage.getItem('table-page-size')).toBe('1000')
    expect(localStorage.getItem('admin-usage-page-size')).toBe('100')
    state.pagination.page = 3
    state.applyFilters()
    await flushPromises()
    expect(query).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 50, group_id: 7 }), expect.anything())
    wrapper.unmount()

    localStorage.setItem('table-page-size', '20')
    query.mockClear()
    const restored = mountUsageView(false, true)
    await flushPromises()
    expect(query).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 50 }), expect.anything())
    expect(query.mock.calls.at(-1)?.[0]).not.toHaveProperty('group_id')
    expect(restored.getComponent(Pagination).props('pageSize')).toBe(50)
    expect(localStorage.getItem('table-page-size')).toBe('20')
    expect(localStorage.getItem('admin-usage-page-size')).toBe('100')
    restored.unmount()
  })

  it('exports historical image rows with image billing mode derived from image_count', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-export-legacy-image',
          actual_cost: 0.2,
          total_cost: 0.2,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 0,
          output_tokens: 0,
          thinking_tokens: 0,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          image_count: 1,
          model: 'gpt-image-2',
          billing_mode: null,
          ip_address: null,
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()
    await flushPromises()

    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    await (wrapper.vm as any).exportToCSV()

    expect(csvContent).toContain('Billing Mode')
    expect(csvContent).toContain('Image')
    expect(csvContent).not.toContain(',Token,0,0,0,0,')

    window.URL.createObjectURL = originalCreateObjectURL
    window.URL.revokeObjectURL = originalRevokeObjectURL
    vi.unstubAllGlobals()
    clickSpy.mockRestore()
  })

  it('does not display a 2K fallback for historical image rows with missing size', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-legacy-missing-image',
          actual_cost: 0.2,
          total_cost: 0.2,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 0,
          output_tokens: 0,
          thinking_tokens: 0,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          image_count: 1,
          image_size: null,
          image_input_size: null,
          image_output_size: null,
          image_size_source: null,
          image_size_breakdown: null,
          billing_mode: null,
          first_token_ms: null,
          duration_ms: 1,
          model: 'gpt-image-2',
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()

    await flushPromises()
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Image')
    expect(text).toContain('not recorded')
    expect(text).not.toContain('(2K)')
  })

  it('shows image billing metadata in the user cost tooltip', async () => {
    query.mockResolvedValue({ items: [], total: 0, pages: 0 })

    const wrapper = mountUsageView()

    await flushPromises()

    const setupState = (wrapper.getComponent(UsageTable).vm as any).$?.setupState
    setupState.tooltipData = {
      request_id: 'req-user-output-image',
      actual_cost: 0.8,
      total_cost: 0.8,
      rate_multiplier: 1,
      service_tier: null,
      input_cost: 0,
      output_cost: 0,
      cache_creation_cost: 0,
      cache_read_cost: 0,
      input_tokens: 0,
      output_tokens: 0,
      thinking_tokens: 0,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      billing_mode: null,
      image_count: 2,
      image_size: '4K',
      image_input_size: '1024x1024',
      image_output_size: '3840x2160',
      image_size_source: 'output',
      image_size_breakdown: { '4K': 2 },
    }
    setupState.tooltipVisible = true
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Image count')
    expect(text).toContain('Billing size')
    expect(text).toContain('4K')
    expect(text).toContain('Size source')
    expect(text).toContain('Upstream output')
    expect(text).toContain('Input size')
    expect(text).toContain('1024x1024')
    expect(text).toContain('Output size')
    expect(text).toContain('3840x2160')
    expect(text).toContain('4K x 2')
  })
})

describe('UsageView subscription feature flag', () => {
  beforeEach(() => {
    localStorage.clear()
    delete window.__APP_CONFIG__
    appStoreState.cachedPublicSettings = { allow_user_view_error_requests: true }
    query.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({ endpoints: [] })
    getDashboardModels.mockResolvedValue({ models: [] })
    getDashboardSnapshotV2.mockResolvedValue({ trend: [], groups: [] })
    list.mockResolvedValue({ items: [], total: 0, page: 1, pages: 0 })
    getAvailable.mockResolvedValue([])
    getMySubscriptions.mockResolvedValue([])
  })

  afterEach(() => {
    appStoreState.cachedPublicSettings = { allow_user_view_error_requests: true }
  })

  function billingSourceSelect(wrapper: ReturnType<typeof mountUsageView>) {
    return wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.value === 'balance')
    )
  }

  it('offers the payment-source filter by default', async () => {
    const wrapper = mountUsageView()
    await flushPromises()

    expect(billingSourceSelect(wrapper)).toBeDefined()
    expect(wrapper.findAll('label').map(label => label.text())).toContain('Billing source')
    wrapper.unmount()
  })

  it('keeps historical subscription sources selectable when the feature is disabled', async () => {
    appStoreState.cachedPublicSettings = { subscription_enabled: false }
    getMySubscriptions.mockResolvedValue([{ id: 4, group_id: 10, status: 'expired', group: { name: 'Expired source' } }])
    const wrapper = mountUsageView()
    await flushPromises()
    expect(billingSourceSelect(wrapper)?.props('options')).toContainEqual({ value: 10, label: 'Expired source' })
    wrapper.unmount()
  })

  it('hides the source filter when subscriptions are disabled and no historical groups are available', async () => {
    appStoreState.cachedPublicSettings = { allow_user_view_error_requests: true, subscription_enabled: false }

    const wrapper = mountUsageView()
    await flushPromises()

    expect(billingSourceSelect(wrapper)).toBeUndefined()
    expect(wrapper.findAll('label').map(label => label.text())).not.toContain('Billing source')
    wrapper.unmount()
  })
})
