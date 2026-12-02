import { readonly, ref } from 'vue'
import type { AccountUsageInfo } from '@/types'

interface UsageSnapshot {
  data: AccountUsageInfo
  version: string
  expiresAt: number
}

const MAX_ENTRIES = 500
const snapshots = new Map<number, UsageSnapshot>()
const session = ref(0)

export const accountBatchUsageSession = readonly(session)

// Auth boundaries also invalidate requests that started in the previous session.
export function clearAccountBatchUsageCache(): void {
  snapshots.clear()
  session.value++
}

function pruneExpired(): void {
  const now = Date.now()
  for (const [id, snapshot] of snapshots) {
    if (snapshot.expiresAt <= now) snapshots.delete(id)
  }
}

export const accountBatchUsageCache = {
  get(id: number): UsageSnapshot | undefined {
    pruneExpired()
    return snapshots.get(id)
  },
  delete(id: number): void {
    snapshots.delete(id)
  },
  set(id: number, snapshot: UsageSnapshot): void {
    pruneExpired()
    snapshots.delete(id)
    snapshots.set(id, snapshot)
    while (snapshots.size > MAX_ENTRIES) {
      snapshots.delete(snapshots.keys().next().value!)
    }
  }
}
