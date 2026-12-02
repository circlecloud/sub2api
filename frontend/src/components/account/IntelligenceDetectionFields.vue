<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue'
import { getAllModelOptions } from '@/composables/useModelWhitelist'
import { adminAPI } from '@/api/admin'
import { getOpenAISettings, getIntelligenceBank, type OpenAIIntelligenceDetectionConfig } from '@/api/admin/settings'
import { intelligenceExpectedFingerprint, intelligenceInputModel, intelligenceModelOptions, intelligenceUnavailableModelClass, intelligenceAccountEffective, intelligenceAccountMode, intelligenceAccountPayload, validateIntelligenceAccount, type IntelligenceAccountConfig, type IntelligenceAccountRule } from '@/utils/openaiIntelligenceDetection'
const props = defineProps<{ modelValue?: IntelligenceAccountConfig | null; disabled?: boolean; batch?: boolean; accountId?: number; accountIds?: number[] }>()
const emit = defineEmits<{ 'update:modelValue': [value: IntelligenceAccountConfig] }>()
const { t } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const loading = ref(true)
const error = ref(false)
const master = ref(false)
const globalDefault = ref(false)
const globalRules = ref<IntelligenceAccountRule[]>([])
const bankModels = ref<string[]>()
const mappings = ref<OpenAIIntelligenceDetectionConfig['model_mappings']>([])
const unavailableModel = (model: string) => !!bankModels.value && !intelligenceExpectedFingerprint(model, bankModels.value, mappings.value)
const mode = computed(() => intelligenceAccountMode(props.modelValue))
const effective = computed(() => intelligenceAccountEffective(props.modelValue, master.value, globalDefault.value))
const locked = computed(() => props.disabled || loading.value || error.value)
const rules = computed(() => (mode.value === 'inherit' ? globalRules.value : props.modelValue?.rules ?? globalRules.value).map(rule => ({ ...rule, model: intelligenceInputModel(rule.model) })).filter((rule, index, all) => all.findIndex(item => item.model === rule.model) === index))
const editableRules = computed(() => mode.value === 'enabled')
const validation = computed(() => validateIntelligenceAccount(props.modelValue))
const options = computed(() => [
  { value: 'inherit', label: text('inherit') },
  { value: 'enabled', label: t('common.enabled') },
  { value: 'disabled', label: t('common.disabled') },
])
type ModelMode = IntelligenceAccountRule['mode']
const nextMode: Record<ModelMode, ModelMode> = { observe: 'enable', enable: 'disabled', disabled: 'observe' }
const modeClasses = {
  observe: 'bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300',
  enable: 'bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300',
  disabled: 'bg-gray-100 text-gray-500 dark:bg-dark-700 dark:text-gray-400',
}
const modeDotClasses = { observe: 'bg-blue-500', enable: 'bg-green-500', disabled: 'bg-gray-500' }
const modeFor = (model: string): ModelMode => rules.value.find(rule => rule.model === model)?.mode || 'observe'
const modelText = (key: string) => t(`admin.settings.openaiIntelligenceDetection.${key}`)
const suggestedModels = ref<string[]>([])
const modelsLoading = ref(false)
const modelsError = ref(false)
const accountKey = computed(() => JSON.stringify(props.batch ? [...new Set(props.accountIds || [])].sort((a, b) => a - b) : props.accountId ?? null))
let modelsRequest = 0
async function loadModels() {
  const request = ++modelsRequest
  suggestedModels.value = []
  modelsError.value = false
  modelsLoading.value = true
  try {
    const ids = [...new Set(props.accountIds || [])]
    const models = props.batch
      ? ids.length ? (await adminAPI.accounts.getBatchAvailableModels(ids)).models : []
      : props.accountId ? await adminAPI.accounts.getAvailableModels(props.accountId) : getAllModelOptions().map(model => ({ id: model.value }))
    if (request === modelsRequest) suggestedModels.value = intelligenceModelOptions(models.map(model => model.id))
  } catch {
    if (request === modelsRequest) modelsError.value = true
  } finally {
    if (request === modelsRequest) modelsLoading.value = false
  }
}
watch(accountKey, () => { void loadModels() }, { immediate: true, flush: 'sync' })
onBeforeUnmount(() => { modelsRequest++ })
function updateModels(models: string[]) {
  setRules(intelligenceModelOptions(models).map(model => ({ model, mode: modeFor(model) })))
}
function cycleMode(model: string) {
  if (unavailableModel(model)) return
  setRules(rules.value.map(rule => rule.model === model ? { ...rule, mode: nextMode[modeFor(model)] } : rule))
}
async function load() {
  loading.value = true; error.value = false
  try {
    const config = (await getOpenAISettings()).openai_intelligence_detection
    master.value = config?.enabled === true
    globalDefault.value = config?.global_default_enabled === true
    mappings.value = (config?.model_mappings || []).map(mapping => ({ ...mapping, model: intelligenceInputModel(mapping.model) }))
    try { const bank = await getIntelligenceBank(); bankModels.value = bank.available && bank.configured ? bank.models : [] } catch { bankModels.value = undefined }
    globalRules.value = (config?.rules || []).map(rule => ({ model: intelligenceInputModel(rule.model), mode: rule.mode || 'enable' }))
  } catch { error.value = true } finally { loading.value = false }
}
function setMode(value: string | number | boolean | null) {
  if (locked.value || !['inherit', 'enabled', 'disabled'].includes(String(value))) return
  const config = { ...intelligenceAccountPayload(props.modelValue), mode: value as IntelligenceAccountConfig['mode'] }
  if (value === 'enabled') config.rules = globalRules.value.map(rule => ({ ...rule }))
  else if (value === 'inherit') config.rules = null
  emit('update:modelValue', config)
}
function setRules(value: IntelligenceAccountRule[]) {
  if (!locked.value && editableRules.value) emit('update:modelValue', { ...intelligenceAccountPayload(props.modelValue), rules: value.map(rule => ({ ...rule })) })
}
const settingsReady = computed(() => !loading.value && !error.value)
defineExpose({ settingsReady })
onMounted(load)
</script>
<template>
  <section class="space-y-3 border-t border-gray-200 pt-4 dark:border-dark-700" data-testid="intelligence-account-settings">
    <slot name="header-actions" />
    <div class="flex items-center justify-between gap-4">
      <div class="min-w-0"><label class="input-label mb-0">{{ text(batch ? 'accountPolicy' : 'title') }} · lm-detector</label><p class="input-hint">{{ text('accountHint') }}</p></div>
      <Select class="w-40 max-w-[45%] shrink-0" :model-value="mode" :options="options" :disabled="locked" :aria-label="text('title')" data-testid="intelligence-account-mode" @update:model-value="setMode" />
    </div>
    <p v-if="loading" class="input-hint">{{ text('loading') }}</p>
    <template v-else-if="error"><p role="alert" class="text-xs text-amber-600">{{ text('unavailable') }}</p><button type="button" class="btn btn-secondary" @click="load">{{ t('common.tryAgain') }}</button></template>
    <template v-else>
      <p class="input-hint" data-testid="intelligence-effective">{{ text('effective') }}: {{ t(effective ? 'common.enabled' : 'common.disabled') }} · {{ text(!master ? 'masterDisabled' : mode === 'inherit' ? 'globalSource' : 'accountSource') }}</p>
      <p class="input-hint">{{ text('modelsHint') }}</p>
      <div v-if="mode !== 'disabled'" class="space-y-2" data-testid="intelligence-model-list">
        <ModelTagInput :key="accountKey" :models="rules.map(rule => rule.model)" :suggested-models="suggestedModels" :suggestions-loading="modelsLoading" :readonly="locked || !editableRules" :tag-class="model => unavailableModel(model) ? intelligenceUnavailableModelClass : modeClasses[modeFor(model)]" :max-models="20" data-testid="intelligence-model-tags" @update:models="updateModels">
          <template #actions="{ model }">
            <button type="button" :disabled="locked || !editableRules || unavailableModel(model)" :data-testid="`intelligence-mode-${model}`" :aria-label="`${editableRules ? modelText('toggleModel') : text('globalSource')} ${model}: ${modelText(unavailableModel(model) ? 'fingerprintUnavailable' : `mode.${modeFor(model)}`)}`" class="group relative inline-flex h-5 w-5 items-center justify-center rounded focus-visible:outline focus-visible:outline-2" @click="cycleMode(model)">
              <svg aria-hidden="true" class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 2v10M5.6 5.6a9 9 0 1 0 12.8 0" /></svg>
              <span role="tooltip" class="pointer-events-none absolute bottom-full left-1/2 z-30 mb-1 hidden -translate-x-1/2 whitespace-nowrap rounded bg-gray-900 px-2 py-1 text-xs text-white group-hover:block group-focus-visible:block">{{ modelText(unavailableModel(model) ? 'fingerprintUnavailable' : `mode.${modeFor(model)}`) }}</span>
            </button>
          </template>
        </ModelTagInput>
        <template v-if="editableRules">
          <p v-if="modelsLoading" class="input-hint">{{ text('loading') }}</p>
          <template v-else-if="modelsError"><p role="alert" class="text-xs text-amber-600">{{ text('unavailable') }}</p><button type="button" class="btn btn-secondary" data-testid="intelligence-model-retry" :disabled="locked" @click="loadModels">{{ t('common.tryAgain') }}</button></template>
        </template>
        <p class="input-hint flex flex-wrap gap-x-4 gap-y-1"><span v-for="(color, ruleMode) in modeDotClasses" :key="ruleMode" class="inline-flex items-center gap-1.5"><span aria-hidden="true" class="h-2 w-2 rounded-full" :class="color" />{{ modelText(`modeLegend.${ruleMode}`) }}</span></p>
        <p v-if="editableRules" class="input-hint">{{ modelText('modeHint') }}</p>
      </div>
      <p v-if="validation" role="alert" class="text-xs text-red-500">{{ t(`admin.settings.openaiIntelligenceDetection.${validation}`) }}</p>
    </template>
  </section>
</template>
