import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { AxiosInstance } from 'axios'
import type { UserBreakdownParams } from '@/api/admin/dashboard'

vi.mock('@/i18n', () => ({
  getLocale: () => 'zh-CN',
}))

describe('usage summary and model pricing API', () => {
  let apiClient: AxiosInstance
  let usageAPI: typeof import('@/api/usage')
  let adminDashboardAPI: typeof import('@/api/admin/dashboard')
  let adapter: ReturnType<typeof vi.fn>

  beforeEach(async () => {
    vi.resetModules()
    const clientMod = await import('@/api/client')
    apiClient = clientMod.apiClient
    usageAPI = await import('@/api/usage')
    adminDashboardAPI = await import('@/api/admin/dashboard')
    adapter = vi.fn().mockResolvedValue({
      status: 200,
      data: { code: 0, data: { items: [], total: { requests: 0, total_tokens: 0, actual_cost: 0 }, truncated: false }, message: 'ok' },
      headers: {},
      config: {},
      statusText: 'OK',
    })
    apiClient.defaults.adapter = adapter
  })

  it('queries trimmed model names once and unwraps pricing including missing models', async () => {
    const prices = { custom: { input_price: 2e-6, output_price: 10e-6, cache_write_price: 4e-6,
      cache_read_price: 0.5e-6, cache_write_1h_price: null, cache_write_12h_price: 8e-6 }, unknown: null }
    adapter.mockResolvedValue({ status: 200, data: { code: 0, data: prices }, headers: {}, config: {}, statusText: 'OK' })
    const controller = new AbortController()
    expect(await usageAPI.getModelPricing([' custom ', 'custom', '', ' ', 'unknown'], { signal: controller.signal })).toEqual(prices)
    const config = adapter.mock.calls[0][0]
    expect(config.method).toBe('post')
    expect(config.url).toBe('/usage/model-pricing')
    expect(JSON.parse(config.data)).toEqual({ models: ['custom', 'unknown'] })
    expect(config.signal).toBe(controller.signal)
    expect(usageAPI.usageAPI.getModelPricing).toBe(usageAPI.getModelPricing)
  })

  it('limits the pricing batch to 100 distinct models and skips empty batches', async () => {
    expect(await usageAPI.getModelPricing(['', ' '])).toEqual({})
    expect(adapter).not.toHaveBeenCalled()
    const models = Array.from({ length: 101 }, (_, index) => `model-${index}`)
    await usageAPI.getModelPricing(models)
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual({ models: models.slice(0, 100) })
  })

  it('passes summary grouping and the complete usage filter contract', async () => {
    await usageAPI.getSummary({
      start_date: '2026-08-01',
      end_date: '2026-08-02',
      granularity: 'hour',
      group_by_api_key: true,
      api_key_id: 3,
      model: 'gpt-5',
      group_id: 7,
      request_type: 'sync',
      billing_type: 1,
      subscription_group_id: 12,
      billing_mode: 'token',
      timezone: 'America/New_York',
    })

    const config = adapter.mock.calls[0][0]
    expect(config.method).toBe('get')
    expect(config.url).toBe('/usage/summary')
    expect(config.params).toEqual(expect.objectContaining({
      granularity: 'hour',
      group_by_api_key: true,
      api_key_id: 3,
      group_id: 7,
      request_type: 'sync',
      billing_type: 1,
      subscription_group_id: 12,
      timezone: 'America/New_York',
    }))
  })

  it.each(['request', 'billing'] as const)('passes %s group source to summary without changing request-group filters', async (groupSource) => {
    const params = {
      group_source: groupSource,
      group_by_api_key: true,
      group_id: 7,
      subscription_group_id: 12,
      timezone: 'UTC',
    }
    await usageAPI.getSummary(params)
    expect(adapter.mock.calls[0][0].url).toBe('/usage/summary')
    expect(adapter.mock.calls[0][0].params).toEqual(params)
  })

  it('keeps summary calls without an explicit group source compatible', async () => {
    await usageAPI.getSummary({ group_by_api_key: false, group_id: 0 })
    expect(adapter.mock.calls[0][0].url).toBe('/usage/summary')
    expect(adapter.mock.calls[0][0].params).toEqual(expect.objectContaining({ group_by_api_key: false, group_id: 0 }))
    expect(adapter.mock.calls[0][0].params).not.toHaveProperty('group_source')
  })

  it('passes filters to the API key breakdown endpoint', async () => {
    await usageAPI.getSummaryAPIKeys({
      start_date: '2026-08-01',
      end_date: '2026-08-02',
      granularity: 'day',
      model: 'claude-sonnet',
      group_id: 9,
      billing_type: 1,
      subscription_group_id: 12,
      timezone: 'UTC',
    })

    const config = adapter.mock.calls[0][0]
    expect(config.method).toBe('get')
    expect(config.url).toBe('/usage/summary/api-keys')
    expect(config.params).toEqual(expect.objectContaining({
      start_date: '2026-08-01',
      end_date: '2026-08-02',
      granularity: 'day',
      model: 'claude-sonnet',
      group_id: 9,
      billing_type: 1,
      subscription_group_id: 12,
      timezone: 'UTC',
    }))
  })

  it.each(['request', 'billing'] as const)('passes %s group source and dimension separately from existing filters', async (groupSource) => {
    const params = { group_source: groupSource, group_dimension_id: 0, group_id: 7, subscription_group_id: 12 }
    await usageAPI.getSummaryAPIKeys(params)
    expect(adapter.mock.calls[0][0].url).toBe('/usage/summary/api-keys')
    expect(adapter.mock.calls[0][0].params).toEqual(expect.objectContaining(params))
    await adminDashboardAPI.getUserBreakdown(params)
    expect(adapter.mock.calls[1][0].url).toBe('/admin/dashboard/user-breakdown')
    expect(adapter.mock.calls[1][0].params).toEqual(expect.objectContaining(params))
  })

  it('passes complete typed admin group breakdown filters without changing their scope', async () => {
    const params: UserBreakdownParams = {
      group_source: 'billing', group_dimension_id: 1, group_id: 0,
      admin_display_cost: true, upstream_model_mismatch: true, model: 'gpt-5',
      user_id: 2, api_key_id: 3, account_id: 4, subscription_group_id: 12, billing_type: 1,
      request_type: 'sync', stream: false, native_compaction_v2: false,
      start_date: '2026-08-01', end_date: '2026-08-02',
    }
    await adminDashboardAPI.getUserBreakdown(params)
    expect(adapter.mock.calls[0][0].url).toBe('/admin/dashboard/user-breakdown')
    expect(adapter.mock.calls[0][0].params).toEqual({
      ...params,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    })
  })

  it.each(['request', 'billing'] as const)('passes %s source to both snapshot endpoints and preserves the groups shape', async (groupSource) => {
    const groups = [{ group_id: 1, group_name: 'group', requests: 2, total_tokens: 3, cost: 0.2, actual_cost: 0.1 }]
    adapter.mockResolvedValue({ status: 200, data: { code: 0, data: { groups }, message: 'ok' }, headers: {}, config: {}, statusText: 'OK' })
    const params = { group_source: groupSource, group_id: 7, subscription_group_id: 12, include_group_stats: true, include_trend: false, include_model_stats: false }
    expect(await usageAPI.getDashboardSnapshotV2(params)).toEqual({ groups })
    expect(adapter.mock.calls[0][0].url).toBe('/usage/dashboard/snapshot-v2')
    expect(adapter.mock.calls[0][0].params).toEqual(expect.objectContaining(params))
    expect(await adminDashboardAPI.getSnapshotV2(params)).toEqual({ groups })
    expect(adapter.mock.calls[1][0].url).toBe('/admin/dashboard/snapshot-v2')
    expect(adapter.mock.calls[1][0].params).toEqual(expect.objectContaining(params))
  })

  it('defaults both snapshot and breakdown endpoints to request group source', async () => {
    await usageAPI.getDashboardSnapshotV2()
    await adminDashboardAPI.getSnapshotV2()
    await usageAPI.getSummaryAPIKeys({})
    await adminDashboardAPI.getUserBreakdown({})
    for (const [config] of adapter.mock.calls) {
      expect(config.params).toEqual(expect.objectContaining({ group_source: 'request' }))
      expect(config.params).not.toHaveProperty('group_dimension_id')
    }
    expect(adapter).toHaveBeenCalledTimes(4)
  })

  it('preserves explicit group_id=0 and omits a missing group filter', async () => {
    await usageAPI.getSummaryAPIKeys({ group_id: 0 })
    expect(adapter.mock.calls[0][0].params).toEqual(expect.objectContaining({ group_id: 0 }))

    await usageAPI.getSummaryAPIKeys({})
    expect(adapter.mock.calls[1][0].params).not.toHaveProperty('group_id')
  })
})
