import { defineComponent } from 'vue'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AdminGroup } from '@/types'
import GroupsView from '@/views/admin/GroupsView.vue'
import { adminAPI } from '@/api/admin'

const {
  listGroups,
  duplicateGroup,
  getLiveCapability,
  updateGroup,
  getModelAllowlistCandidates,
  getUsageSummary,
  getCapacitySummary,
  listVirtualGroups,
  showSuccess,
  showError
} = vi.hoisted(() => ({
  listGroups: vi.fn(),
  duplicateGroup: vi.fn(),
  getLiveCapability: vi.fn(),
  updateGroup: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  listVirtualGroups: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

const authState = vi.hoisted(() => ({ isSimpleMode: false }))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      list: listGroups,
      duplicate: duplicateGroup,
      getLiveCapability,
      getModelAllowlistCandidates,
      getUsageSummary,
      getCapacitySummary,
      getAll: vi.fn(),
      listCompositeRoutes: vi.fn(),
      create: vi.fn(),
      update: updateGroup,
      delete: vi.fn(),
      updateSortOrder: vi.fn()
    },
    virtualGroups: {
      list: listVirtualGroups
    },
    accounts: {
      list: vi.fn(),
      getById: vi.fn()
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => authState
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
    useI18n: () => ({ t: (key: string) => key })
  }
})

const sourceGroup: AdminGroup = {
  id: 42,
  name: 'Primary',
  description: null,
  platform: 'openai',
  rate_multiplier: 1,
  rpm_limit: 0,
  is_exclusive: false,
  status: 'active',
  subscription_type: 'standard',
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  allow_image_generation: false,
  allow_batch_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  batch_image_discount_multiplier: 0.5,
  batch_image_hold_multiplier: 0.6,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  video_rate_independent: false,
  video_rate_multiplier: 1,
  video_price_480p: null,
  video_price_720p: null,
  video_price_1080p: null,
  web_search_price_per_call: null,
  peak_rate_enabled: false,
  peak_start: '',
  peak_end: '',
  peak_rate_multiplier: 1,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  default_mapped_model: '',
  messages_dispatch_model_config: undefined,
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: '2026-07-16T00:00:00Z',
  updated_at: '2026-07-16T00:00:00Z',
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: true,
  supported_model_scopes: [],
  account_count: 1,
  active_account_count: 1,
  rate_limited_account_count: 0,
  model_allowlist: undefined,
  sort_order: 10
}

const AppLayoutStub = defineComponent({
  template: '<main><slot /></main>'
})

const TablePageLayoutStub = defineComponent({
  template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>'
})

const DataTableStub = defineComponent({
  props: {
    data: { type: Array, default: () => [] },
    columns: { type: Array, default: () => [] },
    loading: { type: Boolean, default: false }
  },
  template: '<div><div v-for="row in data" :key="row.id" :data-group-id="row.id"><slot name="cell-status" :value="row.status" /><div data-testid="group-row-actions"><slot name="cell-actions" :row="row" /></div></div></div>'
})

const BaseDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false }
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

enableAutoUnmount(afterEach)

function mountView(stubTeleport = true) {
  return mount(GroupsView, {
    attachTo: document.body,
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        Pagination: true,
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        EmptyState: true,
        Select: true,
        PlatformIcon: true,
        Icon: true,
        GroupCapacityBadge: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        VueDraggable: true,
        Teleport: stubTeleport
      }
    }
  })
}

async function openMenu(wrapper: ReturnType<typeof mountView>, index = 0) {
  await wrapper.findAll('[data-testid="group-more"]')[index]!.trigger('click')
  await flushPromises()
}

describe('GroupsView group actions', () => {
  beforeEach(() => {
    authState.isSimpleMode = false
    localStorage.clear()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    for (const fn of [
      listGroups,
      duplicateGroup,
      getLiveCapability,
      updateGroup,
      getModelAllowlistCandidates,
      getUsageSummary,
      getCapacitySummary,
      listVirtualGroups,
      showSuccess,
      showError
    ]) {
      fn.mockReset()
    }

    listGroups.mockResolvedValue({
      items: [{ ...sourceGroup }],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    duplicateGroup.mockResolvedValue({
      ...sourceGroup,
      id: 43,
      name: 'Primary (Copy)',
      status: 'inactive'
    })
    getModelAllowlistCandidates.mockResolvedValue([])
    getUsageSummary.mockResolvedValue([])
    getCapacitySummary.mockResolvedValue([])
    getLiveCapability.mockResolvedValue({ supported: false })
    listVirtualGroups.mockResolvedValue([])
    vi.mocked(adminAPI.groups.getAll).mockReset().mockResolvedValue([])
    vi.mocked(adminAPI.groups.delete).mockReset().mockResolvedValue(undefined)
    vi.mocked(adminAPI.groups.listCompositeRoutes).mockReset().mockResolvedValue([])
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each([
    ['active', 'inactive', 'admin.users.disable'],
    ['inactive', 'active', 'admin.users.enable']
  ] as const)('places the %s status action first and submits only the next status', async (status, nextStatus, label) => {
    listGroups.mockResolvedValue({ items: [{ ...sourceGroup, status }], total: 1, page: 1, page_size: 20, pages: 1 })
    updateGroup.mockResolvedValue({ ...sourceGroup, status: nextStatus })
    const wrapper = mountView()
    await flushPromises()

    const button = wrapper.get('[data-testid="group-toggle-status"]')
    expect(button.element.parentElement?.firstElementChild).toBe(button.element)
    expect(button.text()).toBe(label)
    const actions = wrapper.get('[data-group-id="42"] [data-testid="group-row-actions"]').findAll('button')
    expect(actions.map(action => action.attributes('data-testid'))).toEqual(['group-toggle-status', 'group-edit', 'group-more'])
    expect(button.classes()).toContain(status === 'active' ? 'text-red-600' : 'text-green-600')
    expect(button.classes()).not.toContain('text-gray-500')
    expect(actions[2]!.text()).toBe('common.more')
    expect(actions[2]!.get('icon-stub').attributes('name')).toBe('more')
    const initialIndexCalls = vi.mocked(adminAPI.groups.getAll).mock.calls.length
    await button.trigger('click')
    await flushPromises()

    expect(updateGroup).toHaveBeenCalledWith(42, { status: nextStatus })
    expect(showSuccess).toHaveBeenCalledWith('admin.groups.groupUpdated')
    expect(listGroups).toHaveBeenCalledTimes(1)
    expect(vi.mocked(adminAPI.groups.getAll)).toHaveBeenCalledTimes(initialIndexCalls)
    expect(wrapper.get('[data-group-id="42"]').text()).toContain(`admin.accounts.status.${nextStatus}`)
    expect(button.text()).toBe(nextStatus === 'active' ? 'admin.users.disable' : 'admin.users.enable')
    expect(button.classes()).toContain(nextStatus === 'active' ? 'text-red-600' : 'text-green-600')
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(false)
    wrapper.unmount()
  })

  it('locks only the selected status action while its request is pending', async () => {
    let resolveUpdate!: (value: AdminGroup) => void
    updateGroup.mockImplementationOnce(() => new Promise<AdminGroup>((resolve) => { resolveUpdate = resolve }))
    listGroups.mockResolvedValue({ items: [{ ...sourceGroup }, { ...sourceGroup, id: 43 }], total: 2, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    await flushPromises()
    const buttons = wrapper.findAll('[data-testid="group-toggle-status"]')
    void buttons[0]!.trigger('click')
    void buttons[0]!.trigger('click')
    await wrapper.vm.$nextTick()

    expect(updateGroup).toHaveBeenCalledTimes(1)
    expect(buttons[0]!.attributes('disabled')).toBeDefined()
    expect(buttons[1]!.attributes('disabled')).toBeUndefined()
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(false)
    expect(wrapper.get('[data-group-id="42"]').text()).toContain('admin.accounts.status.active')
    resolveUpdate({ ...sourceGroup, status: 'inactive' })
    await flushPromises()
    expect(buttons[0]!.attributes('disabled')).toBeUndefined()
    expect(wrapper.findAll('[data-group-id]').map(row => row.attributes('data-group-id'))).toEqual(['42', '43'])
    expect(wrapper.get('[data-group-id="42"]').text()).toContain('admin.accounts.status.inactive')
    expect(wrapper.get('[data-group-id="43"]').text()).toContain('admin.accounts.status.active')
    expect(listGroups).toHaveBeenCalledTimes(1)
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(false)
    wrapper.unmount()
  })

  it('does not report success when the returned status does not match the requested change', async () => {
    updateGroup.mockResolvedValueOnce(sourceGroup)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="group-toggle-status"]').trigger('click')
    await flushPromises()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.groups.failedToUpdate')
    expect(listGroups).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="group-toggle-status"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('preserves the status and restores the action when updating fails', async () => {
    updateGroup.mockRejectedValueOnce({ message: 'status update failed' })
    const wrapper = mountView()
    await flushPromises()
    const button = wrapper.get('[data-testid="group-toggle-status"]')
    const initialIndexCalls = vi.mocked(adminAPI.groups.getAll).mock.calls.length
    await button.trigger('click')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('status update failed')
    expect(vi.mocked(adminAPI.groups.getAll)).toHaveBeenCalledTimes(initialIndexCalls)
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(false)
    expect(wrapper.get('[data-group-id="42"]').text()).toContain('admin.accounts.status.active')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(listGroups).toHaveBeenCalledTimes(1)
    expect(button.text()).toBe('admin.users.disable')
    expect(button.attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('duplicates the selected group, reports success, and refreshes the list', async () => {
    const wrapper = mountView()
    await flushPromises()

    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-duplicate"]').trigger('click')
    await flushPromises()

    expect(duplicateGroup).toHaveBeenCalledTimes(1)
    expect(duplicateGroup).toHaveBeenCalledWith(42)
    expect(showSuccess).toHaveBeenCalledWith('admin.groups.duplicateSuccess')
    expect(listGroups).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('hides advanced group actions in simple mode', async () => {
    authState.isSimpleMode = true
    const compositeGroup = { ...sourceGroup, platform: 'composite' }
    listGroups.mockResolvedValueOnce({ items: [compositeGroup], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="group-toggle-status"]').exists()).toBe(false)
    expect(updateGroup).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="group-row-actions"]').findAll('button').map(button => button.attributes('data-testid'))).toEqual(['group-edit', 'group-more'])
    await openMenu(wrapper)
    expect(wrapper.get('[data-testid="group-action-menu"]').findAll('[role="menuitem"]').map(button => button.attributes('data-testid'))).toEqual(['group-delete'])
    expect(wrapper.find('[data-testid="group-duplicate"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-composite-routes"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-rate-multipliers"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-rpm-overrides"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('guards an already-rendered status action after entering simple mode', async () => {
    const wrapper = mountView()
    await flushPromises()
    const button = wrapper.get('[data-testid="group-toggle-status"]')
    authState.isSimpleMode = true
    await button.trigger('click')
    await flushPromises()
    expect(updateGroup).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(listGroups).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('ignores repeated clicks while the duplicate request is in flight', async () => {
    let resolveDuplicate!: (value: AdminGroup) => void
    duplicateGroup.mockImplementationOnce(
      () => new Promise<AdminGroup>((resolve) => { resolveDuplicate = resolve })
    )
    const wrapper = mountView()
    await flushPromises()

    await openMenu(wrapper)
    const button = wrapper.get('[data-testid="group-duplicate"]')
    await button.trigger('click')
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    await openMenu(wrapper)

    expect(duplicateGroup).toHaveBeenCalledTimes(1)
    const pendingButton = wrapper.get('[data-testid="group-duplicate"]')
    expect(pendingButton.attributes('disabled')).toBeDefined()
    expect(pendingButton.attributes('title')).toBe('admin.groups.duplicating')
    await pendingButton.trigger('click')
    expect(duplicateGroup).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="group-action-menu"]').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)

    resolveDuplicate({ ...sourceGroup, id: 43, name: 'Primary (Copy)', status: 'inactive' })
    await flushPromises()
    await openMenu(wrapper)
    expect(wrapper.get('[data-testid="group-duplicate"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('shows the API error and restores the action when duplication fails', async () => {
    duplicateGroup.mockRejectedValueOnce(new Error('duplicate failed'))
    const wrapper = mountView()
    await flushPromises()

    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-duplicate"]').trigger('click')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('duplicate failed')
    await openMenu(wrapper)
    expect(wrapper.get('[data-testid="group-duplicate"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('does not report a successful duplicate as failed when the refresh fails', async () => {
    listGroups
      .mockResolvedValueOnce({
        items: [{ ...sourceGroup }],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1
      })
      .mockRejectedValueOnce(new Error('refresh failed'))
    const wrapper = mountView()
    await flushPromises()

    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-duplicate"]').trigger('click')
    await flushPromises()

    expect(showSuccess).toHaveBeenCalledWith('admin.groups.duplicateSuccess')
    expect(showError).toHaveBeenCalledWith('admin.groups.failedToLoad')
    expect(showError).not.toHaveBeenCalledWith('admin.groups.duplicateFailed')
    wrapper.unmount()
  })

  it('keeps the current filtered row, pagination and sort when its status changes', async () => {
    updateGroup.mockResolvedValueOnce({ ...sourceGroup, status: 'inactive' })
    const wrapper = mountView()
    await flushPromises()
    const vm = wrapper.vm as unknown as {
      filters: { status: string }; pagination: { page: number }; sortState: { sort_by: string; sort_order: string }; completeGroups: AdminGroup[]
    }
    vm.filters.status = 'active'
    vm.pagination.page = 3
    vm.sortState.sort_by = 'name'
    vm.sortState.sort_order = 'desc'
    vm.completeGroups = [{ ...sourceGroup }]
    const row = wrapper.get('[data-group-id="42"]').element
    const initialIndexCalls = vi.mocked(adminAPI.groups.getAll).mock.calls.length
    await wrapper.get('[data-testid="group-toggle-status"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-group-id="42"]').element).toBe(row)
    expect(vm.filters.status).toBe('active')
    expect(vm.pagination.page).toBe(3)
    expect(vm.sortState).toEqual({ sort_by: 'name', sort_order: 'desc' })
    expect(vm.completeGroups[0]!.status).toBe('inactive')
    expect(listGroups).toHaveBeenCalledTimes(1)
    expect(vi.mocked(adminAPI.groups.getAll)).toHaveBeenCalledTimes(initialIndexCalls)
    expect(wrapper.getComponent(DataTableStub).props('loading')).toBe(false)
    wrapper.unmount()
  })

  it('preserves a confirmed status when an older full-index request finishes later', async () => {
    let resolveIndex!: (groups: AdminGroup[]) => void
    vi.mocked(adminAPI.groups.getAll).mockReturnValueOnce(new Promise<AdminGroup[]>((resolve) => { resolveIndex = resolve }))
    updateGroup.mockResolvedValueOnce({ ...sourceGroup, status: 'inactive' })
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="group-toggle-status"]').trigger('click')
    await flushPromises()
    resolveIndex([{ ...sourceGroup, name: 'Index metadata', status: 'active' }])
    await flushPromises()
    const vm = wrapper.vm as unknown as { completeGroups: AdminGroup[] }
    expect(vm.completeGroups[0]).toMatchObject({ id: 42, name: 'Index metadata', status: 'inactive' })
    expect(wrapper.get('[data-group-id="42"]').text()).toContain('admin.accounts.status.inactive')
    expect(adminAPI.groups.getAll).toHaveBeenCalledTimes(1)
    expect(listGroups).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('opens existing rate and RPM editors from the menu', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="group-duplicate"]').exists()).toBe(false)
    await openMenu(wrapper)
    expect(wrapper.get('[data-testid="group-action-menu"]').findAll('[role="menuitem"]').map(item => item.attributes('data-testid'))).toEqual([
      'group-duplicate', 'group-rate-multipliers', 'group-rpm-overrides', 'group-delete'
    ])
    await wrapper.get('[data-testid="group-rate-multipliers"]').trigger('click')
    const rates = wrapper.getComponent({ name: 'GroupRateMultipliersModal' })
    expect(rates.props('show')).toBe(true)
    expect(rates.props('group')).toMatchObject({ id: 42 })
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    rates.vm.$emit('close')
    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-rpm-overrides"]').trigger('click')
    const rpm = wrapper.getComponent({ name: 'GroupRPMOverridesModal' })
    expect(rpm.props('show')).toBe(true)
    expect(rpm.props('group')).toMatchObject({ id: 42 })
    wrapper.unmount()
  })

  it('exposes composite routes only for composite groups and runs the existing loader', async () => {
    listGroups.mockResolvedValueOnce({ items: [{ ...sourceGroup, platform: 'composite' }], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mountView()
    await flushPromises()
    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-composite-routes"]').trigger('click')
    await flushPromises()
    expect(adminAPI.groups.listCompositeRoutes).toHaveBeenCalledWith(42)
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps deletion separated and requires the existing confirmation', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openMenu(wrapper)
    const menu = wrapper.get('[data-testid="group-action-menu"]')
    expect(menu.get('[role="separator"]').exists()).toBe(true)
    await menu.get('[data-testid="group-delete"]').trigger('click')
    const confirmation = wrapper.findAllComponents({ name: 'ConfirmDialog' }).find(dialog => dialog.props('title') === 'admin.groups.deleteGroup')!
    expect(confirmation.props('show')).toBe(true)
    expect(adminAPI.groups.delete).not.toHaveBeenCalled()
    confirmation.vm.$emit('cancel')
    await flushPromises()
    expect(adminAPI.groups.delete).not.toHaveBeenCalled()
    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-delete"]').trigger('click')
    confirmation.vm.$emit('confirm')
    await flushPromises()
    expect(adminAPI.groups.delete).toHaveBeenCalledWith(42)
    wrapper.unmount()
  })

  it('teleports a measured menu above a bottom-edge trigger and supports keyboard focus', async () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.testid === 'group-more') return new DOMRect(window.innerWidth - 44, window.innerHeight - 44, 40, 40)
      if (this.dataset.testid === 'group-action-menu') return new DOMRect(0, 0, 208, 240)
      return new DOMRect()
    })
    const wrapper = mountView(false)
    await flushPromises()
    const trigger = wrapper.get('[data-testid="group-more"]')
    await openMenu(wrapper)
    const menuElement = document.body.querySelector<HTMLElement>('[data-testid="group-action-menu"]')!
    const menu = new DOMWrapper(menuElement)
    expect(wrapper.element.contains(menuElement)).toBe(false)
    expect(menuElement.style.top).toBe(`${window.innerHeight - 288}px`)
    expect(menuElement.style.left).toBe(`${window.innerWidth - 216}px`)
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(document.activeElement).toBe(menu.get('[data-testid="group-duplicate"]').element)
    await menu.get('[data-testid="group-duplicate"]').trigger('keydown', { key: 'ArrowDown' })
    expect(document.activeElement).toBe(menu.get('[data-testid="group-rate-multipliers"]').element)
    await menu.get('[data-testid="group-rate-multipliers"]').trigger('keydown', { key: 'End' })
    expect(document.activeElement).toBe(menu.get('[data-testid="group-delete"]').element)
    await menu.get('[data-testid="group-delete"]').trigger('keydown', { key: 'Escape' })
    expect(document.body.querySelector('[data-testid="group-action-menu"]')).toBeNull()
    expect(document.activeElement).toBe(trigger.element)
    expect(trigger.attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('limits a tall menu to available viewport space and keeps its own scrolling usable', async () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.testid === 'group-more') return new DOMRect(0, window.innerHeight / 2, 40, 40)
      if (this.dataset.testid === 'group-action-menu') return new DOMRect(0, 0, 208, 2000)
      return new DOMRect()
    })
    const wrapper = mountView()
    await flushPromises()
    await openMenu(wrapper)
    const menu = wrapper.get('[data-testid="group-action-menu"]')
    const element = menu.element as HTMLElement
    expect(element.style.left).toBe('8px')
    expect(element.style.top).toBe('8px')
    expect(Number.parseFloat(element.style.maxHeight)).toBeLessThan(window.innerHeight - 16)
    await menu.trigger('scroll')
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(true)
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('closes on outside clicks, resize, repeated trigger clicks, and Tab', async () => {
    const wrapper = mountView()
    await flushPromises()
    await openMenu(wrapper)
    document.body.click()
    await flushPromises()
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    await openMenu(wrapper)
    window.dispatchEvent(new Event('resize'))
    await flushPromises()
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    await openMenu(wrapper)
    await wrapper.get('[data-testid="group-more"]').trigger('click')
    expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
    for (const shiftKey of [false, true]) {
      await openMenu(wrapper)
      const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
      wrapper.get('[data-testid="group-duplicate"]').element.dispatchEvent(event)
      await wrapper.vm.$nextTick()
      expect(wrapper.find('[data-testid="group-action-menu"]').exists()).toBe(false)
      expect(document.activeElement).toBe(wrapper.get('[data-testid="group-more"]').element)
      expect(event.defaultPrevented).toBe(false)
    }
    wrapper.unmount()
  })

  it('shows the standardized API message when updating a group fails', async () => {
    updateGroup.mockRejectedValueOnce({
      status: 409,
      code: 409,
      message: 'group name already exists',
      reason: 'GROUP_EXISTS'
    })
    const wrapper = mountView()
    await flushPromises()

    const editButton = wrapper.findAll('button').find((button) => button.text() === 'common.edit')
    expect(editButton).toBeTruthy()
    await editButton!.trigger('click')
    await flushPromises()
    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()

    expect(updateGroup).toHaveBeenCalledTimes(1)
    expect(showError).toHaveBeenCalledWith('group name already exists')
    wrapper.unmount()
  })

  it('loads, edits, and saves custom reasoning multipliers for group pricing', async () => {
    const group = {
      ...sourceGroup,
      model_pricing: [{
        platform: 'openai', models: ['example-model'], billing_mode: 'token',
        input_price: 3e-6, output_price: 15e-6, cache_write_price: null, cache_read_price: null,
        image_input_price: null, image_output_price: null, per_request_price: null,
        reasoning_effort_multipliers: { high: 1.5, max: 3 }, intervals: [], time_pricing: null,
      }],
    }
    listGroups.mockResolvedValue({ items: [group], total: 1, page: 1, page_size: 20, pages: 1 })
    updateGroup.mockResolvedValue(group)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === 'common.edit')!.trigger('click')
    await flushPromises()

    expect(wrapper.get<HTMLInputElement>('[data-reasoning-effort="high"]').element.value).toBe('1.5')
    await wrapper.get('[data-reasoning-effort="high"]').setValue('0.5')
    await wrapper.get('[data-reasoning-effort="max"]').setValue('')
    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(updateGroup).toHaveBeenCalledWith(42, expect.objectContaining({
      model_pricing: [expect.objectContaining({ reasoning_effort_multipliers: { high: 0.5 } })],
    }))
    wrapper.unmount()
  })

  it('blocks saving an invalid group reasoning multiplier and allows clearing it', async () => {
    const group = {
      ...sourceGroup,
      model_pricing: [{
        platform: 'openai', models: ['example-model'], billing_mode: 'token',
        input_price: 3e-6, output_price: 15e-6, cache_write_price: null, cache_read_price: null,
        image_input_price: null, image_output_price: null, per_request_price: null,
        reasoning_effort_multipliers: { high: 1.5 }, intervals: [], time_pricing: null,
      }],
    }
    listGroups.mockResolvedValue({ items: [group], total: 1, page: 1, page_size: 20, pages: 1 })
    updateGroup.mockResolvedValue(group)
    const wrapper = mountView()
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === 'common.edit')!.trigger('click')
    await flushPromises()

    await wrapper.get('[data-reasoning-effort="high"]').setValue('0')
    await wrapper.get('#edit-group-form').trigger('submit')
    expect(updateGroup).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith(expect.stringContaining('reasoningEffortMultiplierPositive'))

    await wrapper.get('[data-testid="reasoning-effort-multipliers"] button').trigger('click')
    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(updateGroup).toHaveBeenCalledWith(42, expect.objectContaining({
      model_pricing: [expect.objectContaining({ reasoning_effort_multipliers: null })],
    }))
    wrapper.unmount()
  })

  it('updates manifest controls immediately and submits the displayed selection', async () => {
    vi.useFakeTimers()
    vi.mocked(adminAPI.accounts.list).mockResolvedValue({
      items: [{ id: 5, name: 'Manifest account' }]
    } as never)
    updateGroup.mockResolvedValue(sourceGroup)
    const wrapper = mountView()
    try {
      await flushPromises()
      const editButton = wrapper.findAll('button').find((button) => button.text() === 'common.edit')!
      await editButton.trigger('click')
      await flushPromises()

      const toggle = wrapper.get('[data-testid="codex-manifest-toggle"]')
      await toggle.trigger('click')
      expect(toggle.attributes('aria-checked')).toBe('true')
      const search = wrapper.get('[data-testid="codex-manifest-search"]')
      await search.trigger('focus')
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      expect(adminAPI.accounts.list).toHaveBeenCalledWith(
        1, 20, { search: '', platform: 'openai', group: '42' }, expect.anything()
      )
      await wrapper.get('[data-testid="codex-manifest-dropdown"] button').trigger('click')
      expect(wrapper.get('[data-testid="codex-manifest-selected-tags"]').text()).toContain('Manifest account')

      await wrapper.get('[aria-label="remove account 5"]').trigger('click')
      expect(wrapper.find('[data-testid="codex-manifest-selected-tags"]').exists()).toBe(false)
      await wrapper.get('#edit-group-form').trigger('submit')
      expect(updateGroup).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="codex-manifest-validation-error"]').exists()).toBe(true)

      await search.trigger('focus')
      await wrapper.get('[data-testid="codex-manifest-dropdown"] button').trigger('click')
      expect(wrapper.get('[data-testid="codex-manifest-selected-tags"]').text()).toContain('Manifest account')
      const fallback = wrapper.get('[data-testid="codex-manifest-fallback-toggle"]')
      await fallback.trigger('click')
      expect(fallback.attributes('aria-checked')).toBe('true')
      await fallback.trigger('click')
      expect(fallback.attributes('aria-checked')).toBe('false')
      await fallback.trigger('click')

      await toggle.trigger('click')
      expect(wrapper.find('[data-testid="codex-manifest-search"]').exists()).toBe(false)
      await toggle.trigger('click')
      expect(wrapper.get('[data-testid="codex-manifest-selected-tags"]').text()).toContain('Manifest account')
      await wrapper.get('#edit-group-form').trigger('submit')
      await flushPromises()
      expect(updateGroup).toHaveBeenCalledWith(42, expect.objectContaining({
        codex_models_manifest_config: {
          enabled: true, account_ids: [5], fallback_to_scheduler: true, keep_hidden_auto_modes: false
        }
      }))

      // Reopening reads the saved group afresh, without retaining the prior draft.
      await editButton.trigger('click')
      await flushPromises()
      expect(wrapper.get('[data-testid="codex-manifest-toggle"]').attributes('aria-checked')).toBe('false')
      expect(wrapper.find('[data-testid="codex-manifest-search"]').exists()).toBe(false)
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

})
