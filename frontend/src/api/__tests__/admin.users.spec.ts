import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get,
    post,
  },
}))

import {
  batchUpdateLimits,
  bindUserAuthIdentity,
  getUserApiKeys,
  getAvailableGroups,
  getGroupModels,
  usersAPI,
  type AdminBindAuthIdentityRequest,
  type AdminBoundAuthIdentity,
  type BatchUpdateUserLimitsRequest,
  type BatchUpdateUserLimitsResponse,
} from '@/api/admin/users'
import { listByGroup, listByUser } from '@/api/admin/subscriptions'
import type { PaginatedResponse, UserSubscription } from '@/types'

type Assert<T extends true> = T
type IsExact<T, U> = (
  (<G>() => G extends T ? 1 : 2) extends (<G>() => G extends U ? 1 : 2)
    ? ((<G>() => G extends U ? 1 : 2) extends (<G>() => G extends T ? 1 : 2) ? true : false)
    : false
)

type ExpectedAdminBindAuthIdentityRequest = {
  provider_type: string
  provider_key: string
  provider_subject: string
  issuer?: string
  metadata?: Record<string, unknown>
  channel?: {
    channel: string
    channel_app_id: string
    channel_subject: string
    metadata?: Record<string, unknown>
  }
}

type ExpectedAdminBoundAuthIdentity = {
  user_id: number
  provider_type: string
  provider_key: string
  provider_subject: string
  verified_at?: string | null
  issuer?: string | null
  metadata: Record<string, unknown> | null
  created_at: string
  updated_at: string
  channel?: {
    channel: string
    channel_app_id: string
    channel_subject: string
    metadata: Record<string, unknown> | null
    created_at: string
    updated_at: string
  } | null
}

const requestContractExact: Assert<
  IsExact<AdminBindAuthIdentityRequest, ExpectedAdminBindAuthIdentityRequest>
> = true
const responseContractExact: Assert<
  IsExact<AdminBoundAuthIdentity, ExpectedAdminBoundAuthIdentity>
> = true
const batchRequestContractExact: Assert<
  IsExact<
    BatchUpdateUserLimitsRequest,
    {
      user_ids: number[]
      all?: boolean
      concurrency?: number
      rpm_limit?: number
    }
  >
> = true
const batchResponseContractExact: Assert<
  IsExact<BatchUpdateUserLimitsResponse, { affected: number }>
> = true
const listByGroupResponseContractExact: Assert<
  IsExact<Awaited<ReturnType<typeof listByGroup>>, PaginatedResponse<UserSubscription>>
> = true
const listByUserResponseContractExact: Assert<
  IsExact<Awaited<ReturnType<typeof listByUser>>, UserSubscription[]>
> = true

describe('admin users api auth identity binding', () => {
  beforeEach(() => {
    get.mockReset()
    post.mockReset()
  })

  it('posts the backend-compatible auth identity bind payload and returns the backend response shape', async () => {
    const payload: AdminBindAuthIdentityRequest = {
      provider_type: 'wechat',
      provider_key: 'wechat-main',
      provider_subject: 'union-123',
      metadata: { source: 'admin-repair' },
      channel: {
        channel: 'open',
        channel_app_id: 'wx-open',
        channel_subject: 'openid-123',
        metadata: { scene: 'migration' },
      },
    }

    const response: AdminBoundAuthIdentity = {
      user_id: 9,
      provider_type: 'wechat',
      provider_key: 'wechat-main',
      provider_subject: 'union-123',
      verified_at: '2026-04-22T00:00:00Z',
      issuer: null,
      metadata: { source: 'admin-repair' },
      created_at: '2026-04-22T00:00:00Z',
      updated_at: '2026-04-22T00:00:00Z',
      channel: {
        channel: 'open',
        channel_app_id: 'wx-open',
        channel_subject: 'openid-123',
        metadata: { scene: 'migration' },
        created_at: '2026-04-22T00:00:00Z',
        updated_at: '2026-04-22T00:00:00Z',
      },
    }
    post.mockResolvedValue({ data: response })

    const result = await bindUserAuthIdentity(9, payload)

    expect(post).toHaveBeenCalledWith('/admin/users/9/auth-identities', payload)
    expect(result).toEqual(response)
  })

  it('keeps bind auth identity request and response types aligned with the backend contract', () => {
    expect(requestContractExact).toBe(true)
    expect(responseContractExact).toBe(true)
  })

  it('posts batch limit updates once with only the supplied limit fields', async () => {
    const request: BatchUpdateUserLimitsRequest = {
      user_ids: [4, 7],
      all: false,
      rpm_limit: 0,
    }
    post.mockResolvedValue({ data: { affected: 2 } satisfies BatchUpdateUserLimitsResponse })

    const result = await batchUpdateLimits(request)

    expect(post).toHaveBeenCalledWith('/admin/users/batch-limits', request)
    expect(result).toEqual({ affected: 2 })
    expect(batchRequestContractExact).toBe(true)
    expect(batchResponseContractExact).toBe(true)
  })
})

describe('admin users API key group context', () => {
  beforeEach(() => { get.mockReset() })

  it('returns the target user’s keys and forwards cancellation', async () => {
    const response = { items: [{ id: 10 }], total: 1, page: 1, page_size: 20, pages: 1 }
    const controller = new AbortController()
    get.mockResolvedValue({ data: response })
    await expect(getUserApiKeys(7, { signal: controller.signal })).resolves.toBe(response)
    expect(get).toHaveBeenCalledWith('/admin/users/7/api-keys', { signal: controller.signal })
  })

  it('unwraps the target user’s available groups as an array through the admin export', async () => {
    const groups = [{ id: 2, name: 'Permitted target group' }]
    const controller = new AbortController()
    get.mockResolvedValue({ data: groups })
    await expect(usersAPI.getAvailableGroups(7, { signal: controller.signal })).resolves.toBe(groups)
    expect(get).toHaveBeenCalledWith('/admin/users/7/groups/available', { signal: controller.signal })
    expect(usersAPI.getAvailableGroups).toBe(getAvailableGroups)
  })

  it('reads the group model inventory within the target user’s admin scope', async () => {
    const inventory = { group_id: 2, models: ['target-model'] }
    const controller = new AbortController()
    get.mockResolvedValue({ data: inventory })
    await expect(usersAPI.getGroupModels(7, 2, { signal: controller.signal })).resolves.toBe(inventory)
    expect(get).toHaveBeenCalledWith('/admin/users/7/groups/2/models', { signal: controller.signal })
    expect(usersAPI.getGroupModels).toBe(getGroupModels)
  })

  it('propagates unavailable groups without substituting administrator inventories', async () => {
    const error = { response: { status: 404 } }
    get.mockRejectedValue(error)
    await expect(getGroupModels(8, 99)).rejects.toBe(error)
    expect(get).toHaveBeenCalledWith('/admin/users/8/groups/99/models', undefined)
    expect(get).toHaveBeenCalledOnce()
  })
})

describe('admin subscriptions api nested lists', () => {
  beforeEach(() => {
    get.mockReset()
  })

  it('keeps the group route paginated because the backend explicitly accepts pagination', async () => {
    const response = {
      items: [],
      total: 0,
      page: 2,
      page_size: 50,
      pages: 1,
    } satisfies PaginatedResponse<UserSubscription>
    get.mockResolvedValue({ data: response })

    const result = await listByGroup(7, 2, 50)

    expect(get).toHaveBeenCalledWith('/admin/groups/7/subscriptions', {
      params: { page: 2, page_size: 50 },
    })
    expect(result).toBe(response)
    expect(listByGroupResponseContractExact).toBe(true)
  })

  it('matches the user route direct-array response without pagination parameters', async () => {
    const response: UserSubscription[] = []
    get.mockResolvedValue({ data: response })

    const result = await listByUser(9)

    expect(get).toHaveBeenCalledWith('/admin/users/9/subscriptions')
    expect(result).toBe(response)
    expect(listByUserResponseContractExact).toBe(true)
  })
})
