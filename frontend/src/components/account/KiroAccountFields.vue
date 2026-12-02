<template>
  <div class="flex flex-col gap-4">
    <div
      data-testid="kiro-model-restriction-section"
      :class="[
        'rounded-lg border border-purple-200 bg-purple-50 p-4 dark:border-purple-700 dark:bg-purple-900/20',
        accountType === 'apikey' ? 'order-2' : 'order-1'
      ]"
    >
      <h4 class="mb-3 font-semibold text-purple-900 dark:text-purple-200">
        {{ t('admin.accounts.modelRestriction') }}
      </h4>

      <div class="mb-4 flex gap-2">
        <button
          type="button"
          data-testid="kiro-model-mode-whitelist"
          @click="setModelRestrictionMode('whitelist')"
          :class="[
            'flex-1 rounded-lg px-4 py-2 text-sm font-medium transition-all',
            modelRestrictionMode === 'whitelist'
              ? 'bg-purple-100 text-purple-700 dark:bg-purple-900/40 dark:text-purple-300'
              : 'bg-white text-purple-600 hover:bg-purple-100 dark:bg-dark-700 dark:text-purple-300 dark:hover:bg-purple-900/30'
          ]"
        >
          {{ t('admin.accounts.modelWhitelist') }}
        </button>
        <button
          type="button"
          data-testid="kiro-model-mode-mapping"
          @click="setModelRestrictionMode('mapping')"
          :class="[
            'flex-1 rounded-lg px-4 py-2 text-sm font-medium transition-all',
            modelRestrictionMode === 'mapping'
              ? 'bg-purple-100 text-purple-700 dark:bg-purple-900/40 dark:text-purple-300'
              : 'bg-white text-purple-600 hover:bg-purple-100 dark:bg-dark-700 dark:text-purple-300 dark:hover:bg-purple-900/30'
          ]"
        >
          {{ t('admin.accounts.modelMapping') }}
        </button>
      </div>

      <div v-if="modelRestrictionMode === 'whitelist'">
        <ModelWhitelistSelector
          :model-value="allowedModels"
          platform="kiro"
          :available-models="availableModels"
          :show-upstream-models-button="showUpstreamModelsButton"
          :upstream-models-loading="upstreamModelsLoading"
          @update:model-value="updateWhitelistModels"
          @fetch-upstream-models="emit('fetch-upstream-models')"
        />
        <p class="mt-2 text-xs text-purple-700 dark:text-purple-300">
          {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
          <span v-if="allowedModels.length === 0">{{ t('admin.accounts.supportsAllModels') }}</span>
        </p>
      </div>

      <KiroModelMappingPanel
        v-else
        :mappings="modelMappings"
        @update:mappings="updateModelMappings"
        @load-default="loadDefaultModelMapping"
      />
    </div>

    <div
      data-testid="kiro-credentials-section"
      :class="[
        'rounded-lg border border-gray-200 bg-white p-4 dark:border-dark-600 dark:bg-dark-800',
        accountType === 'apikey' ? 'order-1' : 'order-2'
      ]"
    >
      <h4 class="mb-3 font-semibold text-gray-900 dark:text-white">
        {{ accountType === 'apikey' ? t('admin.accounts.kiro.apiKeyCredentialsTitle') : t('admin.accounts.kiro.baseCredentialsTitle') }}
      </h4>
      <div class="grid gap-4 md:grid-cols-2">
        <div v-if="accountType === 'apikey'" class="md:col-span-2">
          <label class="input-label">{{ t('admin.accounts.kiro.apiKey') }}</label>
          <input
            :value="getCredentialString('api_key')"
            type="password"
            class="input w-full font-mono text-sm"
            autocomplete="new-password"
            data-testid="kiro-api-key"
            :placeholder="t('admin.accounts.kiro.apiKeyPlaceholder')"
            @input="setCredential('api_key', ($event.target as HTMLInputElement).value)"
          />
          <p class="input-hint">{{ t('admin.accounts.kiro.apiKeyHint') }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.accounts.oauth.kiro.region') }}</label>
          <input
            :value="getCredentialString('region')"
            type="text"
            class="input w-full font-mono text-sm"
            :placeholder="t('admin.accounts.oauth.kiro.regionPlaceholder')"
            data-testid="kiro-region"
            @input="setCredential('region', ($event.target as HTMLInputElement).value)"
          />
        </div>
        <div>
          <label class="input-label">{{ t('admin.accounts.kiro.profileArn') }}</label>
          <input
            :value="getCredentialString('profile_arn')"
            type="text"
            class="input w-full font-mono text-sm"
            :placeholder="t('admin.accounts.kiro.profileArnPlaceholder')"
            @input="setCredential('profile_arn', ($event.target as HTMLInputElement).value)"
          />
        </div>
        <div class="md:col-span-2">
          <label class="input-label">{{ t('admin.accounts.kiro.machineId') }}</label>
          <input
            :value="getCredentialString('machine_id')"
            type="text"
            class="input w-full font-mono text-sm"
            data-testid="kiro-machine-id"
            :placeholder="t('admin.accounts.kiro.machineIdPlaceholder')"
            @input="setCredential('machine_id', ($event.target as HTMLInputElement).value)"
          />
          <p class="input-hint">{{ t('admin.accounts.kiro.machineIdHint') }}</p>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import KiroModelMappingPanel from '@/components/account/KiroModelMappingPanel.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import {
  buildModelMappingObject,
  splitModelMappingObject,
  type ModelMappingEntry
} from '@/composables/useModelWhitelist'
import { sanitizeKiroCredentialsForAccountType } from './kiroCredentialCleanup'

const props = withDefaults(defineProps<{
  credentials: Record<string, unknown>
  extra: Record<string, unknown>
  accountType?: 'oauth' | 'apikey'
  availableModels?: string[]
  showUpstreamModelsButton?: boolean
  upstreamModelsLoading?: boolean
}>(), {
  accountType: 'oauth',
  availableModels: undefined,
  showUpstreamModelsButton: false,
  upstreamModelsLoading: false
})

const emit = defineEmits<{
  'update:credentials': [value: Record<string, unknown>]
  'update:extra': [value: Record<string, unknown>]
  'fetch-upstream-models': []
}>()

const { t } = useI18n()
const accountType = computed(() => props.accountType)

type ModelRestrictionMode = 'whitelist' | 'mapping'

// 与其他平台一致：model_mapping 拆成白名单（等值条目）和映射行（非等值条目）两份状态，
// 模式按钮只切换显示的面板，保存时两份合成一份 model_mapping。
const modelRestrictionMode = ref<ModelRestrictionMode>('whitelist')
const allowedModels = ref<string[]>([])
const modelMappings = ref<ModelMappingEntry[]>([])
let pendingModelMappingKey: string | null = null

const sanitizeCredentialsForMode = (credentials: Record<string, unknown>) =>
  sanitizeKiroCredentialsForAccountType(credentials, props.accountType)

const modelMappingKey = (mapping: unknown): string => {
  if (!mapping || typeof mapping !== 'object' || Array.isArray(mapping)) return ''
  return JSON.stringify(
    Object.entries(mapping as Record<string, unknown>)
      .map(([from, to]) => [from, typeof to === 'string' ? to : String(to ?? '')])
      .sort(([left], [right]) => left.localeCompare(right))
  )
}

const emitCombinedModelMapping = () => {
  const mapping = buildModelMappingObject('combined', allowedModels.value, modelMappings.value)
  const next = { ...props.credentials }
  if (mapping) {
    next.model_mapping = mapping
  } else {
    delete next.model_mapping
  }
  pendingModelMappingKey = modelMappingKey(next.model_mapping)
  emit('update:credentials', sanitizeCredentialsForMode(next))
}

const updateWhitelistModels = (models: string[]) => {
  allowedModels.value = models
  emitCombinedModelMapping()
}

const updateModelMappings = (mappings: ModelMappingEntry[]) => {
  modelMappings.value = mappings
  emitCombinedModelMapping()
}

const setModelRestrictionMode = (mode: ModelRestrictionMode) => {
  modelRestrictionMode.value = mode
}

const loadModelRestrictionFromMapping = (mapping: unknown) => {
  const parsed = splitModelMappingObject(
    mapping && typeof mapping === 'object' && !Array.isArray(mapping)
      ? (mapping as Record<string, unknown>)
      : null
  )
  allowedModels.value = parsed.allowedModels
  modelMappings.value = parsed.modelMappings
  modelRestrictionMode.value =
    parsed.modelMappings.length > 0 && parsed.allowedModels.length === 0 ? 'mapping' : 'whitelist'
}

// 加载默认映射时整份替换模型限制，并按加载规则选择显示的面板。
const loadDefaultModelMapping = (mapping: Record<string, string>) => {
  loadModelRestrictionFromMapping(mapping)
  emitCombinedModelMapping()
}

watch(
  () => props.credentials?.model_mapping,
  (mapping) => {
    const key = modelMappingKey(mapping)
    if (pendingModelMappingKey === key) {
      pendingModelMappingKey = null
      return
    }
    pendingModelMappingKey = null
    loadModelRestrictionFromMapping(mapping)
  },
  { immediate: true }
)

// 拉取上游模型后与其他平台一致：把上游模型并入已选白名单，保留原有已选项和映射行。
watch(
  () => props.availableModels,
  (models) => {
    if (!models || models.length === 0) return
    const merged = Array.from(new Set([...allowedModels.value, ...models]))
    if (merged.length === allowedModels.value.length) return
    updateWhitelistModels(merged)
  }
)

watch(
  () => props.accountType,
  () => {
    const sanitized = sanitizeCredentialsForMode(props.credentials)
    const changed = Object.keys({ ...props.credentials, ...sanitized }).some(
      (key) => props.credentials?.[key] !== sanitized[key]
    )
    if (changed) {
      emit('update:credentials', sanitized)
    }
  }
)

const getCredentialString = (key: string): string => {
  const value = props.credentials?.[key]
  return typeof value === 'string' ? value : value == null ? '' : String(value)
}

const setCredential = (key: string, rawValue: string) => {
  const value = rawValue.trim()
  const next = { ...props.credentials }
  if (value) {
    next[key] = value
  } else {
    delete next[key]
  }
  emit('update:credentials', sanitizeCredentialsForMode(next))
}

</script>
