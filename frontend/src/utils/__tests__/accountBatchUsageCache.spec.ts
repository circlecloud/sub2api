import { beforeEach, describe, expect, it, vi } from 'vitest'
import { accountBatchUsageCache as cache, clearAccountBatchUsageCache } from '../accountBatchUsageCache'

const snapshot = (expiresAt = Date.now() + 300_000) => ({ data: { updated_at: '' }, version: 'v1', expiresAt })

describe('account batch usage snapshots', () => {
  beforeEach(clearAccountBatchUsageCache)

  it('bounds snapshots to the 500 most recently written accounts', () => {
    for (let id = 0; id < 500; id++) cache.set(id, snapshot())
    cache.set(0, snapshot())
    cache.set(500, snapshot())
    expect(cache.get(0)).toBeDefined()
    expect(cache.get(1)).toBeUndefined()
    expect(cache.get(500)).toBeDefined()
  })

  it('prunes expired snapshots before applying the capacity limit', () => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1000)
    try {
      cache.set(0, snapshot(3000))
      for (let id = 1; id < 500; id++) cache.set(id, snapshot(2000))
      now.mockReturnValue(2000)
      cache.set(500, snapshot(3000))
      expect(cache.get(0)).toBeDefined()
      expect(cache.get(1)).toBeUndefined()
      expect(cache.get(500)).toBeDefined()
      now.mockReturnValue(3000)
      expect(cache.get(500)).toBeUndefined()
    } finally {
      now.mockRestore()
    }
  })
})
