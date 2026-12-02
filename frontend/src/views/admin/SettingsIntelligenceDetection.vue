<script setup lang="ts">
import { computed, onMounted, ref, toRaw, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue'
import TempUnschedRulesFields from '@/components/account/TempUnschedRulesFields.vue'
import { buildIntelligenceConditionRules, intelligenceConditionForm, type TempUnschedRuleForm } from '@/utils/tempUnschedRules'
import { getAllModelOptions } from '@/composables/useModelWhitelist'
import { getIntelligenceBank, updateIntelligenceBank, importIntelligenceBank, type IntelligenceBankStatus, type OpenAIIntelligenceDegradedModelRule, type OpenAIIntelligenceDetectionConfig, type OpenAIIntelligenceLinkedModelRule, type OpenAIIntelligenceMode } from '@/api/admin/settings'
import { intelligenceExpectedFingerprint, intelligenceInputModel, intelligenceLinkedModels, intelligenceModelOptions, intelligenceUnavailableModelClass, normalizeIntelligenceMode, validateIntelligenceDetection } from '@/utils/openaiIntelligenceDetection'
import { formatDateTimeToMinute } from '@/utils/format'
import { selectedIntelligenceEngine } from '@/utils/intelligenceEngine'
const props = defineProps<{ config: OpenAIIntelligenceDetectionConfig; suggestedModels?: string[] }>()
const config = toRef(props, 'config')
const adapter = computed(() => selectedIntelligenceEngine())
const conditionRows = ref<TempUnschedRuleForm[]>([])
let localConditions = toRaw(config.value.condition_rules)
watch(() => config.value.condition_rules, rules => {
  if (toRaw(rules) !== localConditions || !conditionRows.value.length) conditionRows.value = intelligenceConditionForm(rules ?? [])
  localConditions = toRaw(rules)
}, { immediate: true })
function updateConditions(rows: TempUnschedRuleForm[]) {
  conditionRows.value = rows
  const rules = buildIntelligenceConditionRules(rows)
  if (rules) {
    localConditions = rules
    config.value.condition_rules = rules
  }
}
const { t, locale } = useI18n()
const formatTime = (value?: string | null) => formatDateTimeToMinute(value, locale.value) || '—'
const text = (key: string) => t(`admin.settings.openaiIntelligenceDetection.${key}`)
const ruleModelTagClass = () => 'bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300'
const ruleArrowClass = 'inline-flex h-8 w-8 shrink-0 items-center justify-center justify-self-center rounded-md bg-gray-100 text-gray-400 dark:bg-dark-700 dark:text-gray-400'
const helpButtonClass = 'inline-flex h-6 w-6 shrink-0 items-center justify-center rounded text-gray-500 transition-colors hover:text-primary-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 dark:text-gray-400 dark:hover:text-primary-400'
const error = ref('')
const bankError = ref('')
const bank = ref<IntelligenceBankStatus>()
const busy = ref(false)
const action = ref('')
const ready = computed(() => bank.value?.available === true && bank.value.configured === true)
const bankErrorCodes = new Set(['bank_invalid_format', 'bank_too_large', 'bank_download_failed', 'bank_storage_unavailable', 'bank_unavailable', 'bank_busy', 'bank_changed', 'bank_update_failed'])
const safeBankError = (code: unknown) => adapter.value.bank.errorLabel(code) ? text(adapter.value.bank.errorLabel(code)!) : typeof code === 'string' && bankErrorCodes.has(code) ? text(`bankErrors.${code}`) : text('bankError')
const bankFeedback = computed(() => {
  if (bankError.value) return bankError.value
  if (bank.value?.error_code || bank.value?.error) return safeBankError(bank.value.error_code)
  if (bank.value?.update_error_code || bank.value?.update_error) return safeBankError(bank.value.update_error_code)
  return ''
})
const bankState = computed(() => {
  if (ready.value) return 'bankAvailable'
  if (!bank.value) return busy.value ? 'bankLoading' : 'bankStatusUnavailable'
  return bank.value.configured === false && !bankFeedback.value ? 'bankUnconfigured' : 'bankUnavailable'
})
const bankSource = computed(() => {
  const source = bank.value?.source
  if (!source) return '—'
  if (source === 'upload' || source === 'import') return text(adapter.value.bank.uploadSourceLabel)
  if (source === 'download') return text('bankSources.download')
  try {
    const url = new URL(source)
    if (url.protocol === 'https:') return url.origin
  } catch { /* Unknown sources use a localized label. */ }
  return text('bankSources.unknown')
})
const nextMode: Record<OpenAIIntelligenceMode, OpenAIIntelligenceMode> = { observe: 'enable', enable: 'disabled', disabled: 'observe' }
const modeClasses = {
  observe: 'bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300',
  enable: 'bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300',
  disabled: 'bg-gray-100 text-gray-500 dark:bg-dark-700 dark:text-gray-400',
}
const modeDotClasses = { observe: 'bg-blue-500', enable: 'bg-green-500', disabled: 'bg-gray-500' }
const modeFor = (model: string) => normalizeIntelligenceMode(config.value.rules.find(rule => rule.model === model)?.mode) as OpenAIIntelligenceMode
const modelSuggestions = computed(() => intelligenceModelOptions([
  ...getAllModelOptions().map(option => option.value),
  ...(props.suggestedModels ?? []),
  ...(bank.value?.models ?? []),
  ...config.value.rules.map(rule => rule.model),
  ...(config.value.model_mappings ?? []).map(mapping => mapping.model),
]))
const requestModelOptions = computed(() => modelSuggestions.value.map(model => ({ value: model, label: model })))
type DegradedSide = keyof OpenAIIntelligenceDegradedModelRule
interface DegradedRow { id: number; rule: OpenAIIntelligenceDegradedModelRule }
const degradedRows = ref<DegradedRow[]>([])
const degradedInputs = new Map<string, InstanceType<typeof ModelTagInput>>()
let degradedRowId = 0
let localDegradedRules: OpenAIIntelligenceDegradedModelRule[] | undefined
watch(() => config.value.degraded_model_rules, rules => {
  if (toRaw(rules) === localDegradedRules) return
  localDegradedRules = toRaw(rules)
  degradedInputs.clear()
  degradedRows.value = (rules ?? []).map(rule => ({ id: degradedRowId++, rule }))
}, { immediate: true, flush: 'sync' })
function setDegradedInput(id: number, side: DegradedSide, input: unknown) {
  const key = `${id}-${side}`
  if (input) degradedInputs.set(key, input as InstanceType<typeof ModelTagInput>)
  else degradedInputs.delete(key)
}
function addDegradedRule() {
  if (degradedRows.value.length >= 20) return
  const rule: OpenAIIntelligenceDegradedModelRule = { request_models: [], target_models: ['gpt-5.6-luna'] }
  ;(config.value.degraded_model_rules ??= []).push(rule)
  degradedRows.value.push({ id: degradedRowId++, rule })
}
function removeDegradedRule(index: number) {
  const row = degradedRows.value[index]
  if (!row) return
  degradedInputs.delete(`${row.id}-request_models`)
  degradedInputs.delete(`${row.id}-target_models`)
  config.value.degraded_model_rules?.splice(index, 1)
  degradedRows.value.splice(index, 1)
}
function updateDegradedModels(row: DegradedRow, side: DegradedSide, models: string[]) {
  row.rule[side] = side === 'request_models' ? intelligenceModelOptions(models) : [...new Set(models.map(model => model.trim()).filter(Boolean))]
}
const linkedInputs = new Map<string, InstanceType<typeof ModelTagInput>>()
const linkedSuggestions = computed(() => intelligenceLinkedModels([...modelSuggestions.value, ...(config.value.linked_model_rules ?? []).flatMap(rule => rule.request_models)]))
function setLinkedInput(id: string, input: unknown) {
  if (input) linkedInputs.set(id, input as InstanceType<typeof ModelTagInput>)
  else linkedInputs.delete(id)
}
function addLinkedRule() {
  if ((config.value.linked_model_rules?.length ?? 0) >= 20) return
  const id = globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
  ;(config.value.linked_model_rules ??= []).push({ id, request_models: [], blocked_request_models: [] })
}
function updateLinkedModels(rule: OpenAIIntelligenceLinkedModelRule, models: string[]) {
  rule.request_models = intelligenceLinkedModels(models)
  rule.blocked_request_models = [...rule.request_models]
}
function expectedModelOptions(selected: string) {
  const options = (bank.value?.models ?? []).map(model => ({ value: model, label: model, disabled: false }))
  if (selected && !bank.value?.models.includes(selected)) options.push({ value: selected, label: `${selected} — ${text('invalidMappingTarget')}`, disabled: true })
  return options
}
const fingerprintFor = (model: string) => ready.value ? intelligenceExpectedFingerprint(model, bank.value?.models || [], config.value.model_mappings) : ''
const unavailableModel = (model: string) => !!bank.value && !fingerprintFor(model)
watch(() => bank.value ? new Map(config.value.rules.map(rule => [rule.model, !!fingerprintFor(rule.model)])) : undefined, (next, previous) => {
  if (!next || !previous) return
  for (const rule of config.value.rules) if (previous.get(rule.model) === false && next.get(rule.model)) rule.mode = 'observe'
})
function addMapping() {
  (config.value.model_mappings ??= []).push({ model: '', expected_model_id: '' })
}
function updateModels(models: string[]) {
  config.value.rules = intelligenceModelOptions(models).map(model => ({ model, mode: config.value.rules.some(rule => rule.model === model) ? modeFor(model) : 'observe' }))
}
function cycleMode(model: string) {
  if (unavailableModel(model)) return
  const rule = config.value.rules.find(rule => rule.model === model)
  if (rule) rule.mode = nextMode[modeFor(model)] ?? 'observe'
}
function validate() {
  let pendingDegradedInput = false
  for (const input of [...degradedInputs.values(), ...linkedInputs.values()]) if (!input.commitPending()) pendingDegradedInput = true
  const invalidForm = buildIntelligenceConditionRules(conditionRows.value) === null
  const message = pendingDegradedInput ? 'degradedInputPending' : invalidForm ? 'invalidConditions' : config.value.enabled && !ready.value ? 'bankUnavailable' : validateIntelligenceDetection(props.config, bank.value?.models)
  error.value = message ? text(message) : ''
  if (message) throw new Error(error.value)
}
async function loadBank(update = false, file?: File) {
  if (busy.value) return
  busy.value = true; bankError.value = ''; action.value = file !== undefined ? 'bankImporting' : update ? 'bankUpdating' : 'bankLoading'
  try {
    bank.value = await (file !== undefined ? importIntelligenceBank(file) : update ? updateIntelligenceBank() : getIntelligenceBank())
  } catch (error: unknown) {
    const failure = error as { reason?: unknown; status?: number; response?: { status?: number; data?: { reason?: unknown } } } | null
    bankError.value = safeBankError(failure?.reason ?? failure?.response?.data?.reason ?? ((failure?.status ?? failure?.response?.status) === 413 ? 'bank_too_large' : undefined))
  }
  finally { busy.value = false; action.value = '' }
}
async function upload(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file || busy.value) return
  bankError.value = ''
  try {
    await loadBank(false, await adapter.value.bank.prepare(file))
  } catch (failure) {
    const code = failure instanceof Error ? failure.message : ''
    bankError.value = code === 'bank_too_large' ? safeBankError(code) : text(adapter.value.bank.invalidLabel)
  }
  finally { input.value = '' }
}
onMounted(() => loadBank())
defineExpose({ validate })
</script>
<template>
  <div class="space-y-5" data-testid="openai-intelligence-detection">
    <h2 class="text-lg font-semibold">{{ text('title') }} · {{ adapter.name }}</h2>
    <div class="space-y-5">
      <section class="card space-y-3 p-6" data-testid="intelligence-bank">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h3 class="text-sm font-medium">{{ text('bankTitle') }}</h3>
          <div class="flex flex-wrap gap-2">
            <button type="button" class="btn btn-secondary" :disabled="busy" data-testid="intelligence-bank-update" @click="loadBank(true)">{{ text(adapter.bank.updateLabel) }}</button>
            <label class="btn btn-secondary focus-within:ring-2" :class="busy && 'opacity-50'">{{ text(adapter.bank.importLabel) }}<input type="file" :accept="adapter.bank.accept" class="sr-only" :disabled="busy" data-testid="intelligence-bank-import" @change="upload" /></label>
            <button v-if="bankError" type="button" class="btn btn-secondary" :disabled="busy" @click="loadBank()">{{ t('common.tryAgain') }}</button>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm" data-testid="intelligence-bank-summary">
          <span role="status" :class="ready ? 'text-green-700 dark:text-green-300' : 'text-amber-700 dark:text-amber-300'">{{ text(bank && !ready && adapter.bank.notReadyLabel ? adapter.bank.notReadyLabel : bankState) }}</span>
          <span>{{ t('admin.settings.openaiIntelligenceDetection.bankModelCount', { count: bank?.models.length ?? 0 }) }}</span>
          <span>{{ text(adapter.bank.updatedLabel) }} {{ formatTime(adapter.bank.updatedAt(bank)) }}</span>
        </div>
        <p v-if="busy" role="status" class="text-sm" data-testid="intelligence-bank-progress">{{ text(action) }}</p>
        <p v-if="bankFeedback" role="alert" class="text-sm text-amber-700 dark:text-amber-300">{{ bankFeedback }}</p>
        <label class="flex items-center justify-between gap-3 text-sm">{{ text('bankAutoUpdate') }}<Toggle :model-value="config.bank_auto_update_enabled === true" :disabled="!config.bank_auto_update_enabled && (!ready || busy)" data-testid="intelligence-bank-auto" @update:model-value="config.bank_auto_update_enabled = $event" /></label>

        <details v-if="bank" data-testid="intelligence-bank-details">
          <summary class="cursor-pointer text-sm text-gray-600 dark:text-gray-300">{{ text('bankDetails') }}</summary>
          <dl class="mt-3 min-w-0 space-y-2 text-xs text-gray-900 [overflow-wrap:anywhere] dark:text-gray-100">
            <div><dt class="mr-1 inline text-gray-500 dark:text-gray-400">{{ text('bankModels') }}:</dt><dd class="inline"><span v-for="model in bank.models" :key="model" class="mb-1 mr-1 inline-block max-w-full rounded bg-gray-100 px-1.5 py-0.5 align-middle dark:bg-dark-700">{{ model }}</span><span v-if="!bank.models.length">—</span></dd></div>
            <div><dt class="mr-1 inline text-gray-500 dark:text-gray-400">{{ text('bankHash') }}:</dt><dd class="inline">{{ bank.hash || '—' }}</dd></div>
            <div><dt class="mr-1 inline text-gray-500 dark:text-gray-400">{{ text('bankSource') }}:</dt><dd class="inline">{{ bankSource }}</dd></div>
            <div><dt class="mr-1 inline text-gray-500 dark:text-gray-400">{{ text('bankChecked') }}:</dt><dd class="inline">{{ formatTime(bank.last_checked_at) }}</dd></div>
            <div v-if="adapter.bank.showMetadata && bank.metadata"><pre class="whitespace-pre-wrap">{{ JSON.stringify(bank.metadata, null, 2) }}</pre></div>
            <p>{{ text('bankAutoUpdateHint') }}</p>
          </dl>
        </details>
        <label class="flex items-center justify-between text-sm font-medium">{{ text('enabled') }}<Toggle v-model="config.enabled" :disabled="!config.enabled && (!ready || busy)" data-testid="intelligence-enabled" /></label>
      </section>
      <template v-if="config.enabled">
        <section class="card space-y-5 p-6" data-testid="intelligence-detection-parameters">
          <div class="space-y-2">
            <div class="flex items-center gap-1.5">
              <h3 class="text-sm font-medium">{{ text('detectionConfigTitle') }}</h3>
              <HelpTooltip trigger="click" interactive constrain-to-viewport width-class="w-72" trigger-class="inline-flex shrink-0">
                <template #trigger="{ expanded, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" type="button" :class="helpButtonClass" :aria-label="text('detectionConfigTitle')" aria-haspopup="dialog" :aria-expanded="expanded" :aria-controls="tooltipId" data-testid="intelligence-config-help" @click.stop="toggle"><svg aria-hidden="true" class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><path stroke-linecap="round" stroke-linejoin="round" d="M12 16v-4m0-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg></button></template>
                <div class="space-y-2 pr-4"><p>{{ text('attributionHint') }}</p><p>{{ text('autoLimitsHint') }}</p><p>{{ text(adapter.bank.samplingLabel) }}</p><p>{{ text('looseModeHint') }}</p><p>{{ text('parallelRequestsHint') }}</p></div>
              </HelpTooltip>
            </div>
          </div>
          <div class="grid gap-3 sm:grid-cols-2">
            <div v-for="item in [{ key: 'loose_mode', label: 'looseMode', hint: 'looseModeHint', testId: 'intelligence-loose-mode' }, { key: 'parallel_requests', label: 'parallelRequests', hint: 'parallelRequestsHint', testId: 'intelligence-parallel-requests' }] as const" :key="item.key" class="space-y-1">
              <div class="flex items-center justify-between gap-3 text-sm">
                <label :for="item.testId">{{ text(item.label) }}</label>
                <Toggle :id="item.testId" :model-value="config[item.key] === true" :data-testid="item.testId" :aria-describedby="`${item.testId}-hint`" @update:model-value="config[item.key] = $event" />
              </div>
              <span :id="`${item.testId}-hint`" class="sr-only">{{ text(item.hint) }}</span>
            </div>
          </div>
          <div class="grid gap-4 sm:grid-cols-3" data-testid="intelligence-sampling-config">
            <label for="intelligence-match-pass-rate" class="text-sm">{{ text('matchPassRate') }}<span class="relative mt-2 block"><input id="intelligence-match-pass-rate" v-model.number="config.match_pass_rate" type="number" min="0" max="100" step="any" class="input pr-10" data-testid="intelligence-match-pass-rate" /><span aria-hidden="true" class="pointer-events-none absolute inset-y-0 right-3 flex items-center text-gray-500">%</span></span></label>
            <label for="intelligence-mismatch-pass-rate" class="text-sm">{{ text('mismatchPassRate') }}<span class="relative mt-2 block"><input id="intelligence-mismatch-pass-rate" v-model.number="config.mismatch_pass_rate" type="number" min="0" max="100" step="any" class="input pr-10" data-testid="intelligence-mismatch-pass-rate" /><span aria-hidden="true" class="pointer-events-none absolute inset-y-0 right-3 flex items-center text-gray-500">%</span></span></label>
            <label for="intelligence-request-error-retry-count" class="text-sm">{{ text('requestErrorRetryCount') }}<span class="relative mt-2 block"><input id="intelligence-request-error-retry-count" v-model.number="config.request_error_retry_count" type="number" min="0" step="1" class="input pr-14" data-testid="intelligence-request-error-retry-count" /><span aria-hidden="true" class="pointer-events-none absolute inset-y-0 right-3 flex items-center text-gray-500">{{ text('retryCountUnit') }}</span></span></label>
          </div>
        </section>
        <section class="card space-y-5 p-6" data-testid="intelligence-execution-policy">
          <h3 class="text-sm font-medium">{{ text('executionStrategy') }}</h3>
          <label class="flex items-center justify-between gap-3 text-sm" :title="text('globalDefaultHint')">{{ text('globalDefault') }}<Toggle :model-value="config.global_default_enabled === true" data-testid="intelligence-global-default" @update:model-value="config.global_default_enabled = $event" /></label>
          <div class="grid gap-4 sm:grid-cols-2">
            <label for="intelligence-auto-max-accounts" class="text-sm">{{ text('autoMaxAccounts') }}<input id="intelligence-auto-max-accounts" v-model.number="config.auto_max_accounts" type="number" min="1" max="64" step="1" class="input mt-2" data-testid="intelligence-auto-max-accounts" /></label>
            <label for="intelligence-auto-max-tasks-per-account" class="text-sm">{{ text('autoMaxTasksPerAccount') }}<input id="intelligence-auto-max-tasks-per-account" v-model.number="config.auto_max_tasks_per_account" type="number" min="1" max="20" step="1" class="input mt-2" data-testid="intelligence-auto-max-tasks-per-account" /></label>
          </div>
          <fieldset class="space-y-2" data-testid="intelligence-trigger-mode">
            <legend class="text-sm font-medium">{{ text('triggerMode') }}</legend>
            <div class="flex flex-wrap gap-4">
              <label v-for="mode in ['interval', 'condition'] as const" :key="mode" class="flex items-center gap-2 text-sm">
                <input type="radio" name="intelligence-trigger-mode" :value="mode" :checked="(config.trigger_mode ?? 'interval') === mode" :data-testid="`intelligence-trigger-${mode}`" @change="config.trigger_mode = mode" />{{ text(`triggerModes.${mode}`) }}
              </label>
            </div>
          </fieldset>
          <section v-if="config.trigger_mode === 'condition'" class="space-y-3" data-testid="intelligence-conditions">
            <div class="flex items-center gap-1.5">
              <h3 class="text-sm font-medium">{{ text('conditions.title') }}</h3>
              <HelpTooltip :content="text('conditions.hint')" trigger="click" interactive constrain-to-viewport>
                <template #trigger="{ expanded, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" type="button" :class="helpButtonClass" :aria-label="text('conditions.title')" aria-haspopup="dialog" :aria-expanded="expanded" :aria-controls="tooltipId" data-testid="intelligence-conditions-help" @click.stop="toggle"><svg aria-hidden="true" class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><path stroke-linecap="round" stroke-linejoin="round" d="M12 16v-4m0-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg></button></template>
              </HelpTooltip>
            </div>
            <TempUnschedRulesFields :enabled="true" :model-value="conditionRows" scene="intelligence" hide-enabled-toggle @update:model-value="updateConditions" />
          </section>
          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2"><label v-if="config.trigger_mode !== 'condition' || config.linked_model_rules?.length" class="text-sm">{{ text(config.trigger_mode === 'condition' ? 'linkedInterval' : 'interval') }}<input v-model.number="config.interval_minutes" type="number" min="1" max="1440" class="input mt-2" data-testid="intelligence-interval" /></label><label class="text-sm">{{ text('historyCount') }}<input v-model.number="config.history_count" type="number" min="1" max="10" class="input mt-2" data-testid="intelligence-history-count" /></label></div>
          <div data-testid="intelligence-model-tags">
            <label for="intelligence-request-models" class="mb-2 block text-sm" :title="text('modeHint')">{{ text('model') }}</label>
            <ModelTagInput :models="config.rules.map(rule => rule.model)" input-id="intelligence-request-models" hide-hint :suggested-models="modelSuggestions" :tag-class="model => unavailableModel(model) ? intelligenceUnavailableModelClass : modeClasses[modeFor(model)]" :max-models="20" @update:models="updateModels">
              <template #actions="{ model }">
                <button type="button" :disabled="unavailableModel(model)" :data-testid="`intelligence-mode-${model}`" :aria-label="`${text('toggleModel')} ${model}: ${text(unavailableModel(model) ? 'fingerprintUnavailable' : `mode.${modeFor(model)}`)}`" class="group relative inline-flex h-5 w-5 items-center justify-center rounded focus-visible:outline focus-visible:outline-2" @click="cycleMode(model)">
                  <svg aria-hidden="true" class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 2v10M5.6 5.6a9 9 0 1 0 12.8 0" /></svg>
                  <span role="tooltip" class="pointer-events-none absolute bottom-full left-1/2 z-30 mb-1 hidden -translate-x-1/2 whitespace-nowrap rounded bg-gray-900 px-2 py-1 text-xs text-white group-hover:block group-focus-visible:block">{{ text(unavailableModel(model) ? 'fingerprintUnavailable' : `mode.${modeFor(model)}`) }}</span>
                </button>
              </template>
            </ModelTagInput>
            <p class="input-hint flex flex-wrap gap-x-4 gap-y-1">
              <span v-for="(color, mode) in modeDotClasses" :key="mode" :data-testid="`intelligence-mode-legend-${mode}`" class="inline-flex items-center gap-1.5"><span aria-hidden="true" class="h-2 w-2 rounded-full" :class="color" />{{ text(`modeLegend.${mode}`) }}</span>
            </p>
          </div>
        </section>
          <section class="card space-y-3 p-6" data-testid="intelligence-degraded-model-rules">
            <h3 class="text-sm font-medium">{{ text('degradedRules') }}</h3>
            <div v-for="(row, index) in degradedRows" :key="row.id" class="grid grid-cols-1 items-center gap-3 sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto]" data-testid="intelligence-degraded-rule-row">
              <div class="min-w-0 space-y-1">
                <label :for="`intelligence-degraded-request-${row.id}`" class="sr-only">{{ text('model') }}</label>
                <ModelTagInput :ref="input => setDegradedInput(row.id, 'request_models', input)" :models="row.rule.request_models" :tag-class="ruleModelTagClass" :input-id="`intelligence-degraded-request-${row.id}`" hide-hint :suggested-models="modelSuggestions" data-testid="intelligence-degraded-request" @update:models="updateDegradedModels(row, 'request_models', $event)" />
              </div>
              <span aria-hidden="true" :class="ruleArrowClass" data-testid="intelligence-rule-arrow"><svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><path d="M7 12h10m-4-4 4 4-4 4" stroke-linecap="round" stroke-linejoin="round" /></svg></span>
              <div class="min-w-0 space-y-1">
                <label :for="`intelligence-degraded-target-${row.id}`" class="sr-only">{{ text('degradedModels') }}</label>
                <ModelTagInput :ref="input => setDegradedInput(row.id, 'target_models', input)" :models="row.rule.target_models" :tag-class="ruleModelTagClass" :input-id="`intelligence-degraded-target-${row.id}`" hide-hint :suggested-models="bank?.models ?? []" data-testid="intelligence-degraded-target" @update:models="updateDegradedModels(row, 'target_models', $event)" />
              </div>
              <div class="flex gap-2">
                <button type="button" class="btn btn-secondary" :aria-label="text('removeRule')" :title="text('removeRule')" data-testid="intelligence-degraded-rule-remove" @click="removeDegradedRule(index)">-</button>
                <button type="button" class="btn btn-secondary" :disabled="degradedRows.length >= 20" :aria-label="text('addDegradedRule')" :title="text('addDegradedRule')" data-testid="intelligence-degraded-rule-add" @click="addDegradedRule">+</button>
              </div>
            </div>
            <button v-if="!degradedRows.length" type="button" class="btn btn-secondary" :aria-label="text('addDegradedRule')" :title="text('addDegradedRule')" data-testid="intelligence-degraded-rule-add" @click="addDegradedRule">+</button>
            <p class="input-hint">{{ text('degradedRulesHint') }}</p>
          </section>
          <section class="card space-y-3 p-6" data-testid="intelligence-linked-model-rules">
            <div class="flex flex-wrap items-center justify-between gap-3" data-testid="intelligence-linked-rules-header">
              <h3 class="text-sm font-medium">{{ text('linkedRules') }}</h3>
              <label for="intelligence-linked-oauth-only" class="flex items-center gap-3 text-sm">{{ text('linkedOAuthOnly') }}<Toggle id="intelligence-linked-oauth-only" :model-value="config.linked_model_rules_oauth_only !== false" data-testid="intelligence-linked-oauth-only" @update:model-value="config.linked_model_rules_oauth_only = $event" /></label>
            </div>
            <div v-for="(rule, index) in config.linked_model_rules" :key="rule.id" class="grid grid-cols-1 items-center gap-3 sm:grid-cols-[minmax(0,1fr)_auto]" data-testid="intelligence-linked-rule-row">
              <div class="min-w-0">
                <label :for="`intelligence-linked-request-${rule.id}`" class="sr-only">{{ text('linkedRequests') }}</label>
                <ModelTagInput :ref="input => setLinkedInput(rule.id, input)" :models="rule.request_models" :tag-class="ruleModelTagClass" :input-id="`intelligence-linked-request-${rule.id}`" hide-hint :max-models="20" :suggested-models="linkedSuggestions" :placeholder="text('linkedRequests')" data-testid="intelligence-linked-request" @update:models="updateLinkedModels(rule, $event)">
                  <template #actions="{ model }"><span v-if="model === rule.request_models[0]" class="rounded bg-white/70 px-1 text-[10px] dark:bg-dark-700" data-testid="intelligence-linked-source">{{ text('linkedSample') }}</span></template>
                </ModelTagInput>
              </div>
              <div class="flex gap-2">
                <button type="button" class="btn btn-secondary" :aria-label="text('removeRule')" :title="text('removeRule')" data-testid="intelligence-linked-rule-remove" @click="config.linked_model_rules?.splice(index, 1)">-</button>
                <button type="button" class="btn btn-secondary" :disabled="(config.linked_model_rules?.length ?? 0) >= 20" :aria-label="text('addLinkedRule')" :title="text('addLinkedRule')" data-testid="intelligence-linked-rule-add" @click="addLinkedRule">+</button>
              </div>
            </div>
            <button v-if="!config.linked_model_rules?.length" type="button" class="btn btn-secondary" :aria-label="text('addLinkedRule')" :title="text('addLinkedRule')" data-testid="intelligence-linked-rule-add" @click="addLinkedRule">+</button>
            <p class="input-hint">{{ text('linkedRulesHint') }}</p>
          </section>
      </template>
      <section class="card space-y-3 p-6" data-testid="intelligence-model-mappings">
        <h3 class="text-sm font-medium">{{ text('mappingsTitle') }}</h3>

        <div v-for="(mapping, index) in config.model_mappings" :key="index" class="grid grid-cols-1 items-center gap-3 sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto]" data-testid="intelligence-mapping-row">
          <div class="min-w-0 text-sm font-medium text-gray-700 dark:text-gray-300">
            <label :for="`intelligence-mapping-request-${index}`" class="sr-only">{{ text('mappingRequest') }}</label>
            <Select :id="`intelligence-mapping-request-${index}`" :model-value="mapping.model" @update:model-value="mapping.model = intelligenceInputModel(String($event ?? ''))" :options="requestModelOptions" searchable creatable :placeholder="text('mappingSelect')" :aria-label="text('mappingRequest')" data-testid="intelligence-mapping-request">
              <template #selected="{ option }"><span v-if="mapping.model" class="inline-flex max-w-full rounded-md px-2 py-0.5" :class="ruleModelTagClass()" data-testid="intelligence-mapping-selected">{{ option?.label ?? mapping.model }}</span><span v-else class="text-gray-400 dark:text-gray-500">{{ text('mappingSelect') }}</span></template>
            </Select>
          </div>
          <span aria-hidden="true" :class="ruleArrowClass" data-testid="intelligence-rule-arrow"><svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><path d="M7 12h10m-4-4 4 4-4 4" stroke-linecap="round" stroke-linejoin="round" /></svg></span>
          <div class="min-w-0 text-sm font-medium text-gray-700 dark:text-gray-300">
            <label :for="`intelligence-mapping-expected-${index}`" class="sr-only">{{ text('mappingExpected') }}</label>
            <Select :id="`intelligence-mapping-expected-${index}`" :model-value="mapping.expected_model_id" :options="expectedModelOptions(mapping.expected_model_id)" searchable clearable :placeholder="text('mappingSelect')" :aria-label="text('mappingExpected')" data-testid="intelligence-mapping-expected" @update:model-value="mapping.expected_model_id = String($event ?? '')">
              <template #selected="{ option }"><span v-if="mapping.expected_model_id" class="inline-flex max-w-full rounded-md px-2 py-0.5" :class="ruleModelTagClass()" data-testid="intelligence-mapping-selected">{{ option?.label ?? mapping.expected_model_id }}</span><span v-else class="text-gray-400 dark:text-gray-500">{{ text('mappingSelect') }}</span></template>
            </Select>
          </div>
          <div class="space-y-1">
            <div class="flex gap-2">
              <button type="button" class="btn btn-secondary" data-testid="intelligence-mapping-remove" :aria-label="text('mappingRemove')" :title="text('mappingRemove')" @click="config.model_mappings?.splice(index, 1)">-</button>
              <button type="button" class="btn btn-secondary" data-testid="intelligence-mapping-add" :aria-label="text('mappingAdd')" :title="text('mappingAdd')" @click="addMapping">+</button>
            </div>
          </div>
        </div>
        <button v-if="!config.model_mappings?.length" type="button" class="btn btn-secondary" data-testid="intelligence-mapping-add" :aria-label="text('mappingAdd')" :title="text('mappingAdd')" @click="addMapping">+</button>
        <div class="input-hint space-y-2"><p>{{ text('mappingsHint') }}</p><p>{{ text('sameNameHint') }}</p></div>
      </section>
      <p v-if="error" role="alert" class="text-sm text-red-600">{{ error }}</p>
    </div>
  </div>
</template>
