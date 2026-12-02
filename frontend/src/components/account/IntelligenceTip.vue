<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import IntelligenceProgressSummary from './IntelligenceProgressSummary.vue'
import { sameIntelligenceTipTarget, type createIntelligenceTip } from '@/composables/useIntelligenceTip'
import type { IntelligenceTaskSnapshot } from '@/types'
import { getConstrainedTooltipPosition } from '@/utils/floatingTooltip'
import { intelligenceCurrentModels, intelligenceLinkedSources, intelligenceSnapshotForRequest, intelligenceRuntimeModels, isVisibleIntelligenceModel } from '@/utils/intelligenceHistory'
import { intelligenceDiagnostic, intelligenceTaskResult, intelligenceTaskReason, intelligenceTaskSourceLabel, intelligenceTaskStatusLabel, intelligenceResultView, intelligenceResultAppearance, intelligenceTooltipRows, intelligenceModelSummary } from '@/utils/intelligencePresentation'
import { beginIntelligenceRun, intelligenceRun, intelligenceRunForLinkedSource, isIntelligenceTaskDiscarded, useIntelligenceProjection } from '@/utils/intelligenceRuntime'
import { intelligenceManualEligibility, intelligenceManualReason, launchIntelligence, requestIntelligenceCancellation } from '@/utils/intelligenceActions'
const props = defineProps<{ tip: ReturnType<typeof createIntelligenceTip> }>()
const { t, te, locale } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const target = computed(() => props.tip.target.value)
const status = computed(() => target.value?.status())
const runtimeModels = computed(() => intelligenceRuntimeModels(status.value))
const allModels = computed(() => runtimeModels.value.filter(model => isVisibleIntelligenceModel(model) && (model.request_model || model.model) === target.value?.request))
const models = computed(() => intelligenceCurrentModels(allModels.value))
const model = computed(() => (target.value?.source === 'running' ? allModels.value : models.value).find(model => !target.value?.upstreamModel || model.model === target.value.upstreamModel) || models.value[0])
const linkedSources = computed(() => intelligenceLinkedSources(model.value))
const linkedSource = computed(() => linkedSources.value.find(source => source.is_member))
const sourceModel = computed(() => linkedSource.value ? runtimeModels.value.find(item => (item.request_model || item.model) === linkedSource.value!.request_model && item.model === linkedSource.value!.upstream_model && !item.require_compact) : model.value)
const modelSummary = computed(() => intelligenceModelSummary(status.value, target.value?.request || '', locale.value))
const sharedSource = computed(() => modelSummary.value.sharedSource)
const period = computed(() => {
  const value = linkedSource.value?.period
  return value && !isIntelligenceTaskDiscarded(target.value?.accountId ?? 0, value.task_id, status.value?.engine) ? value : undefined
})
const projected = useIntelligenceProjection(() => [...new Set([model.value, sharedSource.value?.model].filter((item): item is NonNullable<typeof item> => !!item))], undefined, () => target.value?.accountId)
const selectedTaskId = computed(() => target.value?.source === 'running' ? target.value.taskId || target.value.run?.taskId : undefined)
const taskProjection = computed(() => target.value?.source === 'running' ? projected.value.find(item => !!selectedTaskId.value && item.task_id === selectedTaskId.value) : projected.value[0])
const local = computed(() => {
  const selected = target.value
  const own = intelligenceRun(selected?.accountId, model.value)
  const run = own?.requestModel === selected?.request ? own : projected.value.includes(model.value!) ? undefined : intelligenceRunForLinkedSource(selected?.accountId, sharedSource.value?.source)
  return selected?.source !== 'running' || (selected.run ? run === selected.run : !!selectedTaskId.value && run?.taskId === selectedTaskId.value) ? run : undefined
})
const observedRequest = computed(() => snapshot.value?.request_model || (selectedTaskId.value ? target.value?.run?.requestModel : undefined) || (local.value?.taskId ? local.value.requestModel : taskProjection.value?.task_request_model || taskProjection.value?.request_model) || target.value?.request)
const observedUpstream = computed(() => snapshot.value?.upstream_model || (selectedTaskId.value ? target.value?.run?.upstreamModel : undefined) || (local.value?.taskId ? local.value.upstreamModel : taskProjection.value?.task_upstream_model || taskProjection.value?.model) || target.value?.upstreamModel || model.value?.model)
const initialSnapshot = shallowRef<IntelligenceTaskSnapshot>()
const snapshot = shallowRef<IntelligenceTaskSnapshot>()
const observationEnded = ref(false)
const admissionGroupId = ref<string>()
const admittedSnapshot = computed(() => {
  const value = initialSnapshot.value
  const selected = target.value
  if (!value || !selected || value.account_id !== selected.accountId || !intelligenceSnapshotForRequest(value, selected.request)) return undefined
  if (value.request_model !== selected.request && value.linked_group_id !== admissionGroupId.value) return undefined
  return value
})
const cancellableTaskId = computed(() => taskEnded.value ? undefined : target.value?.source === 'running' ? selectedTaskId.value : snapshot.value?.status === 'running' ? snapshot.value.task_id : local.value?.taskId || taskProjection.value?.task_id)
const activeTaskId = computed(() => target.value?.source === 'running' ? selectedTaskId.value : admittedSnapshot.value?.task_id || local.value?.taskId || taskProjection.value?.task_id)
watch(selectedTaskId, taskId => {
  if (taskId && target.value?.source === 'running' && !target.value.taskId) props.tip.bindRunningTask(taskId)
}, { flush: 'sync' })
watch(activeTaskId, id => {
  if (!id || !snapshot.value || id === snapshot.value.task_id) return
  initialSnapshot.value = undefined
  snapshot.value = undefined
}, { flush: 'sync' })
const taskConclusion = computed(() => period.value?.task_id === snapshot.value?.task_id && period.value?.config_valid === false ? undefined : intelligenceTaskResult(snapshot.value))
const taskEnded = computed(() => observationEnded.value || !!snapshot.value && snapshot.value.status !== 'running')
const taskDiscarded = computed(() => snapshot.value?.discarded === true || snapshot.value?.result?.discarded === true)
const admittedTerminal = computed(() => !!admittedSnapshot.value?.linked_group_id && taskEnded.value && !taskDiscarded.value)
const endingReason = computed(() => snapshot.value && taskEnded.value ? intelligenceTaskReason(snapshot.value) : undefined)
watch(taskEnded, ended => {
  if (!ended || !target.value || selectedHistory.value) return
  if (props.tip.finishRunning()) return
  if (target.value.source !== 'running' && !snapshot.value?.discarded) return
  const request = target.value.request
  const sourceAnchor = [...(target.value.trigger.closest('[data-testid="intelligence-linked-group"]')?.querySelectorAll<HTMLElement>('[data-testid="intelligence-model-name"]') || [])].find(button => button.textContent?.trim() === request)
  const anchor = sourceAnchor || target.value.trigger.closest('[data-testid="intelligence-model-tag"]')?.querySelector<HTMLElement>('[data-testid="intelligence-model-name"]')
  if (anchor) props.tip.reanchor(anchor)
}, { flush: 'sync' })
const submitting = ref(false)
const cancelling = ref(false)
const failure = ref('')
let launchController: AbortController | undefined
let launchGeneration = 0
const running = computed(() => target.value?.source === 'running' ? !taskEnded.value && (!!selectedTaskId.value || !!local.value) : !!local.value || projected.value.length > 0 || snapshot.value?.status === 'running')
const unsupported = computed(() => !status.value?.applicable || !model.value || (!linkedSource.value && ['unsupported_model', 'unsupported_account', 'compact_unsupported'].includes(model.value.paused_reason || '')))
const eligibility = computed(() => intelligenceManualEligibility(status.value, model.value, linkedSource.value, sourceModel.value))
const diagnostic = (reason?: string) => intelligenceDiagnostic(reason, text, key => te(`admin.accounts.intelligence.${key}`))
const result = computed(() => target.value?.source === 'history' ? target.value.round : undefined)
const selectedHistory = computed(() => !!target.value?.round)
const detailsUnavailable = computed(() => !selectedHistory.value && (target.value?.source === 'running'
  ? !snapshot.value || observationEnded.value || snapshot.value.status === 'running' && snapshot.value.snapshot_expired === true || snapshot.value.discarded === true || snapshot.value.result?.discarded === true
  : !!local.value?.pending && !activeTaskId.value))
const waitingReason = computed(() => models.value.map(model => intelligenceManualReason(model.paused_reason)).find(Boolean))
const waitingState = computed(() => ['unsupported_model', 'unsupported_account', 'compact_unsupported'].includes(waitingReason.value || '') ? 'unsupported' : waitingReason.value && waitingReason.value !== 'no_history' ? 'paused' : 'lmDetector.pending')
const historyView = computed(() => modelSummary.value.historyView)
const history = computed(() => historyView.value.entries)
const historyCounts = computed(() => modelSummary.value.historyCounts)
const currentModels = computed(() => modelSummary.value.models)
const currentRows = computed(() => modelSummary.value.rows.map(item => ({
  ...item,
  reason: intelligenceManualReason(item.reason),
  compare: item.view?.conclusion === 'mismatch' || !!(item.source && item.view?.showPrediction && item.displayResult?.prediction),
})))
const splitCurrent = computed(() => currentRows.value.length > 1)
const emptySummary = computed(() => !displayedResult.value && !selectedHistory.value && !running.value && !taskEnded.value && !history.value.length && !currentModels.value.some(item => item.displayResult || item.blocked) && target.value?.source !== 'model')
const emptyState = computed(() => unsupported.value ? 'unsupported' : eligibility.value ? 'paused'
  : !historyView.value.available || status.value?.runtime_available === false || models.value.some(item => item.latest_available === false || item.latest_attempt_available === false) || linkedSources.value.some(source => source.latest_available === false || source.latest_attempt_available === false) ? 'unknown' : 'lmDetector.pending')
const neutralBlock = 'bg-gray-200 text-gray-600 dark:bg-gray-700 dark:text-gray-400'
const match = 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
const yellow = 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400'
const taskState = computed(() => observationEnded.value ? 'progressEnded' : taskConclusion.value ? intelligenceResultView(taskConclusion.value).label
  : snapshot.value?.status === 'failed' ? 'progressFailed'
  : snapshot.value?.status === 'cancelled' ? 'progressCancelled'
  : snapshot.value?.status === 'completed' && snapshot.value.engine === 'lm-detector' ? 'lmDetector.unknown' : 'noValidResult')
const taskColor = computed(() => taskConclusion.value ? intelligenceResultAppearance(taskConclusion.value).color : yellow)
const displayedResult = computed(() => result.value || ((target.value?.source !== 'model' || admittedTerminal.value) && taskEnded.value && !selectedHistory.value ? taskConclusion.value : undefined))
const displayedView = computed(() => displayedResult.value ? intelligenceResultView(displayedResult.value, locale.value) : undefined)
const displayedComparison = computed(() => !!displayedView.value && ['match', 'mismatch'].includes(displayedView.value.conclusion))
const displayedConfidence = computed(() => displayedView.value?.confidence === '—' ? undefined : displayedView.value?.confidence)
const roundEndingReason = computed(() => {
  const view = displayedView.value
  if (!view || displayedComparison.value) return undefined
  if (view.reason) return diagnostic(view.reason)
  return view.failed || view.conclusion === 'unknown' ? text(view.label) : undefined
})
const rows = computed(() => {
  const value = displayedResult.value
  const selectedRequest = target.value?.request
  if (!value || !selectedRequest) return []
  const request = value.request_model || selectedRequest
  const rows = intelligenceTooltipRows(value, request, locale.value)
  const view = intelligenceResultView(value)
  if (view.showPrediction && value.prediction && !rows.some(row => row.key === 'prediction')) rows.splice(1, 0, { key: 'prediction', value: value.prediction })
  const state = view.conclusion
  const color = state === 'prediction_only' || state === 'unknown' ? neutralBlock : intelligenceResultAppearance(value).color
  const linkedPrediction = request !== selectedRequest && view.showPrediction && value.prediction
  const compact = !['prediction_only', 'mismatch'].includes(state) && !linkedPrediction
  const detected = value.prediction || '—'
  return rows.filter(row => ['models', 'prediction', 'tooltipDuration', 'tooltipSamples', 'tooltipUsage', 'tooltipCheckedAt'].includes(row.key)).map(row => ({ ...row, mapping: row.key === 'models' ? { expected: selectedRequest, detected, compact, expectedClass: compact ? color : match, detectedClass: color } : undefined }))
})
const metrics = computed(() => rows.value.filter(row => !row.mapping))
const title = computed(() => rows.value.find(row => row.mapping)?.mapping)
const confidenceDescription = computed(() => displayedView.value ? `${text(displayedView.value.probabilityLabel)} ${displayedView.value.confidence} · ${text(displayedView.value.probabilityHint)}` : '')
watch(target, (selected, previous) => {
  if (sameIntelligenceTipTarget(selected, previous)) return
  ++launchGeneration
  launchController?.abort()
  launchController = undefined
  initialSnapshot.value = undefined; snapshot.value = undefined; observationEnded.value = false
  admissionGroupId.value = undefined
  submitting.value = false; cancelling.value = false; failure.value = ''
}, { flush: 'sync' })
async function start() {
  const selected = target.value
  const primary = model.value
  if (!selected?.accountId || !primary || submitting.value || running.value || eligibility.value) return
  const linkedGroupId = linkedSource.value?.group_id
  // Waiting/history buttons can disappear as soon as ownership is created.
  // Keep the same owner and hover/pinned state, anchored to its stable model name.
  const anchor = selected.trigger.closest('[data-testid="intelligence-model-tag"]')?.querySelector<HTMLElement>('[data-testid="intelligence-model-name"]')
  const slot = beginIntelligenceRun(selected.accountId, primary, undefined, sharedSource.value?.source)
  if (!slot) return
  const run = intelligenceRun(selected.accountId, primary)
  props.tip.selectRunning(anchor || selected.trigger, run)
  submitting.value = true
  initialSnapshot.value = undefined
  snapshot.value = undefined
  admissionGroupId.value = linkedGroupId
  failure.value = ''
  const controller = new AbortController()
  launchController = controller
  const generation = ++launchGeneration
  const current = () => generation === launchGeneration && target.value?.accountId === selected.accountId && target.value?.request === selected.request && target.value?.source === 'running' && target.value.run === run
  let admitted = false
  const reject = (reason: string) => {
    if (['busy', 'already_running'].includes(reason)) slot.busy()
    else slot.finish()
    if (current()) {
      props.tip.restoreTarget(selected, selected.trigger.isConnected ? selected.trigger : anchor || selected.trigger)
      failure.value = reason
      selected.refresh(selected.accountId!)
    }
  }
  try {
    await launchIntelligence(selected.accountId, selected.request, controller, event => {
      if (event.event === 'done' && event.data.discarded) {
        slot.finish()
        if (current()) { failure.value = ''; initialSnapshot.value = undefined; snapshot.value = undefined; selected.refresh(selected.accountId!) }
      } else if (event.event === 'done') reject(event.data.reason || 'request_failed')
    }, value => {
      admitted = true
      slot.bind(value.task_id, value.request_model, value.upstream_model, value.linked_group_id || null)
      if (current()) {
        props.tip.bindRunningTask(value.task_id)
        initialSnapshot.value = value; snapshot.value = value
      }
    }, value => value.account_id === selected.accountId && intelligenceSnapshotForRequest(value, selected.request) && (value.request_model === selected.request || value.linked_group_id === linkedGroupId) && !!value.task_id && value.version > 0, { slot, upstreamModel: primary.model, engine: status.value?.engine })
  } catch (error) {
    if (!controller.signal.aborted) {
      const reason = error instanceof Error ? error.message : ''
      if (['busy', 'already_running', 'concurrency_full', 'execution_unavailable', 'forbidden', 'unauthorized', 'not_found', 'invalid_request', 'invalid_account_id', 'service_unavailable'].includes(reason)) reject(reason)
      else {
        // The POST may have succeeded. Discover the task through the existing observer.
        if (slot.current()) slot.busy()
        if (current()) failure.value = 'observationUnavailable'
        if (current()) selected.refresh(selected.accountId)
      }
    }
  } finally {
    if (launchController === controller) launchController = undefined
    if (current()) submitting.value = false
    if (!admitted && current()) selected.refresh(selected.accountId)
  }
}
function receiveSnapshot(value?: IntelligenceTaskSnapshot) {
  const selected = target.value
  if (selected?.source === 'running') {
    if (!value) { observationEnded.value = true; return }
    if (value.account_id !== selected.accountId || !intelligenceSnapshotForRequest(value, selected.request) || selectedTaskId.value && value.task_id !== selectedTaskId.value) return
    if (!selectedTaskId.value) props.tip.bindRunningTask(value.task_id)
  }
  observationEnded.value = false
  snapshot.value = value
}
async function cancel() {
  const selected = target.value
  const id = cancellableTaskId.value
  if (!selected?.accountId || !id || cancelling.value) return
  cancelling.value = true
  await requestIntelligenceCancellation(selected.accountId, id, () => {}, () => {
    if (sameIntelligenceTipTarget(target.value, selected)) failure.value = 'cancelUnavailable'
  })
  if (sameIntelligenceTipTarget(target.value, selected)) cancelling.value = false
}
function details() {
  if (detailsUnavailable.value) return
  const selected = target.value
  const round = selected?.source === 'history' ? selected.round : undefined
  const terminal = !round && (selected?.source === 'running' || taskEnded.value) && snapshot.value?.discarded !== true && snapshot.value?.result?.discarded !== true ? snapshot.value : undefined
  const upstream = round ? round.upstream_model : snapshot.value?.upstream_model || selected?.upstreamModel
  props.tip.close()
  selected?.details(round, upstream, undefined, terminal)
}
const panel = ref<HTMLElement>()
const style = ref<Record<string, string>>({})
function position() {
  if (!target.value || !panel.value) return
  if (!target.value.trigger.isConnected) { props.tip.close(); return }
  const height = panel.value.scrollHeight + panel.value.offsetHeight - panel.value.clientHeight
  const value = getConstrainedTooltipPosition(target.value.trigger.getBoundingClientRect(), { width: panel.value.offsetWidth, height })
  const next = { top: `${value.y}px`, left: `${value.x}px`, maxHeight: `${value.maxHeight}px` }
  if (Object.entries(next).some(([key, value]) => style.value[key] !== value)) style.value = next
}
let positionFrame: number | undefined
let disposed = false
function schedulePosition() {
  if (disposed || !target.value || positionFrame !== undefined) return
  positionFrame = window.requestAnimationFrame(() => { positionFrame = undefined; position() })
}
function cancelPosition() {
  if (positionFrame !== undefined) window.cancelAnimationFrame(positionFrame)
  positionFrame = undefined
}
watch(target, () => {
  if (!target.value) cancelPosition()
  else void nextTick(schedulePosition)
})
// Each trigger explicitly owns its teleported diagnostic through aria-controls.
// Only descendants of this task panel participate, never another row's tooltip.
function samplePopovers() {
  const triggers = panel.value?.querySelectorAll<HTMLButtonElement>('button:is([data-intelligence-sample-popover], [data-intelligence-result-popover])[aria-expanded="true"][aria-controls]') || []
  return [...triggers].map(trigger => ({ trigger, panel: document.getElementById(trigger.getAttribute('aria-controls')!) }))
}
function withinSamplePopover(node: EventTarget | null) {
  return node instanceof Node && samplePopovers().some(popover => popover.panel?.contains(node))
}
function withinTip(node: EventTarget | null) {
  return node instanceof Node && (panel.value?.contains(node) || target.value?.trigger.contains(node) || withinSamplePopover(node))
}
function leavePanel(event: MouseEvent | FocusEvent) {
  const focusedSample = samplePopovers().some(popover => popover.trigger === document.activeElement || popover.panel?.contains(document.activeElement))
  if (withinTip(event.relatedTarget) || focusedSample) props.tip.keep()
  else props.tip.leave()
}
function sampleEnter(event: MouseEvent) { if (withinSamplePopover(event.target)) props.tip.keep() }
function sampleLeave(event: MouseEvent) { if (withinSamplePopover(event.target)) leavePanel(event) }
function outside(event: MouseEvent) {
  if (event.target instanceof Node && !withinTip(event.target)) props.tip.close()
}
function keyboard(event: KeyboardEvent) {
  if (!target.value) return
  if (event.key === 'Escape' && samplePopovers().length) { props.tip.keep(); return }
  if (event.key === 'Escape') { const trigger = target.value.trigger; props.tip.close(); trigger.focus(); props.tip.close() }
  if (event.key === 'Tab' && !event.shiftKey && event.target === target.value.trigger) {
    const button = panel.value?.querySelector<HTMLButtonElement>('button:not(:disabled)')
    if (button) { event.preventDefault(); button.focus() }
  }
}
let observer: ResizeObserver | undefined
let removal: MutationObserver | undefined
onMounted(() => {
  if (typeof ResizeObserver !== 'undefined') { observer = new ResizeObserver(schedulePosition); if (panel.value) observer.observe(panel.value) }
  removal = new MutationObserver(() => { if (target.value && !target.value.trigger.isConnected) props.tip.close() })
  removal.observe(document.body, { childList: true, subtree: true })
  document.addEventListener('click', outside, true); document.addEventListener('keydown', keyboard)
  document.addEventListener('mouseover', sampleEnter, true); document.addEventListener('mouseout', sampleLeave, true)
  window.addEventListener('resize', schedulePosition); window.addEventListener('scroll', schedulePosition, true)
})
onBeforeUnmount(() => {
  disposed = true
  ++launchGeneration
  launchController?.abort()
  props.tip.close(); cancelPosition(); observer?.disconnect(); removal?.disconnect()
  document.removeEventListener('click', outside, true); document.removeEventListener('keydown', keyboard)
  document.removeEventListener('mouseover', sampleEnter, true); document.removeEventListener('mouseout', sampleLeave, true)
  window.removeEventListener('resize', schedulePosition); window.removeEventListener('scroll', schedulePosition, true)
})
</script>
<template>
  <Teleport to="body">
    <div v-show="target" ref="panel" :id="tip.id" role="dialog" :aria-label="target?.request" class="intelligence-tip fixed z-[99999] w-max min-w-[min(320px,calc(100vw-24px))] max-w-[calc(100vw-24px)] -translate-x-1/2 overflow-auto rounded-lg border border-gray-200 bg-white p-[14px] text-xs leading-5 text-gray-700 shadow-xl ring-1 ring-black/5 dark:border-dark-700 dark:bg-dark-800 dark:text-gray-200 dark:ring-white/10" :style="style" data-testid="intelligence-tip" @mouseenter="tip.keep" @mouseleave="leavePanel" @focusin="tip.keep" @focusout="leavePanel">
      <template v-if="target">
        <div class="intelligence-tip-content space-y-[6px]" data-testid="intelligence-tooltip-summary">
          <template v-if="title && displayedResult">
            <p :class="title.compact ? ['intelligence-model flex items-center justify-center gap-2 rounded px-2 py-[5px]', title.expectedClass] : 'intelligence-model intelligence-route grid'" class="font-semibold" data-field="models"><span class="whitespace-nowrap" :class="!title.compact && ['rounded-l px-2 py-[5px]', title.expectedClass]" data-model-name :title="title.expected" :aria-label="title.expected">{{ title.expected }}</span><span v-if="!title.compact" class="intelligence-model-arrow bg-gray-100 text-gray-500 dark:bg-gray-800 dark:text-gray-400" role="img" :aria-label="text('predictionDirection')"><svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M5.5 3.5L10 8L5.5 12.5" /></svg></span><span v-if="!title.compact" class="whitespace-nowrap" :class="['rounded-r px-2 py-[5px]', title.detectedClass]" :data-model-name="title.compact ? undefined : ''" :title="title.detected" :aria-label="title.detected">{{ title.detected }}</span></p>
            <div class="relative" :class="{ 'sm:pr-24': displayedComparison || displayedConfidence }" data-testid="intelligence-round-data">
              <div class="grid gap-[6px]">
                <p v-for="row in metrics" :key="row.key" class="sm:whitespace-nowrap" :data-field="row.key">{{ text(row.key) }}: <strong class="font-semibold">{{ row.value }}</strong></p>
              </div>
              <span v-if="displayedComparison" class="intelligence-state absolute right-0 top-0" :class="intelligenceResultAppearance(displayedResult).color" data-testid="intelligence-round-verdict">{{ text(displayedView!.label) }}</span>
              <span v-if="displayedConfidence" :key="displayedResult.round_id || displayedResult.checked_at" class="intelligence-confidence absolute bottom-0 right-0 rounded-[7px] bg-cyan-100 px-2 py-1 text-center text-sm font-semibold tabular-nums text-cyan-700 dark:bg-cyan-500/15 dark:text-cyan-300" :aria-label="confidenceDescription" :title="confidenceDescription" data-testid="intelligence-tooltip-confidence">{{ displayedConfidence }}</span>
            </div>
            <p v-if="roundEndingReason" class="intelligence-diagnostic" data-field="endingReason">{{ text('endingReason') }}: <strong class="font-semibold">{{ roundEndingReason }}</strong></p>
          </template>
          <p v-if="!taskDiscarded && !displayedResult && (emptySummary || admittedTerminal || target.source === 'running' || target.source === 'waiting')" class="intelligence-model flex items-center justify-center gap-2 rounded px-2 py-[5px] text-center font-semibold" :class="taskEnded ? taskColor : running ? yellow : neutralBlock" data-field="models" :data-testid="emptySummary ? 'intelligence-empty-summary' : undefined"><span class="flex-initial whitespace-nowrap" data-model-name :title="snapshot?.request_model || target.request" :aria-label="snapshot?.request_model || target.request">{{ snapshot?.request_model || target.request }}</span><span class="min-w-0 shrink-0 whitespace-nowrap">{{ text(taskEnded ? taskState : running ? 'detecting' : emptySummary ? emptyState : waitingState) }}</span></p>
          <p v-if="!emptySummary && !displayedResult && target.source === 'waiting' && !running && !taskEnded && waitingReason" class="intelligence-diagnostic" data-testid="intelligence-model-reason">{{ text('reason') }}: {{ diagnostic(waitingReason) }}</p>
          <template v-if="!emptySummary && !admittedTerminal && (target.source === 'model' || taskDiscarded)">
            <div v-for="(item, index) in currentRows" :key="`${item.request}:${item.model}`" class="intelligence-policy" data-testid="intelligence-current-state">
              <p v-if="splitCurrent" class="mb-[6px] whitespace-nowrap">{{ text('upstreamModel') }}: {{ item.model }}<template v-if="item.source"> · {{ t('admin.accounts.intelligence.linkedResult', { model: item.request }) }}</template></p>
              <p v-if="item.compare" class="intelligence-model intelligence-route grid font-semibold" data-field="models"><span class="whitespace-nowrap rounded-l px-2 py-[5px]" :class="match" data-model-name :title="target.request" :aria-label="target.request">{{ target.request }}</span><span class="intelligence-model-arrow bg-gray-100 text-gray-500 dark:bg-gray-800 dark:text-gray-400" role="img" :aria-label="text('predictionDirection')"><svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M5.5 3.5L10 8L5.5 12.5" /></svg></span><span class="whitespace-nowrap rounded-r px-2 py-[5px]" :class="item.color" data-model-name :title="item.displayResult?.prediction || '—'" :aria-label="item.displayResult?.prediction || '—'">{{ item.displayResult?.prediction || '—' }}</span></p>
              <p v-else class="intelligence-model rounded px-2 py-[5px] text-center font-semibold" :class="item.color" data-field="models" data-model-name :title="target.request" :aria-label="target.request">{{ target.request }}</p>
              <div class="intelligence-policy-data relative pr-24" :class="{ 'intelligence-policy-data-running': target.source === 'model' && running && !taskEnded && !selectedHistory }">
                <span class="intelligence-state absolute right-0 top-0" :class="item.appearance.color" data-field="currentState" data-testid="intelligence-policy-state">{{ text(item.appearance.label) }}</span>
                <p v-if="item.view && !['match', 'mismatch'].includes(item.view.conclusion)" class="mb-[6px] whitespace-nowrap" data-testid="intelligence-current-verdict">{{ text(item.view.label) }}</p>
                <div v-if="index === 0 && history.length" class="grid gap-[6px]" data-testid="intelligence-history-summary">
                  <p>{{ t('admin.accounts.intelligence.recentRounds', { count: history.length }) }}</p>
                  <p v-for="entry in historyCounts" :key="entry.label">{{ text(entry.label) }}: <strong class="font-semibold">{{ entry.count }}</strong></p>
                </div>
                <p v-else-if="index === 0 && historyView.available && !item.displayResult">{{ text('historyEmpty') }}</p>
                <p v-if="item.displayResult" class="mt-[6px] whitespace-nowrap" data-testid="intelligence-current-result">{{ text('latestRound') }}: {{ new Date(item.displayResult.checked_at).toLocaleString(locale) }}</p>
                <p v-if="!item.displayResult && !item.blocked && item.reason && item.reason !== 'no_history'" class="intelligence-diagnostic" data-testid="intelligence-model-reason">{{ text('reason') }}: {{ diagnostic(item.reason) }}</p>
              </div>
            </div>
            <p v-if="!historyView.available" data-testid="intelligence-history-unavailable">{{ text('historyUnavailable') }}</p>
          </template>
          <p v-if="emptySummary && !historyView.available" data-testid="intelligence-history-unavailable">{{ text('historyUnavailable') }}</p>
          <p v-if="emptySummary && unsupported && eligibility" class="intelligence-diagnostic" data-testid="intelligence-model-reason">{{ text('reason') }}: {{ diagnostic(eligibility) }}</p>
          <IntelligenceProgressSummary v-if="(running && !submitting && !local?.pending) || initialSnapshot" v-show="running && !taskEnded && !selectedHistory" :visible="true" :account-id="target.accountId" :request-model="observedRequest || target.request" :upstream-model="observedUpstream" :status="status" :snapshot-scope="target.scope()" :initial-snapshot="initialSnapshot" :task-id="activeTaskId || initialSnapshot?.task_id" @snapshot="receiveSnapshot" @refresh="target.refresh" @terminal-pending="target.pending" :terminal-callback="target.terminal" />
          <div v-if="taskEnded && !taskDiscarded && !selectedHistory && (admittedTerminal || target.source !== 'model') && !displayedComparison" role="status" class="space-y-1" data-testid="intelligence-terminal-progress">
            <p>{{ text(observationEnded ? 'progressEnded' : intelligenceTaskStatusLabel(snapshot)) }} · {{ text(intelligenceTaskSourceLabel(snapshot?.source)) }}</p>
            <p v-if="!taskConclusion && snapshot && snapshot.upstream_model !== snapshot.request_model" class="break-all" data-testid="intelligence-terminal-identity">{{ text('upstreamModel') }}: {{ snapshot.upstream_model }}<template v-if="snapshot.expected_model_id && ![snapshot.request_model, snapshot.upstream_model].includes(snapshot.expected_model_id)"> · {{ text('expectedModel') }}: {{ snapshot.expected_model_id }}</template></p>
            <p v-if="snapshot?.truncated" data-testid="intelligence-terminal-truncated">{{ text('outputTruncated') }}</p>
            <p v-if="endingReason || (!taskConclusion && snapshot?.status !== 'completed')" class="intelligence-diagnostic" data-testid="intelligence-terminal-reason">{{ text('endingReason') }}: {{ diagnostic(endingReason || (snapshot?.status === 'cancelled' ? 'cancelled' : 'unknown')) }}</p>
            <p v-if="snapshot?.snapshot_expired" data-testid="intelligence-snapshot-expired">{{ text('linkedSnapshotExpired') }}</p>
            <p v-if="snapshot?.saved === false && !snapshot.snapshot_expired" data-testid="intelligence-terminal-save-status">{{ text('notSaved') }}</p>
          </div>
          <p v-if="!selectedHistory && !taskDiscarded && snapshot?.mapping_warning && snapshot.mapping_warning !== model?.mapping_warning">{{ diagnostic(snapshot.mapping_warning) }}</p>
          <p v-if="failure" class="intelligence-diagnostic">{{ diagnostic(failure) }}</p>
        </div>
        <div v-if="!unsupported || snapshot" class="intelligence-tip-content mt-[10px] border-t border-gray-200 pt-[10px] dark:border-dark-700">
          <p v-if="models.length > 1" class="mb-1" data-testid="intelligence-action-target">{{ text('progressActionTarget') }}: {{ model?.model }}</p>
          <div class="flex gap-2"><button type="button" class="btn btn-secondary flex-1 text-xs" data-testid="intelligence-view-details" :disabled="detailsUnavailable" @click.stop="details">{{ text('viewDetails') }}</button><button v-if="running" type="button" class="btn btn-danger flex-1 text-xs" data-testid="intelligence-cancel" :title="linkedSource ? text('linkedCancelHint') : text('cancelHint')" :disabled="cancelling || submitting || !cancellableTaskId" @click.stop="cancel">{{ text(cancelling ? 'cancelling' : linkedSource ? 'cancelRound' : 'cancel') }}</button><button v-else-if="!linkedSources.length || linkedSource || model?.mode" type="button" class="btn btn-primary flex-1 text-xs" data-testid="intelligence-start" :disabled="submitting || !!eligibility || !target.accountId" @click.stop="start">{{ text(result || taskEnded || history.length || period ? 'restart' : 'start') }}</button></div>
          <p v-if="eligibility" class="intelligence-diagnostic mt-1" :data-testid="emptySummary ? 'intelligence-model-reason' : undefined">{{ diagnostic(eligibility) }}</p>
        </div>
      </template>
    </div>
  </Teleport>
</template>
<style scoped>
.intelligence-tip-content { width: max-content; min-width: 100%; }
.intelligence-model { margin-bottom: 12px; font-size: 13px; line-height: 20px; white-space: nowrap; }
.intelligence-route { grid-template-columns: minmax(max-content, 1fr) 28px minmax(max-content, 1fr); align-items: stretch; gap: 0; text-align: center; }
.intelligence-model-arrow { display: flex; align-items: center; justify-content: center; width: 28px; min-height: 30px; }
.intelligence-state { min-width: 70px; padding: 5px 10px; border-radius: 7px; font-size: 17px; font-weight: 700; line-height: 22px; text-align: center; white-space: nowrap; }
.intelligence-policy-data { min-height: 100px; }
/* Diagnostics follow the width set by the model, metrics and actions. */
.intelligence-diagnostic { contain: inline-size; overflow-wrap: anywhere; }
.intelligence-confidence { min-width: 64px; line-height: 20px; }
.intelligence-policy + .intelligence-policy { padding-top: 12px; }
.intelligence-policy-data-running { min-height: 72px; }
@media (max-width: 639px) {
  .intelligence-tip { width: min(320px, calc(100vw - 24px)); }
  .intelligence-tip-content { width: 100%; min-width: 0; overflow-wrap: anywhere; }
  .intelligence-tip-content p, .intelligence-tip-content [data-model-name] { white-space: normal; }
  .intelligence-model { flex-wrap: wrap; }
  .intelligence-model [data-model-name] { min-width: 0; }
  .intelligence-route { grid-template-columns: minmax(0, 1fr) 28px minmax(0, 1fr); }
  .intelligence-policy-data { min-height: 32px; }
}
</style>
