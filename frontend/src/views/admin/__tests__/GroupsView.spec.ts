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

function givenGroupRows(items: AdminGroup[], allGroups: AdminGroup[] = items) {
  listGroups.mockResolvedValue({ items, total: items.length, page: 1, page_size: 20, pages: 1 })
  getAllGroups.mockResolvedValue(allGroups)
}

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

describe('admin GroupsView', () => {
  beforeEach(() => {
    localStorage.clear()
    listGroups.mockReset()
    getAllGroups.mockReset()
    getUsageSummary.mockReset()
    getCapacitySummary.mockReset()
    getModelAllowlistCandidates.mockReset()
    listVirtualGroups.mockReset()
    createGroup.mockReset()
    updateGroup.mockReset()
    showError.mockReset()
    showSuccess.mockReset()

    createGroup.mockResolvedValue(makeGroup())
    updateGroup.mockResolvedValue(makeGroup())
    listGroups.mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getAllGroups.mockResolvedValue([])
    getUsageSummary.mockResolvedValue([])
    getCapacitySummary.mockResolvedValue([])
    getModelAllowlistCandidates.mockResolvedValue([])
    listVirtualGroups.mockResolvedValue([])
  })

  it('renders cross-page usable groups, source defaults and unavailable IDs in a toggleable column', async () => {
    const source = makeGroup({ id: 1, name: 'Source A', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [10] } } })
    const fallback = makeGroup({ id: 2, name: 'Source default', subscription_type: 'subscription' })
    const unavailable = makeGroup({ id: 3, subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [11, 999] } } })
    const standard = makeGroup({ id: 4 })
    givenGroupRows([source, fallback, unavailable, standard], [
      source, fallback, unavailable, standard,
      makeGroup({ id: 10, name: 'Cross-page target' }),
      makeGroup({ id: 11, name: 'Inactive target', status: 'inactive' }),
    ])
    const wrapper = mountGroupsView(true)
    await flushPromises()

    expect(getAllGroups).toHaveBeenCalledTimes(1)
    expect(getAllGroups).toHaveBeenCalledWith({ include_inactive: true })
    expect(wrapper.get('[data-testid="group-usable-groups-1"]').text()).toContain('Cross-page target')
    const sourceCell = wrapper.get('[data-testid="group-usable-groups-2"]')
    expect(sourceCell.text()).toContain('Source default')
    expect(sourceCell.text()).not.toContain('admin.groups.usableGroups.sourceDefault')
    expect(sourceCell.findAllComponents({ name: 'GroupBadge' })).toHaveLength(1)
    expect(sourceCell.findComponent({ name: 'GroupBadge' }).props('name')).toBe('Source default')
    expect(wrapper.get('[data-testid="group-usable-groups-3"]').text()).toContain('Inactive target')
    expect(wrapper.get('[data-testid="group-usable-groups-3"]').text()).toContain('#999')
    expect(wrapper.get('[data-testid="group-usable-groups-3"]').text()).toContain('payment.planCard.groupUnavailable')
    expect(wrapper.get('[data-testid="group-usable-groups-3"]').text()).not.toContain('admin.groups.usableGroups.sourceDefault')
    expect(wrapper.get('[data-group-id="4"] [data-column="usable_groups"]').text()).toBe('—')

    await wrapper.get('button[title="admin.groups.columnSettings"]').trigger('click')
    await wrapper.findAll('button').find(button => button.text() === 'admin.groups.columns.usableGroups')!.trigger('click')
    expect(wrapper.find('[data-column="usable_groups"]').exists()).toBe(false)
    expect(JSON.parse(localStorage.getItem('group-hidden-columns') || '[]')).toContain('usable_groups')
    wrapper.unmount()
  })

  it('renders explicit self with standard targets and keeps other subscription groups unavailable', async () => {
    const source = makeGroup({ id: 1, name: 'Subscription source', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [1, 10] } } })
    const other = makeGroup({ id: 2, name: 'Other subscription', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [1] } } })
    givenGroupRows([source, other], [source, other, makeGroup({ id: 10, name: 'Standard target' })])
    const wrapper = mountGroupsView(true)
    await flushPromises()
    const cell = wrapper.get('[data-testid="group-usable-groups-1"]')
    expect(cell.text()).toContain('Subscription source')
    expect(cell.text()).toContain('Standard target')
    expect(cell.text()).not.toContain('payment.planCard.groupUnavailable')
    expect(wrapper.get('[data-testid="group-usable-groups-2"]').text()).toContain('payment.planCard.groupUnavailable')
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    const scope = wrapper.get('[data-testid="edit-usable-groups"]')
    expect((scope.get('input[value="1"]').element as HTMLInputElement).checked).toBe(true)
    expect(scope.find('input[value="2"]').exists()).toBe(false)
    expect(scope.find('[data-testid="edit-remove-usable-group-1"]').exists()).toBe(false)
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup.mock.calls[0][1].extra.subscription).not.toHaveProperty('usable_group_ids')
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="edit-usable-groups"] input[value="10"]').setValue(false)
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup).toHaveBeenLastCalledWith(1, expect.objectContaining({ extra: expect.objectContaining({ subscription: expect.objectContaining({ usable_group_ids: [1] }) }) }))
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="edit-usable-groups"] input[value="1"]').setValue(false)
    await wrapper.get('[data-testid="edit-usable-groups"] input[value="10"]').setValue(false)
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup).toHaveBeenLastCalledWith(1, expect.objectContaining({ extra: expect.objectContaining({ subscription: expect.objectContaining({ usable_group_ids: [] }) }) }))
    wrapper.unmount()
  })

  it('keeps real self selectable when the editing platform changes and saves self with a new standard target', async () => {
    const source = makeGroup({ id: 1, platform: 'openai', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [1, 10] } } })
    givenGroupRows([source], [source,
      makeGroup({ id: 2, platform: 'anthropic', subscription_type: 'subscription' }),
      makeGroup({ id: 10, platform: 'openai' }), makeGroup({ id: 20, platform: 'anthropic' }),
    ])
    const wrapper = mountGroupsView(true)
    await flushPromises()
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    const vm = wrapper.vm as any
    vm.editForm.platform = 'anthropic'
    await wrapper.vm.$nextTick()
    const scope = wrapper.get('[data-testid="edit-usable-groups"]')
    expect((scope.get('input[value="1"]').element as HTMLInputElement).checked).toBe(true)
    expect(scope.find('[data-testid="edit-remove-usable-group-1"]').exists()).toBe(false)
    expect(scope.find('input[value="2"]').exists()).toBe(false)
    expect(scope.find('input[value="10"]').exists()).toBe(false)
    expect(scope.find('[data-testid="edit-remove-usable-group-10"]').exists()).toBe(true)
    await scope.get('[data-testid="edit-remove-usable-group-10"]').trigger('click')
    await scope.get('input[value="20"]').setValue(true)
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup).toHaveBeenLastCalledWith(1, expect.objectContaining({ extra: expect.objectContaining({ subscription: expect.objectContaining({ usable_group_ids: [1, 20] }) }) }))
    wrapper.unmount()
  })

  it('creates subscription groups without a placeholder self ID', async () => {
    const wrapper = mountGroupsView(true)
    await flushPromises()
    const vm = wrapper.vm as any
    vm.showCreateModal = true
    vm.createForm.name = 'New subscription'
    vm.createForm.subscription_type = 'subscription'
    await wrapper.vm.$nextTick()
    expect(wrapper.get('#create-group-form').find('[data-testid="edit-usable-groups"]').exists()).toBe(false)
    expect(wrapper.get('#create-group-form').find('input[value="0"]').exists()).toBe(false)
    await wrapper.get('#create-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(createGroup).toHaveBeenCalledTimes(1)
    expect(createGroup.mock.calls[0][0].extra.subscription).not.toHaveProperty('usable_group_ids')
    wrapper.unmount()
  })

  it('shares one pending full-index request between the list and edit selector', async () => {
    const source = makeGroup({ subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [10] } } })
    givenGroupRows([source])
    let resolveGroups!: (groups: AdminGroup[]) => void
    getAllGroups.mockReturnValue(new Promise<AdminGroup[]>(resolve => { resolveGroups = resolve }))
    const wrapper = mountGroupsView(true)
    await flushPromises()
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    expect(getAllGroups).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="edit-remove-usable-group-10"]').exists()).toBe(true)

    resolveGroups([source, makeGroup({ id: 10, name: 'Remote target' })])
    await flushPromises()
    const field = wrapper.get('[data-testid="edit-usable-groups"]')
    expect(field.findAll('p.input-hint').map(hint => hint.text())).toEqual(['admin.groups.usableGroups.editHint'])
    expect(field.text()).toContain('Remote target')
    expect((field.get('input[value="10"]').element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.find('[data-testid="edit-remove-usable-group-10"]').exists()).toBe(false)
    const form = wrapper.get('#edit-group-form')
    const platformField = form.get('[data-tour="group-form-platform"]').element.parentElement!
    expect(platformField.nextElementSibling).toBe(field.element)
    expect(form.get('[data-tour="group-form-platform"] button').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="dialog-close"]').trigger('click')
    await wrapper.get('[data-group-id="1"] [data-column="select"] input').setValue(true)
    await wrapper.get('button[title="admin.groups.bulkEdit.title"]').trigger('click')
    await flushPromises()
    expect(getAllGroups).toHaveBeenCalledTimes(1)
    expect((wrapper.findComponent({ name: 'BulkEditGroupModal' }).props('allGroups') as AdminGroup[]).map(group => group.id)).toContain(10)
    wrapper.unmount()
  })

  it('omits unchanged scope and preserves unrelated extra when saving through the form', async () => {
    const source = makeGroup({ subscription_type: 'subscription', extra: {
      future_top_level: 'keep', subscription: { usable_group_ids: [999], future_subscription_field: 'keep' },
    } })
    givenGroupRows([source])
    const wrapper = mountGroupsView(true)
    await flushPromises()
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="edit-subscription-concurrency"]').setValue('3')
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateGroup).toHaveBeenCalledTimes(1)
    const payload = updateGroup.mock.calls[0][1]
    expect(payload.extra.subscription).not.toHaveProperty('usable_group_ids')
    expect(payload.extra).toMatchObject({ future_top_level: 'keep', subscription: { concurrency: 3, future_subscription_field: 'keep' } })
    wrapper.unmount()
  })

  it('replaces selected scope and submits explicit empty arrays through selector and removal events', async () => {
    const source = makeGroup({ subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [10, 999] } } })
    givenGroupRows([source], [source, makeGroup({ id: 10 }), makeGroup({ id: 11 })])
    const wrapper = mountGroupsView(true)
    await flushPromises()
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="edit-usable-groups"] input[value="10"]').setValue(false)
    await wrapper.get('[data-testid="edit-usable-groups"] input[value="11"]').setValue(true)
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    expect(updateGroup).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.groups.usableGroups.removeUnavailable')
    await wrapper.get('[data-testid="edit-remove-usable-group-999"]').trigger('click')
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup).toHaveBeenLastCalledWith(1, expect.objectContaining({ extra: expect.objectContaining({ subscription: expect.objectContaining({ usable_group_ids: [11] }) }) }))

    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="edit-usable-groups"] input[value="10"]').setValue(false)
    await wrapper.get('[data-testid="edit-remove-usable-group-999"]').trigger('click')
    expect(wrapper.get('[data-testid="edit-usable-groups"]').findAll('p.input-hint').map(hint => hint.text())).toEqual(['admin.groups.usableGroups.editHint'])
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup).toHaveBeenLastCalledWith(1, expect.objectContaining({ extra: expect.objectContaining({ subscription: expect.objectContaining({ usable_group_ids: [] }) }) }))
    wrapper.unmount()
  })

  it('recomputes scope candidates for each source platform while preserving incompatible IDs for removal', async () => {
    const openai = makeGroup({ id: 1, platform: 'openai', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [20] } } })
    const composite = makeGroup({ id: 2, platform: 'composite', subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [10, 20] } } })
    const standard = makeGroup({ id: 3, platform: 'openai', extra: { subscription: { usable_group_ids: [10] } } })
    givenGroupRows([openai, composite, standard], [openai, composite, standard,
      makeGroup({ id: 10, platform: 'openai' }), makeGroup({ id: 20, platform: 'anthropic' }),
      makeGroup({ id: 30, platform: 'openai', status: 'inactive' }),
    ])
    const wrapper = mountGroupsView(true)
    await flushPromises()
    await wrapper.get('[data-group-id="1"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    let scope = wrapper.get('[data-testid="edit-usable-groups"]')
    expect(scope.find('input[value="10"]').exists()).toBe(true)
    expect(scope.find('input[value="20"]').exists()).toBe(false)
    expect(scope.find('input[value="30"]').exists()).toBe(false)
    expect(scope.find('[data-testid="edit-remove-usable-group-20"]').exists()).toBe(true)
    await wrapper.get('[data-testid="dialog-close"]').trigger('click')
    await wrapper.get('[data-group-id="2"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    scope = wrapper.get('[data-testid="edit-usable-groups"]')
    expect((scope.get('input[value="10"]').element as HTMLInputElement).checked).toBe(true)
    expect((scope.get('input[value="20"]').element as HTMLInputElement).checked).toBe(true)
    await wrapper.get('[data-testid="dialog-close"]').trigger('click')
    await wrapper.get('[data-group-id="3"] [data-column="actions"] [data-testid="group-edit"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-usable-groups"]').exists()).toBe(false)
    await wrapper.get('#edit-group-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateGroup.mock.calls[0][1].extra.subscription).not.toHaveProperty('usable_group_ids')
    wrapper.unmount()
  })

  it('offers Kiro as a composite route target platform', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    expect((wrapper.vm as any).compositeRoutePlatformOptions).toContainEqual({
      value: 'kiro',
      label: 'Kiro'
    })
  })

  it('requests inactive groups explicitly when opening the full sort modal', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    getAllGroups.mockClear()
    getAllGroups.mockResolvedValue([
      makeGroup({ id: 1, name: 'Active Group', status: 'active', sort_order: 20 }),
      makeGroup({ id: 2, name: 'Inactive Group', status: 'inactive', sort_order: 10 })
    ])

    await (wrapper.vm as any).openSortModal()
    await flushPromises()

    expect(getAllGroups).toHaveBeenCalledWith({ include_inactive: true })
    expect((wrapper.vm as any).sortableGroups.map((group: AdminGroup) => group.id)).toEqual([2, 1])
  })

  it('keeps the virtual group filter compact without a search field or wide dropdown', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const virtualGroupSelect = wrapper.findAllComponents({ name: 'Select' })[3]

    expect(virtualGroupSelect.props('searchable')).toBeFalsy()
    expect(virtualGroupSelect.props('dropdownMatchTrigger')).toBe(true)
    expect(virtualGroupSelect.classes()).toContain('w-40')
    expect(virtualGroupSelect.classes()).toContain('sm:w-44')
    expect(virtualGroupSelect.classes()).not.toContain('w-52')
  })

  it('keeps virtual group filtering on the paginated group list path', async () => {
    listVirtualGroups.mockResolvedValue([makeVirtualGroup({ id: 'vg-ops', group_ids: [2] })])
    const wrapper = mountGroupsView()
    await flushPromises()

    ;(wrapper.vm as any).filters.virtual_group_id = 'vg-ops'
    listGroups.mockClear()
    listGroups.mockResolvedValue({
      items: [
        makeGroup({ id: 1, status: 'active', sort_order: 10 }),
        makeGroup({ id: 2, status: 'inactive', sort_order: 20 })
      ],
      total: 2,
      page: 1,
      page_size: 200,
      pages: 1
    })

    await (wrapper.vm as any).loadGroups()
    await flushPromises()

    expect(listGroups).toHaveBeenCalledWith(
      1,
      200,
      expect.objectContaining({ sort_by: 'sort_order', sort_order: 'asc' }),
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
    expect((wrapper.vm as any).groups.map((group: AdminGroup) => group.id)).toEqual([2])
  })

  it('renders the model allowlist and requests Gemini candidates for both create and edit dialogs', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()
    const vm = wrapper.vm as any
    vm.showCreateModal = true
    vm.createForm.platform = 'gemini'
    await flushPromises()
    expect(wrapper.text()).toContain('admin.groups.modelAllowlist.title')
    expect(wrapper.text()).toContain('admin.groups.modelAllowlist.hint')
    expect(getModelAllowlistCandidates).toHaveBeenCalledWith(0, 'gemini')
    getModelAllowlistCandidates.mockClear()
    vm.showCreateModal = false
    await vm.handleEdit(makeGroup({ platform: 'gemini' }))
    await flushPromises()
    expect(wrapper.text()).toContain('admin.groups.modelAllowlist.title')
    expect(wrapper.text()).toContain('admin.groups.modelAllowlist.hint')
    expect(getModelAllowlistCandidates).toHaveBeenCalledWith(1, 'gemini')
    wrapper.unmount()
  })

  it('creates image token billing settings and keeps fallback prices editable', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()
    const vm = wrapper.vm as any
    vm.showCreateModal = true
    vm.createForm.name = 'Token images'
    vm.createForm.platform = 'openai'
    await wrapper.vm.$nextTick()
    expect(vm.createForm.extra.image_token_billing_enabled).toBe(false)
    await wrapper.get('[data-test="create-image-token-billing"]').setValue(true)
    expect(wrapper.text()).toContain('admin.groups.imageTokenBillingHint')
    const price = wrapper.get('[data-test="create-image-price-1k"]')
    expect(price.attributes('disabled')).toBeUndefined()
    await price.setValue('0.02')
    await vm.handleCreateGroup()
    expect(createGroup).toHaveBeenCalledWith(expect.objectContaining({
      image_price_1k: 0.02,
      extra: expect.objectContaining({ image_token_billing_enabled: true })
    }))
  })

  it('edits image token billing and submits explicit false while preserving unknown extra', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()
    const vm = wrapper.vm as any
    await vm.handleEdit(makeGroup({
      platform: 'openai',
      image_price_1k: 0.03,
      extra: {
        image_token_billing_enabled: true,
        future_root: { enabled: true },
        subscription: { future_subscription: 'keep' }
      }
    }))
    await wrapper.vm.$nextTick()
    expect(vm.editForm.extra.image_token_billing_enabled).toBe(true)
    await wrapper.get('[data-test="edit-image-token-billing"]').setValue(false)
    await vm.handleUpdateGroup()
    expect(updateGroup).toHaveBeenCalledWith(1, expect.objectContaining({
      image_price_1k: 0.03,
      extra: expect.objectContaining({
        image_token_billing_enabled: false,
        future_root: { enabled: true },
        subscription: expect.objectContaining({ future_subscription: 'keep' })
      })
    }))
  })

  it('creates subscription groups with nested concurrency and request reset defaults', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    vm.showCreateModal = true
    vm.createForm.name = 'Subscription Group'
    vm.createForm.subscription_type = 'subscription'
    await wrapper.vm.$nextTick()

    expect(vm.createForm.extra).toEqual({
      image_token_billing_enabled: false,
      subscription: {
        reset_type: 'request',
        concurrency: 0,
        actual_cost_multiplier: null
      }
    })
    expect(wrapper.text()).toContain('admin.groups.subscription.concurrency')
    expect(wrapper.text()).toContain('admin.groups.subscription.resetType')
    expect(wrapper.text()).toContain('admin.groups.subscription.resetRequestHint')
    const input = wrapper.find('[data-test="create-subscription-concurrency"]')
    expect(input.exists()).toBe(true)
    expect(input.attributes('min')).toBe('0')
    expect(input.attributes('step')).toBe('1')
    const actualCostMultiplierInput = wrapper.find(
      '[data-test="create-subscription-actual-cost-multiplier"]'
    )
    expect(actualCostMultiplierInput.exists()).toBe(true)
    expect(actualCostMultiplierInput.attributes('min')).toBe('0')

    await input.setValue('7')
    await actualCostMultiplierInput.setValue('0')
    await vm.handleCreateGroup()
    await flushPromises()

    expect(createGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Subscription Group',
        subscription_type: 'subscription',
        extra: {
          image_token_billing_enabled: false,
          subscription: {
            reset_type: 'request',
            concurrency: 7,
            actual_cost_multiplier: 0
          }
        },
        subscription_concurrency: 7
      })
    )
  })

  it('submits natural calendar reset mode for subscription groups', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    vm.showCreateModal = true
    vm.createForm.name = 'Calendar Subscription Group'
    vm.createForm.subscription_type = 'subscription'
    vm.createForm.extra.subscription.reset_type = 'calendar'
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('admin.groups.subscription.resetCalendarHint')
    expect(vm.subscriptionResetTypeOptions).toEqual([
      {
        value: 'request',
        label: 'admin.groups.subscription.resetRequest'
      },
      {
        value: 'calendar',
        label: 'admin.groups.subscription.resetCalendar'
      },
      {
        value: 'purchase',
        label: 'admin.groups.subscription.resetPurchase'
      }
    ])

    await vm.handleCreateGroup()
    await flushPromises()

    expect(createGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        extra: {
          image_token_billing_enabled: false,
          subscription: {
            reset_type: 'calendar',
            concurrency: 0,
            actual_cost_multiplier: null
          }
        }
      })
    )
  })

  it('submits and restores purchase-anchored reset mode', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    vm.showCreateModal = true
    vm.createForm.name = 'Purchase Subscription Group'
    vm.createForm.subscription_type = 'subscription'
    vm.createForm.extra.subscription.reset_type = 'purchase'
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('admin.groups.subscription.resetPurchaseHint')
    await vm.handleCreateGroup()
    await flushPromises()
    expect(createGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        extra: {
          image_token_billing_enabled: false,
          subscription: {
            reset_type: 'purchase',
            concurrency: 0,
            actual_cost_multiplier: null
          }
        }
      })
    )

    await vm.handleEdit(makeGroup({
      id: 10,
      name: 'Purchase Subscription Group',
      subscription_type: 'subscription',
      extra: {
        image_token_billing_enabled: false,
        subscription: {
          reset_type: 'purchase',
          concurrency: 2
        }
      }
    }))
    await flushPromises()

    expect(vm.editForm.extra.subscription.reset_type).toBe('purchase')
    expect(wrapper.text()).toContain('admin.groups.subscription.resetPurchaseHint')
    await vm.handleUpdateGroup()
    await flushPromises()
    expect(updateGroup).toHaveBeenCalledWith(
      10,
      expect.objectContaining({
        extra: {
          image_token_billing_enabled: false,
          subscription: {
            reset_type: 'purchase',
            concurrency: 2,
            actual_cost_multiplier: null
          }
        }
      })
    )
  })

  it('prefills nested subscription settings and gives extra precedence when editing', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    await vm.handleEdit(makeGroup({
      id: 9,
      name: 'Subscription Group',
      subscription_type: 'subscription',
      subscription_concurrency: 3,
      extra: {
        image_token_billing_enabled: false,
        future_top_level: { enabled: true },
        subscription: {
          reset_type: 'calendar',
          concurrency: 4,
          actual_cost_multiplier: 0.5,
          future_subscription_field: 'keep'
        }
      }
    }))
    await flushPromises()

    expect(vm.editForm.extra).toEqual({
      image_token_billing_enabled: false,
      future_top_level: { enabled: true },
      subscription: {
        reset_type: 'calendar',
        concurrency: 4,
        actual_cost_multiplier: 0.5,
        future_subscription_field: 'keep'
      }
    })
    expect(wrapper.text()).toContain('admin.groups.subscription.concurrency')
    expect(wrapper.text()).toContain('admin.groups.subscription.resetCalendarHint')
    const input = wrapper.find('[data-test="edit-subscription-concurrency"]')
    expect(input.exists()).toBe(true)
    expect((input.element as HTMLInputElement).value).toBe('4')
    const actualCostMultiplierInput = wrapper.find(
      '[data-test="edit-subscription-actual-cost-multiplier"]'
    )
    expect((actualCostMultiplierInput.element as HTMLInputElement).value).toBe('0.5')

    await input.setValue('5')
    await actualCostMultiplierInput.setValue('')
    expect(vm.editForm.extra.future_top_level).toEqual({ enabled: true })
    expect(vm.editForm.extra.subscription.future_subscription_field).toBe('keep')

    await vm.handleUpdateGroup()
    await flushPromises()

    expect(updateGroup).toHaveBeenCalledWith(
      9,
      expect.objectContaining({
        subscription_type: 'subscription',
        extra: {
          image_token_billing_enabled: false,
          future_top_level: { enabled: true },
          subscription: {
            reset_type: 'calendar',
            concurrency: 5,
            actual_cost_multiplier: null,
            future_subscription_field: 'keep'
          }
        },
        subscription_concurrency: 5
      })
    )
  })

  it('falls back to legacy subscription concurrency and request reset defaults', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    await vm.handleEdit(makeGroup({
      subscription_type: 'subscription',
      subscription_concurrency: 3,
      extra: undefined
    }))
    await flushPromises()

    expect(vm.editForm.extra).toEqual({
      image_token_billing_enabled: false,
      subscription: {
        reset_type: 'request',
        concurrency: 3,
        actual_cost_multiplier: null
      }
    })
  })

  it('hides subscription concurrency for non-subscription groups', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    expect(wrapper.find('[data-test="create-subscription-concurrency"]').exists()).toBe(false)

    const vm = wrapper.vm as any
    await vm.handleEdit(makeGroup({ subscription_type: 'standard' }))
    await flushPromises()

    expect(wrapper.find('[data-test="edit-subscription-concurrency"]').exists()).toBe(false)
  })

  it('preserves the existing default mapped model when editing a group', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    await vm.handleEdit(makeGroup({
      id: 7,
      default_mapped_model: 'gpt-4.1-mini'
    }))
    await flushPromises()

    expect(vm.editForm.default_mapped_model).toBe('gpt-4.1-mini')

    await vm.handleUpdateGroup()
    await flushPromises()

    expect(updateGroup).toHaveBeenCalledWith(
      7,
      expect.objectContaining({
        default_mapped_model: 'gpt-4.1-mini'
      })
    )
  })

  it('sends exact OpenAI messages dispatch mappings in the update payload', async () => {
    const wrapper = mountGroupsView()
    await flushPromises()

    const vm = wrapper.vm as any
    await vm.handleEdit(makeGroup({
      id: 8,
      platform: 'openai',
      allow_messages_dispatch: true,
      messages_dispatch_model_config: {
        opus_mapped_model: 'gpt-5.4',
        sonnet_mapped_model: 'gpt-5.3-codex',
        haiku_mapped_model: 'gpt-5.4-mini',
        exact_model_mappings: {
          'claude-sonnet-4-5-20250929': 'gpt-5.4-mini-high'
        }
      }
    }))
    await flushPromises()

    await vm.handleUpdateGroup()
    await flushPromises()

    expect(updateGroup).toHaveBeenCalledWith(
      8,
      expect.objectContaining({
        allow_messages_dispatch: true,
        messages_dispatch_model_config: {
          opus_mapped_model: 'gpt-5.4',
          sonnet_mapped_model: 'gpt-5.3-codex',
          haiku_mapped_model: 'gpt-5.4-mini',
          exact_model_mappings: {
            'claude-sonnet-4-5-20250929': 'gpt-5.4-mini-high'
          }
        }
      })
    )
  })
})
