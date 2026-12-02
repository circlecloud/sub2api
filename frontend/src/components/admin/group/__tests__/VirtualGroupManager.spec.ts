import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import type { AdminGroup, VirtualGroup } from '@/types'
import VirtualGroupManager from '../VirtualGroupManager.vue'

const {
  getAllGroups,
  listVirtualGroups,
  createVirtualGroup,
  updateVirtualGroup,
  deleteVirtualGroup,
  showError,
  showSuccess
} = vi.hoisted(() => ({
  getAllGroups: vi.fn(),
  listVirtualGroups: vi.fn(),
  createVirtualGroup: vi.fn(),
  updateVirtualGroup: vi.fn(),
  deleteVirtualGroup: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      getAll: getAllGroups
    },
    virtualGroups: {
      list: listVirtualGroups,
      create: createVirtualGroup,
      update: updateVirtualGroup,
      delete: deleteVirtualGroup
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess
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

const makeGroup = (overrides: Partial<AdminGroup> = {}): AdminGroup => ({
  id: 1,
  name: 'Active Group',
  description: null,
  platform: 'anthropic',
  rate_multiplier: 1,
  rpm_limit: 0,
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

function mountManager() {
  return mount(VirtualGroupManager, {
    global: {
      stubs: {
        BaseDialog: {
          props: ['show'],
          template: '<section v-if="show"><slot /><slot name="footer" /></section>'
        },
        ConfirmDialog: {
          props: ['show'],
          template: '<section v-if="show" />'
        },
        PlatformIcon: true,
        Icon: true
      }
    }
  })
}

describe('VirtualGroupManager', () => {
  beforeEach(() => {
    getAllGroups.mockReset()
    listVirtualGroups.mockReset()
    createVirtualGroup.mockReset()
    updateVirtualGroup.mockReset()
    deleteVirtualGroup.mockReset()
    showError.mockReset()
    showSuccess.mockReset()

    getAllGroups.mockResolvedValue([])
    listVirtualGroups.mockResolvedValue([])
  })

  it('管理按钮渲染 grid 图标', () => {
    const wrapper = mountManager()

    const manageButton = wrapper.get('[data-testid="virtual-group-manage-button"]')
    const icon = manageButton.getComponent({ name: 'Icon' })

    expect(icon.props('name')).toBe('grid')
    expect(icon.props('size')).toBe('md')
    expect(icon.classes()).toContain('mr-2')
  })

  it('初始化时请求包含停用分组，并用返回的停用分组计算成员数和渲染成员选择', async () => {
    getAllGroups.mockResolvedValue([
      makeGroup({ id: 1, name: 'Active Group', status: 'active', sort_order: 10 }),
      makeGroup({ id: 2, name: 'Inactive Group', status: 'inactive', sort_order: 20 })
    ])
    listVirtualGroups.mockResolvedValue([
      makeVirtualGroup({ id: 'vg-mixed', group_ids: [2, 404] })
    ])

    const wrapper = mountManager()

    await wrapper.get('[data-testid="virtual-group-manage-button"]').trigger('click')
    await flushPromises()

    expect(getAllGroups).toHaveBeenCalledTimes(1)
    expect(getAllGroups).toHaveBeenCalledWith({ include_inactive: true })
    expect(wrapper.text()).toContain('admin.groups.virtual.memberCount:{"count":1}')

    await wrapper.get('button[title="admin.groups.virtual.edit"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Inactive Group')
    const inactiveCheckbox = wrapper.get<HTMLInputElement>('[data-testid="virtual-group-member-2"]')
    expect(inactiveCheckbox.element.checked).toBe(true)
  })
})
