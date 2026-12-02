import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AxiosInstance } from 'axios'

vi.mock('@/i18n', () => ({
  getLocale: () => 'en-US',
}))

describe('dashboard activity API', () => {
  let apiClient: AxiosInstance
  let usageAPI: typeof import('@/api/usage')
  let adapter: ReturnType<typeof vi.fn>

  beforeEach(async () => {
    vi.resetModules()
    const clientModule = await import('@/api/client')
    apiClient = clientModule.apiClient
    usageAPI = await import('@/api/usage')
    adapter = vi.fn().mockResolvedValue({
      status: 200,
      data: {
        code: 0,
        data: {
          items: [],
          start_date: '2025-09-04',
          end_date: '2026-09-03',
          timezone: 'America/New_York',
        },
        message: 'ok',
      },
      headers: {},
      config: {},
      statusText: 'OK',
    })
    apiClient.defaults.adapter = adapter
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('requests the dashboard activity endpoint with the supplied timezone', async () => {
    const response = await usageAPI.getDashboardActivity({ timezone: 'America/New_York' })

    const config = adapter.mock.calls[0][0]
    expect(config.method).toBe('get')
    expect(config.url).toBe('/usage/dashboard/activity')
    expect(config.params).toEqual({ timezone: 'America/New_York' })
    expect(response.end_date).toBe('2026-09-03')
  })

  it('injects the browser timezone when params are omitted', async () => {
    vi.spyOn(Intl, 'DateTimeFormat').mockReturnValue({
      resolvedOptions: () => ({ timeZone: 'Asia/Shanghai' }),
    } as Intl.DateTimeFormat)

    await usageAPI.getDashboardActivity()

    const config = adapter.mock.calls[0][0]
    expect(config.url).toBe('/usage/dashboard/activity')
    expect(config.params).toEqual({ timezone: 'Asia/Shanghai' })
  })

  it('exposes the method on usageAPI', () => {
    expect(usageAPI.usageAPI.getDashboardActivity).toBe(usageAPI.getDashboardActivity)
  })
})
