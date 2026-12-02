import { getConfiguredTableDefaultPageSize, normalizeTablePageSize } from '@/utils/tablePreferences'

const STORAGE_KEY = 'table-page-size'

export function getPersistedPageSize(
  fallback = getConfiguredTableDefaultPageSize(),
  storageKey = STORAGE_KEY,
  pageSizeOptions?: readonly number[]
): number {
  const normalize = (size: number) => pageSizeOptions
    ? (pageSizeOptions.includes(size) ? size : fallback)
    : normalizeTablePageSize(size)

  if (typeof window !== 'undefined') {
    try {
      const stored = window.localStorage.getItem(storageKey)
      if (stored !== null) {
        const parsed = Number(stored)
        if (Number.isFinite(parsed)) {
          return normalize(parsed)
        }
      }
    } catch (error) {
      console.warn('Failed to read persisted page size:', error)
    }
  }

  return normalize(pageSizeOptions ? fallback : getConfiguredTableDefaultPageSize() || fallback)
}

export function setPersistedPageSize(size: number, storageKey = STORAGE_KEY): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(storageKey, String(size))
  } catch (error) {
    console.warn('Failed to persist page size:', error)
  }
}
