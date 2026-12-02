import { beforeEach, describe, expect, it, vi } from 'vitest'
const { get, put, post } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, put, post } }))
import { getImageUpscaleSettings, updateImageUpscaleSettings, checkImageUpscaleHealth } from '@/api/admin/settings'

const settings = { service_url: 'http://192.168.1.21:8091', api_key_configured: true, enabled_group_ids: [2, 3], timeout_seconds: 390 }
beforeEach(() => vi.resetAllMocks())
describe('image upscale admin API', () => {
  it('loads settings through the admin backend', async () => {
    get.mockResolvedValue({ data: settings })
    expect(await getImageUpscaleSettings()).toEqual(settings)
    expect(get).toHaveBeenCalledWith('/admin/settings/image-upscale')
  })
  it('updates only upscale fields, including an empty key to retain the existing secret', async () => {
    put.mockResolvedValue({ data: settings })
    const payload = { service_url: settings.service_url, api_key: '', enabled_group_ids: [2, 3], timeout_seconds: 390 }
    expect(await updateImageUpscaleSettings(payload)).toEqual(settings)
    expect(put).toHaveBeenCalledWith('/admin/settings/image-upscale', payload)
  })
  it.each(['healthz', 'readyz'] as const)('checks %s using the backend saved configuration', async (check) => {
    const result = { check, ok: true, status_code: 200, body: { ready: true } }
    post.mockResolvedValue({ data: result })
    expect(await checkImageUpscaleHealth(check)).toEqual(result)
    expect(post).toHaveBeenCalledWith('/admin/settings/image-upscale/health', { check })
  })
})
