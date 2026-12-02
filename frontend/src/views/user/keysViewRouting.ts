import type { ApiKey, Group } from '@/types'

/** Request dispatch determines interface compatibility, not the group picker. */
export const filterRouteCompatibleGroups = (_selectedGroupIds: number[], groups: Group[]) => groups

/** Keep configured order and unknown IDs when only part of the group list is available. */
export const filterCompatibleRouteIds = (selectedGroupIds: number[], _groups: Group[] = []) => {
  const seen = new Set<number>()
  return selectedGroupIds.filter((groupId) => {
    if (seen.has(groupId)) return false
    seen.add(groupId)
    return true
  })
}

export const getKeyRouteGroupIds = (key: ApiKey): number[] => {
  const ids = key.multi_group_routing_enabled && key.group_route?.group_ids?.length
    ? key.group_route.group_ids
    : key.group_id ? [key.group_id] : []
  return filterCompatibleRouteIds(ids)
}

/** Current group data takes precedence over the key's route and primary-group snapshots. */
export const mergeKeyRouteGroups = (key: ApiKey | null, groups: Group[]): Group[] => {
  const merged = new Map<number, Group>()
  for (const group of [...(key?.group_route?.groups ?? []), ...(key?.group ? [key.group] : []), ...groups]) {
    merged.set(group.id, { ...merged.get(group.id), ...group })
  }
  return [...merged.values()]
}

export const buildKeyRoutingPayload = (multiGroupRoutingEnabled: boolean, selectedGroupIds: number[]) => {
  const ids = filterCompatibleRouteIds(selectedGroupIds)
  return {
    group_id: ids[0] ?? null,
    multi_group_routing_enabled: multiGroupRoutingEnabled,
    billing_group_ids: multiGroupRoutingEnabled ? ids : []
  }
}
