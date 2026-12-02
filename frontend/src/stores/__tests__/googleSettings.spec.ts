import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useGoogleSettingsStore } from '../googleSettings'

const { getGoogleSettings, updateGoogleSettings, syncGoogleModelList } = vi.hoisted(() => ({ getGoogleSettings: vi.fn(), updateGoogleSettings: vi.fn(), syncGoogleModelList: vi.fn() }))
vi.mock('@/api/admin/settings', () => ({ getGoogleSettings, updateGoogleSettings, syncGoogleModelList }))
const initial = { antigravity_model_ids: ['shared'], antigravity_free_model_ids: null, antigravity_paid_model_ids: null,
  antigravity_free_model_catalog: null, antigravity_paid_model_catalog: null, antigravity_hidden_quota_windows: [], antigravity_quota_tag_prefixes: [], antigravity_quota_bucket_catalog: [] }
beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  getGoogleSettings.mockResolvedValue(initial)
})

describe('Google settings store', () => {
  it('serializes sync and manual saves and ignores an older settings read', async () => {
    let finishLoad!: (result: unknown) => void
    let finishSync!: (result: unknown) => void
    getGoogleSettings.mockImplementationOnce(() => new Promise(resolve => { finishLoad = resolve }))
    syncGoogleModelList.mockImplementationOnce(() => new Promise(resolve => { finishSync = resolve }))
    const synced = { ...initial, antigravity_free_model_ids: ['new'] }
    const catalog = [{ group_key: 'gemini', window: 'weekly', group_name: 'Gemini Models', group_description: 'Shared quota', bucket_ids: ['gemini-weekly'] }]
    const saved = { ...synced, antigravity_paid_model_ids: [], antigravity_quota_bucket_catalog: catalog }
    updateGoogleSettings.mockResolvedValue(saved)
    const store = useGoogleSettingsStore()
    const load = store.load()
    const sync = store.syncModelList({ tier: 'free', account_id: 1 })
    const save = store.save({ antigravity_paid_model_ids: [], antigravity_quota_bucket_catalog: catalog })
    await Promise.resolve()
    expect(store.saving).toBe(true)
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    finishSync(synced)
    await sync
    await save
    finishLoad(initial)
    await load
    expect(store.settings).toEqual(saved)
    expect(store.catalogRevision).toBe(2)
    expect(store.saving).toBe(false)
  })

  it('retains confirmed settings after sync failure and permits a subsequent save', async () => {
    const store = useGoogleSettingsStore()
    await store.load()
    const revision = store.catalogRevision
    syncGoogleModelList.mockRejectedValueOnce(new Error('upstream failed'))
    await expect(store.syncModelList({ tier: 'free', account_id: 1 })).rejects.toThrow('upstream failed')
    expect(store.settings).toEqual(initial)
    expect(store.catalogRevision).toBe(revision)
    updateGoogleSettings.mockResolvedValueOnce({ ...initial, antigravity_free_model_ids: [] })
    await store.save({ antigravity_free_model_ids: [] })
    expect(store.catalogRevision).toBe(revision + 1)
  })

  it('requires a confirmed reload after a committed write cannot be read back', async () => {
    const store = useGoogleSettingsStore()
    await store.load()
    const failure = { response: { data: { code: 'GOOGLE_SETTINGS_COMMITTED_READ_FAILED' } } }
    syncGoogleModelList.mockRejectedValueOnce(failure)
    await expect(store.syncModelList({ tier: 'free', account_id: 1 })).rejects.toBe(failure)
    expect(store.requiresConfirmation).toBe(true)
    expect(store.settings).toBeNull()
    await expect(store.save({ antigravity_paid_model_ids: [] })).rejects.toEqual(failure)
    expect(updateGoogleSettings).not.toHaveBeenCalled()
    await store.load({ force: true })
    expect(store.requiresConfirmation).toBe(false)
    updateGoogleSettings.mockResolvedValueOnce(initial)
    await store.save({ antigravity_free_model_ids: null })
    expect(store.loadState).toBe('loaded')
  })
})
