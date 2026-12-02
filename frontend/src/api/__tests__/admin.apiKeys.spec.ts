import { describe, expect, it, vi, beforeEach } from 'vitest'
import { updateApiKeyGroup } from '@/api/admin/apiKeys'
import { apiClient } from '@/api/client'

vi.mock('@/api/client', () => ({
  apiClient: {
    put: vi.fn()
  }
}))

describe('admin apiKeys API', () => {
  beforeEach(() => {
    vi.mocked(apiClient.put).mockReset()
    vi.mocked(apiClient.put).mockResolvedValue({ data: { api_key: { id: 10 }, auto_granted_group_access: false } })
  })

  it('sends full multi-group route payload', async () => {
    await updateApiKeyGroup(10, {
      group_id: 2,
      multi_group_routing_enabled: true,
      billing_group_ids: [2, 3]
    })

    expect(apiClient.put).toHaveBeenCalledWith('/admin/api-keys/10', {
      group_id: 2,
      multi_group_routing_enabled: true,
      billing_group_ids: [2, 3]
    }, undefined)
  })

  it('keeps legacy group id shorthand', async () => {
    await updateApiKeyGroup(10, null)

    expect(apiClient.put).toHaveBeenCalledWith('/admin/api-keys/10', { group_id: 0 }, undefined)
  })

  it('forwards cancellation for a routing save', async () => {
    const controller = new AbortController()
    const payload = { group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2] }
    await updateApiKeyGroup(10, payload, { signal: controller.signal })
    expect(apiClient.put).toHaveBeenCalledWith('/admin/api-keys/10', payload, { signal: controller.signal })
  })

  it('sends an explicit zero id with routing disabled when unbinding a routed key', async () => {
    const payload = { group_id: 0, multi_group_routing_enabled: false, billing_group_ids: [] }
    await updateApiKeyGroup(10, payload)
    expect(apiClient.put).toHaveBeenCalledWith('/admin/api-keys/10', payload, undefined)
  })
})
