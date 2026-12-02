import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import OpsErrorDetailsModal from '../../components/OpsErrorDetailsModal.vue'
import { buildOpsErrorTimeParams } from '../opsErrorParams'

const mockListRequestErrors = vi.fn()
const mockListUpstreamErrors = vi.fn()

vi.mock('@/api/admin/ops', () => ({
  opsAPI: {
    listRequestErrors: (...args: any[]) => mockListRequestErrors(...args),
    listUpstreamErrors: (...args: any[]) => mockListUpstreamErrors(...args)
  }
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

const BaseDialogStub = defineComponent({
  props: {
    show: {
      type: Boolean,
      default: false
    }
  },
  template: '<div v-if="show"><slot /></div>'
})

function mountErrorDetailsModal(customStartTime: string | null, customEndTime: string | null) {
  return mount(OpsErrorDetailsModal, {
    props: {
      show: false,
      timeRange: 'custom',
      customStartTime,
      customEndTime,
      errorType: 'request'
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: true,
        OpsErrorLogTable: true
      }
    }
  })
}

describe('buildOpsErrorTimeParams', () => {
  it('uses explicit timestamps for a complete custom range', () => {
    expect(buildOpsErrorTimeParams('custom', '2026-08-01T00:00:00Z', '2026-08-02T00:00:00Z')).toEqual({
      start_time: '2026-08-01T00:00:00Z',
      end_time: '2026-08-02T00:00:00Z'
    })
  })

  it('preserves predefined ranges', () => {
    expect(buildOpsErrorTimeParams('24h')).toEqual({ time_range: '24h' })
  })

  it.each([
    [null, null],
    ['2026-08-01T00:00:00Z', null],
    [null, '2026-08-02T00:00:00Z']
  ])('falls back to one hour for incomplete custom range %s - %s', (startTime, endTime) => {
    expect(buildOpsErrorTimeParams('custom', startTime, endTime)).toEqual({ time_range: '1h' })
  })
})

describe('OpsErrorDetailsModal custom range params', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockListRequestErrors.mockResolvedValue({ items: [], total: 0 })
    mockListUpstreamErrors.mockResolvedValue({ items: [], total: 0 })
  })

  it('sends explicit timestamps for a complete custom range', async () => {
    const wrapper = mountErrorDetailsModal('2026-08-01T00:00:00Z', '2026-08-02T00:00:00Z')

    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(mockListRequestErrors).toHaveBeenCalledTimes(1)
    const params = mockListRequestErrors.mock.calls[0][0]
    expect(params).toEqual(expect.objectContaining({
      start_time: '2026-08-01T00:00:00Z',
      end_time: '2026-08-02T00:00:00Z'
    }))
    expect(params).not.toHaveProperty('time_range')

    wrapper.unmount()
  })

  it('refetches with the one-hour fallback when an open custom range becomes incomplete', async () => {
    const wrapper = mountErrorDetailsModal('2026-08-01T00:00:00Z', '2026-08-02T00:00:00Z')

    await wrapper.setProps({ show: true })
    await flushPromises()
    mockListRequestErrors.mockClear()

    await wrapper.setProps({ customEndTime: null })
    await flushPromises()

    expect(mockListRequestErrors).toHaveBeenCalledTimes(1)
    const params = mockListRequestErrors.mock.calls[0][0]
    expect(params).toEqual(expect.objectContaining({ time_range: '1h' }))
    expect(params).not.toHaveProperty('start_time')
    expect(params).not.toHaveProperty('end_time')

    wrapper.unmount()
  })
})
