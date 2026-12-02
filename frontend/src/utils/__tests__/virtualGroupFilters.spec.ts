import { describe, expect, it } from 'vitest'
import { filterGroupsByVirtualGroupMembers } from '../virtualGroupFilters'

const groups = [
  { id: 1, name: 'OpenAI 主组' },
  { id: 2, name: 'OpenAI 备用组' },
  { id: 3, name: 'Anthropic 组' }
] as any

describe('virtualGroupFilters', () => {
  it('filters real groups by virtual group member ids and ignores stale ids', () => {
    const result = filterGroupsByVirtualGroupMembers(groups, new Set([2, 999, 1]))

    expect(result.map((group) => group.id)).toEqual([1, 2])
  })

  it('returns original groups when no virtual group member set is active', () => {
    expect(filterGroupsByVirtualGroupMembers(groups, null)).toBe(groups)
  })
})
