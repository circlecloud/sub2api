import { beforeEach, describe, expect, expectTypeOf, it, vi } from 'vitest'
import type { AxiosInstance } from 'axios'
import type { ApiKey, CreateApiKeyRequest, UpdateApiKeyRequest } from '@/types'

vi.mock('@/i18n', () => ({
  getLocale: () => 'zh-CN'
}))

describe('keysAPI configuration payloads', () => {
  let apiClient: AxiosInstance
  let keysAPI: typeof import('@/api/keys')
  let adapter: ReturnType<typeof vi.fn>

  beforeEach(async () => {
    vi.resetModules()
    const clientMod = await import('@/api/client')
    apiClient = clientMod.apiClient
    keysAPI = await import('@/api/keys')
    adapter = vi.fn().mockResolvedValue({
      status: 200,
      data: { code: 0, data: { id: 1, name: 'multi-key' }, message: 'ok' },
      headers: {},
      config: {},
      statusText: 'OK'
    })
    apiClient.defaults.adapter = adapter
  })

  it('preserves optional response fields for shallow projections and optional write fields', () => {
    expectTypeOf<ApiKey['concurrency_limit']>().toEqualTypeOf<number | undefined>()
    expectTypeOf<ApiKey['rpm_limit']>().toEqualTypeOf<number | undefined>()
    expectTypeOf<CreateApiKeyRequest['concurrency_limit']>().toEqualTypeOf<number | undefined>()
    expectTypeOf<CreateApiKeyRequest['rpm_limit']>().toEqualTypeOf<number | undefined>()
    expectTypeOf<UpdateApiKeyRequest['concurrency_limit']>().toEqualTypeOf<number | undefined>()
    expectTypeOf<UpdateApiKeyRequest['rpm_limit']>().toEqualTypeOf<number | undefined>()
  })

  it.each([
    { concurrency_limit: 0, rpm_limit: 0 },
    { concurrency_limit: 5, rpm_limit: 120 },
    { concurrency_limit: 2147483647, rpm_limit: 2147483647 },
    { concurrency_limit: 0 },
    { rpm_limit: 0 },
    {}
  ])('passes only explicitly configured request limits when creating: %j', async (limits) => {
    await keysAPI.create('limited-key', undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, limits)
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual({ name: 'limited-key', ...limits })
  })

  it.each([
    { concurrency_limit: 0 }, { rpm_limit: 0 },
    { concurrency_limit: 7, rpm_limit: 100 },
    { concurrency_limit: 2147483647, rpm_limit: 2147483647 }
  ])('preserves explicit zeroes and independent request-limit updates: %j', async (limits) => {
    await keysAPI.update(1, limits)
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual(limits)
  })

  it('updates routing and the global model allowlist together while omitting request limits', async () => {
    const updates = {
      group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2, 1],
      model_allowlist: { enabled: true, models: ['models/Exact-ID', 'exact-id'] }
    }
    await keysAPI.update(1, updates)
    expect(adapter).toHaveBeenCalledOnce()
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual(updates)
  })

  it.each([{}, { concurrency_limit: 0, rpm_limit: 120 }])('keeps returned request limits exactly as loaded: %j', async (limits) => {
    adapter.mockResolvedValueOnce({
      status: 200, data: { code: 0, data: { id: 1, ...limits }, message: 'ok' }, headers: {}, config: {}, statusText: 'OK'
    })
    const key = await keysAPI.getById(1)
    expect(key).toEqual({ id: 1, ...limits })
    expect(adapter.mock.calls[0][0]).toMatchObject({ method: 'get', url: '/keys/1' })
  })

  it('passes multi_group_routing_enabled and billing_group_ids when creating keys', async () => {
    await keysAPI.create('multi-key', 2, undefined, [], [], 0, undefined, undefined, {
      multi_group_routing_enabled: true,
      billing_group_ids: [2, 3]
    })

    const config = adapter.mock.calls[0][0]
    expect(config.method).toBe('post')
    expect(config.url).toBe('/keys')
    expect(JSON.parse(config.data)).toEqual({
      name: 'multi-key',
      group_id: 2,
      quota: 0,
      multi_group_routing_enabled: true,
      billing_group_ids: [2, 3]
    })
  })

  it.each([true, false])('passes an explicit model_allowlist with enabled=%s when creating keys', async (enabled) => {
    const modelAllowlist = { enabled, models: ['Gemini-Pro', 'Gemini-Pro-thinking', 'foo', 'models/foo'] }
    await keysAPI.create('restricted-key', 2, undefined, undefined, undefined, undefined, undefined, undefined, undefined, modelAllowlist)
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual({
      name: 'restricted-key', group_id: 2, model_allowlist: modelAllowlist
    })
  })

  it('omits model_allowlist when creating a key without an explicit configuration', async () => {
    await keysAPI.create('legacy-key')
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual({ name: 'legacy-key' })
  })

  it.each([true, false])('passes an explicit model_allowlist with enabled=%s when updating keys', async (enabled) => {
    const modelAllowlist = { enabled, models: ['Gemini-Pro', 'Gemini-Pro-thinking', 'foo', 'models/foo'] }
    await keysAPI.update(1, { model_allowlist: modelAllowlist })
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual({ model_allowlist: modelAllowlist })
  })

  it('keeps model_allowlist omitted for unrelated status updates', async () => {
    await keysAPI.toggleStatus(1, 'inactive')
    expect(JSON.parse(adapter.mock.calls[0][0].data)).toEqual({ status: 'inactive' })
  })

  it('passes multi_group_routing_enabled and billing_group_ids when updating keys', async () => {
    await keysAPI.update(1, {
      group_id: 2,
      multi_group_routing_enabled: true,
      billing_group_ids: [2, 3]
    })

    const config = adapter.mock.calls[0][0]
    expect(config.method).toBe('put')
    expect(config.url).toBe('/keys/1')
    expect(JSON.parse(config.data)).toEqual({
      group_id: 2,
      multi_group_routing_enabled: true,
      billing_group_ids: [2, 3]
    })
  })
})
