<template>
  <div class="space-y-4">
    <section class="space-y-2" data-testid="key-group-selected">
      <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('keys.selectedGroups', { count: selectedIds.length }) }}</h4>
      <p class="input-hint">{{ t('keys.groupRouteQueueHint') }}</p>
      <VueDraggable
        v-model="selectedRows"
        :animation="180"
        :disabled="disabled || selectedIds.length < 2"
        handle=".key-group-drag-handle"
        class="space-y-2"
        data-testid="key-group-queue"
      >
        <div
          v-for="(row, index) in selectedRows"
          :key="row.id"
          :data-group-id="row.id"
          class="flex flex-wrap items-center gap-2 rounded-xl border border-gray-200 bg-gray-50 p-2 dark:border-dark-600 dark:bg-dark-800"
        >
          <span
            class="key-group-drag-handle flex shrink-0 items-center text-gray-400"
            :class="disabled ? 'cursor-not-allowed' : 'cursor-grab active:cursor-grabbing'"
            :title="t('keys.dragGroup')"
            aria-hidden="true"
          >
            <svg class="h-4 w-4" viewBox="0 0 20 20" fill="currentColor">
              <path d="M7 2a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM13 2a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM7 8a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM13 8a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM7 14a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM13 14a2 2 0 1 0 0 4 2 2 0 0 0 0-4z" />
            </svg>
          </span>
          <span class="w-4 shrink-0 text-center text-xs font-medium tabular-nums text-gray-500 dark:text-gray-400">{{ index + 1 }}</span>
          <div class="min-w-0 flex-1">
            <GroupBadge
              v-bind="row.group ? groupBadgeProps(row.group) : { name: groupName(row), truncate: false }"
              :unavailable="!availableById.has(row.id)"
              :title="!availableById.has(row.id) ? t('keys.unavailableGroup') : undefined"
              class="max-w-full flex-wrap"
            />
            <span v-if="!availableById.has(row.id)" class="sr-only">{{ t('keys.unavailableGroup') }}</span>
          </div>
          <div class="ml-auto flex shrink-0 items-center">
            <button
              type="button"
              class="rounded-lg p-2 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 disabled:opacity-40 dark:hover:bg-dark-700 dark:hover:text-primary-400"
              :disabled="disabled || index === 0"
              :title="t('keys.moveGroupUp')"
              :aria-label="`${t('keys.moveGroupUp')}: ${groupName(row)}`"
              data-testid="key-group-move-up"
              @click="moveGroup(index, -1)"
            ><Icon name="chevronUp" size="sm" /></button>
            <button
              type="button"
              class="rounded-lg p-2 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 disabled:opacity-40 dark:hover:bg-dark-700 dark:hover:text-primary-400"
              :disabled="disabled || index === selectedIds.length - 1"
              :title="t('keys.moveGroupDown')"
              :aria-label="`${t('keys.moveGroupDown')}: ${groupName(row)}`"
              data-testid="key-group-move-down"
              @click="moveGroup(index, 1)"
            ><Icon name="chevronDown" size="sm" /></button>
            <button
              type="button"
              class="rounded-lg p-2 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 disabled:opacity-40 dark:hover:bg-red-900/20 dark:hover:text-red-400"
              :disabled="disabled"
              :title="t('keys.removeGroup')"
              :aria-label="`${t('keys.removeGroup')}: ${groupName(row)}`"
              data-testid="key-group-remove"
              @click="removeGroup(index)"
            ><Icon name="trash" size="sm" /></button>
          </div>
        </div>
      </VueDraggable>
      <p v-if="selectedIds.length === 0" class="text-sm text-gray-500 dark:text-gray-400" data-testid="key-group-required">{{ t('keys.groupRequired') }}</p>
    </section>

    <section class="space-y-2" data-testid="key-group-candidates">
      <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('keys.availableGroups') }}</h4>
      <div class="relative">
        <Icon name="search" size="sm" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-gray-400" />
        <input
          v-model="search"
          type="search"
          class="input pl-9"
          :placeholder="t('keys.searchGroup')"
          :aria-label="t('keys.searchGroup')"
          :disabled="disabled"
          data-testid="key-group-search"
        />
      </div>
      <div class="max-h-64 space-y-3 overflow-y-auto overscroll-contain rounded-xl border border-gray-200 p-2 dark:border-dark-600">
        <section v-for="section in candidateSections" :key="section.platform" :data-platform="section.platform">
          <h5 class="mb-1 flex items-center gap-1.5 px-1 text-xs font-medium text-gray-500 dark:text-gray-400">
            <PlatformIcon :platform="section.platform" size="sm" />{{ platformLabel(section.platform) }}
          </h5>
          <button
            v-for="group in section.groups"
            :key="group.id"
            type="button"
            class="flex w-full items-center gap-2 rounded-lg p-2 text-left transition-colors hover:bg-gray-100 disabled:opacity-40 dark:hover:bg-dark-700"
            :disabled="disabled"
            :data-group-id="group.id"
            :aria-label="`${t('keys.addGroup')}: ${group.name}`"
            data-testid="key-group-add"
            @click="addGroup(group.id)"
          >
            <div class="min-w-0 flex-1">
              <GroupBadge v-bind="groupBadgeProps(group)" class="max-w-full flex-wrap" />
              <p v-if="group.description" class="mt-1 whitespace-normal text-xs text-gray-500 [overflow-wrap:anywhere] dark:text-gray-400">{{ group.description }}</p>
            </div>
            <Icon name="plus" size="sm" class="shrink-0 text-primary-500" />
          </button>
        </section>
        <p v-if="candidateSections.length === 0" class="py-4 text-center text-sm text-gray-500 dark:text-gray-400">{{ t('keys.noGroupFound') }}</p>
      </div>
    </section>

    <SelectedKeyGroupModels
      :selected-groups="selectedRows"
      :available-groups="previewAvailableGroups ?? groups"
      :enabled="previewEnabled"
      :disabled="disabled"
      :context-key="previewContext"
      :model-loader="modelLoader"
      :grant-required-group-ids="grantRequiredGroupIds"
      :model-allowlist="modelAllowlist"
      @update:model-allowlist="updateModelAllowlist"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueDraggable } from 'vue-draggable-plus'
import type { ModelAllowlist, Group, GroupPlatform } from '@/types'
import type { getModels } from '@/api/groups'
import GroupBadge from '@/components/common/GroupBadge.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import SelectedKeyGroupModels from './SelectedKeyGroupModels.vue'
import { getKeyGroupProvider, isKeyGroupSelectable, type KeyGroupProvider } from '@/utils/keyGroupProviders'
import { platformLabel } from '@/utils/platformColors'

const props = withDefaults(defineProps<{
  modelValue: number[]
  groups: Group[]
  knownGroups?: Group[]
  provider: KeyGroupProvider | null
  previewEnabled?: boolean
  previewContext?: string | number
  previewAvailableGroups?: Group[]
  modelLoader?: typeof getModels
  grantRequiredGroupIds?: number[]
  modelAllowlist?: ModelAllowlist
  userGroupRates?: Record<number, number>
  disabled?: boolean
}>(), {
  knownGroups: () => [],
  previewEnabled: true,
  previewContext: '',
  userGroupRates: () => ({}),
  disabled: false
})
const emit = defineEmits<{
  'update:modelValue': [value: number[]]
  'update:modelAllowlist': [value: ModelAllowlist]
}>()
const updateModelAllowlist = (value: ModelAllowlist) => {
  if (!props.disabled) emit('update:modelAllowlist', value)
}
const { t } = useI18n()
const search = ref('')
const selectedIds = computed(() => [...new Set(props.modelValue)])
const availableById = computed(() => new Map(props.groups.filter(isKeyGroupSelectable).map((group) => [group.id, group])))
const knownById = computed(() => {
  const merged = new Map<number, Group>()
  for (const group of [...props.knownGroups, ...props.groups]) {
    merged.set(group.id, { ...merged.get(group.id), ...group })
  }
  return merged
})
interface SelectedGroup { id: number; group?: Group }
const selectedRows = computed({
  get: (): SelectedGroup[] => selectedIds.value.map((id) => ({ id, group: knownById.value.get(id) })),
  set: (rows: SelectedGroup[]) => {
    if (props.disabled) return
    const ids = rows.map((row) => row.id)
    if (ids.length !== selectedIds.value.length || new Set(ids).size !== ids.length || ids.some((id) => !selectedIds.value.includes(id))) return
    emitSelection(ids)
  }
})
const candidateSections = computed(() => {
  const query = search.value.trim().toLowerCase()
  const sections = new Map<GroupPlatform, Group[]>()
  for (const group of availableById.value.values()) {
    if (selectedIds.value.includes(group.id) || (props.provider !== null && getKeyGroupProvider(group.platform) !== props.provider)) continue
    if (query && !`${group.name}\n${group.description ?? ''}`.toLowerCase().includes(query)) continue
    const section = sections.get(group.platform) ?? []
    section.push(group)
    sections.set(group.platform, section)
  }
  return [...sections].map(([platform, groups]) => ({ platform, groups }))
})
const groupName = (row: SelectedGroup) => row.group?.name ?? t('keys.unknownGroup', { id: row.id })
const groupBadgeProps = (group: Group) => ({
  name: group.name,
  platform: group.platform,
  subscriptionType: group.subscription_type,
  rateMultiplier: group.rate_multiplier,
  userRateMultiplier: props.userGroupRates[group.id] ?? null,
  peakRateEnabled: group.peak_rate_enabled,
  peakStart: group.peak_start,
  peakEnd: group.peak_end,
  peakRateMultiplier: group.peak_rate_multiplier,
  alwaysShowRate: true,
  truncate: false
})
const emitSelection = (ids: number[]) => {
  if (!props.disabled) emit('update:modelValue', [...new Set(ids)])
}
const addGroup = (id: number) => {
  if (!availableById.value.has(id) || selectedIds.value.includes(id)) return
  emitSelection([...selectedIds.value, id])
}
const moveGroup = (index: number, direction: -1 | 1) => {
  const target = index + direction
  if (target < 0 || target >= selectedIds.value.length) return
  const ids = [...selectedIds.value]
  const [id] = ids.splice(index, 1)
  ids.splice(target, 0, id)
  emitSelection(ids)
}
const removeGroup = (index: number) => emitSelection(selectedIds.value.filter((_, row) => row !== index))
</script>
