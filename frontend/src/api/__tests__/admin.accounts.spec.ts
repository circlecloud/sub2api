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
  list,
  listWithEtag,
  previewBulkUpdateTargets,
  resolveBulkUpdateTargets,
  createExcelShadow,
  update,
  getById,
  prepareOpenAISiwcParent,
  getUsage,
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
  it('resolves selected account identity by IDs without requesting credentials', async () => {
    const result = { total: 1, items: [{ id: 42, platform: 'openai', type: 'oauth', parent_account_id: 1, upstream_protocol: 'excel', quota_dimension: 'global' }] }
    post.mockResolvedValueOnce({ data: result })
    expect(await resolveBulkUpdateTargets({ account_ids: [42] })).toEqual(result)
    expect(post).toHaveBeenCalledWith('/admin/accounts/bulk-update/resolve', { account_ids: [42] })
    expect(get).not.toHaveBeenCalled()
  })

  it('preserves the preview capability summary', async () => {
    const response = { count: 100, platforms: ['openai'], types: ['oauth'], capabilities: { identity_complete: true, all_excel: true, has_excel: true, has_other_shadow: false, can_edit_proxy: true, can_edit_excel_fast_billing: true, can_edit_temp_unschedulable: true, can_edit_compact: false, can_edit_long_context: false, min_concurrency: 0 } }
    post.mockResolvedValueOnce({ data: response })
    expect(await previewBulkUpdateTargets({ shadow_type: 'excel' })).toEqual(response)
    expect(post).toHaveBeenCalledWith('/admin/accounts/bulk-update/preview', { filters: { shadow_type: 'excel' } })
  })

  it.each(['none', 'all', 'spark', 'excel'])('forwards shadow_type=%s across all filtered requests', async shadow_type => {
    const filters = { shadow_type }
    get.mockResolvedValue({ data: {}, headers: {}, status: 200 })
    post.mockResolvedValue({ data: {} })
    await list(2, 20, filters)
    await listWithEtag(2, 20, filters)
    await previewBulkUpdateTargets(filters)
    await resolveBulkUpdateTargets(filters)
    await bulkUpdate({ filters, updates: { schedulable: true } })
    await previewBatchDelete(filters)
    await confirmBatchDelete({ filters, filters_hash: 'hash', preview_token: 'token', confirmed_hash: 'hash', confirmed_count: 1 })
    await exportData({ filters })
    expect(get.mock.calls.slice(0, 2).every(call => call[1].params.shadow_type === shadow_type)).toBe(true)
    expect(get).toHaveBeenLastCalledWith('/admin/accounts/data', { params: { shadow_type } })
    expect(post.mock.calls).toHaveLength(5)
    for (const call of post.mock.calls) expect(call[1].filters).toEqual(filters)
  })

  beforeEach(() => {
    get.mockReset()
    post.mockReset()
    put.mockReset()
  })

  it.each([true, { force: true }])('preserves legacy and options usage force requests (%j)', async options => {
    const response = { five_hour: { utilization: 25 } }
    get.mockResolvedValue({ data: response })

    expect(await getUsage(42, 'active', options)).toBe(response)
    expect(get).toHaveBeenLastCalledWith('/admin/accounts/42/usage', {
      params: { source: 'active', force: true },
    })
    expect(await getUsage(42, undefined, options)).toBe(response)
    expect(get).toHaveBeenLastCalledWith('/admin/accounts/42/usage', { params: { force: true } })
    expect(get).toHaveBeenCalledTimes(2)
  })

  it.each([undefined, false, {}, { force: false }])('keeps usage cache reads unforced (%j)', async options => {
    const response = { five_hour: { utilization: 25 } }
    get.mockResolvedValue({ data: response })

    expect(await getUsage(42, 'passive', options)).toBe(response)
    expect(get).toHaveBeenLastCalledWith('/admin/accounts/42/usage', { params: { source: 'passive' } })
    expect(await getUsage(42, undefined, options)).toBe(response)
    expect(get).toHaveBeenLastCalledWith('/admin/accounts/42/usage', { params: undefined })
    expect(get).toHaveBeenCalledTimes(2)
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

  it('creates an Excel shadow without sending resource fields', async () => {
    const response = { id: 43, name: 'Excel shadow' }
    const payload = { name: 'Excel shadow', group_ids: [7], priority: 10, concurrency: 20 }
    post.mockResolvedValueOnce({ data: response })

    expect(await createExcelShadow(42, payload)).toBe(response)
    expect(post).toHaveBeenCalledOnce()
    expect(post.mock.calls[0]).toStrictEqual(['/admin/accounts/42/shadow', {
      name: 'Excel shadow',
      group_ids: [7],
      proxy_id: undefined,
      proxy_pool_config: undefined,
      shadow_type: 'excel',
    }])
  })

  it.each([
    { proxy_id: undefined, proxy_pool_config: undefined },
    { proxy_id: 0, proxy_pool_config: undefined },
    { proxy_id: 8, proxy_pool_config: undefined },
    { proxy_id: 9, proxy_pool_config: { count: 1, concurrency: 0 } },
    { proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 256 } }
  ])('serializes Excel independent proxy fields in one create request: %j', async (proxy) => {
    post.mockResolvedValueOnce({ data: { id: 43 } })
    const payload = { name: 'Excel', ...proxy, shadow_type: 'spark', concurrency: 99,
      credentials: { access_token: 'parent-token' }, extra: { proxy_pool_config: { count: 99, concurrency: 99 } } }
    await createExcelShadow(42, payload)
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/admin/accounts/42/shadow', {
      name: 'Excel', group_ids: undefined, ...proxy, shadow_type: 'excel'
    })
    expect(put).not.toHaveBeenCalled()
  })

  it('forwards an explicit abort signal when loading account details', async () => {
    const signal = new AbortController().signal
    const response = { id: 42, platform: 'openai' }
    get.mockResolvedValueOnce({ data: response })

    expect(await getById(42, signal)).toEqual(response)
    expect(get).toHaveBeenCalledOnce()
    expect(get.mock.calls[0]).toStrictEqual(['/admin/accounts/42', { signal }])
    expect(get.mock.calls[0][1].signal).toBe(signal)
  })

  it('requests SIWC parent preparation on the account detail endpoint', async () => {
    const response = { id: 42, siwc_parent_login: { email: 'parent@example.invalid', has_password: true, has_totp_secret: false } }
    get.mockResolvedValueOnce({ data: response }).mockResolvedValueOnce({ data: { id: 42 } })

    expect(await prepareOpenAISiwcParent(42)).toBe(response)
    await getById(42)

    expect(get.mock.calls).toStrictEqual([
      ['/admin/accounts/42', { params: { prepare_siwc_parent: 1 } }],
      ['/admin/accounts/42'],
    ])
  })

  it('round-trips local Excel proxy settings and explicit cleared assignments', async () => {
    const response = { id: 43, parent_account_id: 42, upstream_protocol: 'excel', proxy_id: 9,
      proxy_pool_config: { count: 2, concurrency: 4 }, proxy_pool_assignment: null }
    get.mockResolvedValueOnce({ data: response })
    expect(await getById(43)).toEqual(response)
    const proxy = { proxy_id: 9, proxy_pool_config: { count: 0, concurrency: 0 } }
    put.mockResolvedValueOnce({ data: { ...response, proxy_pool_config: null } })
    const updated = await update(43, proxy)
    expect(put).toHaveBeenCalledWith('/admin/accounts/43', proxy)
    expect(updated.proxy_pool_config).toBeNull()
    expect(updated.proxy_pool_assignment).toBeNull()
    post.mockResolvedValueOnce({ data: { success: 2, failed: 0 } })
    await bulkUpdate([42, 43], proxy)
    expect(post).toHaveBeenCalledTimes(1)
    expect(post.mock.calls[0][1]).toEqual({ account_ids: [42, 43], ...proxy })
  })

  it('forces the Excel shadow type when the payload supplies another type', async () => {
    const payload = { name: 'Excel shadow', group_ids: [], shadow_type: 'spark' }
    post.mockResolvedValueOnce({ data: { id: 43 } })

    await createExcelShadow(42, payload)

    expect(post).toHaveBeenCalledOnce()
    expect(post.mock.calls[0]).toStrictEqual(['/admin/accounts/42/shadow', {
      name: 'Excel shadow',
      group_ids: [],
      proxy_id: undefined,
      proxy_pool_config: undefined,
      shadow_type: 'excel',
    }])
    expect(payload.shadow_type).toBe('spark')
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
