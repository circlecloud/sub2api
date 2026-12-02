import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'

import type { AdminGroup, VirtualGroup } from '@/types'
import GroupsView from '../GroupsView.vue'

const {
  listGroups,
  getAllGroups,
  getUsageSummary,
  getCapacitySummary,
  getModelAllowlistCandidates,
  listVirtualGroups,
  createGroup,
  updateGroup,
  showError,
  showSuccess
} = vi.hoisted(() => ({
  listGroups: vi.fn(),
  getAllGroups: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  listVirtualGroups: vi.fn(),
  createGroup: vi.fn(),
  updateGroup: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      list: listGroups,
      getAll: getAllGroups,
      getLiveCapability: vi.fn().mockResolvedValue({ supported: true }),
      getUsageSummary,
      getCapacitySummary,
      getModelAllowlistCandidates,
      create: createGroup,
      update: updateGroup,
      bulkUpdate: vi.fn(),
      delete: vi.fn(),
      updateSortOrder: vi.fn(),
      getGroupRateMultipliers: vi.fn(),
      getGroupRPMOverrides: vi.fn()
    },
    virtualGroups: {
      list: listVirtualGroups
    },
    accounts: {
      searchSimple: vi.fn()
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess
  })
}))

vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({
    isCurrentStep: vi.fn(() => false),
    nextStep: vi.fn()
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, values?: Record<string, unknown>) => (values ? `${key}:${JSON.stringify(values)}` : key)
    })
  }
})

vi.mock('vue-draggable-plus', () => ({
  VueDraggable: {
    template: '<div><slot /></div>'
  }
}))

const makeGroup = (overrides: Partial<AdminGroup> = {}): AdminGroup => ({
  id: 1,
  name: 'Active Group',
  description: null,
  platform: 'anthropic',
  rate_multiplier: 1,
  rpm_limit: 0,
  extra: {
    image_token_billing_enabled: false,
    subscription: {
      reset_type: 'request',
      concurrency: 0
    }
  },
  subscription_concurrency: 0,
  is_exclusive: false,
  status: 'active',
  subscription_type: 'standard',
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  allow_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  default_mapped_model: '',
  messages_dispatch_model_config: {},
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: '2026-04-30T00:00:00Z',
  updated_at: '2026-04-30T00:00:00Z',
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: true,
  supported_model_scopes: [],
  account_count: 0,
  active_account_count: 0,
  rate_limited_account_count: 0,
  sort_order: 10,
  ...overrides
})

const makeVirtualGroup = (overrides: Partial<VirtualGroup> = {}): VirtualGroup => ({
  id: 'vg-1',
  name: 'Virtual Group',
  description: '',
  group_ids: [2],
  sort_order: 10,
  ...overrides
})

function mountGroupsView(interactive = false) {
  return mount(GroupsView, {
    global: {
      plugins: [createPinia()],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><section data-test="filters-slot"><slot name="filters" /></section><section data-test="table-slot"><slot name="table" /></section><section data-test="pagination-slot"><slot name="pagination" /></section></div>'
        },
        DataTable: {
          props: ['columns', 'data', 'loading'],
          emits: ['sort'],
          template: interactive
            ? `<div data-test="groups-table"><div v-for="row in data" :key="row.id" :data-group-id="row.id"><div v-for="column in columns" :key="column.key" :data-column="column.key"><slot :name="'cell-' + column.key" :row="row" :value="row[column.key]" /></div></div></div>`
            : '<div data-test="groups-table"><slot name="empty" /></div>'
        },
        Pagination: true,
        BaseDialog: {
          props: ['show'],
          template: interactive
            ? `<div v-if="show"><button type="button" data-testid="dialog-close" @click="$emit('close')">Close</button><slot /><slot name="footer" /></div>`
            : '<div v-if="show"><slot /></div>'
        },
        ConfirmDialog: true,
        EmptyState: true,
        Select: !interactive,
        PlatformIcon: true,
        Icon: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        BulkEditGroupModal: true,
        VirtualGroupManager: true,
        GroupCapacityBadge: true,
        VueDraggable: true,
        Teleport: true
      }
    }
  })
}

