import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import OpsErrorLogTable from '../OpsErrorLogTable.vue'
import OpsErrorDetailsModal from '../OpsErrorDetailsModal.vue'
import OpsErrorDetailModal from '../OpsErrorDetailModal.vue'
import OpsRequestDetailsModal from '../OpsRequestDetailsModal.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, any>) => {
        if (key === 'admin.ops.errorDetail.requestTypeCyberBlocked') return '安全策略拦截'
        if (!params) return key
        return `${key} ${Object.values(params).join(' ')}`
      },
    }),
  }
})

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showWarning: vi.fn(),
  }),
}))

const mockListRequestDetails = vi.fn()
const mockListRequestErrors = vi.fn()
const mockListUpstreamErrors = vi.fn()
const mockGetRequestErrorDetail = vi.fn()
const mockGetUpstreamErrorDetail = vi.fn()
const mockListRequestErrorUpstreamErrors = vi.fn()
vi.mock('@/api/admin/ops', () => ({
  opsAPI: {
    listRequestDetails: (...args: any[]) => mockListRequestDetails(...args),
    listRequestErrors: (...args: any[]) => mockListRequestErrors(...args),
    listUpstreamErrors: (...args: any[]) => mockListUpstreamErrors(...args),
    getRequestErrorDetail: (...args: any[]) => mockGetRequestErrorDetail(...args),
    getUpstreamErrorDetail: (...args: any[]) => mockGetUpstreamErrorDetail(...args),
    listRequestErrorUpstreamErrors: (...args: any[]) => mockListRequestErrorUpstreamErrors(...args),
  },
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: vi.fn().mockResolvedValue(true) }),
}))

const TooltipStub = defineComponent({
  name: 'ElTooltip',
  props: { content: { type: String, default: '' } },
  template: '<span class="tooltip-stub" :title="content"><slot /></span>',
})

const PaginationStub = defineComponent({
  name: 'Pagination',
  template: '<div class="pagination-stub" />',
})

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show" class="base-dialog"><slot /></div>',
})

describe('ops identity display fields', () => {
  it('renders user email, api key name, and group name in error log table', () => {
    const wrapper = mount(OpsErrorLogTable, {
      props: {
        rows: [{
          id: 1,
          created_at: '2026-05-07T10:00:00Z',
          phase: 'auth',
          type: 'invalid_key',
          error_owner: 'client',
          error_source: 'client_request',
          severity: 'high',
          status_code: 401,
          platform: 'openai',
          model: 'gpt-5',
          is_retryable: false,
          retry_count: 0,
          resolved: false,
          client_request_id: 'client-req',
          request_id: 'req-1',
          message: 'unauthorized',
          user_id: 9,
          user_email: 'user@example.com',
          api_key_id: 8,
          api_key_name: 'prod-key',
          group_id: 6,
          group_name: 'core-group',
        } as any],
        total: 1,
        loading: false,
        page: 1,
        pageSize: 10,
      },
      global: {
        stubs: {
          'el-tooltip': TooltipStub,
          Pagination: PaginationStub,
        },
      },
    })

    expect(wrapper.text()).toContain('user@example.com')
    expect(wrapper.text()).toContain('prod-key')
    expect(wrapper.text()).toContain('core-group')
  })

  it('renders both user and account identity in request and upstream error rows', () => {
    const wrapper = mount(OpsErrorLogTable, {
      props: {
        rows: [
          {
            id: 11,
            created_at: '2026-05-07T10:00:00Z',
            phase: 'request',
            type: 'api_error',
            error_owner: 'client',
            error_source: 'client_request',
            severity: 'high',
            status_code: 500,
            platform: 'openai',
            model: 'gpt-5',
            resolved: false,
            client_request_id: 'client-req',
            request_id: 'req-request',
            message: 'request failed',
            user_id: 9,
            user_email: 'request-user@example.com',
            api_key_id: 8,
            api_key_name: 'request-key',
            account_id: 7,
            account_name: 'request-account',
            group_id: 6,
            group_name: 'core-group',
          } as any,
          {
            id: 12,
            created_at: '2026-05-07T10:01:00Z',
            phase: 'upstream',
            type: 'provider_error',
            error_owner: 'provider',
            error_source: 'upstream_http',
            severity: 'high',
            status_code: 502,
            platform: 'openai',
            model: 'gpt-5',
            resolved: false,
            client_request_id: 'client-req-2',
            request_id: 'req-upstream',
            message: 'upstream failed',
            user_id: 19,
            user_email: 'upstream-user@example.com',
            api_key_id: 18,
            api_key_name: 'upstream-key',
            account_id: 17,
            account_name: 'upstream-account',
            group_id: 6,
            group_name: 'core-group',
          } as any,
        ],
        total: 2,
        loading: false,
        page: 1,
        pageSize: 10,
      },
      global: {
        stubs: {
          'el-tooltip': TooltipStub,
          Pagination: PaginationStub,
        },
      },
    })

    expect(wrapper.text()).toContain('request-user@example.com')
    expect(wrapper.text()).toContain('request-account')
    expect(wrapper.text()).toContain('upstream-user@example.com')
    expect(wrapper.text()).toContain('upstream-account')
  })

  it('renders rectifier retry count for upstream provider error rows', () => {
    const wrapper = mount(OpsErrorLogTable, {
      props: {
        rows: [{
          id: 2,
          created_at: '2026-05-07T10:00:00Z',
          phase: 'upstream',
          type: 'provider_error',
          error_owner: 'provider',
          error_source: 'upstream_response',
          severity: 'high',
          status_code: 502,
          platform: 'openai',
          model: 'gpt-5',
          is_retryable: true,
          retry_count: 0,
          rectifier_retry_count: 2,
          resolved: false,
          client_request_id: 'client-req',
          request_id: 'req-upstream',
          message: 'upstream unavailable',
          account_id: 7,
          account_name: 'primary-provider',
          group_id: 6,
          group_name: 'core-group',
        } as any],
        total: 1,
        loading: false,
        page: 1,
        pageSize: 10,
      },
      global: {
        stubs: {
          'el-tooltip': TooltipStub,
          Pagination: PaginationStub,
        },
      },
    })

    expect(wrapper.text()).toContain('admin.ops.rectifierRetries 2')
  })

  it('uses explicit custom time range for request details query', async () => {
    mockListRequestDetails.mockResolvedValueOnce({ items: [], total: 0 })

    const wrapper = mount(OpsRequestDetailsModal, {
      props: {
        modelValue: false,
        timeRange: 'custom',
        customStartTime: '2026-04-01T02:00:00.000Z',
        customEndTime: '2026-04-01T03:00:00.000Z',
        preset: { title: 'Custom requests', kind: 'all' },
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Pagination: PaginationStub,
        },
      },
    })

    await wrapper.setProps({ modelValue: true })
    await vi.waitFor(() => expect(mockListRequestDetails).toHaveBeenCalled())

    expect(mockListRequestDetails).toHaveBeenCalledWith(expect.objectContaining({
      start_time: '2026-04-01T02:00:00.000Z',
      end_time: '2026-04-01T03:00:00.000Z',
    }))
  })

  it('uses explicit custom time range for request error details query', async () => {
    mockListRequestErrors.mockResolvedValueOnce({ items: [], total: 0 })

    const wrapper = mount(OpsErrorDetailsModal, {
      props: {
        show: false,
        timeRange: 'custom',
        customStartTime: '2026-04-01T02:00:00.000Z',
        customEndTime: '2026-04-01T03:00:00.000Z',
        errorType: 'request',
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          OpsErrorLogTable: true,
        },
      },
    })

    await wrapper.setProps({ show: true })
    await vi.waitFor(() => expect(mockListRequestErrors).toHaveBeenCalled())

    expect(mockListRequestErrors).toHaveBeenCalledWith(expect.objectContaining({
      start_time: '2026-04-01T02:00:00.000Z',
      end_time: '2026-04-01T03:00:00.000Z',
    }))
    expect(mockListRequestErrors).toHaveBeenCalledWith(expect.not.objectContaining({
      time_range: 'custom',
    }))
  })

  it('renders TTFT breakdown whenever request detail rows include segment timings', async () => {
    mockListRequestDetails.mockResolvedValueOnce({
      items: [{
        kind: 'success',
        created_at: '2026-05-07T10:00:00Z',
        request_id: 'req-ttft',
        platform: 'openai',
        model: 'gpt-5',
        duration_ms: 1234,
        ttft_ms: 456,
        auth_latency_ms: 11,
        routing_latency_ms: 22,
        gateway_prepare_latency_ms: 33,
        upstream_latency_ms: 44,
        stream_first_event_ms: 55,
        status_code: null,
      }],
      total: 1,
    })

    const wrapper = mount(OpsRequestDetailsModal, {
      props: {
        modelValue: false,
        timeRange: '1h',
        preset: { title: 'Slow requests', sort: 'ttft_desc' },
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Pagination: PaginationStub,
        },
      },
    })

    await wrapper.setProps({ modelValue: true })
    await vi.waitFor(() => expect(mockListRequestDetails).toHaveBeenCalled())
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('admin.ops.requestDetails.breakdown.auth')
    expect(wrapper.text()).toContain('11 ms')
    expect(wrapper.text()).toContain('admin.ops.requestDetails.breakdown.routing')
    expect(wrapper.text()).toContain('22 ms')
    expect(wrapper.text()).toContain('admin.ops.requestDetails.breakdown.prepare')
    expect(wrapper.text()).toContain('33 ms')
    expect(wrapper.text()).toContain('admin.ops.requestDetails.breakdown.headers')
    expect(wrapper.text()).toContain('44 ms')
    expect(wrapper.text()).toContain('admin.ops.requestDetails.breakdown.firstEvent')
    expect(wrapper.text()).toContain('55 ms')
  })

  it.each([55, 0, null, 900])('displays raw stream first event timing %s', async (firstEvent) => {
    mockListRequestDetails.mockResolvedValueOnce({
      items: [{
        kind: 'success',
        created_at: '2026-05-07T10:00:00Z',
        request_id: 'req-legacy-ttft',
        platform: 'openai',
        model: 'gpt-5',
        duration_ms: 1234,
        ttft_ms: 456,
        first_byte_ms: 80,
        upstream_latency_ms: 44,
        stream_first_event_ms: firstEvent,
        status_code: null,
      }],
      total: 1,
    })

    const wrapper = mount(OpsRequestDetailsModal, {
      props: {
        modelValue: false,
        timeRange: '1h',
        preset: { title: 'Slow requests', sort: 'ttft_desc' },
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Pagination: PaginationStub,
        },
      },
    })

    await wrapper.setProps({ modelValue: true })
    await vi.waitFor(() => expect(mockListRequestDetails).toHaveBeenCalled())
    await wrapper.vm.$nextTick()

    if (firstEvent == null) {
      expect(wrapper.text()).not.toContain('admin.ops.requestDetails.breakdown.firstEvent')
    } else {
      expect(wrapper.text()).toContain('admin.ops.requestDetails.breakdown.firstEvent')
      expect(wrapper.text()).toContain(`${firstEvent} ms`)
      if (firstEvent !== 0) expect(wrapper.text()).not.toContain(`${firstEvent + 44} ms`)
    }
  })

  it('renders user email, api key name, and group name in request details', async () => {
    mockListRequestDetails.mockResolvedValueOnce({
      items: [{
        kind: 'error',
        created_at: '2026-05-07T10:00:00Z',
        request_id: 'req-1',
        platform: 'openai',
        model: 'gpt-5',
        duration_ms: 123,
        ttft_ms: 45,
        status_code: 500,
        error_id: 42,
        user_id: 9,
        user_email: 'user@example.com',
        api_key_id: 8,
        api_key_name: 'prod-key',
        account_id: 7,
        account_name: 'provider-account',
        group_id: 6,
        group_name: 'core-group',
      }],
      total: 1,
    })

    const wrapper = mount(OpsRequestDetailsModal, {
      props: {
        modelValue: false,
        timeRange: '1h',
        preset: { title: 'Slow requests', kind: 'all' },
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Pagination: PaginationStub,
        },
      },
    })

    await wrapper.setProps({ modelValue: true })
    await vi.waitFor(() => expect(mockListRequestDetails).toHaveBeenCalled())
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('user@example.com')
    expect(wrapper.text()).toContain('prod-key')
    expect(wrapper.text()).toContain('provider-account')
    expect(wrapper.text()).toContain('core-group')
  })

  it.each([
    [1, 'admin.ops.errorDetail.requestTypeSync'],
    [2, 'admin.ops.errorDetail.requestTypeStream'],
    [3, 'admin.ops.errorDetail.requestTypeWs'],
    [0, 'admin.ops.errorDetail.requestTypeUnknown'],
  ])('keeps request_type=%s detail label behavior', async (requestType, expectedLabel) => {
    const errorId = 800 + requestType
    mockGetUpstreamErrorDetail.mockResolvedValueOnce({
      id: errorId,
      created_at: '2026-05-07T10:00:00Z',
      phase: 'upstream',
      type: 'provider_error',
      error_owner: 'provider',
      error_source: 'upstream_http',
      severity: 'high',
      status_code: 502,
      platform: 'openai',
      model: 'gpt-5',
      resolved: false,
      request_id: `req-${errorId}`,
      message: 'upstream failed',
      error_body: '{}',
      request_type: requestType,
    })

    const wrapper = mount(OpsErrorDetailModal, {
      props: {
        show: true,
        errorId,
        errorType: 'upstream',
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Icon: true,
        },
      },
    })

    await vi.waitFor(() => expect(mockGetUpstreamErrorDetail).toHaveBeenCalledWith(errorId))
    await wrapper.vm.$nextTick()

    expect(wrapper.get('[data-testid="request-type-label"]').text()).toBe(expectedLabel)
  })

  it('renders both user and account identity in error detail summary', async () => {
    mockGetUpstreamErrorDetail.mockResolvedValueOnce({
      id: 77,
      created_at: '2026-05-07T10:00:00Z',
      phase: 'upstream',
      type: 'provider_error',
      error_owner: 'provider',
      error_source: 'upstream_http',
      severity: 'high',
      status_code: 502,
      platform: 'openai',
      model: 'gpt-5',
      resolved: false,
      client_request_id: 'client-req',
      request_id: 'req-upstream-detail',
      message: 'upstream failed',
      error_body: '{}',
      user_agent: 'test-agent',
      user_id: 9,
      user_email: 'detail-user@example.com',
      api_key_id: 8,
      api_key_name: 'detail-key',
      account_id: 7,
      account_name: 'detail-account',
      group_id: 6,
      group_name: 'core-group',
      request_type: 4,
    })

    const wrapper = mount(OpsErrorDetailModal, {
      props: {
        show: true,
        errorId: 77,
        errorType: 'upstream',
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Icon: true,
        },
      },
    })

    await vi.waitFor(() => expect(mockGetUpstreamErrorDetail).toHaveBeenCalledWith(77))
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('detail-user@example.com')
    expect(wrapper.text()).toContain('detail-account')
    expect(wrapper.get('[data-testid="request-type-label"]').text()).toBe('安全策略拦截')
  })

  describe.each([
    { errorType: 'request' as const, phase: 'request', owner: 'client', missingUser: true, missingAccount: false },
    { errorType: 'request' as const, phase: 'upstream', owner: 'provider', missingUser: false, missingAccount: true },
    { errorType: 'upstream' as const, phase: 'upstream', owner: 'provider', missingUser: false, missingAccount: true },
    { errorType: 'upstream' as const, phase: 'upstream', owner: 'gateway', missingUser: true, missingAccount: false },
  ])('error summary identities for $errorType/$phase/$owner', ({ errorType, phase, owner, missingUser, missingAccount }) => {
    it.each([
      ['missing identities', {}, missingUser, missingAccount],
      ['user email only', { user_email: 'summary-user@example.com' }, true, missingAccount],
      ['user ID zero only', { user_id: 0 }, true, missingAccount],
      ['account name only', { account_name: 'summary-account' }, missingUser, true],
      ['account ID zero only', { account_id: 0 }, missingUser, true],
      ['both identities', { user_email: 'summary-user@example.com', user_id: 9, account_name: 'summary-account', account_id: 7 }, true, true],
    ] as const)('renders %s with the existing empty-state rules', async (_label, identity, showUser, showAccount) => {
      const detail = {
        id: 901,
        created_at: '2026-05-07T10:00:00Z',
        phase,
        error_owner: owner,
        status_code: 502,
        platform: 'openai',
        request_id: 'summary-identities',
        user_email: '',
        user_id: null as number | null,
        account_name: '',
        account_id: null as number | null,
        ...identity,
      }
      const getDetail = errorType === 'upstream' ? mockGetUpstreamErrorDetail : mockGetRequestErrorDetail
      getDetail.mockResolvedValueOnce(detail)
      mockListRequestErrorUpstreamErrors.mockResolvedValue({ items: [] })
      const wrapper = mount(OpsErrorDetailModal, {
        props: { show: true, errorId: detail.id, errorType },
        global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } },
      })

      try {
        await vi.waitFor(() => expect(wrapper.find('.grid.grid-cols-1.gap-4').exists()).toBe(true))
        const cards = wrapper.get('.grid.grid-cols-1.gap-4').findAll('.rounded-xl')
        const userCard = cards.find(card => card.find('div').text() === 'admin.ops.errorDetail.user')
        const accountCard = cards.find(card => card.find('div').text() === 'admin.ops.errorDetail.account')
        expect(Boolean(userCard)).toBe(showUser)
        expect(Boolean(accountCard)).toBe(showAccount)
        if (detail.user_email) expect(userCard?.text()).toContain(detail.user_email)
        if (detail.user_id != null) expect(userCard?.text()).toContain(String(detail.user_id))
        if (detail.account_name) expect(accountCard?.text()).toContain(detail.account_name)
        if (detail.account_id != null) expect(accountCard?.text()).toContain(String(detail.account_id))
        if (showUser && !detail.user_email && detail.user_id == null) expect(userCard?.text()).toContain('—')
        if (showAccount && !detail.account_name && detail.account_id == null) expect(accountCard?.text()).toContain('—')
      } finally {
        wrapper.unmount()
      }
    })
  })
})
