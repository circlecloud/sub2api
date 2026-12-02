<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { intelligenceConfidence, intelligenceCost, intelligenceDiagnostic, intelligenceResultAppearance, intelligenceSeconds, intelligenceTime, type IntelligenceResult } from '@/utils/intelligencePresentation'
import IntelligenceSampleProgress from './IntelligenceSampleProgress.vue'
import { findIntelligenceEngine } from '@/utils/intelligenceEngine'
const props = withDefaults(defineProps<{ result: IntelligenceResult; compact?: boolean; heading?: string; showSamples?: boolean; endingReason?: string; contextModel?: string }>(), { showSamples: true })
const emit = defineEmits<{ 'help-visibility-change': [id: string, visible: boolean] }>()
const { t, te, locale } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const detail = (row: { label: string; value?: string; valueKey?: string; params?: Record<string, string | number> }) => row.params ? t(`admin.accounts.intelligence.${row.label}`, row.params) : row.valueKey ? text(row.valueKey) : row.value
const view = computed(() => findIntelligenceEngine(props.result.engine)?.view(props.result, locale.value))
const appearance = computed(() => intelligenceResultAppearance(props.result))
const count = (value?: number) => typeof value === 'number' && Number.isFinite(value) && value >= 0 ? String(value) : '—'
const diagnostic = (reason?: string) => intelligenceDiagnostic(reason, text, key => te(`admin.accounts.intelligence.${key}`))
const duration = computed(() => props.result.duration_ms != null ? intelligenceSeconds(props.result.duration_ms, locale.value) : '—')
const expanded = ref(false)
const resetKey = ref(0)
const helpPrefix = useId()
const openHelp = new Set<string>()
function helpVisibility(id: string, visible: boolean) {
  if (visible) openHelp.add(id)
  else openHelp.delete(id)
  emit('help-visibility-change', `${helpPrefix}-${id}`, visible)
}
function clearHelp() {
  for (const id of openHelp) emit('help-visibility-change', `${helpPrefix}-${id}`, false)
  openHelp.clear()
}
const resultIdentity = computed(() => JSON.stringify([props.result.engine, props.result.round_id, props.result.checked_at, props.result.request_model, props.result.upstream_model]))
watch(resultIdentity, () => { expanded.value = false; clearHelp(); resetKey.value++ })
onBeforeUnmount(clearHelp)
const candidates = computed(() => {
  if (!view.value) return []
  if (expanded.value) return view.value.candidates
  const top = view.value.candidates.slice(0, 3)
  const expected = view.value.candidates.find(candidate => candidate.model === props.result.expected_model_id)
  return expected && !top.includes(expected) ? [...top, expected] : top
})
const probability = (value?: number | null) => intelligenceConfidence(props.result, value, locale.value)
const modelRows = computed(() => {
  const value = props.result
  const rows: Array<{ labels: string[]; value: string }> = []
  const add = (label: string, model?: string) => {
    if (!model) return
    const row = rows.find(row => row.value === model)
    if (row) row.labels.push(label)
    else rows.push({ labels: [label], value: model })
  }
  if (value.request_model !== props.contextModel) add('requestModel', value.request_model)
  if (value.expected_model_id !== value.request_model) add('expectedModel', value.expected_model_id)
  if (value.upstream_model !== value.request_model) add('upstreamModel', value.upstream_model)
  if (view.value?.showPrediction && value.prediction !== value.request_model) add('prediction', value.prediction)
  return rows
})
const showResponse = computed(() => props.result.response_model && ![props.result.request_model, ...modelRows.value.map(row => row.value)].includes(props.result.response_model))
</script>
<template>
  <div v-if="view" :key="resetKey" class="intelligence-result min-w-0 space-y-3" :data-testid="view.testIds.result">
    <section class="space-y-3" :class="!compact && 'rounded-xl border border-gray-200 p-4 dark:border-dark-600'" data-testid="intelligence-comparison">
      <h3 v-if="heading" class="text-xs font-semibold text-gray-500 dark:text-gray-400">{{ text(heading) }}</h3>
      <div class="flex flex-wrap items-center justify-between gap-3">
        <span class="rounded-md px-2 py-1 font-semibold" :class="appearance.color" :data-testid="view.testIds.conclusion">{{ text(view.label) }}</span>
        <div v-if="view.confidence !== undefined" class="flex min-w-0 items-center gap-1" data-testid="lm-detector-confidence">
          <div class="text-right"><span class="block text-xs text-gray-500 dark:text-gray-400">{{ text(view.probabilityLabel) }}</span><strong class="text-xl tabular-nums">{{ view.confidence }}</strong></div>
          <HelpTooltip :content="text(view.probabilityHint)" trigger="both" interactive constrain-to-viewport @visibility-change="helpVisibility('probability', $event)">
            <template #trigger="{ expanded: visible, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" type="button" class="inline-flex min-h-6 min-w-6 items-center justify-center rounded text-gray-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500" :aria-label="text(view.probabilityHint)" aria-haspopup="dialog" :aria-controls="tooltipId" :aria-expanded="visible" :aria-describedby="visible ? tooltipId : undefined" data-testid="intelligence-confidence-info" @click.stop="toggle"><svg class="h-4 w-4" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg></button></template>
          </HelpTooltip>
        </div>
      </div>
      <div v-if="modelRows.length || showResponse" class="space-y-1.5 text-xs">
        <p v-for="row in modelRows" :key="row.value" class="break-all">{{ row.labels.map(text).join(' / ') }}: <span class="font-medium">{{ row.value }}</span></p>
        <div v-if="showResponse" class="break-all" data-testid="intelligence-response-model">{{ text('responseModel') }}: {{ result.response_model }}
          <HelpTooltip :content="text('responseModelHint')" trigger="both" interactive constrain-to-viewport @visibility-change="helpVisibility('response', $event)">
            <template #trigger="{ expanded: visible, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" type="button" class="inline-flex min-h-6 min-w-6 items-center justify-center rounded text-gray-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500" :aria-label="text('responseModelHint')" aria-haspopup="dialog" :aria-controls="tooltipId" :aria-expanded="visible" :aria-describedby="visible ? tooltipId : undefined" data-testid="intelligence-response-info" @click.stop="toggle"><svg class="h-4 w-4" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg></button></template>
          </HelpTooltip>
        </div>
      </div>
      <dl class="grid grid-cols-3 gap-3 text-xs" data-testid="intelligence-metrics">
        <div class="min-w-0" data-testid="intelligence-metric-samples"><dt class="text-gray-500 dark:text-gray-400">{{ text('tooltipSamples') }}</dt><dd class="mt-1 font-semibold tabular-nums">{{ count(view.samples) }}</dd></div>
        <div class="min-w-0" data-testid="intelligence-metric-durationSeconds"><dt class="text-gray-500 dark:text-gray-400">{{ text('tooltipDuration') }}</dt><dd class="mt-1 font-semibold tabular-nums">{{ duration }}<span v-if="duration !== '—'" class="ml-1 font-normal">s</span></dd></div>
        <div class="min-w-0" :data-testid="view.testIds.cost"><dt class="text-gray-500 dark:text-gray-400">{{ text('rawCost') }}</dt><dd class="mt-1 break-all font-semibold tabular-nums">${{ intelligenceCost(result.total_cost) }}</dd></div>
      </dl>
      <p class="text-xs text-gray-500 dark:text-gray-400" data-testid="intelligence-result-time">{{ text('checkedAt') }} · {{ intelligenceTime(result.checked_at, locale) }}</p>
      <p data-testid="intelligence-execution-status" class="text-xs text-gray-500 dark:text-gray-400">{{ text('executionStatus') }}: {{ text(`lmDetector.${['completed', 'failed', 'cancelled'].includes(result.execution?.status) ? result.execution.status : 'unknown'}`) }}</p>
      <p v-if="endingReason || view.reason" class="text-xs text-amber-700 dark:text-amber-400" data-testid="intelligence-ending-reason">{{ text('endingReason') }}: {{ diagnostic(endingReason || view.reason) }}</p>
      <p v-if="endingReason && view.reason && endingReason !== view.reason" class="text-xs text-amber-700 dark:text-amber-400" data-testid="intelligence-native-reason">{{ text('reason') }}: {{ diagnostic(view.reason) }}</p>
    </section>
    <template v-if="!compact">
      <details v-if="view.candidates.length" class="group min-w-0 rounded-xl border border-gray-200 p-3 dark:border-dark-600" data-testid="intelligence-candidates">
        <summary class="flex cursor-pointer items-center justify-between gap-2 font-medium">{{ text('candidateRanking') }}<svg class="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" viewBox="0 0 20 20" fill="currentColor"><path d="m7 4 6 6-6 6" /></svg></summary>
        <div class="mt-3 space-y-3">
          <table v-if="view.candidates.length" class="w-full table-fixed text-left text-xs" :data-testid="view.testIds.candidates"><thead><tr><th class="py-2">{{ text('candidateModel') }}</th><th class="w-28 text-right">{{ text(view.probabilityLabel) }}</th></tr></thead><tbody><tr v-for="candidate in candidates" :key="`${candidate.model}:${candidate.rank}`" class="border-t border-gray-200 dark:border-dark-600" data-testid="intelligence-candidate-row"><td class="break-all py-2 pr-2">{{ candidate.name }} <span v-if="candidate.model === result.prediction" class="text-primary-600">{{ text('predictedTag') }}</span> <span v-if="candidate.model === result.expected_model_id" class="text-gray-500">{{ text('expectedTag') }}</span></td><td class="text-right tabular-nums">{{ probability(candidate.probability) }}</td></tr></tbody></table>
          <button v-if="view.candidates.length > candidates.length || expanded" type="button" class="text-xs font-medium text-primary-600 focus-visible:outline" :aria-expanded="expanded" data-testid="intelligence-expand-candidates" @click="expanded = !expanded">{{ expanded ? text('collapseCandidates') : t('admin.accounts.intelligence.expandCandidates', { count: view.candidates.length }) }}</button>
        </div>
      </details>
      <details v-if="view.samplesDetail?.length && showSamples" class="group"><summary class="flex cursor-pointer items-center justify-between gap-2 text-xs font-medium">{{ text('currentSamples') }}<svg class="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" viewBox="0 0 20 20" fill="currentColor"><path d="m7 4 6 6-6 6" /></svg></summary><IntelligenceSampleProgress class="mt-2" :samples="view.samplesDetail" /></details>
      <details class="group text-xs" :data-testid="view.testIds.technical">
        <summary class="flex cursor-pointer items-center justify-between gap-2 font-medium">{{ text('technicalInfo') }}<svg class="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" viewBox="0 0 20 20" fill="currentColor"><path d="m7 4 6 6-6 6" /></svg></summary>
        <dl class="mt-2 space-y-1 break-all select-text">
          <div v-if="result.round_id"><dt class="inline">{{ text('roundId') }}: </dt><dd class="inline">{{ result.round_id }}</dd></div>
          <div data-testid="intelligence-metric-tokens"><dt class="inline">{{ text('tokensInOut') }}: </dt><dd class="inline"><span data-testid="intelligence-metric-inputTokens">{{ count(result.usage?.input_tokens) }}</span> / <span data-testid="intelligence-metric-outputTokens">{{ count(result.usage?.output_tokens) }}</span></dd></div>
          <div v-for="row in view.technical" :key="row.label"><dt class="inline">{{ te(`admin.accounts.intelligence.${row.label}`) ? text(row.label) : row.label }}: </dt><dd class="inline">{{ detail(row) }}</dd></div>
        </dl>
        <slot name="technical" />
      </details>
    </template>
  </div>
</template>
<style scoped>
.intelligence-result :deep(summary) { list-style: none; }
.intelligence-result :deep(summary::-webkit-details-marker) { display: none; }
</style>
