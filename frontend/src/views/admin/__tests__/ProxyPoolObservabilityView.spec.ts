import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import ProxyPoolObservabilityView from '../ProxyPoolObservabilityView.vue'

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

