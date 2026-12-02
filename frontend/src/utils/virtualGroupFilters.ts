import type { AdminGroup } from '@/types'

export function filterGroupsByVirtualGroupMembers(
  groups: AdminGroup[],
  memberIds: Set<number> | null
): AdminGroup[] {
  if (!memberIds) return groups
  return groups.filter((group) => memberIds.has(group.id))
}
