import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'

const ipGeoMocks = vi.hoisted(() => ({
  getEntry: vi.fn(() => ({ status: 'idle' as const })),
  fetchOne: vi.fn(),
  fetchBatch: vi.fn(),
}))

const pricingMocks = vi.hoisted(() => ({ getModelPricing: vi.fn() }))
vi.mock('@/api/usage', () => pricingMocks)
beforeEach(() => pricingMocks.getModelPricing.mockReset().mockResolvedValue({}))

const appStoreMocks = vi.hoisted(() => ({
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/utils/ipGeoLookup', () => ipGeoMocks)
vi.mock('@/stores/app', () => ({ useAppStore: () => appStoreMocks }))

import enDashboard from '@/i18n/locales/en/dashboard'
import zhDashboard from '@/i18n/locales/zh/dashboard'
import UsageTable from '../UsageTable.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'

let locale: 'en' | 'zh' = 'en'
const localizedMessages: Record<'en' | 'zh', Record<string, string>> = {
  en: {
    'usage.latencyFirstToken': enDashboard.usage.latencyFirstToken,
    'usage.latencyFirstTokenHint': enDashboard.usage.latencyFirstTokenHint,
    'usage.latencyFirstTokenFallbackHint': enDashboard.usage.latencyFirstTokenFallbackHint,
    'usage.outputTps': enDashboard.usage.outputTps,
    'usage.outputTpsHint': enDashboard.usage.outputTpsHint,
    'usage.longContext': enDashboard.usage.longContext,
  },
  zh: {
    'usage.latencyFirstToken': zhDashboard.usage.latencyFirstToken,
    'usage.latencyFirstTokenHint': zhDashboard.usage.latencyFirstTokenHint,
    'usage.latencyFirstTokenFallbackHint': zhDashboard.usage.latencyFirstTokenFallbackHint,
    'usage.outputTps': zhDashboard.usage.outputTps,
    'usage.outputTpsHint': zhDashboard.usage.outputTpsHint,
    'usage.longContext': zhDashboard.usage.longContext,
  },
}

const originalInnerWidthDescriptor = Object.getOwnPropertyDescriptor(window, 'innerWidth')

function restoreWindowDescriptor(property: 'innerWidth', descriptor?: PropertyDescriptor) {
  if (descriptor) {
    Object.defineProperty(window, property, descriptor)
    return
  }
  delete (window as any)[property]
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const messages: Record<string, string> = {
    'usage.serviceTierUltrafast': 'Ultrafast',
    'usage.subscriptionSource': 'Subscription',
    'usage.balanceSource': 'Balance',
    'usage.subscriptionFallback': 'Subscription #{id}',
    'admin.usage.userDeletedBadge': 'Deleted',
    'usage.imageUnit': '张',
    'usage.fileCountUnit': '个',
    'usage.inputImageCount': 'Input Image Count',
    'usage.inputFileCount': 'Input File Count',
    'usage.cacheRead': 'Cache Read',
    'usage.cacheWrite': 'Cache Write',
    'usage.tokenDetails': 'Token Breakdown',
    'usage.cacheDetails': 'Cache Breakdown',
    'usage.outputTextTokens': 'Output Text Tokens',
    'usage.imageOutputTokens': 'Output Image Tokens',
    'usage.outputImageCount': 'Output Image Count',
    'usage.totalTokens': 'Total Tokens',
    'usage.thinkingTokens': 'Thinking Tokens',
    'usage.thinkingTokensShort': 'Think',
    'usage.ws': 'WS',
    'usage.stream': 'Stream',
    'usage.sync': 'Sync',
    'usage.nativeCompactionV2': 'Compaction',
    'usage.unknown': 'Unknown',
    'usage.imageExecutionPaid': 'Paid',
    'usage.imageExecutionFree': 'Free',
    'usage.imageExecutionApi': 'API',
    'usage.multiGroupRoutingEnabled': 'Multi-group routing enabled',
    'usage.costDetails': 'Cost Breakdown',
    'admin.usage.inputTokens': 'Input Tokens',
    'admin.usage.outputTokens': 'Output Tokens',
    'admin.usage.inputCost': 'Input Cost',
    'admin.usage.outputCost': 'Output Cost',
    'admin.usage.cacheCreationTokens': 'Cache Creation Tokens',
    'admin.usage.cacheCreation5mTokens': 'Cache Creation 5m Tokens',
    'admin.usage.cacheCreation1hTokens': 'Cache Creation 1h Tokens',
    'admin.usage.cacheCreationCost': 'Cache Creation Cost',
    'admin.usage.cacheReadTokens': 'Cache Read Tokens',
    'admin.usage.cacheReadCost': 'Cache Read Cost',
    'usage.inputTokenPrice': 'Input price',
    'usage.outputTokenPrice': 'Output price',
    'usage.cacheCreationPrice': 'Cache Creation Price',
    'usage.cacheReadPrice': 'Cache Read Price',
    'usage.modelInputTokenPrice': 'Model input price',
    'usage.modelOutputTokenPrice': 'Model output price',
    'usage.modelCacheCreationPrice': 'Model cache creation base price',
    'usage.modelCacheReadPrice': 'Model cache read base price',
    'usage.cacheCreationBillingMultiplier': 'Cache creation billing multiplier',
    'usage.cacheReadBillingMultiplier': 'Cache read billing multiplier',
    'usage.inputBillingMultiplier': 'Model input multiplier',
    'usage.outputBillingMultiplier': 'Model output multiplier',
    'usage.perMillionTokens': '/ 1M tokens',
    'usage.serviceTier': 'Service tier',
    'usage.serviceTierPriority': 'Fast',
    'usage.serviceTierFlex': 'Flex',
    'usage.serviceTierStandard': 'Standard',
    'usage.longContext': 'Long context',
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
    'usage.accountMultiplier': 'Account rate',
    'usage.accountBilled': 'Account billed',
    'usage.userBilled': 'User billed',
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
    'admin.usage.billingModeToken': 'Token',
    'admin.usage.billingModePerRequest': 'Per request',
    'admin.usage.billingModeImage': 'Image',
    'admin.usage.requestId': 'Request ID',
    'admin.usage.requestIdCopied': 'Request ID copied',
    'keys.copied': 'Copied',
    'keys.copyToClipboard': 'Copy to clipboard',
    'common.copyFailed': 'Copy failed',
    'usage.requestedModel': 'Requested',
    'usage.sentUpstreamModel': 'Sent upstream',
    'usage.upstreamResponseModel': 'Upstream response',
    'usage.modelVariant': 'Possible version variant',
    'usage.modelMismatch': 'Different model',
    'usage.latencyDetailTitle': '请求耗时详情',
    'usage.latencyDetailAuth': '认证',
    'usage.latencyDetailRouting': '路由',
    'usage.latencyDetailRequestDuration': '请求时长',
    'usage.latencyDetailFirstByte': '首字节',
    'usage.latencyDetailFirstEvent': '首事件',
    'usage.latencyDetailResponse': '响应时长',
    'usage.latencyOutputDuration': '输出时长',
    'usage.latencyOutputRate': '输出速率',
    'usage.latencyDetailTotal': '耗时总计',
  }
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => Object.entries(params ?? {}).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, String(value)), localizedMessages[locale][key] ?? messages[key] ?? key),
    }),
  }
})

const GroupBadgeStub = {
  props: ['name', 'platform'],
  template: '<span data-testid="group-badge" :data-platform="platform" :class="platform === \'openai\' ? \'bg-emerald-100 text-emerald-700\' : \'bg-gray-100 text-gray-700\'"><span data-testid="platform-icon">icon</span>{{ name }}</span>',
}

const DataTableStub = {
  props: ['columns', 'data'],
  template: `
    <div>
      <div v-for="row in data" :key="row.request_id" :data-request-id="row.request_id">
        <template v-if="columns?.length">
          <div v-for="column in columns" :key="column.key">
            <slot :name="'cell-' + column.key" :row="row" :value="row[column.key]">
              {{ row[column.key] }}
            </slot>
          </div>
        </template>
        <template v-else>
          <slot name="cell-model" :row="row" :value="row.model" />
          <slot name="cell-reasoning_effort" :row="row" :value="row.reasoning_effort" />
          <slot name="cell-billing_mode" :row="row" />
          <slot name="cell-tokens" :row="row" />
          <slot name="cell-latency" :row="row" />
          <slot name="cell-cost" :row="row" />
          <slot name="cell-request_id" :row="row" />
          <slot name="cell-group" :row="row" />
          <slot name="cell-routing" :row="row" />
          <slot name="cell-ip_address" :row="row" />
        </template>
      </div>
    </div>
  `,
}

const baseImageRow = {
  request_id: 'req-admin-image',
  model: 'gpt-image-2',
  actual_cost: 0.4,
  total_cost: 0.4,
  account_rate_multiplier: 1,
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
  cache_creation_5m_tokens: 0,
  cache_creation_1h_tokens: 0,
  cache_ttl_overridden: false,
  billing_mode: 'image',
  image_count: 2,
  image_size: '2K',
  image_input_size: null,
  image_output_size: null,
  image_size_source: null,
  image_size_breakdown: null,
}

describe('admin UsageTable request type, token cells and tooltip', () => {
  it('shows the two OpenAI cache-write buckets without Anthropic lifetime labels', async () => {
    const row = { ...baseImageRow, image_count: 0, billing_mode: 'token', cache_creation_tokens: 2399, cache_creation_30m_tokens: 9, cache_creation_12h_tokens: 2390 }
    const wrapper = mount(UsageTable, {
      props: { data: [row], loading: false, columns: [] },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    try {
      await wrapper.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
      await nextTick()
      const text = wrapper.get('.fixed').text()
      expect(text).toContain('30m')
      expect(text).toContain('12h')
      expect(text).toContain('2,390')
      expect(text).not.toContain('5m')
      expect(text).not.toMatch(/\b1h\b/)
    } finally {
      wrapper.unmount()
    }
  })

  it('shows the actual paying subscription group independently of the consumption group with historical fallbacks', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          { ...baseImageRow, request_id: 'source-a', billing_type: 1, subscription_id: 7, subscription_group_name: 'Source A', subscription: { id: 7, group: { name: 'Associated name', platform: 'anthropic' } }, group: { id: 2, name: 'Target B', platform: 'openai', subscription_type: 'standard' } },
          { ...baseImageRow, request_id: 'associated-name', billing_type: 1, subscription_id: 9, subscription_group_name: ' ', subscription: { id: 9, group: { name: 'Source C', platform: 'gemini' } }, group: { id: 3, name: 'Target D', platform: 'grok' } },
          { ...baseImageRow, request_id: 'missing-name', billing_type: 1, subscription_id: 8, group: { name: 'Consumed group only', platform: 'openai' } },
          { ...baseImageRow, request_id: 'missing-id', billing_type: 1, subscription_id: null },
          { ...baseImageRow, request_id: 'balance', billing_type: 0, subscription_id: 7, subscription_group_name: 'Source A', subscription: { id: 7, group: { name: 'Source A', platform: 'anthropic' } } },
        ],
        loading: false,
        columns: [{ key: 'billing_mode', label: 'Mode' }, { key: 'billing_source', label: 'Source' }, { key: 'group', label: 'Group' }],
      },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    const cells = wrapper.findAll('[data-testid="usage-billing-source-cell"]')
    expect(cells.map(cell => Array.from(cell.element.children).map(tag => tag.textContent?.trim()))).toEqual([
      ['Subscription', 'Source A'], ['Subscription', 'Source C'], ['Subscription', 'Subscription #8'], ['Subscription'], ['Balance'],
    ])
    const subscriptionType = cells[0].get('[data-testid="usage-billing-source-type"]')
    const balanceType = cells[4].get('[data-testid="usage-billing-source-type"]')
    expect(subscriptionType.classes()).toEqual(expect.arrayContaining(['bg-violet-100', 'text-violet-700', 'dark:bg-violet-900/30', 'dark:text-violet-300']))
    expect(balanceType.classes()).toEqual(expect.arrayContaining(['bg-emerald-100', 'text-emerald-700', 'dark:bg-emerald-900/30', 'dark:text-emerald-300']))
    expect(subscriptionType.classes()).not.toContain('bg-blue-100')
    expect(balanceType.classes()).not.toContain('bg-blue-100')
    const sourceBadge = cells[0].findComponent(GroupBadge)
    const consumedBadge = wrapper.get('[data-request-id="source-a"]').findAllComponents(GroupBadge).find(badge => badge.props('name') === 'Target B')!
    expect(sourceBadge.props()).toMatchObject({ name: 'Source A', platform: 'anthropic', subscriptionType: 'subscription', showRate: false })
    expect(sourceBadge.classes()).toEqual(expect.arrayContaining(['bg-orange-100', 'dark:bg-orange-900/30']))
    expect(sourceBadge.findComponent(PlatformIcon).props('platform')).toBe('anthropic')
    expect(sourceBadge.element.firstElementChild?.tagName.toLowerCase()).toBe('svg')
    expect(consumedBadge.findComponent(PlatformIcon).props('platform')).toBe('openai')
    expect(consumedBadge.classes()).toContain('bg-green-50')
    expect(cells[1].findComponent(GroupBadge).props('name')).toBe('Source C')
    expect(cells[1].findComponent(PlatformIcon).props('platform')).toBe('gemini')
    expect(cells[2].findComponent(GroupBadge).props('name')).toBe('Subscription #8')
    expect(cells[2].findComponent(PlatformIcon).exists()).toBe(false)
    expect(cells[3].findComponent(GroupBadge).exists()).toBe(false)
    expect(cells[4].findComponent(GroupBadge).exists()).toBe(false)
    expect(cells[0].text()).not.toMatch(/[\[\]]/)
    wrapper.unmount()
  })

  it('shows the payer group badge only when the group IDs cannot confirm a match', () => {
    const group = { id: 2, name: 'Shared group', platform: 'openai', subscription_type: 'standard' }
    const row = {
      ...baseImageRow,
      billing_type: 1,
      group_id: group.id,
      group,
      subscription_id: 2,
      subscription_group_name: group.name,
      subscription: { id: 2, group_id: group.id },
    }
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          { ...row, request_id: 'same-group', subscription_group_name: 'Original name' },
          { ...row, request_id: 'same-associated-group', group_id: null, subscription: { ...row.subscription, group_id: 0, group } },
          { ...row, request_id: 'same-name', subscription: { ...row.subscription, group_id: 3 }, api_key: { group_id: 3 } },
          { ...row, request_id: 'missing-request-group-id', group_id: null, group: { ...group, id: 0 }, api_key: { group_id: group.id } },
          { ...row, request_id: 'missing-payer-group-id', subscription: { id: row.subscription_id } },
        ],
        columns: [{ key: 'billing_source', label: 'Source' }, { key: 'group', label: 'Group' }],
      },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    const cells = wrapper.findAll('[data-testid="usage-billing-source-cell"]')
    expect(cells.map(cell => Array.from(cell.element.children).map(tag => tag.textContent?.trim()))).toEqual([
      ['Subscription'], ['Subscription'], ['Subscription', group.name], ['Subscription', group.name], ['Subscription', group.name],
    ])
    expect(wrapper.get('[data-request-id="same-group"]').findComponent(GroupBadge).props('name')).toBe(group.name)
    wrapper.unmount()
  })

  it('reuses the source slot in mobile cards and keeps long source names accessible', async () => {
    vi.spyOn(window, 'matchMedia').mockReturnValue({
      matches: false, media: '(min-width: 768px)', onchange: null,
      addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn(), dispatchEvent: vi.fn(),
    })
    const sourceName = 'Long subscription source '.repeat(12)
    const wrapper = mount(UsageTable, {
      props: {
        data: [{ ...baseImageRow, billing_type: 1, subscription_id: 7, subscription_group_name: sourceName }],
        loading: false,
        columns: [{ key: 'billing_mode', label: 'Mode' }, { key: 'billing_source', label: 'Source' }],
      },
      global: { stubs: { EmptyState: true, Icon: true, Teleport: true } },
    })
    await nextTick()
    expect(wrapper.findAll('[data-field]').map(field => field.attributes('data-field'))).toEqual(['billing_mode', 'billing_source'])
    const source = wrapper.get('[data-testid="usage-billing-source-cell"]')
    expect(source.text()).toContain(sourceName.trim())
    expect(source.get('[title]').attributes('title')).toBe(sourceName.trim())
    expect(source.get('[data-testid="usage-billing-source-type"]').classes()).toContain('dark:bg-violet-900/30')
    expect(source.findComponent(GroupBadge).findComponent(PlatformIcon).exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows image and mixed output TPS using output duration and hides it without duration', () => {
    const row = { ...baseImageRow, request_type: 'sync', output_tokens: 1000, duration_ms: 20_000, first_token_ms: 10_000 }
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          row,
          { ...row, request_id: 'mixed', output_tokens: 1200, text_output_tokens: 200, image_output_tokens: 1000 },
          { ...row, request_id: 'no-duration', duration_ms: null },
        ],
        loading: false,
        columns: [{ key: 'latency', label: 'Latency' }],
      },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    expect(wrapper.findAll('[data-testid="output-tps"]').map(cell => cell.text())).toEqual([
      '100.0 t/s', '120.0 t/s',
    ])
    expect(wrapper.text()).toContain('Output TPS')
    wrapper.unmount()
  })

  beforeEach(() => {
    locale = 'en'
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
  })

  afterEach(() => {
    vi.restoreAllMocks()
    restoreWindowDescriptor('innerWidth', originalInnerWidthDescriptor)
  })

  function mountLatencyRow(values: Record<string, unknown> = {}) {
    return mount(UsageTable, {
      props: {
        data: [{ ...baseImageRow, ...values }],
        loading: false,
        columns: [{ key: 'latency', label: 'Latency' }],
      },
      global: {
        stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true },
      },
    })
  }

  it.each(['zh', 'en'] as const)('shows synchronous first-byte timing, source hint and health colors for %s', (language) => {
    locale = language
    const wrapper = mountLatencyRow({
      request_type: 'sync', first_token_ms: null, first_byte_ms: 32_100,
      duration_ms: 32_130, output_tokens: 1000,
    })
    const firstLatency = wrapper.get('[data-testid="usage-first-latency"]')
    expect(firstLatency.text()).toBe('32.10s')
    expect(firstLatency.classes()).toEqual(expect.arrayContaining(['text-orange-600', 'dark:text-orange-400']))
    expect(firstLatency.attributes('title')).toContain(localizedMessages[language]['usage.latencyFirstTokenFallbackHint'])
    expect(firstLatency.element.previousElementSibling?.getAttribute('title')).toBe(firstLatency.attributes('title'))
    expect(wrapper.get('[data-testid="usage-latency-health"]').classes()).toEqual(expect.arrayContaining(['from-orange-500', 'to-emerald-500']))
    expect(wrapper.get('[data-testid="usage-first-byte"]').text()).toBe('32.10s')
    expect(wrapper.find('[data-testid="output-tps"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders first-token priority, zero timing, streaming and missing first-latency values', () => {
    const row = { ...baseImageRow, request_type: 'sync', first_token_ms: null, first_byte_ms: 32_100, duration_ms: 32_130, stream_first_event_ms: 100 }
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          { ...row, request_id: 'first-token', first_token_ms: 1234 },
          { ...row, request_id: 'zero-token', first_token_ms: 0 },
          { ...row, request_id: 'zero-byte', first_byte_ms: 0 },
          { ...row, request_id: 'stream', request_type: 'stream', stream: false },
          { ...row, request_id: 'missing', first_byte_ms: null },
        ],
        columns: [{ key: 'latency', label: 'Latency' }],
      },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    const cells = wrapper.findAll('[data-testid="usage-first-latency"]')
    expect(cells.map(cell => cell.text())).toEqual(['1.23s', '0ms', '0ms', '-', '-'])
    expect(cells.slice(0, 3).every(cell => cell.classes().includes('text-emerald-600'))).toBe(true)
    const hints = cells.map(cell => cell.element.previousElementSibling?.getAttribute('title'))
    expect(hints[2]).toContain(enDashboard.usage.latencyFirstTokenFallbackHint)
    expect(hints.filter((_, index) => index !== 2)).toEqual(Array(4).fill(enDashboard.usage.latencyFirstTokenHint))
    wrapper.unmount()
  })

  it.each(['zh', 'en'] as const)('formats the output rate label and unit for %s', (language) => {
    locale = language
    const wrapper = mountLatencyRow({ image_count: 0, billing_mode: 'token', output_tokens: 121, duration_ms: 12_000, first_token_ms: 2_000 })
    const rate = wrapper.get('[data-testid="output-tps"]')
    expect(rate.text()).toBe('12.1 t/s')
    expect(rate.element.previousElementSibling?.textContent).toBe(language === 'zh' ? '秒输出' : 'Output TPS')
    expect(rate.element.previousElementSibling?.getAttribute('title')).toContain('t/s')
    wrapper.unmount()
  })

  it.each([
    { duration_ms: 12_000, output_tokens: 79, expectedRate: '7.9 t/s', rateColor: 'red', durationColor: 'emerald' },
    { duration_ms: 12_000, output_tokens: 80, expectedRate: '8.0 t/s', rateColor: 'amber', durationColor: 'emerald' },
    { duration_ms: 12_000, output_tokens: 149, expectedRate: '14.9 t/s', rateColor: 'amber', durationColor: 'emerald' },
    { duration_ms: 12_000, output_tokens: 150, expectedRate: '15.0 t/s', rateColor: 'emerald', durationColor: 'emerald' },
    { duration_ms: 62_000, output_tokens: 2904, expectedRate: '48.4 t/s', rateColor: 'emerald', durationColor: 'amber' },
    { duration_ms: 182_000, output_tokens: 8712, expectedRate: '48.4 t/s', rateColor: 'emerald', durationColor: 'orange' },
    { duration_ms: 302_000, output_tokens: 14520, expectedRate: '48.4 t/s', rateColor: 'emerald', durationColor: 'red' },
    { duration_ms: 52_000, output_tokens: 399, expectedRate: '8.0 t/s', rateColor: 'red', durationColor: 'emerald' },
    { duration_ms: 52_000, output_tokens: 749, expectedRate: '15.0 t/s', rateColor: 'amber', durationColor: 'emerald' },
  ])('colors $expectedRate independently of total duration $duration_ms ms with $output_tokens tokens', ({ duration_ms, output_tokens, expectedRate, rateColor, durationColor }) => {
    const wrapper = mountLatencyRow({ image_count: 0, billing_mode: 'token', output_tokens, duration_ms, first_token_ms: 2_000 })
    const rate = wrapper.get('[data-testid="output-tps"]')
    const total = rate.element.previousElementSibling?.previousElementSibling
    expect(rate.text()).toBe(expectedRate)
    expect(rate.classes()).toEqual(expect.arrayContaining([`text-${rateColor}-600`, `dark:text-${rateColor}-400`]))
    expect(total?.classList.contains(`text-${durationColor}-600`)).toBe(true)
    expect(total?.classList.contains(`dark:text-${durationColor}-400`)).toBe(true)
    wrapper.unmount()
  })

  it('hides output TPS when no output tokens are recorded', () => {
    const wrapper = mountLatencyRow({ image_count: 0, billing_mode: 'token', output_tokens: 0, duration_ms: 12_000, first_token_ms: 2_000 })
    expect(wrapper.find('[data-testid="output-tps"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Output TPS')
    wrapper.unmount()
  })

  const latencyLabels = ['认证', '路由', '请求时长', '首字节', '首事件', '响应时长', '输出时长', '耗时总计']

  it('shows ordered /responses request timings from the row and preserves the latency cell', async () => {
    const wrapper = mountLatencyRow({
      inbound_endpoint: '/v1/responses',
      upstream_endpoint: '/v1/responses',
      request_type: 'stream',
      auth_latency_ms: 3,
      routing_latency_ms: 17,
      gateway_prepare_latency_ms: 999,
      first_byte_ms: 1420,
      upstream_latency_ms: 2130,
      stream_first_event_ms: 81,
      first_token_ms: 1501,
      duration_ms: 4320,
      image_count: 0,
      billing_mode: 'token',
      output_tokens: 100,
    })
    expect(wrapper.get('[data-testid="output-tps"]').text()).toBe('35.5 t/s')
    expect(wrapper.get('[data-testid="usage-first-byte"]').text()).toBe('1.42s')
    expect(wrapper.get('[data-testid="usage-first-event"]').text()).toBe('81ms')
    expect(wrapper.text()).toContain('1.50s')
    expect(wrapper.text()).toContain('4.32s')
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-testid="usage-latency-tooltip-title"]').text()).toBe('请求耗时详情')
    const rows = wrapper.findAll('[data-testid="usage-latency-detail"]')
    expect(rows.map(row => row.findAll('span')[0].text())).toEqual([
      ...latencyLabels.slice(0, -1), '输出速率', latencyLabels.at(-1),
    ])
    expect(rows.map(row => row.findAll('span')[1].text())).toEqual([
      '3ms', '17ms', '710ms', '1.42s', '81ms', '2.90s', '2.82s', '35.47 t/s', '4.32s',
    ])
    expect(rows[8].classes()).toContain('font-semibold')
    const tooltip = wrapper.get('[data-testid="usage-latency-tooltip"]')
    expect(tooltip.classes()).toEqual(expect.arrayContaining([
      'w-max', 'max-w-[calc(100vw-1rem)]', 'whitespace-normal',
      'sm:whitespace-nowrap', '[&_span]:whitespace-nowrap', 'px-3', 'py-2.5',
    ]))
    expect(wrapper.get('[data-testid="usage-latency-details"]').classes()).toContain('min-w-0')
    expect(rows[2].classes()).toContain('gap-2')
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseleave')
    expect(wrapper.find('[data-testid="usage-latency-tooltip-title"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { name: 'missing fields', value: undefined, expectedRowCount: 0 },
    { name: 'null fields', value: null, expectedRowCount: 0 },
    { name: 'zero fields', value: 0, expectedRowCount: 8 },
  ])('only shows valid timings for $name', async ({ value, expectedRowCount }) => {
    const wrapper = mountLatencyRow({
      auth_latency_ms: value,
      routing_latency_ms: value,
      gateway_prepare_latency_ms: value,
      first_byte_ms: value,
      upstream_latency_ms: value,
      stream_first_event_ms: value,
      duration_ms: value,
    })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    const rows = wrapper.findAll('[data-testid="usage-latency-detail"]')
    expect(rows).toHaveLength(expectedRowCount)
    if (value === 0) {
      expect(rows.map(row => row.findAll('span')[0].text())).toEqual(latencyLabels)
      expect(rows.map(row => row.findAll('span')[1].text())).toEqual(Array(8).fill('0ms'))
    }
    expect(wrapper.get('[data-testid="usage-latency-tooltip"]').text()).not.toContain('—')
    expect(wrapper.find('[data-testid="output-tps"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Output TPS')
    wrapper.unmount()
  })

  it('shows output duration and output rate in the tooltip only', async () => {
    const wrapper = mountLatencyRow({
      duration_ms: 4320,
      first_token_ms: 1500,
      first_byte_ms: 1420,
      stream_first_event_ms: 80,
      output_tokens: 1234,
    })
    expect(wrapper.find('[data-testid="usage-output-rate"]').exists()).toBe(false)
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-duration"]').findAll('span')[1].text()).toBe('2.82s')
    expect(wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()).toBe('437.59 t/s')
    wrapper.unmount()
  })

  it('keeps the outer output TPS consistent with the tooltip output rate', async () => {
    const wrapper = mountLatencyRow({
      request_type: 'stream', image_count: 0, billing_mode: 'token',
      duration_ms: 27_160, first_token_ms: 5_360, output_tokens: 585,
    })
    const outerRate = wrapper.get('[data-testid="output-tps"]').text()
    expect(outerRate).toBe('26.8 t/s')
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-duration"]').findAll('span')[1].text()).toBe('21.80s')
    const tooltipRate = wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()
    expect(tooltipRate).toBe('26.83 t/s')
    expect(`${Number.parseFloat(tooltipRate).toFixed(1)} t/s`).toBe(outerRate)
    wrapper.unmount()
  })

  it.each([
    {
      name: 'Messages with a zero first-event interval',
      upstream_endpoint: '/v1/messages',
      first_token_ms: 928,
      first_byte_ms: null,
      stream_first_event_ms: 0,
      duration_ms: 45_590,
      expectedDuration: '44.66s',
      expectedRate: '22.39 t/s',
      expectedOuterRate: '22.4 t/s',
      expectedFirstEvent: '0ms',
    },
    {
      name: 'Messages converted to Responses with a reliable first output',
      upstream_endpoint: '/v1/responses',
      first_token_ms: 1500,
      first_byte_ms: 893,
      stream_first_event_ms: 607,
      duration_ms: 46_250,
      expectedDuration: '44.75s',
      expectedRate: '22.35 t/s',
      expectedOuterRate: '22.3 t/s',
      expectedFirstEvent: '607ms',
    },
    {
      name: 'Messages converted to Responses with a zero first-event interval',
      upstream_endpoint: '/v1/responses',
      first_token_ms: 893,
      first_byte_ms: 893,
      stream_first_event_ms: 0,
      duration_ms: 46_250,
      expectedDuration: '45.36s',
      expectedRate: '22.05 t/s',
      expectedOuterRate: '22.0 t/s',
      expectedFirstEvent: '0ms',
    },
  ])('derives tooltip output timings from the first token for $name', async ({
    expectedDuration, expectedRate, expectedOuterRate, expectedFirstEvent, ...values
  }) => {
    const wrapper = mountLatencyRow({
      inbound_endpoint: '/v1/messages', request_type: 'stream', image_count: 0,
      billing_mode: 'token', output_tokens: 1000, ...values,
    })
    expect(wrapper.get('[data-testid="output-tps"]').text()).toBe(expectedOuterRate)
    expect(wrapper.get('[data-testid="usage-first-event"]').text()).toBe(expectedFirstEvent)
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-duration"]').findAll('span')[1].text()).toBe(expectedDuration)
    expect(wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()).toBe(expectedRate)
    expect(wrapper.get('[data-latency-key="first-event"]').findAll('span')[1].text()).toBe(expectedFirstEvent)
    if (values.first_byte_ms != null) {
      expect(wrapper.get('[data-latency-key="first-byte"]').findAll('span')[1].text()).toBe('893ms')
      expect(wrapper.get('[data-latency-key="response"]').findAll('span')[1].text()).toBe('45.36s')
    }
    wrapper.unmount()
  })

  it.each([
    { first_byte_ms: 200, stream_first_event_ms: 300 },
    { first_byte_ms: undefined, stream_first_event_ms: undefined },
    { first_byte_ms: null, stream_first_event_ms: null },
    { first_byte_ms: NaN, stream_first_event_ms: Infinity },
    { first_byte_ms: -1, stream_first_event_ms: -1 },
  ])('uses the recorded first token independently of other timings %j', async (values) => {
    const wrapper = mountLatencyRow({ duration_ms: 1000, first_token_ms: 100, output_tokens: 100, ...values })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-duration"]').findAll('span')[1].text()).toBe('900ms')
    expect(wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()).toBe('111.11 t/s')
    wrapper.unmount()
  })

  it.each([undefined, null])('uses first-byte plus first-event timing only for a missing first token %s', async (first_token_ms) => {
    const wrapper = mountLatencyRow({
      duration_ms: 1000, first_token_ms, first_byte_ms: 200, stream_first_event_ms: 100, output_tokens: 100,
    })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-duration"]').findAll('span')[1].text()).toBe('700ms')
    expect(wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()).toBe('142.86 t/s')
    expect(wrapper.get('[data-latency-key="first-event"]').findAll('span')[1].text()).toBe('100ms')
    wrapper.unmount()
  })

  it.each([
    { duration_ms: 1000, first_token_ms: 0, first_byte_ms: 200, stream_first_event_ms: 100, expected: '1.00s' },
    { duration_ms: '1000', first_token_ms: '0', expected: '1.00s' },
    { duration_ms: 1000, first_token_ms: undefined, first_byte_ms: 0, stream_first_event_ms: 0, expected: '1.00s' },
    { duration_ms: '1000', first_token_ms: null, first_byte_ms: '0', stream_first_event_ms: '0', expected: '1.00s' },
    { duration_ms: 1000, first_token_ms: 1000, expected: '0ms' },
    { duration_ms: 1000, first_token_ms: null, first_byte_ms: 1000, stream_first_event_ms: 0, expected: '0ms' },
    { duration_ms: 1000, first_token_ms: undefined, first_byte_ms: 0, stream_first_event_ms: 1000, expected: '0ms' },
    { duration_ms: 0, first_token_ms: 0, expected: '0ms' },
    { duration_ms: 0, first_token_ms: null, first_byte_ms: 0, stream_first_event_ms: 0, expected: '0ms' },
  ])('preserves zero output timings %j', async ({ expected, ...values }) => {
    const wrapper = mountLatencyRow({ output_tokens: 100, ...values })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-duration"]').findAll('span')[1].text()).toBe(expected)
    if (expected === '0ms') {
      expect(wrapper.find('[data-latency-key="output-rate"]').exists()).toBe(false)
    } else {
      expect(wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()).toBe('100.00 t/s')
    }
    wrapper.unmount()
  })

  it.each([undefined, null, -1, NaN, Infinity, -Infinity, '', ' ', 'invalid', false])(
    'hides tooltip output metrics for an invalid total duration %s', async (duration_ms) => {
      const wrapper = mountLatencyRow({
        duration_ms, first_token_ms: 100, first_byte_ms: 80, stream_first_event_ms: 20, output_tokens: 100,
      })
      await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
      expect(wrapper.find('[data-latency-key="output-duration"]').exists()).toBe(false)
      expect(wrapper.find('[data-latency-key="output-rate"]').exists()).toBe(false)
      wrapper.unmount()
    },
  )

  it.each([-1, NaN, Infinity, -Infinity, 1001, '', ' ', 'invalid', false])(
    'hides tooltip output metrics for an invalid recorded first token %s despite valid fallback fields', async (first_token_ms) => {
      const wrapper = mountLatencyRow({
        duration_ms: 1000, first_token_ms, first_byte_ms: 200, stream_first_event_ms: 100, output_tokens: 100,
      })
      await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
      expect(wrapper.find('[data-latency-key="output-duration"]').exists()).toBe(false)
      expect(wrapper.find('[data-latency-key="output-rate"]').exists()).toBe(false)
      wrapper.unmount()
    },
  )

  it.each([
    { first_byte_ms: undefined, stream_first_event_ms: 100 },
    { first_byte_ms: null, stream_first_event_ms: 100 },
    { first_byte_ms: -1, stream_first_event_ms: 100 },
    { first_byte_ms: NaN, stream_first_event_ms: 100 },
    { first_byte_ms: Infinity, stream_first_event_ms: 100 },
    { first_byte_ms: 1001, stream_first_event_ms: 0 },
    { first_byte_ms: '', stream_first_event_ms: 100 },
    { first_byte_ms: false, stream_first_event_ms: 100 },
    { first_byte_ms: 200, stream_first_event_ms: undefined },
    { first_byte_ms: 200, stream_first_event_ms: null },
    { first_byte_ms: 200, stream_first_event_ms: -1 },
    { first_byte_ms: 200, stream_first_event_ms: NaN },
    { first_byte_ms: 200, stream_first_event_ms: Infinity },
    { first_byte_ms: 200, stream_first_event_ms: 1001 },
    { first_byte_ms: 200, stream_first_event_ms: '' },
    { first_byte_ms: 200, stream_first_event_ms: false },
    { first_byte_ms: 800, stream_first_event_ms: 300 },
    { duration_ms: Number.MAX_VALUE, first_byte_ms: Number.MAX_VALUE, stream_first_event_ms: Number.MAX_VALUE },
  ])('hides tooltip output metrics for unreliable historical timing %j', async (values) => {
    const wrapper = mountLatencyRow({ duration_ms: 1000, first_token_ms: null, output_tokens: 100, ...values })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.find('[data-latency-key="output-duration"]').exists()).toBe(false)
    expect(wrapper.find('[data-latency-key="output-rate"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each(['sync', 'stream'])('hides output TPS and tooltip output metrics without an observed first output for %s requests', async (request_type) => {
    const wrapper = mountLatencyRow({
      request_type, first_token_ms: null, first_byte_ms: 32_100, stream_first_event_ms: null,
      duration_ms: 32_130, output_tokens: 1000, image_count: 0, billing_mode: 'token',
    })
    expect(wrapper.find('[data-testid="output-tps"]').exists()).toBe(false)
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.find('[data-latency-key="output-duration"]').exists()).toBe(false)
    expect(wrapper.find('[data-latency-key="output-rate"]').exists()).toBe(false)
    expect(wrapper.get('[data-latency-key="response"]').findAll('span')[1].text()).toBe('30ms')
    wrapper.unmount()
  })

  it.each([undefined, null, -1, 1000, 2000])('uses the recorded first token for TPS regardless of first event %s', async (stream_first_event_ms) => {
    const wrapper = mountLatencyRow({
      image_count: 0, billing_mode: 'token', duration_ms: 1000, first_token_ms: 100, output_tokens: 100, stream_first_event_ms,
    })
    expect(wrapper.get('[data-testid="output-tps"]').text()).toBe('111.1 t/s')
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-latency-key="output-rate"]').findAll('span')[1].text()).toBe('111.11 t/s')
    wrapper.unmount()
  })

  it.each([
    { name: 'missing output tokens', output_tokens: undefined },
    { name: 'null output tokens', output_tokens: null },
    { name: 'zero output tokens', output_tokens: 0 },
    { name: 'negative output tokens', output_tokens: -1 },
    { name: 'NaN output tokens', output_tokens: NaN },
    { name: 'infinite output tokens', output_tokens: Infinity },
    { name: 'empty output tokens', output_tokens: '' },
    { name: 'invalid output tokens', output_tokens: 'invalid' },
    { name: 'overflowing output rate', output_tokens: Number.MAX_VALUE, duration_ms: 101 },
  ])('hides output rate for $name while retaining valid output duration', async (values) => {
    const wrapper = mountLatencyRow({ duration_ms: 1000, first_token_ms: 100, ...values })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.find('[data-latency-key="output-duration"]').exists()).toBe(true)
    expect(wrapper.find('[data-latency-key="output-rate"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="usage-output-rate"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { duration_ms: null }, { output_tokens: null }, { request_type: 'live' },
  ])('hides the complete TPS row for unavailable data %j while preserving timings', async (values) => {
    const wrapper = mountLatencyRow({
      request_type: 'sync', image_count: 0, billing_mode: 'token', duration_ms: 1000, output_tokens: 100,
      first_token_ms: 100, first_byte_ms: 80, ...values,
    })
    expect(wrapper.find('[data-testid="output-tps"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Output TPS')
    expect(wrapper.get('[data-testid="usage-first-byte"]').text()).toBe('80ms')
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.get('[data-testid="usage-latency-tooltip"]').exists()).toBe(true)
    expect(wrapper.get('[data-latency-key="first-byte"]').text()).toContain('80ms')
    wrapper.unmount()
  })

  it.each([
    { total: 1500, firstByte: 1500, expected: '0ms' },
    { total: 1500, firstByte: 0, expected: '1.50s' },
    { total: '1500', firstByte: '200', expected: '1.30s' },
    { total: 100, firstByte: 101, expected: null },
    { total: null, firstByte: 100, expected: null },
    { total: 100, firstByte: undefined, expected: null },
    { total: -1, firstByte: 0, expected: null },
    { total: 100, firstByte: -1, expected: null },
    { total: NaN, firstByte: 0, expected: null },
    { total: 100, firstByte: Infinity, expected: null },
    { total: Infinity, firstByte: 100, expected: null },
    { total: 100, firstByte: NaN, expected: null },
    { total: '', firstByte: 0, expected: null },
    { total: 100, firstByte: ' ', expected: null },
    { total: 'invalid', firstByte: 0, expected: null },
    { total: 100, firstByte: false, expected: null },
    { total: 120000, firstByte: 1000, expected: '1m 59s' },
  ])('derives response duration from $total minus $firstByte', async ({ total, firstByte, expected }) => {
    const wrapper = mountLatencyRow({ duration_ms: total, first_byte_ms: firstByte })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    const response = wrapper.find('[data-latency-key="response"]')
    if (expected == null) {
      expect(response.exists()).toBe(false)
    } else {
      expect(response.findAll('span')[1].text()).toBe(expected)
    }
    wrapper.unmount()
  })

  it.each([
    { name: 'missing upstream latency', upstream_latency_ms: undefined, first_byte_ms: 100 },
    { name: 'missing first-byte latency', upstream_latency_ms: 200, first_byte_ms: undefined },
    { name: 'negative request duration', upstream_latency_ms: 100, first_byte_ms: 101 },
  ])('hides request duration for $name', async ({ upstream_latency_ms, first_byte_ms }) => {
    const wrapper = mountLatencyRow({
      gateway_prepare_latency_ms: 999,
      upstream_latency_ms,
      first_byte_ms,
    })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    expect(wrapper.find('[data-latency-key="request-duration"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows stage-only data and hides invalid stage durations', async () => {
    const wrapper = mountLatencyRow({
      auth_latency_ms: 0,
      routing_latency_ms: -1,
      gateway_prepare_latency_ms: Infinity,
      upstream_latency_ms: NaN,
      stream_first_event_ms: '',
    })
    await wrapper.get('[data-testid="usage-latency-tooltip-trigger"]').trigger('mouseenter')
    const rows = wrapper.findAll('[data-testid="usage-latency-detail"]')
    expect(rows.map(row => row.findAll('span')[0].text())).toEqual(['认证'])
    expect(rows.map(row => row.findAll('span')[1].text())).toEqual(['0ms'])
    expect(wrapper.get('[data-testid="usage-latency-tooltip"]').text()).not.toContain('—')
    expect(wrapper.find('[data-testid="output-tps"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Output TPS')
    wrapper.unmount()
  })

  it.each([
    ['en', 'Long context'],
    ['zh', '长上下文'],
  ] as const)('shows combined cost multipliers and keeps long-context tags in the billing mode in %s', (language, label) => {
    locale = language
    const cases = [
      { requestId: 'req-standard', serviceTier: 'standard', longContext: false, multiplier: null },
      { requestId: 'req-fast', serviceTier: 'fast', longContext: false, multiplier: 'x2' },
      { requestId: 'req-priority', serviceTier: 'priority', longContext: false, multiplier: 'x2' },
      { requestId: 'req-long-context', serviceTier: null, longContext: true, multiplier: 'x2' },
      { requestId: 'req-fast-long-context', serviceTier: 'fast', longContext: true, multiplier: 'x4' },
      { requestId: 'req-priority-long-context', serviceTier: 'priority', longContext: true, multiplier: 'x4' },
      { requestId: 'req-long-context-absent', serviceTier: null, longContext: undefined, multiplier: null },
    ]
    const wrapper = mount(UsageTable, {
      props: {
        data: cases.map(({ requestId, serviceTier, longContext }) => ({
          ...baseImageRow,
          request_id: requestId,
          service_tier: serviceTier,
          long_context_billing_applied: longContext,
        })),
        loading: false,
        columns: [{ key: 'billing_mode', label: 'Billing mode' }, { key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.findAll('[data-testid="usage-cost-cell"]')).toHaveLength(cases.length)
    expect(wrapper.findAll('[data-testid="usage-long-context-tag"]')).toHaveLength(3)
    for (const { requestId, serviceTier, longContext, multiplier } of cases) {
      const row = wrapper.get(`[data-request-id="${requestId}"]`)
      const costCell = row.get('[data-testid="usage-cost-cell"]')
      const amount = costCell.get('span.text-green-600')
      const multiplierTag = costCell.find('[data-testid="usage-billing-multiplier"]')
      expect(amount.text()).toBe('$0.400000')
      expect(costCell.get('div.text-orange-500').text()).toBe('A $0.400000')
      expect(costCell.text()).not.toContain(label)
      if (multiplier) {
        expect(multiplierTag.text()).toBe(multiplier)
        expect(multiplierTag.element.previousElementSibling).toBe(amount.element)
      } else {
        expect(multiplierTag.exists()).toBe(false)
      }

      const billingMode = row.get('[data-testid="usage-billing-mode-cell"]')
      expect(billingMode.get('[data-testid="usage-billing-mode-label"]').text()).toBe('Image')
      const longContextTag = billingMode.find('[data-testid="usage-long-context-tag"]')
      if (longContext) {
        expect(longContextTag.text()).toBe(label)
      } else {
        expect(longContextTag.exists()).toBe(false)
      }
      const serviceTierTag = billingMode.find('[data-testid="usage-service-tier-tag"]')
      if (serviceTier === 'fast' || serviceTier === 'priority') {
        expect(serviceTierTag.text()).toBe('Fast')
      } else {
        expect(serviceTierTag.exists()).toBe(false)
      }
    }
    wrapper.unmount()
  })

  it('keeps the request type badge and adds a separate badge only for native compaction rows', () => {
    const DataTableStreamStub = {
      props: ['data'],
      template: `
        <div>
          <div v-for="row in data" :key="row.request_id">
            <slot name="cell-stream" :row="row" />
          </div>
        </div>
      `,
    }
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            ...baseImageRow,
            request_id: 'req-compaction-stream',
            request_type: 'stream',
            stream: true,
            native_compaction_v2: true,
          },
          {
            ...baseImageRow,
            request_id: 'req-historical-sync',
            request_type: 'sync',
            stream: false,
            native_compaction_v2: false,
          },
        ],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStreamStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const requestBadges = wrapper.findAll('[data-testid="usage-type-badge-primary"]')
    expect(requestBadges).toHaveLength(2)
    expect(requestBadges[0].text()).toBe('Stream')
    expect(requestBadges[1].text()).toBe('Sync')
    expect(wrapper.findAll('[data-testid="native-compaction-badge"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="native-compaction-badge"]').text()).toBe('Compaction')
  })

  it.each([
    [0, '0.0x'],
    [0.5, '0.50x'],
    [undefined, '1.00x'],
  ])('shows the stored user rate %s in cost details', async (rate, expected) => {
    const wrapper = mount(UsageTable, {
      props: { data: [{ ...baseImageRow, rate_multiplier: rate }], loading: false, columns: [] },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    const rateLabel = wrapper.get('.fixed').findAll('span').find(span => span.text() === 'Rate')!
    expect(rateLabel.element.parentElement?.textContent).toContain(expected)
    wrapper.unmount()
  })

  it.each([
    { column: 'cost', trigger: 'usage-cost-tooltip-trigger' },
    { column: 'tokens', trigger: 'usage-token-details-trigger' },
  ])('keeps the $column tooltip inside a narrow mobile viewport', async ({ column, trigger }) => {
    const originalWidth = window.innerWidth
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      // 浮层宽 260，触发图标贴在 375px 视口右侧
      if (this.classList.contains('fixed')) return { left: 0, top: 0, right: 260, bottom: 200, width: 260, height: 200 } as DOMRect
      return { left: 340, top: 100, right: 356, bottom: 116, width: 16, height: 16 } as DOMRect
    })
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 })
    const wrapper = mount(UsageTable, {
      props: { data: [{ ...baseImageRow, billing_mode: 'token', image_count: 0, input_cost: 0.01, input_tokens: 100 }], loading: false, columns: [{ key: column, label: 'Details' }] },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    try {
      await wrapper.get(`[data-testid="${trigger}"]`).trigger('mouseenter')
      await nextTick()
      await nextTick()
      const style = wrapper.get('.fixed').attributes('style') ?? ''
      const left = Number(style.match(/left:\s*([\d.]+)px/)?.[1])
      const top = Number(style.match(/top:\s*([\d.]+)px/)?.[1])
      expect(left).toBe(340 - 8 - 260)
      expect(left + 260).toBeLessThanOrEqual(375)
      // 与图标垂直居中（108 - 100），再夹到视口上边距 8
      expect(top).toBe(8)
    } finally {
      wrapper.unmount()
      rectSpy.mockRestore()
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
    }
  })

  it('prefers display actual cost, including zero, and falls back to actual cost', async () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            ...baseImageRow,
            request_id: 'req-display-zero',
            actual_cost: 0.4,
            display_actual_cost: 0,
            account_rate_multiplier: null,
          },
          {
            ...baseImageRow,
            request_id: 'req-display-fallback',
            actual_cost: 0.25,
            account_rate_multiplier: null,
          },
        ],
        loading: false,
        columns: [{ key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const costCells = wrapper.findAll('[data-testid="usage-cost-cell"]')
    expect(costCells).toHaveLength(2)
    expect(costCells[0].text()).toBe('$0.000000')
    expect(costCells[1].text()).toBe('$0.250000')

    const tooltipTriggers = wrapper.findAll('[data-testid="usage-cost-tooltip-trigger"]')
    await tooltipTriggers[0].trigger('mouseenter')
    await nextTick()
    expect(wrapper.text()).toContain('User billed$0.000000')

    await tooltipTriggers[1].trigger('mouseenter')
    await nextTick()
    expect(wrapper.text()).toContain('User billed$0.250000')
  })

  describe('ultrafast current model pricing', () => {
    const tokenPricing = { input_price: 2e-6, output_price: 10e-6, cache_write_price: 4e-6, cache_read_price: 0.5e-6 }
    const model = 'custom-priced-model'
    function mountUltrafastRows(rows: Record<string, unknown>[] = [{}]) {
      return mount(UsageTable, {
        props: {
          data: rows.map((row, index) => ({ ...baseImageRow, request_id: `ultrafast-${index}`, model,
            billing_mode: 'token', image_count: 0, service_tier: 'ultrafast', rate_multiplier: 1.75,
            input_tokens: 1000, output_tokens: 200, input_cost: 0.006, output_cost: 0.006,
            cache_creation_tokens: 100, cache_read_tokens: 400, cache_creation_cost: 0.0024, cache_read_cost: 0.0016,
            ...row })),
          loading: false,
          columns: [{ key: 'billing_mode', label: 'Mode' }, { key: 'cost', label: 'Cost' }],
        },
        global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
      })
    }

    it.each([
      { input: 3, output: 3, longContext: false },
      { input: 6, output: 4.5, longContext: true },
      { input: 8, output: 2, longContext: false },
    ])('compares recorded costs against arbitrary model prices: $input / $output', async ({ input, output, longContext }) => {
      pricingMocks.getModelPricing.mockResolvedValue({ [model]: tokenPricing })
      const wrapper = mountUltrafastRows([{ input_cost: input * 0.002, output_cost: output * 0.002,
        long_context_billing_applied: longContext, display_actual_cost: 0.123456 }])
      await flushPromises()
      expect(wrapper.get('[data-testid="usage-billing-multiplier"]').text()).toBe(`x${input}`)
      expect(wrapper.get('[data-testid="usage-cost-cell"] span.text-green-600').text()).toBe('$0.123456')
      expect(wrapper.get('[data-testid="usage-service-tier-tag"]').classes()).toContain('bg-violet-100')
      await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
      const details = wrapper.get('[data-testid="usage-model-billing-details"]')
      expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').text()).toBe(`${input}x`)
      expect(wrapper.get('[data-testid="usage-output-billing-multiplier"]').text()).toBe(`${output}x`)
      expect(wrapper.get('[data-testid="usage-cache-creation-billing-multiplier"]').text()).toBe('6x')
      expect(wrapper.get('[data-testid="usage-cache-read-billing-multiplier"]').text()).toBe('8x')
      expect(details.text()).toContain('Model input price$2.0000 / 1M tokens')
      expect(details.text()).toContain('Model output price$10.0000 / 1M tokens')
      expect(details.text()).toContain('Model cache creation base price$4.0000 / 1M tokens')
      expect(details.text()).toContain('Model cache read base price$0.5000 / 1M tokens')
      expect(wrapper.text()).toContain(`Input price$${(input * 2).toFixed(4)} / 1M tokens`)
      expect(wrapper.text()).toContain('Rate1.75x')
      expect(wrapper.text()).toContain('Original$0.40000000')
      expect(wrapper.find('[data-testid="usage-billing-multiplier-estimate"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="usage-service-tier-tooltip"]').classes()).toContain('text-violet-300')
      wrapper.unmount()
    })

    it.each(['en', 'zh'] as const)('keeps zero cost and a unit multiplier distinct in %s', async language => {
      locale = language
      pricingMocks.getModelPricing.mockResolvedValue({ [model]: tokenPricing })
      const wrapper = mountUltrafastRows([{ input_cost: 0 }, { input_cost: 0.002 }])
      await flushPromises()
      const costs = wrapper.findAll('[data-testid="usage-cost-cell"]')
      expect(costs[0].get('[data-testid="usage-billing-multiplier"]').text()).toBe('x0')
      expect(costs[1].find('[data-testid="usage-billing-multiplier"]').exists()).toBe(false)
      await wrapper.findAll('[data-testid="usage-cost-tooltip-trigger"]')[0].trigger('mouseenter')
      expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').text()).toBe('0x')
      expect(wrapper.find('[data-testid="usage-billing-multiplier-estimate"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('usage.billingMultiplierEstimate')
      expect(wrapper.text()).not.toContain('按记录费用与当前模型基准价估算')
      expect(wrapper.text()).not.toContain('Estimated from recorded costs and current model base prices')
      wrapper.unmount()
    })

    it('formats all four tooltip ratios and hides a badge rounded to one', async () => {
      pricingMocks.getModelPricing.mockResolvedValue({ [model]: tokenPricing })
      const wrapper = mountUltrafastRows([
        { input_tokens: 100, output_tokens: 100, cache_read_tokens: 100, input_cost: 0.000600000000006,
          output_cost: 0.00300000000003, cache_creation_cost: 0.001200000000012, cache_read_cost: 0.0001500000000015 },
        { input_tokens: 100, input_cost: 0.000200000000006 },
      ])
      await flushPromises()
      const costs = wrapper.findAll('[data-testid="usage-cost-cell"]')
      expect(costs[0].get('[data-testid="usage-billing-multiplier"]').text()).toBe('x3')
      expect(costs[1].find('[data-testid="usage-billing-multiplier"]').exists()).toBe(false)
      const triggers = wrapper.findAll('[data-testid="usage-cost-tooltip-trigger"]')
      await triggers[0].trigger('mouseenter')
      for (const direction of ['input', 'output', 'cache-creation', 'cache-read']) {
        expect(wrapper.get(`[data-testid="usage-${direction}-billing-multiplier"]`).text()).toBe('3x')
      }
      expect(wrapper.get('[data-testid="usage-model-billing-details"]').text()).toContain('Model input price$2.0000 / 1M tokens')
      await triggers[1].trigger('mouseenter')
      expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').text()).toBe('1x')
      wrapper.unmount()
    })

    it('omits the cache-read comparison for recorded image-cache tokens while preserving text directions', async () => {
      pricingMocks.getModelPricing.mockResolvedValue({ [model]: tokenPricing })
      const wrapper = mountUltrafastRows([{ image_input_tokens: 0, image_input_count: 0,
        image_size_breakdown: { image_cache_read_tokens: 50 }, cache_read_tokens: 100, cache_read_cost: 0.000225 }])
      await flushPromises()
      await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
      expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').text()).toBe('3x')
      expect(wrapper.get('[data-testid="usage-output-billing-multiplier"]').text()).toBe('3x')
      expect(wrapper.find('[data-testid="usage-cache-read-billing-multiplier"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('shows only evidenced directions and keeps the recorded prices when the input baseline is missing', async () => {
      pricingMocks.getModelPricing.mockResolvedValue({ [model]: { ...tokenPricing, input_price: 0, cache_write_price: 0 } })
      const wrapper = mountUltrafastRows([{ long_context_billing_applied: true }])
      await flushPromises()
      expect(wrapper.find('[data-testid="usage-billing-multiplier"]').exists()).toBe(false)
      await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
      expect(wrapper.find('[data-testid="usage-input-billing-multiplier"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="usage-cache-creation-billing-multiplier"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="usage-output-billing-multiplier"]').text()).toBe('3x')
      expect(wrapper.get('[data-testid="usage-cache-read-billing-multiplier"]').text()).toBe('8x')
      expect(wrapper.text()).toContain('Input price$6.0000 / 1M tokens')
      wrapper.unmount()
    })

    it('uses complete cache TTL prices and omits a cache direction with an unknown TTL price', async () => {
      pricingMocks.getModelPricing.mockResolvedValue({ [model]: { ...tokenPricing, cache_write_12h_price: 12e-6 } })
      const wrapper = mountUltrafastRows([
        { cache_creation_tokens: 0, cache_creation_30m_tokens: 100, cache_creation_12h_tokens: 100, cache_creation_cost: 0.0096 },
        { cache_creation_1h_tokens: 100 },
      ])
      await flushPromises()
      const triggers = wrapper.findAll('[data-testid="usage-cost-tooltip-trigger"]')
      await triggers[0].trigger('mouseenter')
      expect(wrapper.get('[data-testid="usage-cache-creation-billing-multiplier"]').text()).toBe('6x')
      expect(wrapper.get('[data-testid="usage-model-billing-details"]').text()).toContain('Model cache creation base price$8.0000 / 1M tokens')
      await triggers[1].trigger('mouseenter')
      expect(wrapper.find('[data-testid="usage-cache-creation-billing-multiplier"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').text()).toBe('3x')
      wrapper.unmount()
    })

    it('skips pricing for fast, image, and per-request rows', async () => {
      const wrapper = mountUltrafastRows([{ service_tier: 'priority' }, { image_count: 1, billing_mode: 'image' }, { billing_mode: 'per_request' }])
      await flushPromises()
      expect(pricingMocks.getModelPricing).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('batches distinct trimmed models and refreshes their prices when page data is replaced', async () => {
      pricingMocks.getModelPricing.mockResolvedValueOnce({ [model]: tokenPricing })
        .mockResolvedValueOnce({ [model]: { ...tokenPricing, input_price: 1e-6 } })
      const wrapper = mountUltrafastRows([{ model: ` ${model} ` }, { model }, { model: 'another-model' }])
      await flushPromises()
      expect(pricingMocks.getModelPricing).toHaveBeenCalledTimes(1)
      expect(pricingMocks.getModelPricing.mock.calls[0][0]).toEqual([model, 'another-model'])
      expect(wrapper.findAll('[data-testid="usage-billing-multiplier"]').map(tag => tag.text())).toEqual(['x3', 'x3'])
      await wrapper.setProps({ data: wrapper.props('data').map(row => ({ ...row })) })
      await flushPromises()
      expect(pricingMocks.getModelPricing).toHaveBeenCalledTimes(2)
      expect(pricingMocks.getModelPricing.mock.calls[0][1].signal.aborted).toBe(true)
      expect(wrapper.findAll('[data-testid="usage-billing-multiplier"]').map(tag => tag.text())).toEqual(['x6', 'x6'])
      wrapper.unmount()
      expect(pricingMocks.getModelPricing.mock.calls[1][1].signal.aborted).toBe(true)
    })

    it('discards older responses after a page switch and aborts pending requests on unmount', async () => {
      let resolveFirst!: (value: unknown) => void
      let resolveLast!: (value: unknown) => void
      pricingMocks.getModelPricing.mockImplementationOnce(() => new Promise(resolve => { resolveFirst = resolve }))
        .mockResolvedValueOnce({ second: { ...tokenPricing, input_price: 0.75e-6 } })
        .mockImplementationOnce(() => new Promise(resolve => { resolveLast = resolve }))
      const wrapper = mountUltrafastRows()
      await wrapper.setProps({ data: wrapper.props('data').map(row => ({ ...row, model: 'second' })) })
      await flushPromises()
      expect(wrapper.get('[data-testid="usage-billing-multiplier"]').text()).toBe('x8')
      resolveFirst({ second: tokenPricing })
      await flushPromises()
      expect(wrapper.get('[data-testid="usage-billing-multiplier"]').text()).toBe('x8')
      await wrapper.setProps({ data: wrapper.props('data').map(row => ({ ...row, model: 'third' })) })
      expect(wrapper.find('[data-testid="usage-billing-multiplier"]').exists()).toBe(false)
      wrapper.unmount()
      expect(pricingMocks.getModelPricing.mock.calls[2][1].signal.aborted).toBe(true)
      resolveLast({ third: tokenPricing })
      await flushPromises()
    })

    it('quietly omits estimates on missing prices or request failure and retries on refresh', async () => {
      pricingMocks.getModelPricing.mockResolvedValueOnce({ [model]: null }).mockRejectedValueOnce(new Error('unavailable'))
        .mockResolvedValueOnce({ [model]: tokenPricing })
      const wrapper = mountUltrafastRows([{ long_context_billing_applied: true }])
      await flushPromises()
      expect(wrapper.find('[data-testid="usage-billing-multiplier"]').exists()).toBe(false)
      await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
      expect(wrapper.find('[data-testid="usage-model-billing-details"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('Input price$6.0000 / 1M tokens')
      await wrapper.setProps({ data: wrapper.props('data').map(row => ({ ...row })) })
      await flushPromises()
      expect(wrapper.find('[data-testid="usage-billing-multiplier"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="usage-cost-cell"] span.text-green-600').text()).toBe('$0.400000')
      expect(appStoreMocks.showError).not.toHaveBeenCalled()
      await wrapper.setProps({ data: wrapper.props('data').map(row => ({ ...row })) })
      await flushPromises()
      expect(wrapper.get('[data-testid="usage-billing-multiplier"]').text()).toBe('x3')
      wrapper.unmount()
    })
  })

  it('renders service tier tags after the billing mode with matching tooltip colors', async () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            ...baseImageRow,
            request_id: 'req-priority',
            service_tier: 'priority',
            long_context_billing_applied: true,
          },
          {
            ...baseImageRow,
            request_id: 'req-priority-alias',
            service_tier: ' fast ',
          },
          {
            ...baseImageRow,
            request_id: 'req-ultrafast',
            service_tier: 'ultrafast',
          },
          {
            ...baseImageRow,
            request_id: 'req-ultrafast-normalized',
            service_tier: ' ULTRAFAST ',
          },
          {
            ...baseImageRow,
            request_id: 'req-flex',
            service_tier: 'flex',
          },
          {
            ...baseImageRow,
            request_id: 'req-future-tier',
            service_tier: 'future-tier',
          },
        ],
        loading: false,
        columns: [{ key: 'billing_mode', label: 'Billing mode' }, { key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const billingModeCells = wrapper.findAll('[data-testid="usage-billing-mode-cell"]')
    expect(billingModeCells).toHaveLength(6)

    const expectedLabels = ['Fast', 'Fast', 'Ultrafast', 'Ultrafast', 'Flex', 'future-tier']
    const expectedColors = ['cyan', 'cyan', 'violet', 'violet', 'cyan', 'cyan']
    const tooltipTriggers = wrapper.findAll('[data-testid="usage-cost-tooltip-trigger"]')
    for (const [index, cell] of billingModeCells.entries()) {
      const billingModeLabel = cell.get('[data-testid="usage-billing-mode-label"]')
      const serviceTierTag = cell.get('[data-testid="usage-service-tier-tag"]')

      expect(billingModeLabel.text()).toBe('Image')
      expect(serviceTierTag.text()).toBe(expectedLabels[index])
      expect(serviceTierTag.classes()).toEqual(expect.arrayContaining([
        `bg-${expectedColors[index]}-100`,
        `text-${expectedColors[index]}-800`,
        `dark:bg-${expectedColors[index]}-900/30`,
        `dark:text-${expectedColors[index]}-300`,
      ]))
      expect(serviceTierTag.element.previousElementSibling).toBe(billingModeLabel.element)

      await tooltipTriggers[index].trigger('mouseenter')
      await nextTick()
      const tooltipTier = wrapper.get('[data-testid="usage-service-tier-tooltip"]')
      expect(tooltipTier.text()).toBe(expectedLabels[index])
      expect(tooltipTier.classes()).toContain(`text-${expectedColors[index]}-300`)
    }

    const longContextTags = wrapper.findAll('[data-testid="usage-long-context-tag"]')
    expect(longContextTags).toHaveLength(1)
    expect(longContextTags[0].text()).toBe('Long context')
    expect(longContextTags[0].element.previousElementSibling).toBe(
      billingModeCells[0].get('[data-testid="usage-service-tier-tag"]').element,
    )
    wrapper.unmount()
  })

  it.each([
    { serviceTier: 'priority', tierLabel: 'Fast', costMultiplier: 'x4', inputMultiplier: '4x', outputMultiplier: '3x', inputPrice: '$1.2500', outputPrice: '$10.0000' },
    { serviceTier: 'fast', tierLabel: 'Fast', costMultiplier: 'x4', inputMultiplier: '4x', outputMultiplier: '3x', inputPrice: '$1.2500', outputPrice: '$10.0000' },
    { serviceTier: 'standard', tierLabel: 'Standard', costMultiplier: 'x2', inputMultiplier: '2x', outputMultiplier: '1.5x', inputPrice: '$2.5000', outputPrice: '$20.0000' },
  ])('keeps direction-specific billing details for long-context $serviceTier usage', async ({ serviceTier, tierLabel, costMultiplier, inputMultiplier, outputMultiplier, inputPrice, outputPrice }) => {
    const row = {
      request_id: 'req-admin-1',
      actual_cost: 0.092883,
      total_cost: 0.092883,
      account_rate_multiplier: 1,
      rate_multiplier: 1,
      service_tier: serviceTier,
      long_context_billing_applied: true,
      input_cost: 0.020285,
      output_cost: 0.00303,
      cache_creation_cost: 0.010000,
      cache_read_cost: 0.069568,
      cache_creation_tokens: 2000,
      cache_read_tokens: 4000,
      input_tokens: 4057,
      output_tokens: 101,
      image_count: 0,
      billing_mode: 'token',
    }

    const wrapper = mount(UsageTable, {
      props: {
        data: [row],
        loading: false,
        columns: [{ key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    await nextTick()

    const costCell = wrapper.get('[data-testid="usage-cost-cell"]')
    expect(costCell.get('span.text-green-600').text()).toBe('$0.092883')
    expect(costCell.get('div.text-orange-500').text()).toBe('A $0.092883')
    expect(costCell.get('[data-testid="usage-billing-multiplier"]').text()).toBe(costMultiplier)
    const text = wrapper.text()
    expect(text).toContain('Service tier')
    expect(text).toContain(tierLabel)
    expect(text).toContain('Rate')
    expect(text).toContain('1.00x')
    expect(text).toContain('Account rate')
    expect(text).toContain('User billed')
    expect(text).toContain('Account billed')
    expect(text).toContain('$0.092883')
    expect(text).toContain('$5.0000 / 1M tokens')
    expect(text).toContain('$30.0000 / 1M tokens')
    expect(text).toContain('$0.069568')
    expect(text).toContain('Cache Creation Price')
    expect(text).toContain('Cache Read Price')
    expect(text).toContain('$5.0000 / 1M tokens')
    expect(text).toContain('$17.3920 / 1M tokens')

    const billingDetails = wrapper.get('[data-testid="usage-model-billing-details"]')
    const costBreakdown = billingDetails.element.parentElement
    expect(costBreakdown).not.toBeNull()
    expect(costBreakdown?.classList.contains('mb-2')).toBe(true)
    expect(costBreakdown?.firstElementChild?.classList.contains('mb-1')).toBe(true)
    expect(billingDetails.classes()).not.toContain('space-y-1.5')
    expect(costBreakdown?.classList.contains('space-y-1.5')).toBe(false)
    expect(billingDetails.text()).toContain(`Model input price${inputPrice} / 1M tokens`)
    expect(billingDetails.text()).toContain(`Model output price${outputPrice} / 1M tokens`)
    expect(billingDetails.text()).toContain(`Model input multiplier${inputMultiplier}`)
    expect(billingDetails.text()).toContain(`Model output multiplier${outputMultiplier}`)
    expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').text()).toBe(inputMultiplier)
    expect(wrapper.get('[data-testid="usage-output-billing-multiplier"]').text()).toBe(outputMultiplier)
    const billingDividerClasses = wrapper.get('[data-testid="usage-model-billing-divider"]').classes()
    expect(billingDividerClasses).toEqual(expect.arrayContaining(['border-t', 'border-gray-700']))
    expect(billingDividerClasses).not.toContain('mt-1.5')
    expect(billingDividerClasses).not.toContain('pt-1.5')
    expect(wrapper.get('[data-testid="usage-input-billing-multiplier"]').classes()).toContain('text-blue-400')
    expect(wrapper.get('[data-testid="usage-output-billing-multiplier"]').classes()).toContain('text-blue-400')
    expect(text.indexOf('Model input price')).toBeLessThan(text.indexOf('Input Cost'))
    wrapper.unmount()
  })

  it('derives base model prices for fast records from costs and token counts', async () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          request_id: 'req-fast-derived',
          actual_cost: 0.02,
          total_cost: 0.02,
          rate_multiplier: 1,
          service_tier: 'fast',
          long_context_billing_applied: false,
          input_cost: 0.01,
          output_cost: 0.01,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 1000,
          output_tokens: 100,
          image_count: 0,
          billing_mode: 'token',
        }],
        loading: false,
        columns: [{ key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    await nextTick()

    const billingDetails = wrapper.get('[data-testid="usage-model-billing-details"]')
    expect(billingDetails.text()).toContain('Model input price$5.0000 / 1M tokens')
    expect(billingDetails.text()).toContain('Model output price$50.0000 / 1M tokens')
    expect(billingDetails.text()).toContain('Model input multiplier2x')
    expect(billingDetails.text()).toContain('Model output multiplier2x')
  })

  describe('cache base prices in model billing details', () => {
    const mountCacheTooltip = async (overrides: Record<string, unknown> = {}) => {
      const wrapper = mount(UsageTable, {
        props: {
          data: [{
            ...baseImageRow,
            model: 'test-model',
            billing_mode: 'token',
            image_count: 0,
            service_tier: 'fast',
            long_context_billing_applied: false,
            rate_multiplier: 3,
            cache_creation_cost: 0.012,
            cache_read_cost: 0.004,
            cache_creation_tokens: 2000,
            cache_read_tokens: 1000,
            ...overrides,
          }],
          columns: [{ key: 'cost', label: 'Cost' }],
        },
        global: {
          stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true },
        },
      })
      await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
      return wrapper
    }

    describe.each([
      { name: 'fast', serviceTier: 'fast', longContext: false, multiplier: 2 },
      { name: 'long context', serviceTier: 'standard', longContext: true, multiplier: 2 },
      { name: 'fast and long context', serviceTier: 'priority', longContext: true, multiplier: 4 },
    ])('$name', ({ serviceTier, longContext, multiplier }) => {
      it.each([
        { name: 'read only', creationCost: 0, readCost: 0.004 },
        { name: 'creation only', creationCost: 0.012, readCost: 0 },
        { name: 'both', creationCost: 0.012, readCost: 0.004 },
        { name: 'neither with nonzero tokens', creationCost: 0, readCost: 0 },
      ])('shows paired prices and multipliers for $name', async ({ creationCost, readCost }) => {
        const wrapper = await mountCacheTooltip({
          service_tier: serviceTier,
          long_context_billing_applied: longContext,
          cache_creation_cost: creationCost,
          cache_read_cost: readCost,
        })
        try {
          const details = wrapper.get('[data-testid="usage-model-billing-details"]')
          const text = details.text()
          for (const { label, cost, tokens } of [
            { label: 'creation', cost: creationCost, tokens: 2000 },
            { label: 'read', cost: readCost, tokens: 1000 },
          ]) {
            const priceLabel = `Model cache ${label} base price`
            const multiplierLabel = `Cache ${label} billing multiplier`
            if (cost > 0) {
              expect(text).toContain(`${priceLabel}$${(cost / multiplier / tokens * 1_000_000).toFixed(4)} / 1M tokens`)
              expect(text).toContain(`${multiplierLabel}${multiplier}x`)
              expect(text.indexOf(priceLabel)).toBeLessThan(text.indexOf('Model input multiplier'))
              expect(text.indexOf(multiplierLabel)).toBeGreaterThan(text.indexOf('Model output multiplier'))
            } else {
              expect(text).not.toContain(priceLabel)
              expect(text).not.toContain(multiplierLabel)
            }
          }
          // The user settlement rate is independent of the model billing multipliers.
          expect(wrapper.text()).toContain('Rate3.00x')
        } finally {
          wrapper.unmount()
        }
      })
    })

    it.each([
      { name: 'positive aggregate before duration totals', aggregate: 2000, fiveMinutes: 1000, oneHour: 3000, expected: '$3.0000' },
      { name: 'missing aggregate with mixed durations', aggregate: undefined, fiveMinutes: 1000, oneHour: 3000, expected: '$1.5000' },
      { name: 'zero aggregate', aggregate: 0, fiveMinutes: 1000, oneHour: 3000, expected: '$1.5000' },
      { name: 'negative aggregate and duration', aggregate: -1, fiveMinutes: -100, oneHour: 3000, expected: '$2.0000' },
      { name: 'nonfinite aggregate and duration', aggregate: Infinity, fiveMinutes: NaN, oneHour: 3000, expected: '$2.0000' },
      { name: 'missing duration', aggregate: undefined, fiveMinutes: 3000, oneHour: undefined, expected: '$2.0000' },
      { name: 'zero tokens', aggregate: 0, fiveMinutes: 0, oneHour: 0, expected: '-' },
      { name: 'missing tokens', aggregate: undefined, fiveMinutes: undefined, oneHour: undefined, expected: '-' },
      { name: 'invalid tokens', aggregate: NaN, fiveMinutes: -100, oneHour: Infinity, expected: '-' },
    ])('uses $name for cache creation base price', async ({ aggregate, fiveMinutes, oneHour, expected }) => {
      const wrapper = await mountCacheTooltip({
        cache_creation_tokens: aggregate,
        cache_creation_5m_tokens: fiveMinutes,
        cache_creation_1h_tokens: oneHour,
      })
      try {
        const text = wrapper.get('[data-testid="usage-model-billing-details"]').text()
        expect(text).toContain(`Model cache creation base price${expected} / 1M tokens`)
        expect(text).toContain('Cache creation billing multiplier2x')
        expect(text).not.toMatch(/NaN|Infinity/)
      } finally {
        wrapper.unmount()
      }
    })

    it.each([0, undefined, -1, NaN, Infinity])('keeps the read multiplier with unavailable tokens (%s)', async (tokens) => {
      const wrapper = await mountCacheTooltip({ cache_read_tokens: tokens })
      try {
        const text = wrapper.get('[data-testid="usage-model-billing-details"]').text()
        expect(text).toContain('Model cache read base price- / 1M tokens')
        expect(text).toContain('Cache read billing multiplier2x')
        expect(text).not.toMatch(/NaN|Infinity/)
      } finally {
        wrapper.unmount()
      }
    })
  })

  it.each([
    { name: 'standard token', billingMode: 'token', imageCount: 0, serviceTier: 'standard' },
    { name: 'image billing', billingMode: 'image', imageCount: 1, serviceTier: 'priority' },
    { name: 'per-request billing', billingMode: 'per_request', imageCount: 0, serviceTier: 'priority' },
  ])('hides model billing details for $name usage', async ({ billingMode, imageCount, serviceTier }) => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          ...baseImageRow,
          request_id: `req-hidden-${billingMode}`,
          cache_creation_cost: 0.012,
          cache_read_cost: 0.004,
          cache_creation_tokens: 2000,
          cache_read_tokens: 1000,
          billing_mode: billingMode,
          image_count: imageCount,
          service_tier: serviceTier,
          long_context_billing_applied: false,
        }],
        loading: false,
        columns: [{ key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    await nextTick()

    expect(wrapper.find('[data-testid="usage-model-billing-details"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="usage-model-billing-divider"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Cache Creation Cost$0.01200000')
    expect(wrapper.text()).toContain('Cache Read Cost$0.00400000')
    expect(wrapper.text()).toContain('Cache Creation Price$6.0000 / 1M tokens')
    expect(wrapper.text()).toContain('Cache Read Price$4.0000 / 1M tokens')
  })

  it.each(['token', 'image', 'per_request'])('keeps eight decimal places in %s cost details', async (billingMode) => {
    const row = {
      ...baseImageRow,
      billing_mode: billingMode,
      image_count: billingMode === 'image' ? 2 : 0,
      input_cost: 0.00000001,
      image_input_cost: 0.00000002,
      output_cost: 0.00000003,
      image_output_cost: 0.00000004,
      cache_creation_cost: 0.00000005,
      cache_read_cost: 0.00000006,
      total_cost: 0.00000022,
      actual_cost: 0.00000042,
      account_stats_cost: 0.00000012,
      account_rate_multiplier: 1.5,
    }
    const wrapper = mount(UsageTable, {
      props: { data: [row], loading: false, columns: [] },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    const amounts = wrapper.get('.fixed').findAll('span').map(span => span.text())
    expect(amounts).toEqual(expect.arrayContaining([
      '$0.00000001', '$0.00000002', '$0.00000003', '$0.00000004',
      '$0.00000005', '$0.00000006', '$0.00000022', '$0.00000042', '$0.00000018',
    ]))
    if (billingMode === 'image') expect(amounts).toContain('$0.00000011')
    wrapper.unmount()
  })

  it('uses eight decimal places for missing cost values', async () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{ ...baseImageRow, billing_mode: 'per_request', image_count: 0, total_cost: undefined, actual_cost: undefined }],
        loading: false,
        columns: [],
      },
      global: { stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true } },
    })
    await wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    const amounts = wrapper.get('.fixed').findAll('span').map(span => span.text()).filter(text => text.startsWith('$'))
    expect(amounts).toEqual(['$0.00000000', '$0.00000000', '$0.00000000', '$0.00000000'])
    wrapper.unmount()
  })

  it('vertically centers the cost details icon within the cost cell', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [baseImageRow],
        columns: [{ key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.get('[data-testid="usage-cost-cell"]').classes()).toContain('items-center')
    expect(wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').classes()).toContain('self-center')
    expect(wrapper.get('[data-testid="usage-cost-tooltip-trigger"]').classes()).not.toContain('mt-0.5')
  })

  it('keeps sync as primary type and shows free as secondary image execution badge', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            request_id: 'req-admin-image-1',
            request_type: 'sync',
            image_count: 1,
            image_size: '2K',
            billing_mode: 'image',
            upstream_endpoint: '/backend-api/f/conversation',
            input_tokens: 160,
            output_tokens: 1756,
            thinking_tokens: 0,
            cache_read_tokens: 32,
            cache_creation_tokens: 0,
            cache_creation_5m_tokens: 0,
            cache_creation_1h_tokens: 0,
            cache_ttl_overridden: false,
            image_output_tokens: 1756,
            actual_cost: 0.02,
            total_cost: 0.02,
            rate_multiplier: 1,
          },
        ],
        columns: [{ key: 'stream', label: 'Type' }, { key: 'tokens', label: 'Tokens' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const primaryBadge = wrapper.get('[data-testid="usage-type-badge-primary"]')
    const secondaryBadge = wrapper.get('[data-testid="usage-type-badge-secondary"]')
    expect(primaryBadge.text()).toBe('Sync')
    expect(secondaryBadge.text()).toBe('Free')
    expect(secondaryBadge.classes().join(' ')).toContain('green')

    const text = wrapper.text()
    expect(text).toContain('1张')
    expect(text).toContain('(2K)')
    expect(text).not.toContain('Backend')
    expect(text).toContain('160')
    expect(text).toContain('1,756')
    expect(text).toContain('32')
    expect(text).not.toContain('Cache Read')

    const cacheLine = wrapper.get('[data-testid="usage-token-cache-line"]')
    expect(cacheLine.text()).toContain('32')
    expect(cacheLine.get('[data-testid="usage-image-output-tokens"]').text()).toContain('1,756')
  })

  it('renders thinking and image output tokens in the same cache row exactly once', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            ...baseImageRow,
            request_id: 'req-admin-image-thinking',
            input_tokens: 160,
            output_tokens: 1756,
            thinking_tokens: 15,
            cache_read_tokens: 32,
            cache_creation_tokens: 8,
            image_output_tokens: 1756,
          },
        ],
        columns: [{ key: 'tokens', label: 'Tokens' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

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

  it('renders input image and aggregated document, audio, and video counts with output image details', async () => {
    const nonImageInputCounts = { documents: 1, audio: 1, video: 1 }
    const fileInputCount = Object.values(nonImageInputCounts).reduce((total, count) => total + count, 0)

    const wrapper = mount(UsageTable, {
      props: {
        columns: [{ key: 'tokens', label: 'Tokens' }],
        data: [{
          ...baseImageRow,
          input_tokens: 160,
          output_tokens: 1756,
          image_output_tokens: 1756,
          image_count: 2,
          image_input_count: 10,
          file_input_count: fileInputCount,
        }],
        loading: false,
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const mediaCounts = wrapper.findAll('[data-testid$="-count"]')
    expect(mediaCounts.map((node) => node.attributes('data-testid'))).toEqual([
      'usage-input-file-count',
      'usage-input-image-count',
      'usage-output-image-count',
    ])
    expect(wrapper.get('[data-testid="usage-input-file-count"]').text()).toBe('3个')
    expect(wrapper.get('[data-testid="usage-input-file-count"] svg').exists()).toBe(true)
    expect(wrapper.get('[data-testid="usage-input-image-count"]').text()).toBe('10张')
    expect(wrapper.get('[data-testid="usage-output-image-count"]').text()).toContain('2张')
    expect(wrapper.get('[data-testid="usage-output-image-count"]').text()).toContain('(2K)')

    await wrapper.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Input File Count3')
    expect(text).toContain('Input Image Count10')
    expect(text).toContain('Output Image Count2')
    expect(text).toContain('Output Image Tokens')
    expect(text).not.toContain('usage.imageOutputTokens')
  })


  it('flips cost tooltip inside the mobile viewport when the info icon is near the right edge', async () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 320 })
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('fixed')) return { left: 0, top: 0, right: 260, bottom: 200, width: 260, height: 200 } as DOMRect
      return { left: 300, top: 20, right: 316, bottom: 36, width: 16, height: 16 } as DOMRect
    })

    const row = {
      request_id: 'req-admin-mobile-tooltip',
      image_count: 0,
      image_size: null,
      billing_mode: 'token',
      upstream_endpoint: '/v1/responses',
      input_tokens: 100,
      output_tokens: 200,
      thinking_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      cache_creation_5m_tokens: 0,
      cache_creation_1h_tokens: 0,
      cache_ttl_overridden: false,
      image_output_tokens: 0,
      input_cost: 0.01,
      output_cost: 0.01,
      cache_creation_cost: 0,
      cache_read_cost: 0,
      actual_cost: 0.02,
      total_cost: 0.02,
      rate_multiplier: 1,
      account_rate_multiplier: 1,
      upstream_usage_quantity: 0.021287865,
      upstream_usage_unit: 'kiro_credit',
      upstream_usage_usd_per_unit: 0.04,
      upstream_usage_source: 'metering_event',
    }

    const wrapper = mount(UsageTable, {
      props: {
        data: [row],
        columns: [{ key: 'cost', label: 'Cost' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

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

    const setupState = (wrapper.vm as any).$?.setupState
    setupState.showTooltip({ currentTarget: target } as MouseEvent, row)
    await nextTick()
    await nextTick()

    const tooltip = wrapper.get('.fixed')
    const style = tooltip.attributes('style') ?? ''
    const left = Number(style.match(/left:\s*([\d.]+)px/)?.[1])
    const top = Number(style.match(/top:\s*([\d.]+)px/)?.[1])
    expect(left).toBe(300 - 8 - 260)
    expect(left + 260).toBeLessThanOrEqual(320 - 8)
    expect(top).toBe(8)
    expect(top + 200).toBeLessThanOrEqual(window.innerHeight - 8)
    expect(tooltip.classes()).not.toContain('-translate-x-full')

    const text = wrapper.text()
    expect(text).toContain('Upstream usage')
    expect(text).toContain('Quantity0.021288')
    expect(text).toContain('Rate$0.04/Credits')
    expect(text).toContain('SourceKiro')

    for (const [rate, expected] of [[1, '$1.00/Credits'], [1.5, '$1.5/Credits'], [0.125, '$0.125/Credits']] as const) {
      await wrapper.setProps({ data: [{ ...row, upstream_usage_usd_per_unit: rate }] })
      setupState.showTooltip({ currentTarget: target } as MouseEvent, { ...row, upstream_usage_usd_per_unit: rate })
      await nextTick()
      expect(wrapper.text()).toContain(`Rate${expected}`)
    }
  })

  it('renders model mapping chain from admin usage rows', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            request_id: 'req-admin-image-responses-text-1',
            model: 'gpt-image-2',
            model_mapping_chain: 'gpt-image-2→gpt-5.4-mini',
            image_count: 0,
            billing_mode: 'token',
            input_tokens: 12,
            output_tokens: 34,
            thinking_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            cache_creation_5m_tokens: 0,
            cache_creation_1h_tokens: 0,
            image_output_tokens: 0,
            actual_cost: 0.001,
            total_cost: 0.001,
            rate_multiplier: 1,
          },
        ],
        columns: [{ key: 'model', label: 'Model' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const text = wrapper.text()
    expect(text).toContain('gpt-image-2')
    expect(text).toContain('gpt-5.4-mini')
  })

  it('renders group with platform badge styling', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            request_id: 'req-admin-group-1',
            group: {
              id: 7,
              name: 'OpenAI Pro',
              platform: 'openai',
              subscription_type: 'standard',
              rate_multiplier: 1,
            },
            image_count: 0,
            billing_mode: 'token',
            input_tokens: 0,
            output_tokens: 0,
            thinking_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            cache_creation_5m_tokens: 0,
            cache_creation_1h_tokens: 0,
            cache_ttl_overridden: false,
            image_output_tokens: 0,
            actual_cost: 0,
            total_cost: 0,
            rate_multiplier: 1,
          },
        ],
        columns: [{ key: 'group', label: 'Group' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
          GroupBadge: GroupBadgeStub,
        },
      },
    })

    const badge = wrapper.get('[data-testid="group-badge"]')
    expect(badge.text()).toContain('OpenAI Pro')
    expect(badge.attributes('data-platform')).toBe('openai')
    expect(badge.classes()).toEqual(expect.arrayContaining(['bg-emerald-100', 'text-emerald-700']))
    expect(badge.classes()).not.toEqual(expect.arrayContaining(['bg-indigo-100', 'text-indigo-800']))
    expect(badge.find('[data-testid="platform-icon"]').exists()).toBe(true)
  })

  it.each([
    ['shows', 'gpt-5.5-2026-01-01', true],
    ['hides', null, false],
  ])('%s the actual response model for user rows', (_label, responseModel, visible) => {
    const row = {
      request_id: 'req-user-model-1',
      model: 'gpt-5.5',
      response_model: responseModel,
      actual_cost: 0,
      total_cost: 0,
      rate_multiplier: 1,
      input_cost: 0,
      output_cost: 0,
      cache_creation_cost: 0,
      cache_read_cost: 0,
      input_tokens: 0,
      output_tokens: 0,
    }

    const wrapper = mount(UsageTable, {
      props: {
        data: [row],
        loading: false,
        columns: [],
        showAccountBilling: false,
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const text = wrapper.text()
    expect(text).toContain('gpt-5.5')
    expect(text.includes('↳gpt-5.5-2026-01-01') || text.includes('↳ gpt-5.5-2026-01-01')).toBe(visible)
  })

  it('shows requested and forwarded reasoning effort separately when they differ', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          request_id: 'req-admin-effort-1',
          model: 'gpt-5.4',
          reasoning_effort: 'max',
          upstream_reasoning_effort: 'xhigh',
        }],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const text = wrapper.text()
    expect(text).toContain('Max')
    expect(text).toContain('XHigh')
    expect(text).toContain('↳')
  })

  it('shows a single reasoning effort when requested matches forwarded', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          request_id: 'req-admin-effort-2',
          model: 'gpt-5.6-sol',
          reasoning_effort: 'max',
        }],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const text = wrapper.text()
    expect(text).toContain('Max')
    expect(text).not.toContain('↳')
  })

  it('hides mapped reasoning effort for user rows that only have the requested value', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          request_id: 'req-user-effort-1',
          model: 'gpt-5.4',
          reasoning_effort: 'max',
        }],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).toContain('Max')
    expect(wrapper.text()).not.toContain('XHigh')
    expect(wrapper.text()).not.toContain('↳')
  })

  it.each([
    {
      name: 'possible version variant',
      responseModel: 'gpt-5.5-2026-08-01',
      expectedBadge: 'Possible version variant',
    },
    {
      name: 'different upstream model',
      responseModel: 'gpt-5.4',
      expectedBadge: 'Different model',
    },
  ])('shows a compact upstream response audit marker for $name', ({ responseModel, expectedBadge }) => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          request_id: `req-${responseModel}`,
          model: 'gpt-5.6-sol',
          upstream_model: 'gpt-5.5',
          model_mapping_chain: 'gpt-5.6-sol→gpt-5.5',
          upstream_response_model: responseModel,
          upstream_model_mismatch: true,
        }],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    const text = wrapper.text()
    expect(text).toContain('gpt-5.6-sol')
    expect(text).toContain('gpt-5.5')
    expect(text).toContain(responseModel)
    expect(text).toContain(expectedBadge)
  })

  it.each([
    { model_mapping_chain: undefined, upstream_model: undefined },
    { model_mapping_chain: undefined, upstream_model: 'gpt-5.4-mini' },
    { model_mapping_chain: 'requested→gpt-5.4-mini→gpt-5.4-mini', upstream_model: 'gpt-5.4-mini' },
  ])('keeps the audit badge next to the first model independently of response length: %j', (mapping) => {
    const model = mapping.upstream_model ? 'requested' : 'gpt-5.4-mini'
    const wrapper = mount(UsageTable, {
      props: {
        data: [{
          request_id: 'req-model-badge-layout',
          model,
          ...mapping,
          upstream_response_model: 'gpt-5.4-mini-2026-03-17',
          upstream_model_mismatch: true,
        }],
        loading: false,
        columns: [{ key: 'model', label: 'Model' }],
      },
      global: {
        stubs: { DataTable: DataTableStub, EmptyState: true, Icon: true, Teleport: true },
      },
    })

    const badge = wrapper.findAll('span').find(span => span.text() === 'Possible version variant')!
    const firstLine = badge.element.parentElement!
    expect(firstLine.classList.contains('flex')).toBe(true)
    expect(firstLine.classList.contains('gap-1')).toBe(true)
    expect(firstLine.children[0].textContent?.trim()).toBe(model)
    expect(firstLine.children[1]).toBe(badge.element)
    expect(badge.classes()).not.toContain('absolute')
    const cell = firstLine.parentElement!
    expect(cell.classList.contains('pr-20')).toBe(false)
    expect(cell.lastElementChild?.textContent).toContain('↳ Upstream response:gpt-5.4-mini-2026-03-17')
    expect(cell.lastElementChild?.classList.contains('text-amber-600')).toBe(true)
    expect(firstLine.textContent).not.toContain('Upstream response')
    wrapper.unmount()
  })

  it('renders multi-group routing chain with group badges and fallback ids', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            request_id: 'req-admin-routing-1',
            group: {
              id: 7,
              name: 'OpenAI Pro',
              platform: 'openai',
              subscription_type: 'standard',
              rate_multiplier: 1,
            },
            current_group: {
              id: 9,
              name: 'Claude Backup',
              platform: 'anthropic',
              subscription_type: 'standard',
              rate_multiplier: 1,
            },
            group_id: 7,
            group_ids: [7, 9, 42],
            multi_group_routing_enabled: true,
            current_group_unavailable_reason: 'rate limited',
            image_count: 0,
            billing_mode: 'token',
            input_tokens: 0,
            output_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            cache_creation_5m_tokens: 0,
            cache_creation_1h_tokens: 0,
            cache_ttl_overridden: false,
            image_output_tokens: 0,
            actual_cost: 0,
            total_cost: 0,
            rate_multiplier: 1,
          },
        ],
        columns: [{ key: 'routing', label: 'Route' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
          GroupBadge: GroupBadgeStub,
        },
      },
    })

    const routeBadges = wrapper.findAll('[data-testid="usage-group-route-badge"]')
    expect(routeBadges).toHaveLength(3)
    expect(wrapper.text()).toContain('OpenAI Pro')
    expect(wrapper.text()).toContain('Claude Backup')
    expect(wrapper.text()).toContain('#42')
    expect(wrapper.text()).toContain('Multi-group routing enabled')
    expect(wrapper.text()).toContain('rate limited')
  })

  it('does not show route text for non-image rows', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            request_id: 'req-admin-text-1',
            image_count: 0,
            image_size: null,
            billing_mode: 'token',
            upstream_endpoint: '/v1/responses',
            input_tokens: 12,
            output_tokens: 34,
            thinking_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            cache_creation_5m_tokens: 0,
            cache_creation_1h_tokens: 0,
            cache_ttl_overridden: false,
            image_output_tokens: 0,
            actual_cost: 0,
            total_cost: 0,
            rate_multiplier: 1,
          },
        ],
        columns: [{ key: 'tokens', label: 'Tokens' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).not.toContain('Responses')
    expect(wrapper.text()).not.toContain('Backend')
    expect(wrapper.text()).not.toContain('API')
    expect(wrapper.text()).toContain('12')
    expect(wrapper.text()).toContain('34')
  })

  it.each([
    {
      name: 'defaulted row',
      row: {
        ...baseImageRow,
        request_id: 'req-admin-default-image',
        image_size: '2K',
        image_input_size: 'auto',
        image_output_size: null,
        image_size_source: 'default',
      },
      expected: ['2K', 'Default billing tier', 'auto', 'unknown'],
    },
    {
      name: 'output-sourced row',
      row: {
        ...baseImageRow,
        request_id: 'req-admin-output-image',
        image_size: '4K',
        image_input_size: '1024x1024',
        image_output_size: '3840x2160',
        image_size_source: 'output',
        image_size_breakdown: { '4K': 1 },
      },
      expected: ['4K', 'Upstream output', '1024x1024', '3840x2160', '4K x 1'],
    },
    {
      name: 'input-sourced row',
      row: {
        ...baseImageRow,
        request_id: 'req-admin-input-image',
        image_size: '1K',
        image_input_size: '1024x1024',
        image_output_size: null,
        image_size_source: 'input',
      },
      expected: ['1K', 'Request input', '1024x1024', 'unknown'],
    },
    {
      name: 'legacy unstandardized row',
      row: {
        ...baseImageRow,
        request_id: 'req-admin-legacy-unstandardized-image',
        image_size: '512x512',
        image_input_size: null,
        image_output_size: null,
        image_size_source: null,
      },
      expected: ['legacy unstandardized: 512x512', 'Legacy record', 'unknown'],
    },
  ])('shows image usage metadata for $name', async ({ row, expected }) => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [row],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.find('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Image count')
    expect(text).toContain('Billing size')
    expect(text).toContain('Size source')
    expect(text).toContain('Input size')
    expect(text).toContain('Output size')
    expect(text).toContain('Per-image price')
    expect(text).toContain('Image total price')
    for (const value of expected) {
      expect(text).toContain(value)
    }
  })

  it('displays historical image rows with missing billing_mode as image usage without a 2K fallback', async () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          {
            ...baseImageRow,
            request_id: 'req-admin-legacy-missing-image',
            billing_mode: null,
            image_size: null,
            image_input_size: null,
            image_output_size: null,
            image_size_source: null,
            image_size_breakdown: null,
          },
        ],
        loading: false,
        columns: [],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.find('[data-testid="usage-cost-tooltip-trigger"]').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Image')
    expect(text).toContain('Image count')
    expect(text).toContain('Per-image price')
    expect(text).toContain('not recorded')
    expect(text).not.toContain('(2K)')
  })
})

describe('admin UsageTable request ID column', () => {
  beforeEach(() => {
    appStoreMocks.showSuccess.mockReset()
    appStoreMocks.showError.mockReset()
  })

  it('renders and copies the request ID', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })

    const wrapper = mount(UsageTable, {
      props: {
        data: [{ ...baseImageRow, request_id: 'req-admin-visible-id' }],
        loading: false,
        columns: [{ key: 'request_id', label: 'Request ID' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStub,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).toContain('req-admin-visible-id')
    await wrapper.get('button[title="Copy to clipboard"]').trigger('click')

    expect(writeText).toHaveBeenCalledWith('req-admin-visible-id')
    expect(appStoreMocks.showSuccess).toHaveBeenCalledWith('Request ID copied')
  })
})

describe('admin UsageTable IP geolocation batch toolbar', () => {
  const DataTableStubWithIp = {
    props: ['data'],
    template: `
      <div>
        <div v-for="row in data" :key="row.request_id">
          <slot name="cell-ip_address" :row="row" />
        </div>
      </div>
    `,
  }

  beforeEach(() => {
    ipGeoMocks.getEntry.mockReset()
    ipGeoMocks.fetchOne.mockReset()
    ipGeoMocks.fetchBatch.mockReset()
    ipGeoMocks.getEntry.mockReturnValue({ status: 'idle' })
  })

  it('does not render the batch toolbar when the ip_address column is not visible', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [{ request_id: 'r1', ip_address: '8.8.8.8' }],
        loading: false,
        columns: [],
      },
      global: { stubs: { DataTable: DataTableStubWithIp, EmptyState: true, Teleport: true } },
    })
    expect(wrapper.text()).not.toContain('usage.ipGeo.batchFetch')
  })

  it('renders the batch toolbar with a pending count when the ip_address column is visible', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          { request_id: 'r1', ip_address: '8.8.8.8' },
          { request_id: 'r2', ip_address: '8.8.8.8' },
          { request_id: 'r3', ip_address: '1.1.1.1' },
        ],
        loading: false,
        columns: [{ key: 'ip_address', label: 'IP' }],
      },
      global: { stubs: { DataTable: DataTableStubWithIp, EmptyState: true, Teleport: true } },
    })
    expect(wrapper.text()).toContain('usage.ipGeo.pending')
    const button = wrapper.find('button')
    expect(button.exists()).toBe(true)
    expect((button.element as HTMLButtonElement).disabled).toBe(false)
  })

  it('fetches deduplicated IPs from the current page when the batch button is clicked', async () => {
    ipGeoMocks.fetchBatch.mockResolvedValue(true)
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          { request_id: 'r1', ip_address: '8.8.8.8' },
          { request_id: 'r2', ip_address: '8.8.8.8' },
          { request_id: 'r3', ip_address: '1.1.1.1' },
        ],
        loading: false,
        columns: [{ key: 'ip_address', label: 'IP' }],
      },
      global: { stubs: { DataTable: DataTableStubWithIp, EmptyState: true, Teleport: true } },
    })
    await wrapper.find('button').trigger('click')
    expect(ipGeoMocks.fetchBatch).toHaveBeenCalledWith(['8.8.8.8', '1.1.1.1'])
    expect(wrapper.emitted('ipGeoBatchFailed')).toBeUndefined()
  })

  it('emits ipGeoBatchFailed when the batch request reports a network-level failure', async () => {
    ipGeoMocks.fetchBatch.mockResolvedValue(false)
    const wrapper = mount(UsageTable, {
      props: {
        data: [{ request_id: 'r1', ip_address: '8.8.8.8' }],
        loading: false,
        columns: [{ key: 'ip_address', label: 'IP' }],
      },
      global: { stubs: { DataTable: DataTableStubWithIp, EmptyState: true, Teleport: true } },
    })
    await wrapper.find('button').trigger('click')
    expect(wrapper.emitted('ipGeoBatchFailed')).toHaveLength(1)
  })

  it('renders IpGeoCell content for ip_address cells', () => {
    ipGeoMocks.getEntry.mockReturnValue({ status: 'success', label: 'CN · Guangdong · Shenzhen', detail: {} })
    const wrapper = mount(UsageTable, {
      props: {
        data: [{ request_id: 'r1', ip_address: '121.35.47.43' }],
        loading: false,
        columns: [{ key: 'ip_address', label: 'IP' }],
      },
      global: { stubs: { DataTable: DataTableStubWithIp, EmptyState: true, Teleport: true } },
    })
    expect(wrapper.text()).toContain('121.35.47.43')
    expect(wrapper.text()).toContain('CN · Guangdong · Shenzhen')
  })
})

// A DataTable stub that also renders cell-user, so the deleted badge can be asserted.
const DataTableStubWithUser = {
  props: ['data'],
  template: `
    <div>
      <div v-for="row in data" :key="row.request_id">
        <slot name="cell-user" :row="row" />
        <slot name="cell-model" :row="row" :value="row.model" />
        <slot name="cell-reasoning_effort" :row="row" :value="row.reasoning_effort" />
        <slot name="cell-billing_mode" :row="row" />
        <slot name="cell-tokens" :row="row" />
        <slot name="cell-cost" :row="row" />
      </div>
    </div>
  `,
}

describe('admin UsageTable deleted-user badge', () => {
  it('renders deleted badge for a soft-deleted user row', () => {
    const row = {
      request_id: 'req-deleted-user-1',
      model: 'claude-3',
      user_id: 2,
      user: { id: 2, email: 'd@test.com', deleted_at: '2026-05-28T00:00:00Z' },
      actual_cost: 0,
      total_cost: 0,
      input_cost: 0,
      output_cost: 0,
      rate_multiplier: 1,
      input_tokens: 1,
      output_tokens: 1,
    }

    const wrapper = mount(UsageTable, {
      props: {
        data: [row],
        loading: false,
        columns: [{ key: 'user', label: 'User' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStubWithUser,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).toContain('Deleted')
    expect(wrapper.text()).toContain('d@test.com')
  })

  it('does NOT render deleted badge for an active user row', () => {
    const row = {
      request_id: 'req-active-user-1',
      model: 'claude-3',
      user_id: 3,
      user: { id: 3, email: 'active@test.com', deleted_at: null },
      actual_cost: 0,
      total_cost: 0,
      input_cost: 0,
      output_cost: 0,
      rate_multiplier: 1,
      input_tokens: 1,
      output_tokens: 1,
    }

    const wrapper = mount(UsageTable, {
      props: {
        data: [row],
        loading: false,
        columns: [{ key: 'user', label: 'User' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStubWithUser,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).not.toContain('Deleted')
    expect(wrapper.text()).toContain('active@test.com')
  })
})

describe('admin UsageTable username column', () => {
  const DataTableStubWithUsername = {
    props: ['data'],
    template: `
      <div>
        <div v-for="row in data" :key="row.request_id" :data-request-id="row.request_id">
          <slot name="cell-username" :row="row" />
        </div>
      </div>
    `,
  }

  it('renders trimmed username when present and falls back to "-" when empty or missing', () => {
    const wrapper = mount(UsageTable, {
      props: {
        data: [
          { ...baseImageRow, request_id: 'req-with-username', user_id: 1, user: { id: 1, email: 'alice@test.com', username: '  Alice  ' } },
          { ...baseImageRow, request_id: 'req-empty-username', user_id: 2, user: { id: 2, email: 'bob@test.com', username: '   ' } },
          { ...baseImageRow, request_id: 'req-no-user', user_id: 3 },
        ],
        loading: false,
        columns: [{ key: 'username', label: 'Username' }],
      },
      global: {
        stubs: {
          DataTable: DataTableStubWithUsername,
          EmptyState: true,
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.get('[data-request-id="req-with-username"]').text()).toBe('Alice')
    expect(wrapper.get('[data-request-id="req-empty-username"]').text()).toBe('-')
    expect(wrapper.get('[data-request-id="req-no-user"]').text()).toBe('-')
  })
})
