<template>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { userGroupsAPI } from '@/api'
import type { getModels } from '@/api/groups'
import ModelIcon from '@/components/common/ModelIcon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import { isKeyGroupSelectable } from '@/utils/keyGroupProviders'
import { platformBadgeClass } from '@/utils/platformColors'

interface SelectedGroup { id: number; group?: Group }
interface ModelState { status: 'loading' | 'success' | 'error'; models: string[] }
const props = withDefaults(defineProps<{
  selectedGroups: SelectedGroup[]
  availableGroups: Group[]
  enabled?: boolean
  disabled?: boolean
  contextKey?: string | number
  modelLoader?: typeof getModels
  grantRequiredGroupIds?: number[]
  modelAllowlist?: ModelAllowlist
}>(), {
  enabled: true,
  disabled: false,
  contextKey: ''
})
const { t } = useI18n()
const states = reactive(new Map<number, ModelState>())
const pending = new Map<number, AbortController>()
let generation = 0
const selectedRows = computed(() => [...new Map(props.selectedGroups.map((row) => [row.id, row])).values()])
const availableIds = computed(() => new Set(props.availableGroups.filter(isKeyGroupSelectable).map((group) => group.id)))
const grantRequiredIds = computed(() => new Set(props.grantRequiredGroupIds ?? []))
const requestedIds = computed(() => props.enabled ? selectedRows.value.filter((row) => availableIds.value.has(row.id)).map((row) => row.id) : [])
const groupName = (row: SelectedGroup) => row.group?.name ?? t('keys.unknownGroup', { id: row.id })

const loadModels = async (id: number) => {
  if (!requestedIds.value.includes(id) || pending.has(id)) return
  const controller = new AbortController()
  const requestGeneration = generation
  const context = props.contextKey
  pending.set(id, controller)
  states.set(id, { status: 'loading', models: [] })
  const isCurrent = () => requestGeneration === generation && context === props.contextKey
    && pending.get(id) === controller && !controller.signal.aborted && requestedIds.value.includes(id)
  try {
    const data = await (props.modelLoader ?? userGroupsAPI.getModels)(id, { signal: controller.signal })
    if (!isCurrent()) return
    if (data.group_id !== id || !Array.isArray(data.models) || data.models.some((model) => typeof model !== 'string')) throw new Error('Invalid group model inventory')
    states.set(id, { status: 'success', models: [...new Set(data.models.filter((model) => model.length > 0))] })
  } catch {
    // Errors, including expired permissions, never retain a successful inventory.
    if (isCurrent()) states.set(id, { status: 'error', models: [] })
  } finally {
    if (pending.get(id) === controller) pending.delete(id)
  }
}

const syncRequests = () => {
  const ids = new Set(requestedIds.value)
  for (const [id, controller] of pending) {
    if (ids.has(id)) continue
    controller.abort()
    pending.delete(id)
  }
  for (const id of states.keys()) {
    if (!ids.has(id)) states.delete(id)
  }
  for (const id of ids) {
    if (!states.has(id)) void loadModels(id)
  }
}
const clearState = () => {
  generation += 1
  for (const controller of pending.values()) controller.abort()
  pending.clear()
  states.clear()
}
const retry = (id: number) => {
  if (!props.disabled) void loadModels(id)
}
watch(() => [props.contextKey, props.enabled, props.modelLoader], () => {
  search.value = ''
  onlySelected.value = false
  clearState()
  syncRequests()
})
watch(requestedIds, syncRequests, { immediate: true })
onBeforeUnmount(clearState)
</script>
