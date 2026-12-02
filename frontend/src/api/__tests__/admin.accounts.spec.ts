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

import {
  update,
  getById,
  bulkUpdate,
  confirmBatchDelete,
  exchangeOpenAIWebOAuthCode,
  exportData,
  getAvailableModels,
  previewBatchDelete,
  refreshCredentials,
  refreshOpenAIReferrals,
  sendOpenAIReferralInvite,
  setPrivacy,
} from '@/api/admin/accounts'

describe('admin accounts api', () => {
  beforeEach(() => {
    get.mockReset()
    post.mockReset()
    put.mockReset()
  })

  it('sends a referral invitation once with a 90-second timeout and returns its data', async () => {
    const payload = { email: 'invitee@example.com', program_id: 'program-1', confirmed: true }
    const response = {
      email: payload.email, sent: true, refresh_failed: false, eligibility: null, cache_persisted: true,
    }
    post.mockResolvedValueOnce({ data: response })

    expect(await sendOpenAIReferralInvite(42, payload)).toBe(response)
    expect(post).toHaveBeenCalledOnce()
    expect(post.mock.calls[0]).toStrictEqual([
      '/admin/openai/accounts/42/referrals/invite',
      payload,
      { timeout: 90_000 },
    ])
  })

  it('propagates invitation failures unchanged without retrying', async () => {
    const payload = { email: 'invitee@example.com', program_id: 'program-1', confirmed: true }
    const error = new Error('Invitation result unknown')
    post.mockRejectedValueOnce(error)

    await expect(sendOpenAIReferralInvite(42, payload)).rejects.toBe(error)
    expect(post).toHaveBeenCalledOnce()
    expect(post.mock.calls[0]).toStrictEqual([
      '/admin/openai/accounts/42/referrals/invite',
      payload,
      { timeout: 90_000 },
    ])
  })

  it('refreshes referrals using the default request configuration', async () => {
    const response = { eligibility: null, cache_persisted: true }
    post.mockResolvedValueOnce({ data: response })

    expect(await refreshOpenAIReferrals(42)).toBe(response)
    expect(post).toHaveBeenCalledOnce()
    expect(post.mock.calls[0]).toStrictEqual(['/admin/openai/accounts/42/referrals/refresh'])
  })

  it('passes refresh-token filters through account data export', async () => {
    const response = { accounts: [], proxies: [] }
    get.mockResolvedValue({ data: response })

    const result = await exportData({
      filters: {
        platform: 'openai',
        openai_plan_type: 'prolite',
        has_refresh_token: 'yes',
      },
      includeProxies: false,
    })

    expect(get).toHaveBeenCalledWith('/admin/accounts/data', {
      params: {
        platform: 'openai',
        openai_plan_type: 'prolite',
        has_refresh_token: 'yes',
        include_proxies: 'false',
      },
    })
    expect(result).toBe(response)
  })

  it('uses canonical OpenAI Web OAuth code exchange endpoint', async () => {
    const response = { access_token: 'web-access' }
    post.mockResolvedValue({ data: response })

    const payload = { session_id: 'session-id', code: 'code', state: 'state', proxy_id: 7 }
    const result = await exchangeOpenAIWebOAuthCode(42, payload)

    expect(post).toHaveBeenCalledWith('/admin/openai/web/accounts/42/oauth/exchange-code', payload)
    expect(result).toBe(response)
  })

  it('passes optional timeout through account credential refresh', async () => {
    const account = {
      id: 10,
      platform: 'openai',
      type: 'oauth',
    }
    post.mockResolvedValue({ data: account })

    const result = await refreshCredentials(10, { timeout: 120000 })

    expect(post).toHaveBeenCalledWith('/admin/accounts/10/refresh', undefined, {
      timeout: 120000,
    })
    expect(result).toEqual({ account })
    expect(result.account).toBe(account)
  })

  it.each([undefined, { timeout: 120000 }])('preserves credential refresh warnings with options %j', async (options) => {
    const response = {
      account: { id: 10, platform: 'antigravity', type: 'oauth' },
      message: 'Token refreshed, but project_id is temporarily unavailable',
      warning: 'missing_project_id_temporary',
    }
    post.mockResolvedValue({ data: response })

    const result = await refreshCredentials(10, options)

    expect(result).toBe(response)
    if (options) {
      expect(post).toHaveBeenCalledWith('/admin/accounts/10/refresh', undefined, options)
    } else {
      expect(post).toHaveBeenCalledWith('/admin/accounts/10/refresh')
    }
  })

  it('wraps a plain credential refresh account without timeout options', async () => {
    const account = { id: 10, platform: 'openai', type: 'oauth' }
    post.mockResolvedValue({ data: account })

    expect(await refreshCredentials(10)).toEqual({ account })
    expect(post).toHaveBeenCalledWith('/admin/accounts/10/refresh')
  })

  it('passes refresh flag through account available models request', async () => {
    const models = [{ id: 'claude-sonnet-4.6', display_name: 'Claude Sonnet 4.6' }]
    get.mockResolvedValue({ data: models })

    const result = await getAvailableModels(42, { refresh: true })

    expect(get).toHaveBeenCalledWith('/admin/accounts/42/models', {
      params: { refresh: true },
    })
    expect(result).toBe(models)
  })

  it('previews filtered account deletion with the current filters', async () => {
    const response = {
      filters_hash: 'filters-hash',
      preview_token: 'token',
      confirmed_hash: 'confirmed-hash',
      confirmed_count: 3,
      account_ids: [10, 11, 12],
      accounts: [
        { id: 10, name: 'Parent', platform: 'openai', type: 'oauth', is_shadow: false },
        { id: 11, name: 'Shadow', platform: 'openai', type: 'oauth', parent_account_id: 10, is_shadow: true },
        { id: 12, name: 'Direct', platform: 'openai', type: 'oauth', is_shadow: false },
      ],
      matched_count: 3,
      summary: {
        direct_count: 2,
        shadow_count: 1,
        missing_count: 0,
        platforms: ['openai'],
        types: ['oauth'],
      },
      expires_at: '2026-08-21T12:00:00Z',
    }
    post.mockResolvedValue({ data: response })

    const filters = {
      platform: 'openai',
      status: 'active',
      group: '1,2',
      search: 'target',
      has_refresh_token: 'yes',
      last_used_filter: 'range',
      last_used_start_date: '2026-08-01',
      last_used_end_date: '2026-08-21',
      timezone: 'UTC',
    }
    const result = await previewBatchDelete(filters)

    expect(post).toHaveBeenCalledWith('/admin/accounts/batch-delete/preview', { filters })
    expect(result).toBe(response)
  })

  it('allows an empty filter object when previewing all accounts', async () => {
    const response = {
      filters_hash: 'filters-hash',
      preview_token: 'token',
      confirmed_hash: 'confirmed-hash',
      confirmed_count: 3,
      account_ids: [1, 2, 3],
      accounts: [
        { id: 1, name: 'target', platform: 'openai', type: 'oauth', is_shadow: false },
      ],
      matched_count: 3,
      summary: {
        direct_count: 2,
        shadow_count: 1,
        missing_count: 0,
        platforms: ['openai'],
        types: ['oauth'],
      },
      expires_at: '2026-08-21T12:00:00Z',
    }
    post.mockResolvedValue({ data: response })

    const filters = { platform: 'openai', search: 'target' }
    const result = await previewBatchDelete(filters)

    expect(post).toHaveBeenCalledWith('/admin/accounts/batch-delete/preview', { filters })
    expect(result).toBe(response)
  })

  it('confirms filtered account deletion on the canonical batch-delete route', async () => {
    const response = { deleted_count: 3, failed: 0, direct_deleted_count: 2, shadow_count: 1 }
    post.mockResolvedValue({ data: response })

    const payload = {
      filters: { platform: 'openai', search: 'target' },
      filters_hash: 'filters-hash',
      preview_token: 'token',
      confirmed_hash: 'confirmed-hash',
      confirmed_count: 3,
    }
    const result = await confirmBatchDelete(payload)

    expect(post).toHaveBeenCalledWith('/admin/accounts/batch-delete', payload)
    expect(result).toBe(response)
  })

  it('confirms filtered account deletion on the main batch-delete path', async () => {
    const response = { deleted_count: 3, direct_deleted_count: 2, shadow_count: 1 }
    post.mockResolvedValue({ data: response })

    const payload = {
      filters: { platform: 'openai', status: 'active', group: '1,2', search: 'target' },
      filters_hash: 'filters-hash',
      preview_token: 'token',
      confirmed_hash: 'confirmed-hash',
      confirmed_count: 3,
    }
    const result = await confirmBatchDelete(payload)

    expect(post).toHaveBeenCalledWith('/admin/accounts/batch-delete', payload)
    expect(result).toBe(response)
  })

  it('rejects privacy responses that persist a failed privacy mode', async () => {
    const account = {
      id: 10,
      platform: 'openai',
      type: 'oauth',
      extra: {
        privacy_mode: 'training_set_failed',
      },
    }
    post.mockResolvedValue({ data: account })

    await expect(setPrivacy(10)).rejects.toThrow('Privacy setting failed')
    expect(post).toHaveBeenCalledWith('/admin/accounts/10/set-privacy')
  })
})
