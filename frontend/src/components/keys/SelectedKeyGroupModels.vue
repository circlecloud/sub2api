<template>
  <div v-if="enabled" class="space-y-3">
    <section v-if="modelAllowlist" class="space-y-2" data-testid="key-model-allowlist">
      <div class="flex items-center justify-between gap-3">
        <span class="input-label mb-0">{{ t('keys.modelAllowlist') }}</span>
        <button
          type="button"
          role="switch"
          :aria-checked="modelAllowlist.enabled"
          :aria-label="t('keys.modelAllowlist')"
          :disabled="disabled || (!modelAllowlist.enabled && modelsLoading)"
          :class="[
            'relative inline-flex h-5 w-9 shrink-0 rounded-full border-2 border-transparent transition-colors disabled:opacity-40',
            modelAllowlist.enabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
          ]"
          data-testid="key-model-allowlist-toggle"
          @click="toggleAllowlist"
        >
          <span :class="['pointer-events-none inline-block h-4 w-4 rounded-full bg-white shadow transition-transform', modelAllowlist.enabled ? 'translate-x-4' : 'translate-x-0']" />
        </button>
      </div>
      <p class="input-hint">{{ t('keys.modelAllowlistHint') }}</p>
      <div v-if="modelAllowlist.enabled" class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs" data-testid="key-model-selection-toolbar">
        <span class="text-gray-600 dark:text-gray-300" data-testid="key-model-selected-count">{{ t('keys.modelAllowlistSelected', { count: selectedModelIds.length }) }}</span>
        <button
          type="button"
          class="font-medium text-primary-600 underline underline-offset-2 disabled:opacity-40 dark:text-primary-400"
          :disabled="disabled || selectableModelIds.length === 0"
          data-testid="key-model-select-all"
          @click="updateAllowlist([...new Set([...selectedModelIds, ...selectableModelIds])])"
        >{{ t('keys.modelAllowlistSelectAll') }}</button>
        <button
          type="button"
          class="font-medium text-gray-600 underline underline-offset-2 disabled:opacity-40 dark:text-gray-300"
          :disabled="disabled || selectedModelIds.length === 0"
          data-testid="key-model-clear"
          @click="updateAllowlist([])"
        >{{ t('keys.modelAllowlistClear') }}</button>
      </div>
      <p v-if="modelAllowlist.enabled && selectedModelIds.length === 0" class="text-xs text-red-600 dark:text-red-400" role="alert">{{ t('keys.modelAllowlistRequired') }}</p>
      <div v-if="modelAllowlist.enabled && unavailableModelIds.length" class="space-y-1.5" data-testid="key-model-unavailable">
        <p class="text-xs text-amber-700 dark:text-amber-400">{{ t('keys.modelAllowlistUnavailable', { count: unavailableModelIds.length }) }}</p>
        <ul class="flex max-h-32 flex-wrap gap-1.5 overflow-y-auto overscroll-contain">
          <li v-for="model in unavailableModelIds" :key="model" class="max-w-full rounded-md bg-amber-50 px-1.5 py-0.5 text-xs text-amber-800 dark:bg-amber-900/20 dark:text-amber-300">
            <button
              type="button"
              class="m-0 inline-flex max-w-full cursor-pointer appearance-none items-center gap-1 border-0 bg-transparent p-0 text-left [font:inherit] [line-height:inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 disabled:cursor-not-allowed"
              aria-pressed="true"
              :disabled="disabled"
              :data-model-id="model"
              data-testid="key-model-unavailable-option"
              @click="toggleModel(model)"
            >
              <span class="min-w-0 [overflow-wrap:anywhere]">{{ model }}</span>
            </button>
          </li>
        </ul>
      </div>
    </section>
  <section v-if="selectedRows.length" class="space-y-2" data-testid="key-group-model-preview">
    <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('keys.selectedGroupModels') }}</h4>
    <div class="flex flex-wrap items-center gap-2">
      <div class="relative min-w-0 flex-1 basis-48">
        <Icon name="search" size="sm" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-gray-400" />
        <input
          v-model="search"
          type="search"
          class="input pl-9"
          :placeholder="t('keys.searchModels')"
          :aria-label="t('keys.searchModels')"
          :disabled="disabled"
          data-testid="key-model-search"
        />
      </div>
      <button
        v-if="search"
        type="button"
        class="rounded-lg px-2 py-1 text-xs font-medium text-gray-600 underline underline-offset-2 focus-visible:ring-2 focus-visible:ring-primary-500 disabled:opacity-40 dark:text-gray-300"
        :disabled="disabled"
        data-testid="key-model-search-clear"
        @click="search = ''"
      >{{ t('keys.clearModelSearch') }}</button>
      <label v-if="modelAllowlist?.enabled" class="flex items-center gap-2 text-xs text-gray-600 dark:text-gray-300">
        <input v-model="onlySelected" type="checkbox" class="checkbox" :disabled="disabled" data-testid="key-model-only-selected" />
        {{ t('keys.onlySelectedModels') }}
      </label>
    </div>
    <article
      v-for="row in selectedRows"
      :key="row.id"
      :data-group-id="row.id"
      class="space-y-2 rounded-xl border p-3 dark:!border-dark-600 dark:!bg-dark-800/60 dark:!text-gray-200"
      :class="platformBadgeClass(row.group?.platform ?? '')"
      data-testid="key-group-model-card"
    >
      <h5 class="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-sm font-semibold">
        <PlatformIcon v-if="row.group" :platform="row.group.platform" size="sm" class="shrink-0" aria-hidden="true" />
        <span class="min-w-0 [overflow-wrap:anywhere]">{{ groupName(row) }}</span>
        <span v-if="availableIds.has(row.id) && states.get(row.id)?.status === 'success'" class="text-xs font-medium">
          · {{ filtering ? t('keys.groupModelMatchCount', { count: filteredRowModels(row.id).length, total: rowModels(row.id).length }) : t('keys.groupModelCount', { count: rowModels(row.id).length }) }}
        </span>
      </h5>
      <p v-if="!availableIds.has(row.id)" class="text-xs text-gray-500 dark:text-gray-400">{{ t(grantRequiredIds.has(row.id) ? 'keys.groupModelsAfterGrant' : 'keys.groupModelsUnavailable') }}</p>
      <p v-else-if="!states.has(row.id) || states.get(row.id)?.status === 'loading'" class="text-xs text-gray-500 dark:text-gray-400" role="status">{{ t('common.loading') }}</p>
      <div v-else-if="states.get(row.id)?.status === 'error'" class="flex flex-wrap items-center gap-2">
        <p class="text-xs text-red-600 dark:text-red-400" role="alert">{{ t('keys.groupModelsError') }}</p>
        <button
          type="button"
          class="rounded px-1.5 py-1 text-xs font-medium underline underline-offset-2 disabled:opacity-40"
          :disabled="disabled"
          :aria-label="`${t('keys.retryGroupModels')}: ${groupName(row)}`"
          data-testid="key-group-model-retry"
          @click="retry(row.id)"
        >{{ t('keys.retryGroupModels') }}</button>
      </div>
      <p v-else-if="rowModels(row.id).length === 0" class="text-xs text-gray-500 dark:text-gray-400" data-testid="key-group-model-empty">{{ t('keys.groupModelsEmpty') }}</p>
      <ul v-else-if="filteredRowModels(row.id).length" class="flex max-h-48 flex-wrap gap-1.5 overflow-y-auto overscroll-contain">
        <li v-for="model in filteredRowModels(row.id)" :key="model" class="inline-flex max-w-full text-xs">
          <component
            :is="isModelOption(model) ? 'button' : 'span'"
            :type="isModelOption(model) ? 'button' : undefined"
            class="m-0 inline-flex max-w-full appearance-none items-center gap-1 rounded-md border-0 px-1.5 py-0.5 text-left text-gray-700 [font:inherit] [line-height:inherit] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 dark:text-gray-200"
            :class="[
              isModelOption(model) && selectedModelSet.has(model) ? 'bg-primary-100 dark:bg-primary-900/70' : 'bg-white/70 dark:bg-dark-900/50',
              isModelOption(model) ? 'cursor-pointer disabled:cursor-not-allowed' : ''
            ]"
            :aria-pressed="isModelOption(model) ? selectedModelSet.has(model) : undefined"
            :disabled="isModelOption(model) ? disabled : undefined"
            :data-model-id="model"
            data-testid="key-group-model-tag"
            @click="isModelOption(model) && toggleModel(model)"
          >
            <ModelIcon :model="model" size="14px" class="shrink-0" aria-hidden="true" />
            <span class="min-w-0 [overflow-wrap:anywhere]">{{ model }}</span>
          </component>
        </li>
      </ul>
      <p v-else class="text-xs text-gray-500 dark:text-gray-400" role="status" data-testid="key-group-model-no-match">{{ t('keys.noMatchingModels') }}</p>
    </article>
  </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { userGroupsAPI } from '@/api'
import type { ModelAllowlist, Group } from '@/types'
import type { getModels } from '@/api/groups'
import ModelIcon from '@/components/common/ModelIcon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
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
const emit = defineEmits<{ 'update:modelAllowlist': [value: ModelAllowlist] }>()
const { t } = useI18n()
const states = reactive(new Map<number, ModelState>())
const pending = new Map<number, AbortController>()
let generation = 0
const selectedRows = computed(() => [...new Map(props.selectedGroups.map((row) => [row.id, row])).values()])
const availableIds = computed(() => new Set(props.availableGroups.filter(isKeyGroupSelectable).map((group) => group.id)))
const grantRequiredIds = computed(() => new Set(props.grantRequiredGroupIds ?? []))
const requestedIds = computed(() => props.enabled ? selectedRows.value.filter((row) => availableIds.value.has(row.id)).map((row) => row.id) : [])
const groupName = (row: SelectedGroup) => row.group?.name ?? t('keys.unknownGroup', { id: row.id })
// Public model IDs are exact; prefixes, case and inference suffixes stay distinct.
const normalizeModelId = (model: string) => model.trim()
const isConcreteModelId = (model: string) => !model.includes('*')
const isModelOption = (model: string) => props.modelAllowlist?.enabled && isConcreteModelId(model)
const selectedModelIds = computed(() => [...new Set((props.modelAllowlist?.models ?? []).map(normalizeModelId).filter(Boolean))])
const selectedModelSet = computed(() => new Set(selectedModelIds.value))
const search = ref('')
const onlySelected = ref(false)
const query = computed(() => search.value.trim().toLowerCase())
const filtering = computed(() => !!query.value || (!!props.modelAllowlist?.enabled && onlySelected.value))
const filteredRowModels = (id: number) => rowModels(id).filter((model) =>
  (!query.value || model.toLowerCase().includes(query.value))
  && (!props.modelAllowlist?.enabled || !onlySelected.value || selectedModelSet.value.has(model))
)
const rowModels = (id: number) => {
  const models = states.get(id)?.models ?? []
  return props.modelAllowlist
    ? [...new Set(models.map(normalizeModelId).filter(Boolean))]
    : models
}
const modelsLoading = computed(() => requestedIds.value.some((id) => !states.has(id) || states.get(id)?.status === 'loading'))
const selectableModelIds = computed(() => [...new Set(requestedIds.value.flatMap((id) => rowModels(id)).filter(isConcreteModelId))])
const selectableModelSet = computed(() => new Set(selectableModelIds.value))
const unavailableModelIds = computed(() => selectedModelIds.value.filter((model) => !selectableModelSet.value.has(model)))
const updateAllowlist = (models: string[]) => {
  if (props.disabled || !props.modelAllowlist?.enabled) return
  emit('update:modelAllowlist', { enabled: true, models: [...models] })
}
const toggleAllowlist = () => {
  if (props.disabled || !props.modelAllowlist || (!props.modelAllowlist.enabled && modelsLoading.value)) return
  const enabled = !props.modelAllowlist.enabled
  const models = enabled ? [...new Set([...selectedModelIds.value, ...selectableModelIds.value])] : [...selectedModelIds.value]
  emit('update:modelAllowlist', { enabled, models })
}
const toggleModel = (model: string) => {
  if (selectedModelSet.value.has(model)) {
    updateAllowlist(selectedModelIds.value.filter((id) => id !== model))
  } else if (selectableModelSet.value.has(model)) {
    updateAllowlist([...selectedModelIds.value, model])
  }
}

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
watch(() => props.modelAllowlist?.enabled, (enabled) => {
  if (!enabled) onlySelected.value = false
})
watch(requestedIds, syncRequests, { immediate: true })
onBeforeUnmount(clearState)
</script>
