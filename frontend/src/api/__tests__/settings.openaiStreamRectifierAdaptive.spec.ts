import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get } = vi.hoisted(() => ({
  get: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get,
  },
}))

import { getOpenAIStreamRectifierAdaptiveModelStatuses, getOpenAIStreamRectifierAdaptiveStatus } from '@/api/admin/settings'

describe('admin settings OpenAI stream rectifier adaptive api', () => {
  beforeEach(() => {
    get.mockReset()
  })

  it('fetches adaptive model statuses without params', async () => {
    const response = { items: [], global: { model: 'all', upstream_model: 'all' }, total: 0, updated_at: '2026-05-03T00:00:00Z' }
    get.mockResolvedValue({ data: response })

    const result = await getOpenAIStreamRectifierAdaptiveModelStatuses()

    expect(get).toHaveBeenCalledWith('/admin/settings/openai/stream-rectifier/adaptive-model-statuses', undefined)
    expect(result).toBe(response)
  })

  it('serializes adaptive model status query params', async () => {
    const response = { items: [], global: { model: 'all', upstream_model: 'all' }, total: 0, updated_at: '2026-05-03T00:00:00Z' }
    get.mockResolvedValue({ data: response })

    await getOpenAIStreamRectifierAdaptiveModelStatuses({ model: ['gpt-5.5', ' gpt-5.4-mini '], limit: 20 })

    expect(get).toHaveBeenCalledWith('/admin/settings/openai/stream-rectifier/adaptive-model-statuses', {
      params: { model: 'gpt-5.5,gpt-5.4-mini', limit: 20 },
    })
  })

  it('fetches adaptive status from the dedicated endpoint', async () => {
    const response = {
      enabled: true,
      applied: true,
      source: 'adaptive',
      reason: 'ok',
      updated_at: '2026-05-03T00:00:00Z',
      response_header_enabled: true,
      first_token_enabled: true,
      static_response_header_timeouts: [1, 2],
      static_first_token_timeouts: [3, 4],
      suggested_response_header_timeouts: [2, 3],
      suggested_first_token_timeouts: [4, 5],
      effective_response_header_timeouts: [2, 3],
      effective_first_token_timeouts: [4, 5],
      response_header: {
        sample_count: 10,
        success_count: 9,
        timeout_count: 1,
        failure_count: 0,
        retry_succeeded_count: 1,
        exhausted_count: 0,
        p50_ms: 100,
        p90_ms: 200,
        p95_ms: 250,
        avg_ms: 120,
        timeout_rate: 0.1,
      },
      first_token: {
        sample_count: 8,
        success_count: 7,
        timeout_count: 1,
        failure_count: 0,
        retry_succeeded_count: 1,
        exhausted_count: 0,
        p50_ms: 300,
        p90_ms: 500,
        p95_ms: 600,
        avg_ms: 350,
        timeout_rate: 0.125,
      },
      request: {
        request_count: 10,
        retry_count: 2,
        retry_rate: 0.2,
        retry_success_rate: 0.5,
        exhausted_rate: 0,
        upstream_error_rate: 0.1,
      },
    }
    get.mockResolvedValue({ data: response })

    const result = await getOpenAIStreamRectifierAdaptiveStatus()

    expect(get).toHaveBeenCalledWith('/admin/settings/openai/stream-rectifier/adaptive-status')
    expect(result).toBe(response)
  })
})
