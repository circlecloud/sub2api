import type { OpenAIWorkspaceOption } from '@/composables/useOpenAILoginFlowStream'

export type OpenAIWorkspaceSelection = { kind: 'personal' } | { kind: 'organization'; workspaceId: string }

export function resolveOpenAIWorkspaceSelection(workspaces: OpenAIWorkspaceOption[], workspaceId: string): OpenAIWorkspaceSelection | null {
  const ids = new Set<string>()
  let personalCount = 0
  for (const workspace of workspaces) {
    if (typeof workspace.id !== 'string' || !workspace.id.trim() || ids.has(workspace.id)) return null
    if (workspace.kind !== 'personal' && workspace.kind !== 'organization') return null
    ids.add(workspace.id)
    if (workspace.kind === 'personal') personalCount++
  }
  if (personalCount > 1) return null
  const selected = workspaces.find((workspace) => workspace.id === workspaceId)
  if (!selected) return null
  return selected.kind === 'personal' ? { kind: 'personal' } : { kind: 'organization', workspaceId: selected.id }
}

export function matchOpenAIWorkspaceSelection(workspaces: OpenAIWorkspaceOption[], selection: OpenAIWorkspaceSelection): string {
  const workspaceId = selection.kind === 'personal'
    ? workspaces.find((workspace) => workspace.kind === 'personal')?.id
    : selection.workspaceId
  if (!workspaceId) return ''
  const matched = resolveOpenAIWorkspaceSelection(workspaces, workspaceId)
  return matched?.kind === selection.kind ? workspaceId : ''
}
