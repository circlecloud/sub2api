import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount } from '@vue/test-utils'

import ProxiesView from '../ProxiesView.vue'

const { listProxies, routerPush } = vi.hoisted(() => ({
  listProxies: vi.fn(),
  routerPush: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    proxies: {
      list: listProxies,
      getById: vi.fn(),
      getAll: vi.fn().mockResolvedValue([]),
      getAllWithCount: vi.fn().mockResolvedValue([]),
      create: vi.fn(),
      update: vi.fn(),
      delete: vi.fn(),
      test: vi.fn(),
      checkProxyQuality: vi.fn(),
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn(),
  }),
}))

vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({
    isCurrentStep: vi.fn(() => false),
    nextStep: vi.fn(),
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, values?: Record<string, unknown>) => (values ? `${key}:${JSON.stringify(values)}` : key),
    }),
  }
})

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({
    push: routerPush,
    replace: vi.fn(),
  }),
}))

const makePoolProxy = () => ({
  id: 4,
  name: 'pool-observable',
  protocol: 'pool',
  host: '',
  port: 0,
  username: null,
  password: '',
  status: 'active',
  account_count: 0,
  fallback_mode: 'none',
  backup_proxy_id: null,
  expiry_warn_days: 7,
  pool_strategy: 'sticky_account',
  pool_engine: 'native',
  pool_links: 'socks5h://a.example:1080',
  pool_member_count: 1,
  created_at: '2026-06-01T00:00:00Z',
  updated_at: '2026-06-01T00:00:00Z',
})

describe('ProxiesView pool observability route', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listProxies.mockResolvedValue({
      items: [makePoolProxy()],
      total: 1,
      page: 1,
      page_size: 20,
    })
  })

  it('navigates to the pool observability page when clicking a pool proxy address', async () => {
    const wrapper = shallowMount(ProxiesView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /></div>' },
          DataTable: {
            props: ['data'],
            template: `
              <div>
                <div v-for="row in data" :key="row.id">
                  <slot name="cell-address" :row="row" />
                </div>
              </div>
            `,
          },
          Teleport: true,
          RouterLink: true,
        },
      },
    })
    await flushPromises()

    await wrapper.get('[data-testid="proxy-pool-observability-link-4"]').trigger('click')

    expect(routerPush).toHaveBeenCalledWith({
      name: 'AdminProxyPoolObservability',
      params: { id: 4 },
    })
  })
})
