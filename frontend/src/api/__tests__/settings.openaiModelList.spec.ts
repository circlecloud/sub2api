import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post, put } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get,
    post,
    put,
  },
}))

import { getOpenAIModelListAccounts, syncOpenAIModelList } from '@/api/admin/settings'

describe('admin settings OpenAI model list api', () => {
  beforeEach(() => {
    get.mockReset()
    post.mockReset()
    put.mockReset()
  })

  it('loads remote-search account candidates', async () => {
    const response = [
      { id: 101, name: 'Free Account', email: 'free@example.com', plan_type: 'free', type: 'oauth', status: 'active' },
    ]
    get.mockResolvedValue({ data: response })

    await expect(getOpenAIModelListAccounts({ tier: 'free', q: 'free@example.com' })).resolves.toBe(response)

    expect(get).toHaveBeenCalledWith('/admin/settings/openai/model-lists/accounts', {
      params: { tier: 'free', q: 'free@example.com' },
    })
  })

  it('syncs a selected account model list', async () => {
    const response = {
      openai_free_model_ids: ['free-a'],
      openai_paid_model_ids: ['paid-a'],
    }
    post.mockResolvedValue({ data: response })

    await expect(syncOpenAIModelList({ tier: 'paid', account_id: 202 })).resolves.toBe(response)

    expect(post).toHaveBeenCalledWith('/admin/settings/openai/model-lists/sync', {
      tier: 'paid',
      account_id: 202,
    })
  })
})
