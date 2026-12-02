import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post, put } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, post, put } }))
import { fetchGoogleQuotaBuckets, getGoogleModelListAccounts, getGoogleSettings, syncGoogleModelList, updateGoogleSettings } from '@/api/admin/settings'

const legacy = { antigravity_model_ids: ['shared'], antigravity_hidden_quota_windows: [] }
beforeEach(() => { vi.resetAllMocks() })

describe('Google settings API', () => {
  it('distinguishes inherited catalogs from explicit empty lists and preserves partial updates', async () => {
    get.mockResolvedValueOnce({ data: legacy })
    expect(await getGoogleSettings()).toEqual({ ...legacy, antigravity_free_model_ids: null, antigravity_paid_model_ids: null,
      antigravity_free_model_catalog: null, antigravity_paid_model_catalog: null, antigravity_quota_tag_prefixes: [], antigravity_quota_bucket_catalog: [] })
    put.mockResolvedValueOnce({ data: { ...legacy, antigravity_free_model_ids: [], antigravity_paid_model_ids: null } })
    expect((await updateGoogleSettings({ antigravity_free_model_ids: [] })).antigravity_free_model_ids).toEqual([])
    expect(put).toHaveBeenCalledWith('/admin/settings/google', { antigravity_free_model_ids: [] })
    put.mockResolvedValueOnce({ data: { ...legacy, antigravity_free_model_ids: null, antigravity_paid_model_ids: ['paid'] } })
    expect((await updateGoogleSettings({ antigravity_free_model_ids: null })).antigravity_free_model_ids).toBeNull()
    expect(put).toHaveBeenLastCalledWith('/admin/settings/google', { antigravity_free_model_ids: null })
  })

  it('searches tiered or all known-plan accounts and parses the confirmed sync response', async () => {
    const accounts = [{ id: 1, name: 'AG', email: 'ag@example.test', plan_type: 'free', type: 'oauth', status: 'active' }]
    get.mockResolvedValue({ data: accounts })
    expect(await getGoogleModelListAccounts({ tier: 'free', q: 'ag' })).toBe(accounts)
    expect(get).toHaveBeenLastCalledWith('/admin/settings/google/model-lists/accounts', { params: { tier: 'free', q: 'ag' } })
    await getGoogleModelListAccounts({ q: 'ag' })
    expect(get).toHaveBeenLastCalledWith('/admin/settings/google/model-lists/accounts', { params: { q: 'ag' } })
    const catalog = { recommended: ['new'], all: ['new', 'image'], source: 'recommended' }
    post.mockResolvedValueOnce({ data: { ...legacy, antigravity_free_model_ids: ['new'], antigravity_paid_model_ids: null,
      antigravity_free_model_catalog: catalog, antigravity_quota_tag_prefixes: [{ group_key: ' GEMINI ', window: ' WEEKLY ', tag_prefix: ' G ' }],
      antigravity_quota_bucket_catalog: [{ group_key: ' GEMINI ', window: ' WEEKLY ', group_name: ' Gemini Models ', bucket_ids: ['gemini-weekly'] }],
      model_sync_warnings: [{ code: 'invalid_recommended_models', count: 1 }] } })
    const result = await syncGoogleModelList({ tier: 'free', account_id: 1 })
    expect(result.antigravity_free_model_ids).toEqual(['new'])
    expect(result.antigravity_free_model_catalog).toEqual(catalog)
    expect(result.antigravity_quota_tag_prefixes).toEqual([{ group_key: 'gemini', window: 'weekly', tag_prefix: 'G' }])
    expect(result.antigravity_quota_bucket_catalog).toEqual([{ group_key: 'gemini', window: 'weekly', group_name: 'Gemini Models', group_description: '', bucket_ids: ['gemini-weekly'] }])
    expect(result.model_sync_warnings).toEqual([{ code: 'invalid_recommended_models', count: 1 }])
    expect(post).toHaveBeenLastCalledWith('/admin/settings/google/model-lists/sync', { tier: 'free', account_id: 1 })
  })

  it('keeps actual bucket identities, custom windows and unmappable entries', async () => {
    const response = { buckets: [
      { group_key: 'gemini', window: 'custom-14d', bucket_id: 'gemini-custom-14d', display_name: 'Custom', group_name: 'Gemini', mappable: true },
      { group_key: '', window: '5h', bucket_id: 'unknown', display_name: 'Unknown', group_name: 'Unknown', mappable: false, warning: 'Unmapped' },
    ] }
    post.mockResolvedValueOnce({ data: response })
    expect(await fetchGoogleQuotaBuckets({ account_id: 1 })).toBe(response)
    expect(post).toHaveBeenCalledWith('/admin/settings/google/quota-buckets/fetch', { account_id: 1 })
    const catalog = [{ group_key: 'gemini', window: 'custom-14d', group_name: 'Gemini Models', group_description: 'Shared quota\nUpstream details', bucket_ids: ['gemini-custom-14d'] }]
    put.mockResolvedValueOnce({ data: { ...legacy, antigravity_quota_bucket_catalog: catalog } })
    expect((await updateGoogleSettings({ antigravity_quota_bucket_catalog: catalog })).antigravity_quota_bucket_catalog).toEqual(catalog)
    expect(put).toHaveBeenCalledWith('/admin/settings/google', { antigravity_quota_bucket_catalog: catalog })
  })
})
