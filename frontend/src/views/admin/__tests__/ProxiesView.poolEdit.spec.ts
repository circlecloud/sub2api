import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount } from '@vue/test-utils'

import ProxiesView from '../ProxiesView.vue'

const { listProxies, getProxyById, showError } = vi.hoisted(() => ({
  listProxies: vi.fn(),
  getProxyById: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    proxies: {
      list: listProxies,
      getById: getProxyById,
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
    showError,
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
  useRouter: () => ({ replace: vi.fn() }),
}))

const makePoolProxy = (overrides: Record<string, unknown> = {}) => ({
  id: 7,
  name: 'pool-a',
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
  pool_links: '',
  pool_member_count: 0,
  created_at: '2026-06-01T00:00:00Z',
  updated_at: '2026-06-01T00:00:00Z',
  ...overrides,
})

describe('ProxiesView proxy pool editing', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listProxies.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20 })
    getProxyById.mockResolvedValue(makePoolProxy({ pool_links: 'socks5h://a.example:1080\nsocks5h://b.example:1080', pool_member_count: 2 }))
  })

  it('explains that pool connection and quality checks use one strategy-selected member', async () => {
    listProxies.mockResolvedValue({ items: [makePoolProxy()], total: 1, page: 1, page_size: 20 })
    const wrapper = shallowMount(ProxiesView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="table" /></div>' },
          DataTable: { props: ['data'], template: '<div v-for="row in data" :key="row.id"><slot name="cell-actions" :row="row" /></div>' },
          Teleport: true,
          RouterLink: true,
        },
      },
    })
    await flushPromises()

    for (const label of ['admin.proxies.testConnection', 'admin.proxies.qualityCheck']) {
      const button = wrapper.findAll('button').find(item => item.text() === label)
      expect(button?.attributes('title')).toBe('admin.proxies.poolTestHint')
    }
    wrapper.unmount()
  })

  it('loads full proxy details before editing a pool proxy from list rows', async () => {
    const wrapper = shallowMount(ProxiesView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /></div>' },
          Teleport: true,
          RouterLink: true,
        },
      },
    })
    await flushPromises()

    await (wrapper.vm as unknown as { handleEdit: (proxy: unknown) => Promise<void> }).handleEdit(makePoolProxy({ pool_member_count: 1700 }))
    await flushPromises()

    expect(getProxyById).toHaveBeenCalledWith(7)
    expect((wrapper.vm as unknown as { editForm: { pool_links_text: string } }).editForm.pool_links_text).toContain('socks5h://a.example:1080')
  })
})
