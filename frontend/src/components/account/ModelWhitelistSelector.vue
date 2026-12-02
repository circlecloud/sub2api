<template>
  <div>
    <!-- Multi-select Dropdown -->
    <div v-if="showSelection" class="relative mb-3">
      <div
        role="button"
        tabindex="0"
        :aria-expanded="showDropdown"
        :aria-label="t('admin.accounts.modelWhitelist')"
        @keydown.enter.prevent="toggleDropdown"
        @keydown.space.prevent="toggleDropdown"
        @click="toggleDropdown"
        class="cursor-pointer rounded-lg border border-gray-300 bg-white px-3 py-2 dark:border-dark-500 dark:bg-dark-700"
      >
        <div class="grid grid-cols-2 gap-1.5">
          <span
            v-for="model in modelValue"
            :key="model"
            class="inline-flex items-center justify-between gap-1 rounded bg-gray-100 px-2 py-1 text-xs text-gray-700 dark:bg-dark-600 dark:text-gray-300"
          >
            <span class="flex items-center gap-1 truncate">
              <ModelIcon :model="model" size="14px" />
              <span class="truncate" :title="model">{{ availableOptions.find(option => option.value === model)?.label || model }}</span>
            </span>
            <button
              type="button"
              @click.stop="removeModel(model)"
              :aria-label="`${t('common.delete')} ${model}`"
              :disabled="isUpdatingSelection"
              class="shrink-0 rounded-full hover:bg-gray-200 dark:hover:bg-dark-500"
            >
              <Icon name="x" size="xs" class="h-3.5 w-3.5" :stroke-width="2" />
            </button>
          </span>
        </div>
        <div class="mt-2 flex items-center justify-between border-t border-gray-200 pt-2 dark:border-dark-600">
          <span class="text-xs text-gray-400">{{ t('admin.accounts.modelCount', { count: modelValue.length }) }}</span>
          <svg class="h-5 w-5 text-gray-400" fill="none" viewBox="0 0 24 24" stroke="currentColor">
            <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7" />
          </svg>
        </div>
      </div>
      <!-- Dropdown List -->
      <div
        v-if="showDropdown"
        class="absolute left-0 right-0 top-full z-50 mt-1 rounded-lg border border-gray-200 bg-white shadow-lg dark:border-dark-600 dark:bg-dark-700"
      >
        <div class="sticky top-0 border-b border-gray-200 bg-white p-2 dark:border-dark-600 dark:bg-dark-700">
          <input
            v-model="searchQuery"
            type="text"
            class="input w-full text-sm"
            :placeholder="t('admin.accounts.searchModels')"
            :aria-label="t('admin.accounts.searchModels')"
            @click.stop
            @keydown.enter.prevent.stop
          />
        </div>
        <div class="max-h-52 overflow-auto">
          <div
            v-for="model in filteredModels"
            :key="model.value"
            data-testid="model-option"
            class="group flex items-center hover:bg-gray-100 dark:hover:bg-dark-600"
          >
            <button
              type="button"
              data-testid="select-model"
              :disabled="isUpdatingSelection"
              class="flex min-w-0 flex-1 items-center gap-2 px-3 py-2 text-left text-sm"
              @click="toggleModel(model.value)"
            >
              <span
                :class="[
                  'flex h-4 w-4 shrink-0 items-center justify-center rounded border',
                  modelValue.includes(model.value)
                    ? 'border-primary-500 bg-primary-500 text-white'
                    : 'border-gray-300 dark:border-dark-500'
                ]"
              >
                <svg v-if="modelValue.includes(model.value)" class="h-3 w-3" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                  <path stroke-linecap="round" stroke-linejoin="round" stroke-width="3" d="M5 13l4 4L19 7" />
                </svg>
              </span>
              <ModelIcon :model="model.value" size="18px" />
              <span class="truncate text-gray-900 dark:text-white" :title="model.value">{{ model.label }}</span>
            </button>
            <button
              type="button"
              data-testid="copy-model-id"
              class="mr-2 rounded p-1.5 text-gray-400 opacity-70 transition-colors hover:bg-gray-200 hover:text-primary-600 focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 group-hover:opacity-100 dark:text-gray-500 dark:hover:bg-dark-500 dark:hover:text-primary-400"
              :title="`${t('common.copy')} ${model.value}`"
              :aria-label="`${t('common.copy')} ${model.value}`"
              @click="copyModelId(model.value)"
            >
              <Icon name="copy" size="sm" />
            </button>
          </div>
          <div v-if="filteredModels.length === 0" class="px-3 py-4 text-center text-sm text-gray-500">
            {{ t('admin.accounts.noMatchingModels') }}
          </div>
        </div>
      </div>
    </div>

    <!-- Quick Actions -->
    <div class="mb-4 flex flex-wrap gap-2">
      <button
        type="button"
        data-testid="fill-related-models"
        :disabled="isLoadingRelatedModels || isUpdatingSelection"
        @click="fillRelated"
        class="rounded-lg border border-blue-200 px-3 py-1.5 text-sm text-blue-600 hover:bg-blue-50 dark:border-blue-800 dark:text-blue-400 dark:hover:bg-blue-900/30"
      >
        {{ t('admin.accounts.fillRelatedModels') }}
      </button>
      <button
        v-if="showFetchUpstreamModelsButton"
        type="button"
        data-testid="sync-upstream-models"
        :disabled="effectiveUpstreamModelsLoading || isUpdatingSelection"
        @click="handleFetchUpstreamModels"
        class="rounded-lg border border-emerald-200 px-3 py-1.5 text-sm text-emerald-600 hover:bg-emerald-50 disabled:cursor-not-allowed disabled:opacity-60 dark:border-emerald-800 dark:text-emerald-400 dark:hover:bg-emerald-900/30"
      >
        {{ effectiveUpstreamModelsLoading
          ? t((props.showUpstreamModelsButton || props.updateModels) ? 'admin.accounts.fetchingUpstreamModels' : 'admin.accounts.syncUpstreamModelsLoading')
          : t((props.showUpstreamModelsButton || props.updateModels) ? 'admin.accounts.fetchUpstreamModels' : 'admin.accounts.syncUpstreamModels') }}
      </button>
      <button
        type="button"
        data-testid="clear-all-models"
        :title="clearAllTooltip"
        @click="clearAll"
        class="rounded-lg border border-red-200 px-3 py-1.5 text-sm text-red-600 hover:bg-red-50 dark:border-red-800 dark:text-red-400 dark:hover:bg-red-900/30"
      >
        {{ t('admin.accounts.clearAllModels') }}
      </button>
    </div>

    <!-- Custom Model Input -->
    <div v-if="showSelection && allowCustomModels" class="mb-3">
      <label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.customModelName') }}</label>
      <div class="flex gap-2">
        <input
          v-model="customModel"
          :disabled="isUpdatingSelection"
          type="text"
          class="input flex-1"
          :placeholder="t('admin.accounts.enterCustomModelName')"
          @keydown.enter.prevent.stop="handleEnter"
          @compositionstart="isComposing = true"
          @compositionend="isComposing = false"
        />
        <button
          type="button"
          @click="addCustom"
          :disabled="isUpdatingSelection"
          class="rounded-lg bg-primary-50 px-4 py-2 text-sm font-medium text-primary-600 hover:bg-primary-100 dark:bg-primary-900/30 dark:text-primary-400 dark:hover:bg-primary-900/50"
        >
          {{ t('admin.accounts.addModel') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { accountsAPI } from '@/api/admin/accounts'
import type { SyncUpstreamPreviewParams, SyncUpstreamModelsResult } from '@/api/admin/accounts'
import { useClipboard } from '@/composables/useClipboard'
import ModelIcon from '@/components/common/ModelIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import { allModels, getAllModelOptions, getDefaultModelSelection } from '@/composables/useModelWhitelist'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import { supportsUpstreamModelSync } from '@/constants/platformCatalog'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()

type ModelOption = {
  value: string
  label: string
}

type AvailableModel = string | ModelOption

const props = withDefaults(defineProps<{
  modelValue: string[]
  modelMappings?: { from: string; to: string }[]
  platform?: string
  platforms?: string[]
  accountType?: string | null
  accountId?: number
  availableModels?: AvailableModel[]
  syncCredentials?: SyncUpstreamPreviewParams
  showSyncButton?: boolean
  showUpstreamModelsButton?: boolean
  upstreamModelsLoading?: boolean
  showSelection?: boolean
  allowCustomModels?: boolean
  clearAllTooltip?: string
  modelDraftKey?: string
  loadRelatedModels?: () => Promise<string[]>
  updateModels?: (models: string[], source: 'selection' | 'related' | 'upstream') => Promise<boolean>
}>(), { showSyncButton: true, showSelection: true, allowCustomModels: true })

const emit = defineEmits<{
  'update:modelValue': [value: string[]]
  'upstream-synced': []
  'upstream-sync-finished': []
  'upstream-catalog': [catalog: SyncUpstreamModelsResult]
  'fetch-upstream-models': []
  'clear-all': []
}>()

const appStore = useAppStore()
// Shared candidates are read-only here; only administrator entry points load settings.
const googleSettingsStore = useGoogleSettingsStore()
const catalogOptions = computed(() => getAllModelOptions(googleSettingsStore.settings?.antigravity_model_ids))
const { copyToClipboard } = useClipboard()

const showDropdown = ref(false)
const searchQuery = ref('')
const customModel = ref('')
const isComposing = ref(false)
const isSyncingUpstream = ref(false)
let upstreamSyncVersion = 0
let relatedModelsVersion = 0
const isLoadingRelatedModels = ref(false)
const isUpdatingSelection = ref(false)
let selectionVersion = 0
const draftSnapshot = () => JSON.stringify([props.modelValue, props.modelMappings])
const invalidatePendingModels = () => {
  upstreamSyncVersion += 1
  relatedModelsVersion += 1
  selectionVersion += 1
  isSyncingUpstream.value = false
  isLoadingRelatedModels.value = false
  isUpdatingSelection.value = false
}

watch(
  [() => props.accountId, () => props.modelDraftKey],
  invalidatePendingModels,
  { flush: 'sync' }
)

onBeforeUnmount(invalidatePendingModels)

const normalizedPlatforms = computed(() => {
  const rawPlatforms =
    props.platforms && props.platforms.length > 0
      ? props.platforms
      : props.platform
        ? [props.platform]
        : []

  return Array.from(
    new Set(
      rawPlatforms
        .map(platform => platform?.trim())
        .filter((platform): platform is string => Boolean(platform))
    )
  )
})

const canSyncUpstream = computed(() => {
  if (props.accountId) {
    if (normalizedPlatforms.value.length === 0) return true
    return normalizedPlatforms.value.some(supportsUpstreamModelSync)
  }
  if (props.syncCredentials) {
    return supportsUpstreamModelSync(props.syncCredentials.platform)
  }
  return false
})
const showFetchUpstreamModelsButton = computed(() =>
  Boolean(props.showUpstreamModelsButton) || (canSyncUpstream.value && props.showSyncButton)
)
const effectiveUpstreamModelsLoading = computed(() => Boolean(props.upstreamModelsLoading) || isSyncingUpstream.value)

const buildExplicitOptions = (models: AvailableModel[]) => {
  const seen = new Set<string>()
  const options: ModelOption[] = []

  for (const model of models) {
    const rawValue = typeof model === 'string' ? model : model.value
    const value = rawValue.trim()
    if (!value || seen.has(value)) continue
    seen.add(value)

    if (typeof model === 'string') {
      options.push(allModels.find(option => option.value === value) ?? { value, label: value })
    } else {
      const label = model.label.trim() || value
      options.push({ value, label })
    }
  }

  return options
}

const resolveAvailableModelIDs = () => {
  if (props.availableModels !== undefined) {
    return buildExplicitOptions(props.availableModels).map(option => option.value)
  }
  if (normalizedPlatforms.value.length === 0) {
    return catalogOptions.value.map(model => model.value)
  }

  const allowedModels = new Set<string>()
  for (const platform of normalizedPlatforms.value) {
    for (const model of getDefaultModelSelection(platform.toLowerCase(), {
      accountType: props.accountType,
      antigravityModelIDs: googleSettingsStore.settings?.antigravity_model_ids
    })) {
      allowedModels.add(model)
    }
  }

  return Array.from(allowedModels)
}

const resolveDefaultModelSelectionIDs = () => {
  if (normalizedPlatforms.value.length === 0) {
    return catalogOptions.value.map(model => model.value)
  }

  const selectedModels = new Set<string>()
  for (const platform of normalizedPlatforms.value) {
    for (const model of getDefaultModelSelection(platform.toLowerCase(), {
      accountType: props.accountType,
      antigravityModelIDs: googleSettingsStore.settings?.antigravity_model_ids
    })) {
      selectedModels.add(model)
    }
  }

  return Array.from(selectedModels)
}

const shouldUseDefaultFillSelection = () =>
  props.accountType === 'oauth' && normalizedPlatforms.value.some(platform => platform.toLowerCase() === 'openai')

const resolveFillRelatedModelIDs = () => {
  if (props.availableModels !== undefined) {
    return resolveAvailableModelIDs()
  }
  if (shouldUseDefaultFillSelection()) {
    return resolveDefaultModelSelectionIDs()
  }

  return resolveAvailableModelIDs()
}

const availableOptions = computed(() => buildExplicitOptions([
  ...(props.availableModels ?? resolveAvailableModelIDs()),
  ...props.modelValue
]))

const filteredModels = computed(() => {
  const query = searchQuery.value.toLowerCase().trim()
  if (!query) return availableOptions.value
  return availableOptions.value.filter(
    m => m.value.toLowerCase().includes(query) || m.label.toLowerCase().includes(query)
  )
})

const toggleDropdown = () => {
  showDropdown.value = !showDropdown.value
  if (!showDropdown.value) searchQuery.value = ''
}

const applyModels = async (models: string[], source: 'selection' | 'related' | 'upstream') => {
  if (props.updateModels) return props.updateModels(models, source)
  emit('update:modelValue', models)
  return true
}
const updateSelection = async (models: string[]) => {
  if (!props.updateModels) {
    emit('update:modelValue', models)
    return true
  }
  if (isUpdatingSelection.value) return false
  // A manual choice supersedes pending discovery, and waits for its alias before accepting another choice.
  invalidatePendingModels()
  const version = selectionVersion
  isUpdatingSelection.value = true
  try {
    return await applyModels(models, 'selection')
  } catch (error) {
    if (version === selectionVersion) {
      appStore.showError(extractApiErrorMessage(error, t('admin.accounts.modelConfigurationFailed')))
    }
    return false
  } finally {
    if (version === selectionVersion) isUpdatingSelection.value = false
  }
}
const removeModel = (model: string) => {
  updateSelection(props.modelValue.filter(m => m !== model))
}

const toggleModel = (model: string) => {
  if (props.modelValue.includes(model)) {
    removeModel(model)
  } else {
    updateSelection([...props.modelValue, model])
  }
}

const copyModelId = async (model: string) => {
  await copyToClipboard(model)
}

const addCustom = async () => {
  const model = customModel.value.trim()
  if (!model) return
  if (model.includes('*')) {
    appStore.showInfo(t('admin.accounts.modelWildcardNotSupported'))
    return
  }
  if (props.modelValue.includes(model)) {
    appStore.showInfo(t('admin.accounts.modelExists'))
    return
  }
  const conflict = props.modelMappings?.find(mapping => mapping.from.trim() === model && mapping.to.trim() && mapping.to.trim() !== model)
  if (conflict) {
    appStore.showInfo(t('admin.accounts.modelMappingConflict', { from: model, to: conflict.to.trim() }))
    return
  }
  if (await updateSelection([...props.modelValue, model])) customModel.value = ''
}

const handleEnter = () => {
  if (!isComposing.value) addCustom()
}

const fillRelated = async () => {
  const version = ++relatedModelsVersion
  const snapshot = draftSnapshot()
  isLoadingRelatedModels.value = true
  try {
    const sourceModels = props.loadRelatedModels ? await props.loadRelatedModels() : resolveFillRelatedModelIDs()
    if (version !== relatedModelsVersion || (props.updateModels && snapshot !== draftSnapshot())) return
    await applyModels([...new Set([...props.modelValue, ...sourceModels])], 'related')
  } catch (error) {
    if (version === relatedModelsVersion) {
      appStore.showError(extractApiErrorMessage(error, t('admin.accounts.modelConfigurationFailed')))
    }
  } finally {
    if (version === relatedModelsVersion) isLoadingRelatedModels.value = false
  }
}

const syncUpstreamModels = async () => {
  if (isSyncingUpstream.value || !canSyncUpstream.value) return

  const syncVersion = ++upstreamSyncVersion
  const accountId = props.accountId
  const previewCredentials = props.syncCredentials
  const snapshot = draftSnapshot()
  const isCurrentSync = () => syncVersion === upstreamSyncVersion
  isSyncingUpstream.value = true
  try {
    let result
    if (accountId) {
      result = await accountsAPI.syncUpstreamModels(accountId)
    } else if (previewCredentials) {
      result = await accountsAPI.syncUpstreamModelsPreview(previewCredentials)
    } else {
      return
    }
    if (!isCurrentSync() || (props.updateModels && snapshot !== draftSnapshot())) return

    if (result.discovery_source === 'configured_fallback') {
      appStore.showWarning(t('admin.accounts.grokModelDiagnostics.configuredFallback'))
      return
    }

    emit('upstream-catalog', result)
    const upstreamModels = result.models.map(model => model.trim()).filter(Boolean)
    if (upstreamModels.length === 0) {
      appStore.showInfo(t('admin.accounts.syncUpstreamModelsEmpty'))
      return
    }

    if (!accountId) {
      emit('upstream-synced')
    }

    const newModels = [...props.modelValue]
    let addedCount = 0
    for (const model of upstreamModels) {
      if (!newModels.includes(model)) {
        newModels.push(model)
        addedCount += 1
      }
    }

    if (!await applyModels(newModels, 'upstream')) return
    const warnings = result.warnings ?? []
    const hasPartialMetadata = warnings.some(
      warning => warning.code === 'upstream_model_metadata_partial'
    )
    const hasIncompleteMetadata = warnings.some(
      warning => warning.code === 'upstream_model_metadata_incomplete'
    )
    if (hasIncompleteMetadata) {
      appStore.showWarning(t('admin.accounts.syncUpstreamModelsMetadataIncomplete'))
      return
    }
    if (addedCount > 0) {
      appStore.showSuccess(t('admin.accounts.syncUpstreamModelsSuccess', { count: addedCount, total: upstreamModels.length }))
    } else {
      appStore.showInfo(t('admin.accounts.syncUpstreamModelsNoChanges', { count: upstreamModels.length }))
    }
    if (hasPartialMetadata) {
      appStore.showWarning(t('admin.accounts.syncUpstreamModelsMetadataPartial'))
    }
  } catch (error) {
    if (!isCurrentSync()) return
    const message = extractApiErrorMessage(error, t('admin.accounts.syncUpstreamModelsFailed'))
    appStore.showError(t('admin.accounts.syncUpstreamModelsError', { message }))
  } finally {
    if (isCurrentSync()) {
      isSyncingUpstream.value = false
      if (accountId) {
        emit('upstream-sync-finished')
      }
    }
  }
}

const selectModel = (model: string) => updateSelection([...props.modelValue, model])
const isPending = computed(() => Boolean(props.updateModels) &&
  (isUpdatingSelection.value || isLoadingRelatedModels.value || isSyncingUpstream.value))
defineExpose({ syncUpstreamModels, isSyncingUpstream, selectModel, isUpdatingSelection, isPending })

const handleFetchUpstreamModels = () => {
  if (props.showUpstreamModelsButton) {
    emit('fetch-upstream-models')
    return
  }
  void syncUpstreamModels()
}

const clearAll = () => {
  if (props.updateModels) {
    invalidatePendingModels()
    customModel.value = ''
  }
  emit('clear-all')
  emit('update:modelValue', [])
}

</script>
