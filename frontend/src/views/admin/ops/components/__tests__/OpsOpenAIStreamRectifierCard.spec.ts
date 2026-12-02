import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpsOpenAIStreamRectifierCard from '../OpsOpenAIStreamRectifierCard.vue'

const mockGetOpenAIStreamRectifierAdaptiveStatus = vi.fn()
const mockGetOpenAIStreamRectifierAdaptiveModelStatuses = vi.fn()

vi.mock('@/api', () => ({
  adminAPI: {
    settings: {
      getOpenAIStreamRectifierAdaptiveStatus: (...args: any[]) => mockGetOpenAIStreamRectifierAdaptiveStatus(...args),
      getOpenAIStreamRectifierAdaptiveModelStatuses: (...args: any[]) => mockGetOpenAIStreamRectifierAdaptiveModelStatuses(...args),
    },
  },
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => ({
        'admin.settings.openaiRectifier.statusSources.frozen': '冻结保护',
        'admin.settings.openaiRectifier.statusSources.probation': '恢复观察',
        'admin.settings.openaiRectifier.statusReasons.freezeHold': '冻结保护中',
        'admin.settings.openaiRectifier.statusReasons.probationHold': '恢复观察中',
      }[key] ?? key),
    }),
  }
})

const baseStatus = {
  enabled: true,
  applied: true,
  source: 'adaptive',
  reason: 'ok',
  updated_at: '2026-05-03T10:00:00Z',
  response_header_enabled: true,
  first_token_enabled: true,
  static_response_header_timeouts: [11, 13],
  static_first_token_timeouts: [7, 9],
  suggested_response_header_timeouts: [14, 18],
  suggested_first_token_timeouts: [9, 12],
  effective_response_header_timeouts: [14, 18],
  effective_first_token_timeouts: [9, 12],
  response_header: {
    sample_count: 30,
    success_count: 28,
    timeout_count: 2,
    failure_count: 0,
    retry_succeeded_count: 1,
    exhausted_count: 0,
    retry_rate: 0.25,
    retry_success_rate: 0.5,
    p50_ms: 1000,
    p90_ms: 2000,
    p95_ms: 2500,
    avg_ms: 1200,
    timeout_rate: 0.05,
  },
  first_token: {
    sample_count: 25,
    success_count: 24,
    timeout_count: 1,
    failure_count: 0,
    retry_succeeded_count: 1,
    exhausted_count: 0,
    retry_rate: 0.75,
    retry_success_rate: 0.333,
    p50_ms: 1500,
    p90_ms: 2800,
    p95_ms: 3200,
    avg_ms: 1700,
    timeout_rate: 0.04,
  },
  request: {
    request_count: 40,
    retry_count: 8,
    retry_rate: 0.1,
    retry_success_rate: 0.7,
    exhausted_rate: 0.02,
    upstream_error_rate: 0.03,
  },
}

const modelStatus = {
  ...baseStatus,
  model: 'client-gpt',
  upstream_model: 'gpt-5.4',
  response_header: {
    ...baseStatus.response_header,
    sample_count: 37,
    p95_ms: 987,
  },
  effective_response_header_timeouts: [15, 19],
  first_token: {
    ...baseStatus.first_token,
    sample_count: 42,
    p95_ms: 1234,
  },
  request: {
    ...baseStatus.request,
    retry_rate: 0,
    retry_success_rate: 0,
  },
}

describe('OpsOpenAIStreamRectifierCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGetOpenAIStreamRectifierAdaptiveStatus.mockResolvedValue(baseStatus)
    mockGetOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValue({
      items: [modelStatus],
      global: {
        ...baseStatus,
        model: 'all',
        upstream_model: 'all',
      },
      total: 1,
      updated_at: '2026-05-03T10:00:00Z',
    })
  })

  it('渲染动态整流器概览、模型表，并给 th/td 添加 nowrap', async () => {
    const wrapper = mount(OpsOpenAIStreamRectifierCard, {
      props: { refreshToken: 0 },
    })

    await flushPromises()

    expect(mockGetOpenAIStreamRectifierAdaptiveModelStatuses).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('admin.ops.openaiStreamRectifier.title')
    expect(wrapper.text()).toContain('admin.settings.openaiRectifier.globalOverview')
    expect(wrapper.text()).toContain('14, 18')
    expect(wrapper.text()).toContain('9, 12')
    expect(wrapper.get('[data-testid="ops-openai-stream-rectifier-phase-metrics-grid"]').classes()).toContain('lg:grid-cols-2')
    expect(wrapper.text()).not.toContain('admin.settings.openaiRectifier.metrics.requestCount')
    expect(wrapper.text()).not.toContain('admin.settings.openaiRectifier.metrics.retryCount')
    const table = wrapper.get('[data-testid="ops-openai-stream-rectifier-model-table"]')
    const cardText = wrapper.text()
    const updatedAtIndex = cardText.indexOf('admin.settings.openaiRectifier.updatedAt')
    const modelStatusIndex = cardText.indexOf('admin.settings.openaiRectifier.multiModelStatusTitle')
    const staticTimeoutsIndex = cardText.indexOf('admin.settings.openaiRectifier.staticTimeouts')
    expect(updatedAtIndex).toBeGreaterThanOrEqual(0)
    expect(modelStatusIndex).toBeGreaterThanOrEqual(0)
    expect(staticTimeoutsIndex).toBeGreaterThanOrEqual(0)
    expect(updatedAtIndex).toBeLessThan(modelStatusIndex)
    expect(modelStatusIndex).toBeLessThan(staticTimeoutsIndex)
    expect(table.text()).toContain('gpt-5.4')
    expect(table.text()).toContain('37')
    expect(table.text()).toContain('987ms')
    expect(table.text()).toContain('15, 19')
    expect(table.text()).toContain('42')
    expect(table.text()).toContain('1234ms')

    const rows = table.findAll('[data-testid="ops-openai-stream-rectifier-model-row"]')
    expect(rows[0].text()).toContain('admin.settings.openaiRectifier.responseHeaderShort')
    expect(rows[0].text()).toContain('37')
    expect(rows[0].text()).toContain('987ms')
    expect(rows[0].text()).toContain('25.0%')
    expect(rows[0].text()).toContain('50.0%')
    expect(rows[0].text()).toContain('15, 19')
    expect(rows[1].text()).toContain('admin.settings.openaiRectifier.firstTokenShort')
    expect(rows[1].text()).toContain('42')
    expect(rows[1].text()).toContain('1234ms')
    expect(rows[1].text()).toContain('75.0%')
    expect(rows[1].text()).toContain('33.3%')
    expect(rows[1].text()).toContain('9, 12')
    expect(rows).toHaveLength(2)

    expect(table.findAll('thead th')).not.toHaveLength(0)
    expect(table.findAll('tbody td')).not.toHaveLength(0)
    expect(table.findAll('thead th').every((node) => node.classes().includes('whitespace-nowrap'))).toBe(true)
    expect(table.findAll('tbody td').every((node) => node.classes().includes('whitespace-nowrap'))).toBe(true)
  })

  it('模型列表失败时回退全局状态接口', async () => {
    mockGetOpenAIStreamRectifierAdaptiveModelStatuses.mockRejectedValueOnce(new Error('model status unavailable'))

    const wrapper = mount(OpsOpenAIStreamRectifierCard, {
      props: { refreshToken: 0 },
    })

    await flushPromises()

    expect(mockGetOpenAIStreamRectifierAdaptiveStatus).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('admin.ops.openaiStreamRectifier.modelStatusFallback')
    expect(wrapper.text()).toContain('admin.ops.openaiStreamRectifier.noModelStatus')
  })

  it('总开关关闭时不渲染卡片内容', async () => {
    mockGetOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValueOnce({
      items: [modelStatus],
      global: {
        ...baseStatus,
        model: 'all',
        upstream_model: 'all',
        enabled: false,
      },
      total: 1,
      updated_at: '2026-05-03T10:00:00Z',
    })

    const wrapper = mount(OpsOpenAIStreamRectifierCard, {
      props: { refreshToken: 0 },
    })

    await flushPromises()

    expect(mockGetOpenAIStreamRectifierAdaptiveModelStatuses).toHaveBeenCalledTimes(1)
    expect(wrapper.find('section').exists()).toBe(false)
    expect(wrapper.text()).toBe('')
  })

  it('单阶段关闭时仍展示该阶段统计与禁用状态', async () => {
    mockGetOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValueOnce({
      items: [modelStatus],
      global: {
        ...baseStatus,
        model: 'all',
        upstream_model: 'all',
        first_token_enabled: false,
      },
      total: 1,
      updated_at: '2026-05-03T10:00:00Z',
    })

    const wrapper = mount(OpsOpenAIStreamRectifierCard, {
      props: { refreshToken: 0 },
    })

    await flushPromises()

    const phaseMetrics = wrapper.get('[data-testid="ops-openai-stream-rectifier-phase-metrics-grid"]')
    expect(phaseMetrics.text()).toContain('admin.settings.openaiRectifier.firstTokenMetrics')
    expect(phaseMetrics.text()).toContain('common.disabled')
    expect(phaseMetrics.text()).toContain('25')
    expect(phaseMetrics.text()).toContain('3200ms')
    expect(phaseMetrics.text()).toContain('1700ms')
    expect(phaseMetrics.text()).toContain('4.0%')
  })

  it('展示 frozen/probation 保护态时使用可读状态和原因', async () => {
    mockGetOpenAIStreamRectifierAdaptiveModelStatuses.mockResolvedValueOnce({
      items: [
        {
          ...modelStatus,
          model: 'client-freeze-model',
          upstream_model: 'gpt-freeze-model',
          source: 'frozen',
          reason: 'freeze_hold',
        },
        {
          ...modelStatus,
          model: 'client-probation-model',
          upstream_model: 'gpt-probation-model',
          source: 'probation',
          reason: 'probation_hold',
        },
      ],
      global: {
        ...baseStatus,
        model: 'all',
        upstream_model: 'all',
        source: 'frozen',
        reason: 'freeze_hold',
      },
      total: 2,
      updated_at: '2026-05-03T10:00:00Z',
    })

    const wrapper = mount(OpsOpenAIStreamRectifierCard, {
      props: { refreshToken: 0 },
    })

    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('冻结保护')
    expect(text).toContain('冻结保护中')
    expect(text).toContain('恢复观察')
    expect(text).toContain('恢复观察中')
    expect(text).not.toContain('freeze_hold')
    expect(text).not.toContain('probation_hold')
  })
})
