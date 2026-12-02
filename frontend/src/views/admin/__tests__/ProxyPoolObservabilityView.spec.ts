import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'

import ProxyPoolObservabilityView from '../ProxyPoolObservabilityView.vue'
import enAdminResources from '@/i18n/locales/en/admin/resources'
import zhAdminResources from '@/i18n/locales/zh/admin/resources'

const {
  getPoolObservability,
  listPoolObservabilityMembers,
  getPoolObservabilityMemberGeos,
  getPoolObservabilityLogs,
  getPoolObservabilityMemberDetail,
  testPoolObservabilityMember,
  checkPoolObservabilityMemberQuality,
  deletePoolObservabilityMember,
  showSuccess,
  showError,
  copyToClipboard,
  setMemberSortState,
  routerPush,
  routeState,
} = vi.hoisted(() => ({
  getPoolObservability: vi.fn(),
  listPoolObservabilityMembers: vi.fn(),
  getPoolObservabilityMemberGeos: vi.fn(),
  getPoolObservabilityLogs: vi.fn(),
  getPoolObservabilityMemberDetail: vi.fn(),
  testPoolObservabilityMember: vi.fn(),
  checkPoolObservabilityMemberQuality: vi.fn(),
  deletePoolObservabilityMember: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  copyToClipboard: vi.fn(),
  setMemberSortState: vi.fn(),
  routerPush: vi.fn(),
  routeState: { current: null as { params: { id: string } } | null },
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    proxies: {
      getPoolObservability,
      listPoolObservabilityMembers,
      getPoolObservabilityMemberGeos,
      getPoolObservabilityLogs,
      getPoolObservabilityMemberDetail,
      testPoolObservabilityMember,
      checkPoolObservabilityMemberQuality,
      deletePoolObservabilityMember,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'common.details') return '详情'
        if (key === 'common.delete') return '删除'
        if (key === 'common.copy') return '复制'
        if (key === 'admin.proxies.testConnection') return '测试连接'
        if (key === 'admin.proxies.qualityCheck') return '质量检测'
        if (key === 'admin.proxies.latencyFailed') return '连接失败'
        if (key === 'admin.proxies.poolObservability.members.enabled') return '启用'
        if (key === 'admin.proxies.poolObservability.members.disabled') return '禁用'
        if (key === 'admin.proxies.poolObservability.status.enabled') return '有效'
        if (key === 'admin.proxies.poolObservability.status.unreachable') return '不可达'
        if (key === 'admin.proxies.poolObservability.status.rate_limited') return '限流'
        if (key === 'admin.proxies.poolObservability.status.disabled') return '禁用'
        if (key === 'admin.proxies.poolObservability.members.configurationLine') {
          return `成员配置：${params?.enabled} · ${params?.status}`
        }
        if (key.startsWith('admin.proxies.poolObservability.members.reasons.')) {
          return `reason:${key.split('.').at(-1)}`
        }
        if (key === 'admin.proxies.qualityInline') return `质量 ${params?.grade}/${params?.score}`
        return key
      },
    }),
  }
})

vi.mock('vue-router', () => ({
  useRoute: () => routeState.current,
  useRouter: () => ({
    push: routerPush,
    back: vi.fn(),
  }),
}))

vi.mock('@/utils/format', () => ({
  formatDateTime: (value: string) => value,
}))

const snapshot = {
  generated_at: '2026-06-30T12:00:00Z',
  pool: {
    pool_id: 4,
    pool_name: 'Primary pool',
    strategy: 'sticky_account',
    engine: 'native',
  },
  summary: {
    member_count: 7,
    available_count: 5,
    limited_count: 1,
    in_use_count: 2,
    disabled_count: 1,
    inactive_count: 0,
    unreachable_count: 4,
    recent_switch_count: 3,
  },
  warm_pool: {
    enabled: true,
    ready_count: 2,
    probing_count: 1,
    probe_failure_count: 3,
    quarantined_count: 1,
    candidate_size: 8,
    refill_below: 3,
    entry_ttl_seconds: 300,
    probe_interval_seconds: 40,
    probe_timeout_seconds: 5,
    probe_concurrency: 2,
    last_refill_at: '2026-06-30T11:59:00Z',
  },
  recent_logs: [],
}

const member = {
  member_id: 10,
  proxy_id: 4,
  name: 'secret member',
  raw_url: 'http://user:pass@example.test:8080',
  normalized_url: 'http://user:pass@example.test:8080',
  member_status: 'active',
  enabled: true,
  failure_count: 2,
  consecutive_failures: 1,
  status: 'enabled',
  display_status: 'enabled',
  display_status_reason: 'healthy',
  in_use: 1,
  total_selections: 9,
  disabled_until: null,
  last_status_code: 429,
  last_target_url: 'https://api.example.test/v1/messages',
  last_retry_after_raw: '10',
  last_retry_after_seconds: 10,
  country: '美国',
  city: '洛杉矶',
  country_code: 'US',
  exit_ip: '1.2.3.4',
  latency_ms: 123,
}

const logsPageWithNetworkSwitch = {
  items: [
    {
      seq: 7,
      created_at: '2026-06-30T00:18:00Z',
      pool_id: 4,
      event_type: 'network_switch',
      member_id: 101,
      account_id: 42,
      from_member_id: 101,
      to_member_id: 102,
      status_code: 503,
      error: 'connect timeout',
      latency_ms: 1200,
      target_host: 'api.openai.com',
      retry_after_raw: '10',
      retry_after_seconds: 10,
      disabled_until: '2026-06-30T00:28:00Z',
      response_headers: { 'retry-after': '10' },
    },
  ],
  capacity: 100,
  limit: 100,
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

const mountedWrappers: Array<{ unmount: () => void }> = []

function mountView() {
  const wrapper = mount(ProxyPoolObservabilityView, {
    global: {
      stubs: {
        AppLayout: { template: '<main><slot /></main>' },
        AutoRefreshButton: { template: '<button type="button" data-testid="auto-refresh-button">auto</button>' },
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<section v-if="show" role="dialog"><h2>{{ title }}</h2><slot /><slot name="footer" /></section>',
        },
        ConfirmDialog: {
          props: ['show', 'title', 'message', 'loading', 'loadingText', 'disabled'],
          emits: ['confirm', 'cancel'],
          template: '<section v-if="show" data-testid="member-delete-dialog"><h2>{{ title }}</h2><p>{{ message }}</p><button data-testid="member-delete-confirm" :disabled="loading || disabled" :aria-busy="loading" @click="$emit(\'confirm\')">{{ loading ? loadingText : \'confirm\' }}</button><button data-testid="member-delete-cancel" :disabled="loading || disabled" @click="$emit(\'cancel\')">cancel</button></section>',
        },
        HelpTooltip: {
          props: ['content', 'trigger', 'widthClass', 'triggerClass'],
          template: '<span data-testid="member-error-tooltip" :data-content="content" :data-trigger="trigger" :data-width-class="widthClass" :data-trigger-class="triggerClass"><span data-testid="member-error-trigger"><slot name="trigger" /></span><span data-testid="member-error-content"><slot>{{ content }}</slot></span></span>',
        },
        Icon: {
          props: ['name'],
          template: '<i :data-icon="name"></i>',
        },
        DataTable: {
          props: ['columns', 'data', 'defaultSorts', 'serverSideSort', 'clearableSort'],
          emits: ['sort', 'sort-state-change'],
          setup(_props: Record<string, unknown>, { expose }: { expose: (value: Record<string, unknown>) => void }) {
            expose({ setSortState: setMemberSortState })
          },
          template: `
            <div data-testid="pool-members-data-table">
              <div class="table-header" data-testid="pool-members-table-header">
                <button data-testid="sort-last-selected-at" @click="$emit('sort', 'last_selected_at', 'desc')">sort</button>
                <button data-testid="sort-default-empty" @click="$emit('sort-state-change', [])">default</button>
                <button data-testid="sort-illegal-field" @click="$emit('sort', 'raw_url', 'asc')">illegal</button>
              </div>
              <div data-testid="pool-members-column-keys">
                <span v-for="column in columns" :key="column.key" data-testid="pool-members-column">{{ column.key }}:{{ column.label }}</span>
              </div>
              <div v-for="row in data" :key="row.member_id" data-testid="pool-member-row">
                <slot name="cell-member_id" :row="row" :value="row.member_id" />
                <slot name="cell-location" :row="row" :value="row.country" />
                <slot name="cell-latency_ms" :row="row" :value="row.latency_ms" />
                <slot name="cell-display_status" :row="row" :value="row.display_status" />
                <slot name="cell-current_state" :row="row" :value="row.current_state_label" />
                <slot name="cell-last_selected_at" :row="row" :value="row.last_selected_at" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        },
        InfoItem: {
          props: ['label', 'value', 'variant'],
          template: '<div :data-variant="variant" data-testid="proxy-pool-detail-info-item"><span>{{ label }}</span><code>{{ value }}</code></div>',
        },
        Pagination: {
          emits: ['update:page', 'update:pageSize'],
          template: `
            <nav data-testid="pool-members-pagination">
              <button type="button" data-testid="pool-members-page-2" @click="$emit('update:page', 2)">page 2</button>
              <button type="button" data-testid="pool-members-page-size-50" @click="$emit('update:pageSize', 50)">size 50</button>
            </nav>
          `,
        },
        Select: {
          props: ['options', 'modelValue'],
          emits: ['update:modelValue', 'change'],
          template: '<select data-testid="pool-members-status-filter" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value); $emit(\'change\', $event.target.value, null)"><option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option></select>',
        },
      },
    },
  })
  mountedWrappers.push(wrapper)
  return wrapper
}

describe('ProxyPoolObservabilityView', () => {
  beforeEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
    routeState.current = reactive({ params: { id: '4' } })
    getPoolObservability.mockResolvedValue(snapshot)
    listPoolObservabilityMembers.mockResolvedValue({ data: [], total: 0, page: 1, page_size: 20 })
    getPoolObservabilityMemberGeos.mockResolvedValue([])
    getPoolObservabilityLogs.mockResolvedValue({ items: [], capacity: 100, limit: 100 })
    getPoolObservabilityMemberDetail.mockResolvedValue({ member, logs: { items: [], capacity: 100, limit: 100 } })
    testPoolObservabilityMember.mockResolvedValue({ success: true, message: 'ok', latency_ms: 88 })
    checkPoolObservabilityMemberQuality.mockResolvedValue({
      proxy_id: 4,
      score: 95,
      grade: 'A',
      summary: 'healthy',
      exit_ip: '5.6.7.8',
      country: '美国',
      country_code: 'US',
      base_latency_ms: 66,
      passed_count: 2,
      warn_count: 0,
      failed_count: 0,
      challenge_count: 0,
      checked_at: 1782820800,
      items: [{ target: 'base_connectivity', status: 'pass', http_status: 200, latency_ms: 66, message: 'ok' }],
    })
    deletePoolObservabilityMember.mockResolvedValue({ message: 'deleted' })
  })

  afterEach(() => {
    while (mountedWrappers.length) mountedWrappers.pop()?.unmount()
    document.body.innerHTML = ''
    document.body.className = ''
    vi.useRealTimers()
  })

  it('loads snapshot by route id and renders the compact overview without duplicating the page header title', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(getPoolObservability).toHaveBeenCalledWith(4, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(wrapper.findAll('[data-testid="pool-summary-card"]')).toHaveLength(7)
    expect(wrapper.text()).toContain('admin.proxies.poolObservability.generatedAt')
    expect(wrapper.text()).toContain('Primary pool')
    expect(wrapper.find('[data-testid="proxy-pool-compact-overview"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="proxy-pool-fixed-shell"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="proxy-pool-table-region"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="proxy-pool-page-title"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-page-description"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-generated-at"]').exists()).toBe(true)
  })

  it('keeps a single compact observability shell with the table region in the main flow', async () => {
    const wrapper = mountView()
    await flushPromises()

    const page = wrapper.get('[data-testid="proxy-pool-observability-page"]')
    const shell = wrapper.get('[data-testid="proxy-pool-fixed-shell"]')
    const overview = wrapper.get('[data-testid="proxy-pool-compact-overview"]')
    const membersPanel = wrapper.get('[data-testid="proxy-pool-members-panel"]')
    const tableRegion = wrapper.get('[data-testid="proxy-pool-table-region"]')

    expect(page.findAll('[data-testid="proxy-pool-fixed-shell"]')).toHaveLength(1)
    expect(shell.find('[data-testid="proxy-pool-compact-overview"]').exists()).toBe(true)
    expect(shell.find('[data-testid="proxy-pool-members-panel"]').exists()).toBe(true)
    expect(membersPanel.find('[data-testid="proxy-pool-table-region"]').exists()).toBe(true)
    expect(tableRegion.find('[data-testid="pool-members-data-table"]').exists()).toBe(true)
    expect(overview.element.compareDocumentPosition(tableRegion.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('allows page-level vertical scrolling while clipping the table region to its rounded border', async () => {
    const wrapper = mountView()
    await flushPromises()

    const pageClasses = wrapper.get('[data-testid="proxy-pool-observability-page"]').classes()
    const shellClasses = wrapper.get('[data-testid="proxy-pool-fixed-shell"]').classes()
    const membersPanelClasses = wrapper.get('[data-testid="proxy-pool-members-panel"]').classes()
    const tableRegionClasses = wrapper.get('[data-testid="proxy-pool-table-region"]').classes()
    const visibleOverflowClassGroups = [pageClasses, shellClasses, membersPanelClasses]

    expect(pageClasses).toEqual(expect.arrayContaining(['h-auto', 'overflow-visible', 'md:min-h-0']))
    expect(pageClasses).not.toContain('min-h-0')
    expect(pageClasses.some(className => className.startsWith('h-[calc('))).toBe(false)
    expect(pageClasses).toEqual(expect.arrayContaining(['md:h-[calc(100vh-4rem-3rem)]', 'lg:h-[calc(100vh-4rem-4rem)]']))

    for (const classes of visibleOverflowClassGroups) {
      expect(classes).toContain('overflow-visible')
      expect(classes).not.toContain('overflow-hidden')
      expect(classes).not.toContain('md:overflow-hidden')
    }

    expect(tableRegionClasses).toContain('overflow-hidden')
    expect(tableRegionClasses).not.toContain('overflow-visible')

    expect(shellClasses).toContain('md:min-h-0')
    expect(shellClasses).not.toContain('min-h-0')

    expect(membersPanelClasses).toContain('md:min-h-0')
    expect(membersPanelClasses).not.toContain('min-h-0')

    expect(tableRegionClasses).toContain('md:min-h-0')
    expect(tableRegionClasses).not.toContain('min-h-0')
  })

  it('renders warm pool stats in the compact overview', async () => {
    const wrapper = mountView()
    await flushPromises()

    const warmPool = wrapper.get('[data-testid="proxy-pool-warm-pool"]')
    expect(warmPool.text()).toContain('admin.proxies.poolObservability.warmPool.title')
    expect(warmPool.text()).toContain('admin.proxies.poolObservability.warmPool.ready')
    expect(warmPool.text()).toContain('2')
    expect(warmPool.text()).toContain('admin.proxies.poolObservability.warmPool.probing')
    expect(warmPool.text()).toContain('admin.proxies.poolObservability.warmPool.quarantined')
    expect(warmPool.text()).toContain('admin.proxies.poolObservability.warmPool.failures')
    expect(warmPool.text()).toContain('8/3')
    expect(warmPool.text()).toContain('5s / 2')
  })

  it('renders unreachable summary from unreachable_count instead of inactive_count', async () => {
    const wrapper = mountView()
    await flushPromises()

    const unreachableCard = wrapper
      .findAll('[data-testid="pool-summary-card"]')
      .find(card => card.text().includes('admin.proxies.poolObservability.summary.unreachable'))

    expect(unreachableCard).toBeTruthy()
    expect(unreachableCard?.text()).toContain('4')
    expect(unreachableCard?.text()).not.toContain('0')
  })

  it('refreshes snapshot, members, and logs when clicking the refresh button', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="pool-observability-refresh"]').trigger('click')
    await flushPromises()

    expect(getPoolObservability).toHaveBeenCalledTimes(2)
    expect(listPoolObservabilityMembers).toHaveBeenCalledTimes(2)
    expect(getPoolObservabilityLogs).toHaveBeenCalledTimes(2)
  })

  it('renders members in a DataTable with required columns', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="pool-members-data-table"]').exists()).toBe(true)
    const columnKeys = wrapper.find('[data-testid="pool-members-column-keys"]').text()
    const keys = wrapper.findAll('[data-testid="pool-members-column"]').map(column => column.text().split(':')[0])
    expect(keys).toEqual(['member_id', 'location', 'latency_ms', 'display_status', 'current_state', 'last_selected_at', 'actions'])
    expect(keys.indexOf('location')).toBeLessThan(keys.indexOf('display_status'))
    expect(keys.indexOf('latency_ms')).toBeLessThan(keys.indexOf('display_status'))
    expect(columnKeys).toContain('member_id')
    expect(columnKeys).toContain('location')
    expect(columnKeys).toContain('latency_ms')
    expect(columnKeys).toContain('display_status')
    expect(columnKeys).toContain('current_state')
    expect(columnKeys).toContain('last_selected_at')
    expect(columnKeys).toContain('actions')
    expect(columnKeys).not.toContain('total_selections')
    expect(columnKeys).not.toContain('failure_count')
    expect(columnKeys).not.toContain('disabled_until')
    expect(columnKeys).not.toContain('last_target')
  })

  it('uses the failed Tag and icon together as a click tooltip trigger with selectable copyable error details', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [{
        ...member,
        latency_ms: null,
        latency_status: 'failed',
        latency_message: 'connect timeout\nupstream refused the connection',
        connectivity_status: 'unreachable',
        last_error: 'connect timeout\nupstream refused the connection',
        quality_checked: 1782820800,
        quality_grade: 'B',
        quality_score: 82,
        quality_status: 'warn',
      }],
      total: 1,
      page: 1,
      page_size: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    const row = wrapper.get('[data-testid="pool-member-row"]')
    const tooltip = row.get('[data-testid="member-error-tooltip"]')
    const trigger = tooltip.get('[data-testid="member-error-trigger"]')
    const content = tooltip.get('[data-testid="member-error-content"]')
    expect(trigger.text()).toContain('连接失败')
    expect(trigger.find('[data-icon="exclamationCircle"]').exists()).toBe(true)
    expect(tooltip.attributes('data-trigger')).toBe('click')
    expect(tooltip.attributes('data-width-class')).toBe('w-80')
    expect(content.text()).toContain('connect timeout\nupstream refused the connection')
    expect(content.get('.select-text').classes()).toContain('whitespace-pre-wrap')

    await content.get('button[aria-label="复制"]').trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith('connect timeout\nupstream refused the connection')
    expect(row.text()).toContain('质量 B/82')
    expect(row.text()).toContain('成员配置：启用 · active')
    expect(row.text()).toContain('reason:healthy')

    const actions = [
      wrapper.get('[data-testid="proxy-pool-member-test-10"]'),
      wrapper.get('[data-testid="proxy-pool-member-quality-10"]'),
      wrapper.get('[data-testid="proxy-pool-member-detail-10"]'),
      wrapper.get('[data-testid="proxy-pool-member-delete-10"]'),
    ]
    expect(actions.map(button => button.text())).toEqual(['测试连接', '质量检测', '详情', '删除'])
    for (const button of actions) {
      expect(button.classes()).toContain('flex-col')
      expect(button.classes()).toContain('items-center')
    }
  })

  it('keeps connectivity latency visible when upstream is rate limited', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [{
        ...member,
        display_status: 'rate_limited',
        display_status_reason: 'rate_limited',
        status_label: '限流(60s)',
        latency_ms: 23,
        latency_status: 'success',
        latency_message: 'Proxy is accessible',
        connectivity_status: 'reachable',
        upstream_status: 'rate_limited',
        upstream_status_code: 429,
        last_error: 'quota exhausted',
      }],
      total: 1,
      page: 1,
      page_size: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    const row = wrapper.get('[data-testid="pool-member-row"]')
    expect(row.text()).toContain('23ms')
    expect(row.text()).toContain('限流(60s)')
    expect(row.text()).not.toContain('连接失败')
    expect(row.find('[data-testid="member-error-tooltip"]').exists()).toBe(false)
  })

  it('shows no latency failure when connectivity observation is missing', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [{
        ...member,
        latency_ms: null,
        latency_status: undefined,
        latency_message: undefined,
        connectivity_status: undefined,
        upstream_status: 'error',
        upstream_status_code: 503,
        last_error: 'upstream status 503',
      }],
      total: 1,
      page: 1,
      page_size: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    const row = wrapper.get('[data-testid="pool-member-row"]')
    expect(row.text()).not.toContain('连接失败')
    expect(row.find('[data-testid="member-error-tooltip"]').exists()).toBe(false)
  })

  it('tests one member with row-level loading and writes the latency result back to that row', async () => {
    const pending = deferred<{ success: boolean; message: string; latency_ms: number; ip_address: string }>()
    listPoolObservabilityMembers.mockResolvedValue({ data: [member], total: 1, page: 1, page_size: 20 })
    testPoolObservabilityMember.mockReturnValueOnce(pending.promise)

    const wrapper = mountView()
    await flushPromises()

    const button = wrapper.get('[data-testid="proxy-pool-member-test-10"]')
    await button.trigger('click')
    expect(testPoolObservabilityMember).toHaveBeenCalledWith(4, 10, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(button.attributes('disabled')).toBeDefined()
    expect(button.find('[data-icon="refresh"]').exists()).toBe(true)

    pending.resolve({ success: true, message: 'ok', latency_ms: 88, ip_address: '5.6.7.8' })
    await flushPromises()

    expect(button.attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[data-testid="pool-member-row"]').text()).toContain('88ms')
    expect(wrapper.get('[data-testid="pool-member-row"]').text()).toContain('5.6.7.8')
    expect(showSuccess).toHaveBeenCalled()
  })

  it('keeps disabled and rate-limited display state after a failed manual connectivity test', async () => {
    for (const initial of [
      { display_status: 'disabled', status_label: '禁用', display_status_reason: 'member_disabled' },
      { display_status: 'rate_limited', status_label: '限流', display_status_reason: 'rate_limited' },
    ]) {
      listPoolObservabilityMembers.mockResolvedValueOnce({ data: [{ ...member, ...initial }], total: 1, page: 1, page_size: 20 })
      testPoolObservabilityMember.mockResolvedValueOnce({ success: false, message: 'dial timeout', latency_ms: 17 })

      const wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-testid="proxy-pool-member-test-10"]').trigger('click')
      await flushPromises()

      const row = wrapper.get('[data-testid="pool-member-row"]')
      expect(row.text()).toContain(initial.status_label)
      expect(row.text()).toContain(`reason:${initial.display_status_reason}`)
      expect(row.text()).toContain('连接失败')
      wrapper.unmount()
    }
  })

  it('keeps disabled and rate-limited display state after a successful manual connectivity test', async () => {
    for (const initial of [
      { display_status: 'disabled', status_label: '禁用', display_status_reason: 'member_disabled' },
      { display_status: 'rate_limited', status_label: '限流', display_status_reason: 'rate_limited' },
    ]) {
      listPoolObservabilityMembers.mockResolvedValueOnce({ data: [{ ...member, ...initial }], total: 1, page: 1, page_size: 20 })
      testPoolObservabilityMember.mockResolvedValueOnce({ success: true, message: 'ok', latency_ms: 88 })

      const wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-testid="proxy-pool-member-test-10"]').trigger('click')
      await flushPromises()

      const row = wrapper.get('[data-testid="pool-member-row"]')
      expect(row.text()).toContain(initial.status_label)
      expect(row.text()).toContain(`reason:${initial.display_status_reason}`)
      expect(row.text()).toContain('88ms')
      wrapper.unmount()
    }
  })

  it('runs member quality check, writes quality fields back, and opens the IP-style report dialog', async () => {
    listPoolObservabilityMembers.mockResolvedValue({ data: [member], total: 1, page: 1, page_size: 20 })

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="proxy-pool-member-quality-10"]').trigger('click')
    await flushPromises()

    expect(checkPoolObservabilityMemberQuality).toHaveBeenCalledWith(4, 10, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(wrapper.get('[data-testid="pool-member-row"]').text()).toContain('66ms')
    expect(wrapper.get('[data-testid="pool-member-row"]').text()).toContain('质量 A/95')
    const report = wrapper.get('[data-testid="proxy-pool-member-quality-report"]')
    expect(report.text()).toContain('healthy')
    expect(report.text()).toContain('95')
    expect(report.text()).toContain('5.6.7.8')
    expect(report.text()).toContain('66ms')
    expect(showSuccess).toHaveBeenCalled()
  })

  it('updates display status from the quality base-connectivity result', async () => {
    listPoolObservabilityMembers.mockResolvedValueOnce({ data: [member], total: 1, page: 1, page_size: 20 })
    checkPoolObservabilityMemberQuality.mockResolvedValueOnce({
      proxy_id: 4,
      score: 20,
      grade: 'F',
      summary: 'base connectivity failed',
      base_latency_ms: 0,
      passed_count: 0,
      warn_count: 0,
      failed_count: 1,
      challenge_count: 0,
      checked_at: 1782820800,
      items: [{ target: 'base_connectivity', status: 'fail', latency_ms: 0, message: 'dial timeout' }],
    })

    const failedWrapper = mountView()
    await flushPromises()
    await failedWrapper.get('[data-testid="proxy-pool-member-quality-10"]').trigger('click')
    await flushPromises()
    const failedRow = failedWrapper.get('[data-testid="pool-member-row"]')
    expect(failedRow.text()).toContain('不可达')
    expect(failedRow.text()).toContain('reason:network_or_probe_failure')
    expect(failedRow.text()).toContain('连接失败')
    failedWrapper.unmount()

    listPoolObservabilityMembers.mockResolvedValueOnce({
      data: [{ ...member, display_status: 'rate_limited', status_label: '限流', display_status_reason: 'rate_limited' }],
      total: 1,
      page: 1,
      page_size: 20,
    })
    checkPoolObservabilityMemberQuality.mockResolvedValueOnce({
      proxy_id: 4,
      score: 95,
      grade: 'A',
      summary: 'healthy',
      base_latency_ms: 66,
      passed_count: 1,
      warn_count: 0,
      failed_count: 0,
      challenge_count: 0,
      checked_at: 1782820800,
      items: [{ target: 'base_connectivity', status: 'pass', latency_ms: 66, message: 'ok' }],
    })

    const passedWrapper = mountView()
    await flushPromises()
    await passedWrapper.get('[data-testid="proxy-pool-member-quality-10"]').trigger('click')
    await flushPromises()
    const passedRow = passedWrapper.get('[data-testid="pool-member-row"]')
    expect(passedRow.text()).toContain('限流')
    expect(passedRow.text()).toContain('reason:rate_limited')
    expect(passedRow.text()).toContain('66ms')
  })

  it('keeps disabled and rate-limited display state after a failed quality base-connectivity check', async () => {
    for (const initial of [
      { display_status: 'disabled', status_label: '禁用', display_status_reason: 'member_disabled' },
      { display_status: 'rate_limited', status_label: '限流', display_status_reason: 'rate_limited' },
    ]) {
      listPoolObservabilityMembers.mockResolvedValueOnce({ data: [{ ...member, ...initial }], total: 1, page: 1, page_size: 20 })
      checkPoolObservabilityMemberQuality.mockResolvedValueOnce({
        proxy_id: 4,
        score: 20,
        grade: 'F',
        summary: 'base connectivity failed',
        base_latency_ms: 0,
        passed_count: 0,
        warn_count: 0,
        failed_count: 1,
        challenge_count: 0,
        checked_at: 1782820800,
        items: [{ target: 'base_connectivity', status: 'fail', latency_ms: 0, message: 'dial timeout' }],
      })

      const wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-testid="proxy-pool-member-quality-10"]').trigger('click')
      await flushPromises()

      const row = wrapper.get('[data-testid="pool-member-row"]')
      expect(row.text()).toContain(initial.status_label)
      expect(row.text()).toContain(`reason:${initial.display_status_reason}`)
      expect(row.text()).toContain('连接失败')
      wrapper.unmount()
    }
  })

  it('confirms member deletion, calls the member API, and refreshes observability data on success', async () => {
    listPoolObservabilityMembers.mockResolvedValue({ data: [member], total: 1, page: 1, page_size: 20 })

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="proxy-pool-member-delete-10"]').trigger('click')
    expect(wrapper.find('[data-testid="member-delete-dialog"]').exists()).toBe(true)

    await wrapper.get('[data-testid="member-delete-confirm"]').trigger('click')
    await flushPromises()

    expect(deletePoolObservabilityMember).toHaveBeenCalledWith(4, 10, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(getPoolObservability).toHaveBeenCalledTimes(2)
    expect(listPoolObservabilityMembers).toHaveBeenCalledTimes(2)
    expect(getPoolObservabilityLogs).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="member-delete-dialog"]').exists()).toBe(false)
    expect(showSuccess).toHaveBeenCalled()
  })

  it('keeps member deletion pending feedback and ignores duplicate confirmation', async () => {
    const pending = deferred<{ message: string }>()
    listPoolObservabilityMembers.mockResolvedValue({ data: [member], total: 1, page: 1, page_size: 20 })
    deletePoolObservabilityMember.mockReturnValueOnce(pending.promise)

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="proxy-pool-member-delete-10"]').trigger('click')

    const confirm = wrapper.get('[data-testid="member-delete-confirm"]')
    await confirm.trigger('click')

    expect(confirm.attributes('disabled')).toBeDefined()
    expect(confirm.attributes('aria-busy')).toBe('true')
    expect(confirm.text()).toContain('common.processing')
    await confirm.trigger('click')
    expect(deletePoolObservabilityMember).toHaveBeenCalledTimes(1)

    pending.resolve({ message: 'deleted' })
    await flushPromises()
    expect(wrapper.find('[data-testid="member-delete-dialog"]').exists()).toBe(false)
  })

  it('closes and clears the previous quality report before a new check and leaves no stale report on failure', async () => {
    const pending = deferred<never>()
    listPoolObservabilityMembers.mockResolvedValue({ data: [member], total: 1, page: 1, page_size: 20 })

    const wrapper = mountView()
    await flushPromises()
    const qualityButton = wrapper.get('[data-testid="proxy-pool-member-quality-10"]')
    await qualityButton.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="proxy-pool-member-quality-report"]').exists()).toBe(true)

    checkPoolObservabilityMemberQuality.mockReturnValueOnce(pending.promise)
    await qualityButton.trigger('click')
    expect(wrapper.find('[data-testid="proxy-pool-member-quality-report"]').exists()).toBe(false)

    pending.reject(new Error('quality failed'))
    await flushPromises()
    expect(wrapper.find('[data-testid="proxy-pool-member-quality-report"]').exists()).toBe(false)
    expect(showError).toHaveBeenCalledWith('quality failed')
  })

  it('does not let an old member test response or finally update the next pool page', async () => {
    const first = deferred<{ success: boolean; message: string; latency_ms: number }>()
    const second = deferred<{ success: boolean; message: string; latency_ms: number }>()
    listPoolObservabilityMembers
      .mockResolvedValueOnce({ data: [member], total: 1, page: 1, page_size: 20 })
      .mockResolvedValueOnce({ data: [{ ...member, proxy_id: 5, name: 'pool five member' }], total: 1, page: 1, page_size: 20 })
    testPoolObservabilityMember.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="proxy-pool-member-test-10"]').trigger('click')
    const firstSignal = testPoolObservabilityMember.mock.calls[0][2].signal as AbortSignal

    routeState.current!.params.id = '5'
    await nextTick()
    await flushPromises()
    expect(firstSignal.aborted).toBe(true)
    await wrapper.get('[data-testid="proxy-pool-member-test-10"]').trigger('click')

    first.resolve({ success: true, message: 'old', latency_ms: 999 })
    await flushPromises()
    const currentButton = wrapper.get('[data-testid="proxy-pool-member-test-10"]')
    expect(currentButton.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('pool five member')
    expect(wrapper.text()).not.toContain('999ms')
    expect(showSuccess).not.toHaveBeenCalled()

    second.resolve({ success: true, message: 'new', latency_ms: 55 })
    await flushPromises()
    expect(currentButton.attributes('disabled')).toBeUndefined()
    expect(wrapper.text()).toContain('55ms')
    expect(showSuccess).toHaveBeenCalledTimes(1)
  })

  it('keeps the latest member detail response and loading state when an older request settles', async () => {
    const first = deferred<{ member: typeof member; logs: { items: never[]; capacity: number; limit: number } }>()
    const secondMember = { ...member, member_id: 20, name: 'second member' }
    const second = deferred<{ member: typeof secondMember; logs: { items: never[]; capacity: number; limit: number } }>()
    listPoolObservabilityMembers.mockResolvedValue({ data: [member, secondMember], total: 2, page: 1, page_size: 20 })
    getPoolObservabilityMemberDetail.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="proxy-pool-member-detail-10"]').trigger('click')
    const firstSignal = getPoolObservabilityMemberDetail.mock.calls[0][3].signal as AbortSignal
    await wrapper.get('[data-testid="proxy-pool-member-detail-20"]').trigger('click')
    expect(firstSignal.aborted).toBe(true)

    first.resolve({ member: { ...member, name: 'stale detail' }, logs: { items: [], capacity: 100, limit: 100 } })
    await flushPromises()
    const currentButton = wrapper.get('[data-testid="proxy-pool-member-detail-20"]')
    expect(currentButton.attributes('disabled')).toBeDefined()
    expect(currentButton.find('[data-icon="refresh"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('second member #20')
    expect(wrapper.text()).not.toContain('stale detail')

    second.resolve({ member: { ...secondMember, display_address: 'second.example:8080' }, logs: { items: [], capacity: 100, limit: 100 } })
    await flushPromises()
    expect(currentButton.attributes('disabled')).toBeUndefined()
    expect(wrapper.text()).toContain('second.example:8080')
  })

  it('does not open an old quality report after switching pools', async () => {
    const pending = deferred<{
      proxy_id: number
      score: number
      grade: string
      summary: string
      passed_count: number
      warn_count: number
      failed_count: number
      challenge_count: number
      checked_at: number
      items: never[]
    }>()
    listPoolObservabilityMembers
      .mockResolvedValueOnce({ data: [member], total: 1, page: 1, page_size: 20 })
      .mockResolvedValueOnce({ data: [{ ...member, proxy_id: 5, name: 'pool five member' }], total: 1, page: 1, page_size: 20 })
    checkPoolObservabilityMemberQuality.mockReturnValueOnce(pending.promise)

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="proxy-pool-member-quality-10"]').trigger('click')
    const signal = checkPoolObservabilityMemberQuality.mock.calls[0][2].signal as AbortSignal

    routeState.current!.params.id = '5'
    await nextTick()
    await flushPromises()
    expect(signal.aborted).toBe(true)

    pending.resolve({
      proxy_id: 4,
      score: 10,
      grade: 'F',
      summary: 'old report',
      passed_count: 0,
      warn_count: 0,
      failed_count: 1,
      challenge_count: 0,
      checked_at: 1782820800,
      items: [],
    })
    await flushPromises()

    expect(wrapper.text()).toContain('pool five member')
    expect(wrapper.find('[data-testid="proxy-pool-member-quality-report"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('old report')
    expect(showSuccess).not.toHaveBeenCalled()
  })

  it('does not refresh or toast from an old deletion after switching pools', async () => {
    const pending = deferred<{ message: string }>()
    listPoolObservabilityMembers
      .mockResolvedValueOnce({ data: [member], total: 1, page: 1, page_size: 20 })
      .mockResolvedValueOnce({ data: [{ ...member, proxy_id: 5, name: 'pool five member' }], total: 1, page: 1, page_size: 20 })
    deletePoolObservabilityMember.mockReturnValueOnce(pending.promise)

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="proxy-pool-member-delete-10"]').trigger('click')
    await wrapper.get('[data-testid="member-delete-confirm"]').trigger('click')
    const signal = deletePoolObservabilityMember.mock.calls[0][2].signal as AbortSignal

    routeState.current!.params.id = '5'
    await nextTick()
    await flushPromises()
    expect(signal.aborted).toBe(true)
    expect(wrapper.find('[data-testid="member-delete-dialog"]').exists()).toBe(false)

    pending.resolve({ message: 'old deleted' })
    await flushPromises()
    expect(getPoolObservability).toHaveBeenCalledTimes(2)
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('pool five member')
  })

  it('localizes both backend network/probe failure reason spellings', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [
        { ...member, member_id: 10, display_status_reason: 'network_or_probe_failure' },
        { ...member, member_id: 20, display_status_reason: 'probe_or_network_failure' },
      ],
      total: 2,
      page: 1,
      page_size: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.text()).toContain('reason:network_or_probe_failure')
    expect(wrapper.text()).toContain('reason:probe_or_network_failure')
    expect(zhAdminResources.proxies.poolObservability.members.reasons.network_or_probe_failure).toBe('网络或探活失败')
    expect(zhAdminResources.proxies.poolObservability.members.reasons.probe_or_network_failure).toBe('网络或探活失败')
    expect(enAdminResources.proxies.poolObservability.members.reasons.network_or_probe_failure).toBe('Network or health probe failed')
    expect(enAdminResources.proxies.poolObservability.members.reasons.probe_or_network_failure).toBe('Network or health probe failed')
    expect(zhAdminResources.proxies.latencyFailed).toBe('连接失败')
  })

  it('sends server-side sort query when DataTable sort changes', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.find('[data-testid="sort-last-selected-at"]').trigger('click')
    await flushPromises()

    expect(listPoolObservabilityMembers).toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({ sort_by: 'last_selected_at', sort_order: 'desc', page: 1 }),
      expect.any(Object)
    )
  })

  it('clears server-side sorting with the DataTable state and ignores non-whitelisted sort fields', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.find('[data-testid="sort-last-selected-at"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="sort-default-empty"]').trigger('click')
    await flushPromises()

    const clearedParams = listPoolObservabilityMembers.mock.calls.at(-1)?.[1]
    expect(clearedParams).toEqual(expect.objectContaining({ page: 1 }))
    expect(clearedParams).not.toHaveProperty('sort_by')
    expect(clearedParams).not.toHaveProperty('sort_order')

    const callsAfterClear = listPoolObservabilityMembers.mock.calls.length
    await wrapper.find('[data-testid="sort-illegal-field"]').trigger('click')
    await flushPromises()

    expect(listPoolObservabilityMembers).toHaveBeenCalledTimes(callsAfterClear)
    expect(listPoolObservabilityMembers).not.toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({ sort_by: 'raw_url' }),
      expect.any(Object)
    )
  })

  it('refreshes members and resets page when status filter changes', async () => {
    listPoolObservabilityMembers.mockResolvedValue({ data: [], total: 100, page: 1, page_size: 20 })
    const wrapper = mountView()
    await flushPromises()

    await wrapper.find('[data-testid="pool-members-page-2"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="pool-members-status-filter"]').setValue('disabled')
    await flushPromises()

    expect(listPoolObservabilityMembers).toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({ status: 'disabled', page: 1 }),
      expect.any(Object)
    )
  })

  it('refreshes members and resets page when search changes after debounce', async () => {
    vi.useFakeTimers()
    listPoolObservabilityMembers.mockResolvedValue({ data: [], total: 100, page: 1, page_size: 20 })
    const wrapper = mountView()
    await flushPromises()

    await wrapper.find('[data-testid="pool-members-page-2"]').trigger('click')
    await flushPromises()
    const searchInput = wrapper.find('input[type="search"]')
    await searchInput.setValue(' secret ')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(listPoolObservabilityMembers).toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({ search: 'secret', page: 1 }),
      expect.any(Object)
    )
  })

  it('resets member filters and sends exactly one member request without stale debounced search', async () => {
    vi.useFakeTimers()
    listPoolObservabilityMembers.mockResolvedValue({ data: [], total: 100, page: 1, page_size: 20 })
    const wrapper = mountView()
    await flushPromises()

    await wrapper.find('[data-testid="pool-members-page-2"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="pool-members-status-filter"]').setValue('disabled')
    await flushPromises()
    await wrapper.find('input[type="search"]').setValue('stale')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    await wrapper.find('[data-testid="sort-last-selected-at"]').trigger('click')
    await flushPromises()

    listPoolObservabilityMembers.mockClear()
    setMemberSortState.mockClear()
    await wrapper.find('input[type="search"]').setValue('pending')
    await wrapper.find('[data-testid="pool-members-reset"]').trigger('click')
    await flushPromises()

    expect(setMemberSortState).toHaveBeenCalledWith([{ key: 'last_selected_at', order: 'desc' }])
    expect(listPoolObservabilityMembers).toHaveBeenCalledTimes(1)
    expect(listPoolObservabilityMembers).toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({
        status: 'all',
        search: '',
        sort_by: 'last_selected_at',
        sort_order: 'desc',
        page: 1,
      }),
      expect.any(Object)
    )

    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(listPoolObservabilityMembers).toHaveBeenCalledTimes(1)
  })

  it('refreshes members on pagination changes and resets page when page size changes', async () => {
    listPoolObservabilityMembers.mockResolvedValue({ data: [], total: 100, page: 1, page_size: 20 })
    const wrapper = mountView()
    await flushPromises()

    await wrapper.find('[data-testid="pool-members-page-2"]').trigger('click')
    await flushPromises()

    expect(listPoolObservabilityMembers).toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({ page: 2, page_size: 20 }),
      expect.any(Object)
    )

    await wrapper.find('[data-testid="pool-members-page-size-50"]').trigger('click')
    await flushPromises()

    expect(listPoolObservabilityMembers).toHaveBeenLastCalledWith(
      4,
      expect.objectContaining({ page: 1, page_size: 50 }),
      expect.any(Object)
    )
  })

  it('loads geo separately for current-page member ids and merges cache hits', async () => {
    listPoolObservabilityMembers.mockResolvedValue({ data: [{ ...member, country: undefined, city: undefined, country_code: undefined, exit_ip: undefined }], total: 1, page: 1, page_size: 20 })
    getPoolObservabilityMemberGeos.mockResolvedValue([{ member_id: 10, country: '美国', city: '洛杉矶', country_code: 'US', exit_ip: '1.2.3.4' }])

    const wrapper = mountView()
    await flushPromises()

    expect(getPoolObservabilityMemberGeos).toHaveBeenCalledWith(4, [10], expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(wrapper.text()).toContain('美国')
    expect(wrapper.text()).toContain('洛杉矶')
    expect(wrapper.text()).toContain('1.2.3.4')
    expect(wrapper.text()).toContain('123ms')
  })

  it('ignores stale geo responses after pagination replaces the current page', async () => {
    const firstGeo = deferred<Array<{ member_id: number; country: string }>>()
    listPoolObservabilityMembers
      .mockResolvedValueOnce({ data: [{ ...member, member_id: 10 }], total: 2, page: 1, page_size: 20 })
      .mockResolvedValueOnce({ data: [{ ...member, member_id: 20, name: 'page two member' }], total: 2, page: 2, page_size: 20 })
    getPoolObservabilityMemberGeos
      .mockReturnValueOnce(firstGeo.promise)
      .mockResolvedValueOnce([{ member_id: 20, country: '日本', city: '东京' }])

    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-testid="pool-members-page-2"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('日本')
    firstGeo.resolve([{ member_id: 10, country: '美国' }])
    await flushPromises()

    expect(wrapper.text()).toContain('日本')
    expect(wrapper.text()).not.toContain('美国')
  })

  it('shows country code when it is the only cached location field', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [{ ...member, country: null, city: null, country_code: null, exit_ip: null, latency_ms: null }],
      total: 1,
      page: 1,
      page_size: 20,
    })
    getPoolObservabilityMemberGeos.mockResolvedValue([{ member_id: 10, country_code: 'JP' }])

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="pool-members-data-table"]').text()).toContain('JP')
  })

  it('shows empty location and latency without probing state or actions when geo cache misses', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [{ ...member, country: null, city: null, country_code: null, exit_ip: null, latency_ms: null }],
      total: 1,
      page: 1,
      page_size: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    const table = wrapper.get('[data-testid="pool-members-data-table"]')
    expect(table.text()).not.toContain('检测中')
    expect(table.text()).not.toContain('探测')
    expect(wrapper.find('[data-testid*="probe"]').exists()).toBe(false)
  })

  it('shows display address for unnamed members without table URL reveal controls', async () => {
    listPoolObservabilityMembers.mockResolvedValue({
      data: [{ ...member, name: '', display_address: '1.2.3.4', current_state_label: '使用中(10)', in_use: 10 }],
      total: 1,
      page: 1,
      page_size: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.text()).toContain('1.2.3.4')
    expect(wrapper.text()).toContain('使用中(10)')
    expect(wrapper.text()).not.toContain('admin.proxies.poolObservability.members.unnamed')
    expect(wrapper.text()).not.toContain('http://user:pass@example.test:8080')
    expect(wrapper.text()).not.toContain('admin.proxies.poolObservability.proxyUrlHidden')
    expect(wrapper.text()).not.toContain('admin.proxies.poolObservability.showProxyUrl')
    expect(wrapper.text()).not.toContain('admin.proxies.poolObservability.hideProxyUrl')
    expect(wrapper.find('[data-testid="proxy-pool-member-url-toggle-10"]').exists()).toBe(false)
  })

  it('opens member detail dialog and renders URLs with logs from detail API', async () => {
    listPoolObservabilityMembers.mockResolvedValue({ data: [member], total: 1, page: 1, page_size: 20 })
    getPoolObservabilityMemberDetail.mockResolvedValue({
      member: { ...member, display_address: 'example.test:8080', current_state_label: '使用中(1)' },
      logs: logsPageWithNetworkSwitch,
    })

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="proxy-pool-member-detail-10"]').trigger('click')
    await flushPromises()

    const detailDialog = wrapper.get('[data-testid="proxy-pool-member-detail-dialog"]')
    expect(getPoolObservabilityMemberDetail).toHaveBeenCalledWith(4, 10, expect.any(Number), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(wrapper.text()).toContain('secret member #10')
    expect(wrapper.text()).toContain('http://user:pass@example.test:8080')
    expect(wrapper.text()).toContain('connect timeout')
    expect(wrapper.text()).toContain('api.openai.com')
    expect(wrapper.text()).not.toContain('common.details')
    expect(detailDialog.text()).toContain('admin.proxies.poolObservability.members.details.fields.rawUrl')
    expect(detailDialog.text()).toContain('admin.proxies.poolObservability.members.details.fields.countryCode')
    expect(detailDialog.text()).not.toContain('raw_url')
    expect(detailDialog.text()).not.toContain('country_code')
    const addressItems = detailDialog.findAll('[data-testid="proxy-pool-detail-info-item"][data-variant="address"]')
    expect(addressItems).toHaveLength(3)
  })

  it('maps every backend event type to its localized label and badge style', async () => {
    const eventTypes = [
      { seq: 1, event_type: 'rate_limit_switch', badge: 'badge-warning' },
      { seq: 2, event_type: 'status_switch', badge: 'badge-primary' },
      { seq: 3, event_type: 'network_switch', badge: 'badge-danger' },
      { seq: 4, event_type: 'probe_failure', badge: 'badge-gray' },
      { seq: 5, event_type: 'member_disabled', badge: 'badge-danger' },
      { seq: 6, event_type: 'network_failure_switch', badge: 'badge-gray', label: 'unknown' },
    ]
    getPoolObservabilityLogs.mockResolvedValue({
      items: eventTypes.map(({ seq, event_type }) => ({
        seq,
        event_type,
        created_at: '2026-06-30T00:18:00Z',
        pool_id: 4,
      })),
      capacity: 100,
      limit: 100,
    })

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="proxy-pool-open-logs"]').trigger('click')

    for (const event of eventTypes) {
      const badge = wrapper.get(`[data-testid="proxy-pool-log-event-${event.seq}"]`)
      expect(badge.text()).toBe(`admin.proxies.poolObservability.logs.eventTypes.${event.label || event.event_type}`)
      expect(badge.classes()).toContain(event.badge)
    }

    expect(enAdminResources.proxies.poolObservability.logs.eventTypes).toMatchObject({
      rate_limit_switch: 'Rate-limit switch',
      status_switch: 'Status switch',
      network_switch: 'Network switch',
      probe_failure: 'Probe failure',
      member_disabled: 'Member disabled',
    })
    expect(zhAdminResources.proxies.poolObservability.logs.eventTypes).toMatchObject({
      rate_limit_switch: '限流切换',
      status_switch: '状态切换',
      network_switch: '网络切换',
      probe_failure: '探活失败',
      member_disabled: '成员禁用',
    })
  })

  it('removes tabs, keeps members table visible, and opens logs in a dialog', async () => {
    getPoolObservabilityLogs.mockResolvedValue(logsPageWithNetworkSwitch)

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="proxy-pool-tab-members"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-tab-logs"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-pool-members-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="pool-members-data-table"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="proxy-pool-logs-dialog"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('connect timeout')

    await wrapper.find('[data-testid="proxy-pool-open-logs"]').trigger('click')

    expect(wrapper.find('[data-testid="proxy-pool-members-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="proxy-pool-logs-dialog"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('admin.proxies.poolObservability.logs.title')
    expect(wrapper.text()).toContain('connect timeout')
    expect(wrapper.text()).toContain('admin.proxies.poolObservability.logs.eventTypes.network_switch')
    expect(wrapper.get('[data-testid="proxy-pool-log-event-7"]').classes()).toContain('badge-danger')
    expect(wrapper.text()).toContain('2026-06-30T00:18:00Z')
    expect(wrapper.text()).toContain('#101')
    expect(wrapper.text()).toContain('42')
    expect(wrapper.text()).toContain('503')
    expect(wrapper.text()).toContain('api.openai.com')
    expect(wrapper.text()).toContain('1200ms')
    expect(wrapper.text()).toContain('10')
    expect(wrapper.text()).toContain('2026-06-30T00:28:00Z')
    expect(wrapper.text()).toContain('retry-after')
  })

  it('does not call APIs and shows an invalid id message for invalid route id', async () => {
    routeState.current!.params.id = 'not-a-number'

    const wrapper = mountView()
    await flushPromises()

    expect(getPoolObservability).not.toHaveBeenCalled()
    expect(listPoolObservabilityMembers).not.toHaveBeenCalled()
    expect(getPoolObservabilityLogs).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.proxies.poolObservability.invalidPoolId')
  })
})
