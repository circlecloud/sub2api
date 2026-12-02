<template>
  <div ref="containerRef" class="relative w-full sm:w-72">
    <SplitTrigger
      class="w-full"
      :left-label="triggerLabel"
      :right-label="metaLabel"
      :left-open="isOpen"
      :right-active="isExact"
      :right-disabled="!canToggleExact"
      :left-title="hintText"
      :right-title="hintText"
      trigger-test-id="account-group-filter-trigger"
      meta-test-id="group-filter-match-toggle"
      @left-click="togglePopover"
      @right-click="toggleMatchMode"
    />

    <div
      v-if="isOpen"
      data-test="group-filter-popover"
      class="absolute left-0 top-full z-30 mt-2 w-full rounded-xl border border-gray-200 bg-white p-3 shadow-xl dark:border-dark-600 dark:bg-dark-800"
      @click.stop
    >
      <div class="mb-3 flex items-center justify-between gap-2">
        <p class="text-xs text-gray-500 dark:text-dark-300">{{ hintText }}</p>
        <button
          type="button"
          data-test="group-filter-reset"
          class="text-xs font-medium text-primary-600 hover:text-primary-500"
          @click="resetFilters"
        >
          {{ t('common.reset') }}
        </button>
      </div>

      <div class="space-y-3">
        <div>
          <div class="mb-2 flex items-center justify-between gap-2">
            <p class="text-xs font-medium text-gray-600 dark:text-dark-100">
              {{ t('admin.accounts.groupIncludeSectionLabel') }}
            </p>
            <p class="text-[11px] text-gray-400 dark:text-dark-300">{{ includeHintText }}</p>
          </div>

          <div class="mb-2 flex flex-wrap gap-2">
            <button
              type="button"
              data-test="group-filter-all"
              class="rounded-md border px-2.5 py-1 text-xs transition-colors"
              :class="isAllGroupsSelected
                ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-500/10 dark:text-primary-300'
                : 'border-gray-200 text-gray-600 hover:border-primary-300 dark:border-dark-600 dark:text-dark-200'"
              @click="selectAllGroups"
            >
              {{ t('admin.accounts.allGroups') }}
            </button>
            <button
              type="button"
              data-test="group-filter-ungrouped"
              class="rounded-md border px-2.5 py-1 text-xs transition-colors"
              :class="isUngrouped
                ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-500/10 dark:text-primary-300'
                : 'border-gray-200 text-gray-600 hover:border-primary-300 dark:border-dark-600 dark:text-dark-200'"
              @click="selectUngrouped"
            >
              {{ t('admin.accounts.ungroupedGroup') }}
            </button>
          </div>

          <div class="max-h-40 space-y-1 overflow-y-auto rounded-lg border border-gray-100 p-1 dark:border-dark-700">
            <label
              v-for="group in normalizedGroups"
              :key="`include-${group.id}`"
              class="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm transition-colors hover:bg-gray-50 dark:hover:bg-dark-700"
            >
              <input
                type="checkbox"
                :data-test="`group-filter-include-${group.id}`"
                :checked="includeIdSet.has(group.id)"
                class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
                @change="toggleInclude(group.id, ($event.target as HTMLInputElement).checked)"
              />
              <span class="min-w-0 flex-1 truncate" :title="group.name">{{ group.name }}</span>
            </label>
            <div v-if="normalizedGroups.length === 0" class="px-2 py-3 text-center text-sm text-gray-500 dark:text-dark-300">
              {{ t('common.noGroupsAvailable') }}
            </div>
          </div>
        </div>

        <div v-if="!isUngrouped">
          <div class="mb-2 flex items-center justify-between gap-2">
            <p class="text-xs font-medium text-gray-600 dark:text-dark-100">
              {{ t('admin.accounts.groupExcludeSectionLabel') }}
            </p>
            <p class="text-[11px] text-gray-400 dark:text-dark-300">{{ t('admin.accounts.groupExcludeHint') }}</p>
          </div>

          <div class="max-h-40 space-y-1 overflow-y-auto rounded-lg border border-gray-100 p-1 dark:border-dark-700">
            <label
              v-for="group in normalizedGroups"
              :key="`exclude-${group.id}`"
              class="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm transition-colors hover:bg-gray-50 dark:hover:bg-dark-700"
            >
              <input
                type="checkbox"
                :data-test="`group-filter-exclude-${group.id}`"
                :checked="excludeIdSet.has(group.id)"
                class="h-4 w-4 rounded border-gray-300 text-red-500 focus:ring-red-400"
                @change="toggleExclude(group.id, ($event.target as HTMLInputElement).checked)"
              />
              <span class="min-w-0 flex-1 truncate" :title="group.name">{{ group.name }}</span>
            </label>
            <div v-if="normalizedGroups.length === 0" class="px-2 py-3 text-center text-sm text-gray-500 dark:text-dark-300">
              {{ t('common.noGroupsAvailable') }}
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import SplitTrigger from '@/components/common/SplitTrigger.vue'
import type { AdminGroup } from '@/types'

defineOptions({ name: 'AccountGroupFilterPopover' })

export interface AccountGroupFilterPatch {
  group: string
  group_exclude: string
  group_match: string
}

const props = withDefaults(defineProps<{
  filters: Record<string, unknown>
  groups?: AdminGroup[]
}>(), {
  groups: () => []
})

const emit = defineEmits<{
  (e: 'update:filters', value: AccountGroupFilterPatch): void
  (e: 'change'): void
}>()

const { t } = useI18n()
const containerRef = ref<HTMLElement | null>(null)
const isOpen = ref(false)

const ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE = 'ungrouped'
const ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE = 'exact'

const stringFilter = (key: string) => {
  const value = props.filters[key]
  return typeof value === 'string' ? value.trim() : ''
}

const normalizeIds = (ids: number[]) => [...new Set(ids.filter((id) => Number.isSafeInteger(id) && id > 0))]
  .sort((a, b) => a - b)

const parseGroupCsv = (value: string) => {
  const trimmed = value.trim()
  if (!trimmed) return { ids: [] as number[], ungrouped: false }
  if (trimmed.toLowerCase() === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) {
    return { ids: [] as number[], ungrouped: true }
  }
  const ids = trimmed
    .split(',')
    .map((part) => Number(part.trim()))
    .filter((id) => Number.isSafeInteger(id) && id > 0)
  return { ids: normalizeIds(ids), ungrouped: false }
}

const formatIds = (ids: number[]) => normalizeIds(ids).join(',')

const groupValue = computed(() => stringFilter('group'))
const groupExcludeValue = computed(() => stringFilter('group_exclude'))
const groupMatchValue = computed(() => stringFilter('group_match').toLowerCase())
const includeGroupFilter = computed(() => parseGroupCsv(groupValue.value))
const excludeGroupFilter = computed(() => parseGroupCsv(groupExcludeValue.value))
const includeIds = computed(() => includeGroupFilter.value.ids)
const excludeIds = computed(() => includeGroupFilter.value.ungrouped ? [] : excludeGroupFilter.value.ids)
const includeIdSet = computed(() => new Set(includeIds.value))
const excludeIdSet = computed(() => new Set(excludeIds.value))
const isUngrouped = computed(() => includeGroupFilter.value.ungrouped)
const isExact = computed(() => !isUngrouped.value && groupMatchValue.value === ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE)
const canToggleExact = computed(() => includeIds.value.length > 0 && !isUngrouped.value)
const hasExcludedGroups = computed(() => excludeIds.value.length > 0)
const isAllGroupsSelected = computed(() => !groupValue.value)

const normalizedGroups = computed(() => props.groups
  .filter((group) => Number.isSafeInteger(group.id) && group.id > 0)
)

const groupNameById = computed(() => new Map(normalizedGroups.value.map((group) => [group.id, group.name])))

const orderIdsByGroupOrder = (ids: number[]) => {
  if (ids.length === 0) return [] as number[]
  const selected = new Set(ids)
  const ordered = normalizedGroups.value
    .map((group) => group.id)
    .filter((id) => selected.has(id))
  ids.forEach((id) => {
    if (!ordered.includes(id)) ordered.push(id)
  })
  return ordered
}

const formatGroupNames = (ids: number[]) => orderIdsByGroupOrder(ids)
  .map((id) => groupNameById.value.get(id) || `#${id}`)

const selectedGroupNames = computed(() => formatGroupNames(includeIds.value))

const triggerLabel = computed(() => {
  if (isUngrouped.value) return t('admin.accounts.ungroupedGroup')
  if (selectedGroupNames.value.length === 0) return t('admin.accounts.allGroups')
  if (selectedGroupNames.value.length === 1) return selectedGroupNames.value[0]
  return t('admin.accounts.groupFilterSelectedSummary', {
    first: selectedGroupNames.value[0],
    count: selectedGroupNames.value.length - 1
  })
})

const includeHintText = computed(() => {
  if (isUngrouped.value) return t('admin.accounts.groupFilterUngroupedHint')
  if (!canToggleExact.value) return t('admin.accounts.groupFilterHintDefault')
  return isExact.value
    ? t('admin.accounts.groupFilterExactHint')
    : t('admin.accounts.groupFilterContainsHint')
})

const hintText = computed(() => {
  if (isUngrouped.value) return t('admin.accounts.groupFilterUngroupedHint')
  if (!canToggleExact.value && hasExcludedGroups.value) return t('admin.accounts.groupFilterExcludeOnlyHint')
  return includeHintText.value
})

const metaLabel = computed(() => {
  const parts: string[] = []
  if (!isUngrouped.value && includeIds.value.length > 0) {
    parts.push(isExact.value
      ? t('admin.accounts.groupFilterMetaExact')
      : t('admin.accounts.groupFilterMetaContains'))
  }
  if (hasExcludedGroups.value) {
    parts.push(t('admin.accounts.groupFilterMetaExcludeCount', { count: excludeIds.value.length }))
  }
  return parts.length > 0 ? parts.join(' · ') : t('admin.accounts.groupFilterMetaDefault')
})

const emitPatch = (patch: AccountGroupFilterPatch) => {
  emit('update:filters', patch)
  emit('change')
}

const buildPatch = (nextIncludeIds: number[], nextExcludeIds: number[], exact = isExact.value): AccountGroupFilterPatch => {
  const group = formatIds(nextIncludeIds)
  const groupExclude = formatIds(nextExcludeIds)
  return {
    group,
    group_exclude: group === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE ? '' : groupExclude,
    group_match: group && exact ? ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE : ''
  }
}

const applyGroupFilters = (group: string, groupExclude: string, exact = false) => {
  emitPatch({
    group,
    group_exclude: group === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE ? '' : groupExclude,
    group_match: group && group !== ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE && exact ? ACCOUNT_GROUP_MATCH_EXACT_QUERY_VALUE : ''
  })
}

const togglePopover = () => {
  isOpen.value = !isOpen.value
}

const toggleInclude = (id: number, checked: boolean) => {
  const include = new Set(includeIds.value)
  const exclude = new Set(excludeIds.value)
  if (checked) {
    include.add(id)
    exclude.delete(id)
  } else {
    include.delete(id)
  }
  emitPatch(buildPatch([...include], [...exclude], isExact.value))
}

const toggleExclude = (id: number, checked: boolean) => {
  const include = new Set(includeIds.value)
  const exclude = new Set(excludeIds.value)
  if (checked) {
    exclude.add(id)
    include.delete(id)
  } else {
    exclude.delete(id)
  }
  emitPatch(buildPatch([...include], [...exclude], isExact.value))
}

const toggleMatchMode = () => {
  if (!canToggleExact.value) return
  emitPatch(buildPatch(includeIds.value, excludeIds.value, !isExact.value))
}

const selectAllGroups = () => {
  applyGroupFilters('', groupExcludeValue.value, false)
}

const selectUngrouped = () => {
  applyGroupFilters(ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE, '', false)
}

const resetFilters = () => {
  applyGroupFilters('', '', false)
}

const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as Node | null
  if (!target || !containerRef.value || containerRef.value.contains(target)) return
  isOpen.value = false
}

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
})

onUnmounted(() => {
  document.removeEventListener('click', handleClickOutside)
})
</script>
