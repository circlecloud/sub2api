import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getGoogleSettings, updateGoogleSettings, syncGoogleModelList } from '@/api/admin/settings'
import type { GoogleSettings, GoogleSettingsUpdate, GoogleModelListTier, GoogleModelListSyncResult } from '@/api/admin/settings'
import { extractApiErrorCode } from '@/utils/apiError'

export type GoogleSettingsLoadState = 'idle' | 'loading' | 'loaded' | 'error'

export const useGoogleSettingsStore = defineStore('googleSettings', () => {
  const settings = ref<GoogleSettings | null>(null)
  const loadState = ref<GoogleSettingsLoadState>('idle')
  const error = ref<unknown>(null)
  const saving = ref(false)
  const requiresConfirmation = ref(false)
  // Candidate consumers watch this revision; only confirmed settings advance it.
  const catalogRevision = ref(0)
  let generation = 0
  let loadRequest: Promise<GoogleSettings> | null = null
  let writeQueue: Promise<void> = Promise.resolve()
  let pendingWrites = 0

  function invalidate(): void {
    generation += 1
    loadRequest = null
    loadState.value = 'idle'
    error.value = null
  }

  function load(options: { force?: boolean } = {}): Promise<GoogleSettings> {
    if (pendingWrites) return writeQueue.then(() => load(options))
    if (loadRequest && !options.force) return loadRequest
    if (loadState.value === 'loaded' && settings.value && !options.force) {
      return Promise.resolve(settings.value)
    }
    const requestGeneration = ++generation
    loadState.value = 'loading'
    error.value = null
    const request = getGoogleSettings().then((result) => {
      if (requestGeneration === generation) {
        if (requiresConfirmation.value || JSON.stringify(settings.value) !== JSON.stringify(result)) catalogRevision.value += 1
        settings.value = result
        loadState.value = 'loaded'
        requiresConfirmation.value = false
      }
      return result
    }).catch((cause: unknown) => {
      if (requestGeneration === generation) {
        loadState.value = 'error'
        error.value = cause
      }
      throw cause
    }).finally(() => {
      if (loadRequest === request) loadRequest = null
    })
    loadRequest = request
    return request
  }

  function write<T extends GoogleSettings>(operation: () => Promise<T>): Promise<T> {
    pendingWrites += 1
    saving.value = true
    // Both manual edits and upstream sync share the same ordered write queue.
    const request = writeQueue.then(async () => {
      if (requiresConfirmation.value) throw error.value ?? new Error('Google settings require confirmation')
      generation += 1
      loadRequest = null
      error.value = null
      try {
        const result = await operation()
        settings.value = result
        loadState.value = 'loaded'
        catalogRevision.value += 1
        return result
      } catch (cause) {
        error.value = cause
        if (extractApiErrorCode(cause) === 'GOOGLE_SETTINGS_COMMITTED_READ_FAILED') {
          settings.value = null
          requiresConfirmation.value = true
          loadState.value = 'error'
        } else {
          loadState.value = settings.value ? 'loaded' : 'error'
        }
        throw cause
      }
    }).finally(() => {
      pendingWrites -= 1
      saving.value = pendingWrites > 0
    })
    writeQueue = request.then(() => undefined, () => undefined)
    return request
  }

  function save(patch: GoogleSettingsUpdate): Promise<GoogleSettings> {
    return write(() => updateGoogleSettings(patch))
  }

  function syncModelList(params: { tier: GoogleModelListTier; account_id: number }): Promise<GoogleModelListSyncResult> {
    return write(() => syncGoogleModelList(params))
  }

  return { settings, loadState, error, saving, requiresConfirmation, catalogRevision, load, save, syncModelList, invalidate }
})
