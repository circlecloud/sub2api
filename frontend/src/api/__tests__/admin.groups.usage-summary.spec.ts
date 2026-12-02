import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get } = vi.hoisted(() => ({
  get: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: { get },
}))

import { getAll, getUsageSummary } from '@/api/admin/groups'

describe('admin group usage summary API', () => {
  beforeEach(() => {
    get.mockReset()
    get.mockResolvedValue({ data: [] })
  })

  it('does not send browser timezone parameters', async () => {
    const summary = [
      { group_id: 1, today_cost: 1.25, yesterday_cost: 2.5, total_cost: 9.75 },
    ]
    get.mockResolvedValue({ data: summary })

    await expect(getUsageSummary()).resolves.toEqual(summary)

    expect(get).toHaveBeenCalledWith('/admin/groups/usage-summary')
  })

  it('forwards cancellation when loading active group candidates', async () => {
    const controller = new AbortController()
    await getAll({ signal: controller.signal })
    expect(get).toHaveBeenCalledWith('/admin/groups/all', { params: undefined, signal: controller.signal })
  })

  it('forwards cancellation across paginated inventory requests', async () => {
    const controller = new AbortController()
    get.mockResolvedValueOnce({ data: { items: [{ id: 1 }], pages: 2 } }).mockResolvedValueOnce({ data: { items: [{ id: 2 }], pages: 2 } })
    await expect(getAll({ include_inactive: true, signal: controller.signal })).resolves.toEqual([{ id: 1 }, { id: 2 }])
    expect(get).toHaveBeenCalledTimes(2)
    expect(get.mock.calls.every((call) => call[1].signal === controller.signal)).toBe(true)
  })
})
