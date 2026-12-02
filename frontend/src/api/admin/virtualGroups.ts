import { apiClient } from '../client'
import type { VirtualGroup, VirtualGroupPayload } from '@/types'

export async function listVirtualGroups(): Promise<VirtualGroup[]> {
  const { data } = await apiClient.get<VirtualGroup[]>('/admin/virtual-groups')
  return data
}

export async function createVirtualGroup(payload: VirtualGroupPayload): Promise<VirtualGroup> {
  const { data } = await apiClient.post<VirtualGroup>('/admin/virtual-groups', payload)
  return data
}

export async function updateVirtualGroup(
  id: string,
  payload: VirtualGroupPayload
): Promise<VirtualGroup> {
  const { data } = await apiClient.put<VirtualGroup>(`/admin/virtual-groups/${id}`, payload)
  return data
}

export async function deleteVirtualGroup(id: string): Promise<void> {
  await apiClient.delete(`/admin/virtual-groups/${id}`)
}

export const virtualGroupsAPI = {
  list: listVirtualGroups,
  create: createVirtualGroup,
  update: updateVirtualGroup,
  delete: deleteVirtualGroup
}

export default virtualGroupsAPI
