import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount } from '@vue/test-utils'
import Select from '@/components/common/Select.vue'
import OpsErrorLogTable from '../OpsErrorLogTable.vue'
import OpsErrorDetailsModal from '../OpsErrorDetailsModal.vue'

const { listRequestErrors, listUpstreamErrors } = vi.hoisted(() => ({
  listRequestErrors: vi.fn(),
  listUpstreamErrors: vi.fn(),
}))

vi.mock('@/api/admin/ops', () => ({ opsAPI: { listRequestErrors, listUpstreamErrors } }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))

function mountDetails(errorType: 'request' | 'upstream', show = false) {
  return shallowMount(OpsErrorDetailsModal, {
    props: { show, errorType, timeRange: '1h', platform: 'openai', groupId: 7 },
    global: { stubs: { BaseDialog: { template: '<div><slot /></div>' } } },
  })
}

type Wrapper = ReturnType<typeof mountDetails>
let wrapper: Wrapper

async function select(index: number, value: string | number) {
  wrapper.findAllComponents(Select)[index].vm.$emit('update:model-value', value)
  await flushPromises()
}

function expectDefaults(errorType: 'request' | 'upstream') {
  const api = errorType === 'upstream' ? listUpstreamErrors : listRequestErrors
  expect(api).toHaveBeenLastCalledWith(expect.objectContaining({
    page: 1, page_size: 10, view: errorType === 'upstream' ? 'all' : 'errors',
    time_range: '1h', platform: 'openai', group_id: 7,
  }))
  const params = api.mock.calls.at(-1)![0]
  for (const key of ['phase', 'error_owner', 'status_codes', 'q']) {
    expect(params).not.toHaveProperty(key)
  }
  expect(wrapper.findAllComponents(Select)[1].props('modelValue')).toBe('')
}

describe('OpsErrorDetailsModal filters', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listRequestErrors.mockResolvedValue({ items: [], total: 0 })
    listUpstreamErrors.mockResolvedValue({ items: [{ id: 429, status_code: 429 }], total: 1 })
  })

  afterEach(() => wrapper?.unmount())

  it.each(['request', 'upstream'] as const)('opens and resets %s details with its defaults', async (errorType) => {
    wrapper = mountDetails(errorType)
    expect(listRequestErrors).not.toHaveBeenCalled()
    expect(listUpstreamErrors).not.toHaveBeenCalled()
    await wrapper.setProps({ show: true })
    await flushPromises()
    expectDefaults(errorType)
    if (errorType === 'upstream') {
      expect(wrapper.findComponent(OpsErrorLogTable).props('rows')).toEqual([{ id: 429, status_code: 429 }])
      expect(listRequestErrors).not.toHaveBeenCalled()
    } else {
      expect(listUpstreamErrors).not.toHaveBeenCalled()
    }
    await select(0, 429)
    await select(1, 'routing')
    await select(2, 'provider')
    await select(3, 'excluded')
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expectDefaults(errorType)
  })

  it('initializes an already open upstream dialog', async () => {
    wrapper = mountDetails('upstream', true)
    await flushPromises()
    expectDefaults('upstream')
  })

  it.each(['errors', 'excluded', 'all'])('preserves manual %s, phase and owner filters across pagination and resume', async (view) => {
    wrapper = mountDetails('upstream', true)
    await flushPromises()
    await select(0, 429)
    await select(1, 'network')
    await select(2, 'provider')
    await select(3, view)
    const filters = { status_codes: '429', phase: 'network', error_owner: 'provider', view }
    expect(listUpstreamErrors).toHaveBeenLastCalledWith(expect.objectContaining(filters))
    wrapper.findComponent(OpsErrorLogTable).vm.$emit('update:page', 2)
    await flushPromises()
    expect(listUpstreamErrors).toHaveBeenLastCalledWith(expect.objectContaining({ ...filters, page: 2 }))
    await wrapper.setProps({ show: false })
    listUpstreamErrors.mockClear()
    await wrapper.setProps({ show: true, resumeState: true })
    expect(listUpstreamErrors).not.toHaveBeenCalled()
    expect(wrapper.findComponent(OpsErrorLogTable).props('page')).toBe(2)
    await wrapper.setProps({ platform: 'anthropic' })
    await flushPromises()
    expect(listUpstreamErrors).toHaveBeenLastCalledWith(expect.objectContaining({ ...filters, platform: 'anthropic' }))
  })

  it.each(['request', 'upstream'] as const)('resets filters when reopening %s details normally', async (errorType) => {
    wrapper = mountDetails(errorType, true)
    await flushPromises()
    await select(1, 'network')
    await select(3, 'excluded')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expectDefaults(errorType)
  })

  it.each([true, false])('resets both detail types even with resume enabled (visible switch: %s)', async (visible) => {
    wrapper = mountDetails('upstream', true)
    await flushPromises()
    await wrapper.setProps({ resumeState: true })
    for (const errorType of ['request', 'upstream'] as const) {
      await select(1, 'network')
      await select(2, 'platform')
      await select(3, 'excluded')
      wrapper.findComponent(OpsErrorLogTable).vm.$emit('update:pageSize', 20)
      await flushPromises()
      if (!visible) await wrapper.setProps({ show: false })
      await wrapper.setProps({ errorType })
      if (!visible) await wrapper.setProps({ show: true })
      await flushPromises()
      expectDefaults(errorType)
    }
  })
})
