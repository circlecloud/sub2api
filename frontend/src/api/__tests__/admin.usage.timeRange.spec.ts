import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getStats, list } from '@/api/admin/usage'
import { getModelStats, getSnapshotV2, getUserBreakdown } from '@/api/admin/dashboard'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get } }))

const range = {
  start_date: '2026-09-01',
  end_date: '2026-09-01',
  start_time: '2026-09-01T08:35:00+08:00',
  end_time: '2026-09-01T09:15:00+08:00',
  timezone: 'Asia/Shanghai',
  user_id: 12,
}

describe('admin usage exact time request contract', () => {
  beforeEach(() => get.mockReset().mockResolvedValue({ data: { ...range, items: [], models: [], users: [], trend: [] } }))

  it.each([
    { endpoint: '/admin/usage', invoke: () => list({ ...range, page: 3, page_size: 50 }) },
    { endpoint: '/admin/usage/stats', invoke: () => getStats(range) },
    { endpoint: '/admin/dashboard/models', invoke: () => getModelStats(range) },
    { endpoint: '/admin/dashboard/snapshot-v2', invoke: () => getSnapshotV2(range) },
    { endpoint: '/admin/dashboard/user-breakdown', invoke: () => getUserBreakdown(range) },
  ])('forwards paired RFC3339 boundaries unchanged to $endpoint', async ({ endpoint, invoke }) => {
    const response = await invoke()
    expect(get).toHaveBeenCalledWith(endpoint, expect.objectContaining({ params: expect.objectContaining(range) }))
    expect(response).toMatchObject({ start_time: range.start_time, end_time: range.end_time })
  })

  it('keeps legacy date-only calls date-only', async () => {
    await list({ start_date: '2026-09-01', end_date: '2026-09-02' })
    expect(get.mock.calls[0]![1].params).toEqual({ start_date: '2026-09-01', end_date: '2026-09-02' })
  })
})
