import { beforeEach, describe, expect, it, vi } from 'vitest'

const { post, deleteRequest } = vi.hoisted(() => ({
  post: vi.fn(),
  deleteRequest: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    post,
    delete: deleteRequest,
  },
}))

import {
  checkPoolObservabilityMemberQuality,
  deletePoolObservabilityMember,
  getPoolObservabilityMemberGeos,
  testPoolObservabilityMember,
} from '@/api/admin/proxies'

describe('admin proxies member geo api', () => {
  beforeEach(() => {
    post.mockReset()
    deleteRequest.mockReset()
  })

  it('posts only the requested current-page member ids and forwards cancellation', async () => {
    const controller = new AbortController()
    const geos = [{ member_id: 101, country_code: 'JP' }]
    post.mockResolvedValue({ data: geos })

    const result = await getPoolObservabilityMemberGeos(7, [101, 102], { signal: controller.signal })

    expect(post).toHaveBeenCalledWith(
      '/admin/proxies/7/pool-observability/member-geos',
      { member_ids: [101, 102] },
      { signal: controller.signal }
    )
    expect(result).toBe(geos)
  })

  it('uses member-scoped test and quality-check endpoints and forwards cancellation', async () => {
    const controller = new AbortController()
    const testResult = { success: true, message: 'ok', latency_ms: 42 }
    const qualityResult = { proxy_id: 7, score: 100, grade: 'A', summary: 'ok', passed_count: 1, warn_count: 0, failed_count: 0, challenge_count: 0, checked_at: 1788019200, items: [] }
    post.mockResolvedValueOnce({ data: testResult }).mockResolvedValueOnce({ data: qualityResult })

    await expect(testPoolObservabilityMember(7, 101, { signal: controller.signal })).resolves.toBe(testResult)
    await expect(checkPoolObservabilityMemberQuality(7, 101, { signal: controller.signal })).resolves.toBe(qualityResult)

    expect(post).toHaveBeenNthCalledWith(1, '/admin/proxies/7/pool-observability/members/101/test', undefined, { signal: controller.signal })
    expect(post).toHaveBeenNthCalledWith(2, '/admin/proxies/7/pool-observability/members/101/quality-check', undefined, { signal: controller.signal })
  })

  it('uses the member-scoped delete endpoint and forwards cancellation', async () => {
    const controller = new AbortController()
    const result = { message: 'deleted' }
    deleteRequest.mockResolvedValue({ data: result })

    await expect(deletePoolObservabilityMember(7, 101, { signal: controller.signal })).resolves.toBe(result)

    expect(deleteRequest).toHaveBeenCalledWith('/admin/proxies/7/pool-observability/members/101', { signal: controller.signal })
  })
})
