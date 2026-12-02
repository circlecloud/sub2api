import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import type { OpsDashboardOverview } from '@/api/admin/ops'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import OpsDashboardHeader from '../OpsDashboardHeader.vue'
import OpsRequestDetailsModal from '../OpsRequestDetailsModal.vue'
import { resetAccountNameCacheForTests } from '../../utils/accountNameMap'

const { listRequestDetails, listAccounts, viewport } = vi.hoisted(() => ({
  listRequestDetails: vi.fn(),
  listAccounts: vi.fn(),
  viewport: { desktop: true },
}))

vi.mock('@vueuse/core', () => ({ useMediaQuery: () => ref(viewport.desktop) }))
vi.mock('@/api/admin/ops', () => ({ opsAPI: { listRequestDetails } }))
vi.mock('@/api/admin/accounts', () => ({ accountsAPI: { list: listAccounts } }))
vi.mock('@/api', () => ({ adminAPI: { groups: { getAll: vi.fn().mockResolvedValue([]) } } }))
vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError: vi.fn() }),
  useAdminSettingsStore: () => ({ opsRealtimeMonitoringEnabled: false }),
}))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn() }) }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))

async function openDetails(sort: 'duration_desc' | 'ttft_desc') {
  const wrapper = mount(OpsRequestDetailsModal, {
    props: { modelValue: false, timeRange: '1h', preset: { title: 'Details', sort } },
    global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, Pagination: true } },
  })
  await wrapper.setProps({ modelValue: true })
  await flushPromises()
  return wrapper
}

describe('Ops request latency details', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetAccountNameCacheForTests()
    viewport.desktop = true
    listRequestDetails.mockResolvedValue({
      items: [
        { kind: 'success', created_at: '2026-09-10T00:00:00Z', duration_ms: 12000, first_token_ms: 800, account_id: 101 },
        { kind: 'success', created_at: '2026-09-10T00:00:01Z', duration_ms: 9000, first_token_ms: 0, account_id: 102 },
        { kind: 'success', created_at: '2026-09-10T00:00:02Z', duration_ms: 5000, first_token_ms: null, account_id: 999 },
      ],
      total: 3,
    })
    listAccounts.mockResolvedValue({
      items: [
        { id: 101, name: 'acc-alpha' },
        { id: 102, name: 'acc-beta' },
      ],
      total: 2,
    })
  })

  it('opens the TTFT card with first-token sorting and successful requests', async () => {
    const wrapper = shallowMount(OpsDashboardHeader, {
      props: { overview: {} as OpsDashboardOverview, platform: '', groupId: null, timeRange: '1h', queryMode: 'auto', loading: false, lastUpdated: null },
    })
    await flushPromises()
    const button = wrapper.findAll('button').find((item) =>
      item.text() === 'admin.ops.requestDetails.details' &&
      item.element.parentElement?.textContent?.includes('TTFT'),
    )
    expect(button).toBeDefined()
    await button!.trigger('click')
    expect(wrapper.emitted('openRequestDetails')).toEqual([[
      { title: 'admin.ops.ttftLabel', kind: 'success', sort: 'ttft_desc', metric: 'ttft' },
    ]])
    wrapper.unmount()
  })

  it.each([true, false])('prioritizes TTFT and preserves zero and missing values (desktop: %s)', async (desktop) => {
    viewport.desktop = desktop
    const wrapper = await openDetails('ttft_desc')
    expect(listRequestDetails).toHaveBeenCalledWith(expect.objectContaining({ sort: 'ttft_desc' }))
    if (desktop) {
      const headers = wrapper.findAll('thead th').map((header) => header.text())
      const ttftIndex = headers.indexOf('admin.ops.requestDetails.table.ttft')
      const durationIndex = headers.indexOf('admin.ops.requestDetails.table.duration')
      expect(ttftIndex).toBeGreaterThanOrEqual(0)
      expect(durationIndex).toBe(ttftIndex + 1)
      const rows = wrapper.findAll('tbody tr')
      expect(rows.map((row) => row.findAll('td')[ttftIndex].text())).toEqual(['800 ms', '0 ms', '-'])
      expect(rows.map((row) => row.findAll('td')[durationIndex].text())).toEqual(['12000 ms', '9000 ms', '5000 ms'])
    } else {
      expect(wrapper.text()).toContain('admin.ops.ttftLabel: 800 ms')
      expect(wrapper.text()).toContain('admin.ops.ttftLabel: 0 ms')
      expect(wrapper.text()).toContain('admin.ops.ttftLabel: -')
      expect(wrapper.text()).not.toContain('12000 ms')
      expect(wrapper.text()).not.toContain('9000 ms')
      expect(wrapper.text()).not.toContain('5000 ms')
    }
    wrapper.unmount()
  })

  it.each([true, false])('shows account names with id fallback (desktop: %s)', async (desktop) => {
    viewport.desktop = desktop
    const wrapper = await openDetails('ttft_desc')
    if (desktop) {
      const headers = wrapper.findAll('thead th').map((header) => header.text())
      const identityIndex = headers.indexOf('admin.ops.errorLog.user / admin.ops.errorDetail.account / API Key')
      expect(identityIndex).toBeGreaterThanOrEqual(0)
      const accountNames = wrapper.findAll('tbody tr').map((row) =>
        row.findAll('td')[identityIndex].findAll('[title]')[1].text(),
      )
      expect(accountNames).toEqual(['acc-alpha', 'acc-beta', '#999'])
    } else {
      expect(wrapper.text()).toContain('admin.ops.requestDetails.table.account: acc-alpha')
      expect(wrapper.text()).toContain('admin.ops.requestDetails.table.account: acc-beta')
      expect(wrapper.text()).toContain('admin.ops.requestDetails.table.account: #999')
    }
    // 999 不在账号映射里，应触发一次强制刷新重建缓存
    expect(listAccounts).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it.each([true, false])('prefers the request account name over the account cache (desktop: %s)', async (desktop) => {
    viewport.desktop = desktop
    listRequestDetails.mockResolvedValue({
      items: [{ kind: 'success', account_id: 101, account_name: 'request-account' }],
      total: 1,
    })
    const wrapper = await openDetails('ttft_desc')
    expect(wrapper.text()).toContain('request-account')
    expect(wrapper.text()).not.toContain('acc-alpha')
    wrapper.unmount()
  })

  it('prioritizes total duration and includes TTFT for duration details', async () => {
    const wrapper = await openDetails('duration_desc')
    expect(listRequestDetails).toHaveBeenCalledWith(expect.objectContaining({ sort: 'duration_desc' }))
    const headers = wrapper.findAll('thead th').map((header) => header.text())
    const durationIndex = headers.indexOf('admin.ops.requestDetails.table.duration')
    const ttftIndex = headers.indexOf('admin.ops.requestDetails.table.ttft')
    expect(durationIndex).toBeGreaterThanOrEqual(0)
    expect(ttftIndex).toBe(durationIndex + 1)
    const rows = wrapper.findAll('tbody tr')
    expect(rows.map((row) => row.findAll('td')[durationIndex].text())).toEqual(['12000 ms', '9000 ms', '5000 ms'])
    expect(rows.map((row) => row.findAll('td')[ttftIndex].text())).toEqual(['800 ms', '0 ms', '-'])
    wrapper.unmount()
  })
})
