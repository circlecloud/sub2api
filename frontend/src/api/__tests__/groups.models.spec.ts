import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getModels, userGroupsAPI } from '@/api/groups'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get } }))

describe('user group models API', () => {
  beforeEach(() => {
    get.mockReset()
  })

  it('unwraps the JWT group inventory endpoint and forwards cancellation', async () => {
    const inventory = { group_id: 42, models: ['model-one', 'model-two'] }
    get.mockResolvedValue({ data: inventory })
    const controller = new AbortController()
    await expect(userGroupsAPI.getModels(42, { signal: controller.signal })).resolves.toEqual(inventory)
    expect(get).toHaveBeenCalledWith('/groups/42/models', { signal: controller.signal })
  })

  it('propagates permission failures without inventing model results', async () => {
    const error = { response: { status: 403 } }
    get.mockRejectedValue(error)
    await expect(getModels(42)).rejects.toBe(error)
    expect(get).toHaveBeenCalledWith('/groups/42/models', undefined)
  })
})
