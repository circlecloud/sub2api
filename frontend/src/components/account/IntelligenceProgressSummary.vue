<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { acquireIntelligenceObserver, type IntelligenceObservationState } from '@/utils/intelligenceObserver'
import IntelligenceSampleProgress from './IntelligenceSampleProgress.vue'
import { intelligenceDiagnostic, intelligenceTaskSourceLabel, intelligenceTaskResult, intelligenceResultView, intelligenceTaskReason, intelligenceTaskStatusLabel } from '@/utils/intelligencePresentation'
import { intelligenceLinkedSources } from '@/utils/intelligenceHistory'
import { intelligenceRunForRequest, intelligenceRunForUpstream } from '@/utils/intelligenceRuntime'
import type { Account, IntelligenceTaskSnapshot } from '@/types'

const props = defineProps<{ visible: boolean; accountId?: number; requestModel: string; upstreamModel?: string; status?: Account['intelligence_status']; snapshotScope?: number; initialSnapshot?: IntelligenceTaskSnapshot; taskId?: string; terminalCallback?: (accountId: number, account: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']) => void }>()
const emit = defineEmits<{ snapshot: [value: IntelligenceTaskSnapshot | undefined]; refresh: [accountId: number]; 'terminal-pending': [accountId: number, scope: number | undefined, previous: Account['intelligence_status']]; terminal: [accountId: number, account: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']] }>()
const { t, te } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const diagnostic = (reason?: string) => intelligenceDiagnostic(reason, text, key => te(`admin.accounts.intelligence.${key}`))
const snapshot = shallowRef<IntelligenceTaskSnapshot>()
const state = ref<IntelligenceObservationState>('loading')
const now = ref(Date.now())
let observation: ReturnType<typeof acquireIntelligenceObserver> | undefined
let stop: (() => void) | undefined
let clock: ReturnType<typeof setInterval> | undefined
let generation = 0
let observedTaskId: string | undefined
function release() {
  ++generation
  stop?.()
  stop = undefined
  observation?.release()
  observation = undefined
  clearInterval(clock)
}
watch(() => [props.visible, props.accountId, props.requestModel, props.upstreamModel, props.initialSnapshot, props.taskId] as const, ([visible, accountId], previous) => {
  const taskId = props.taskId || props.initialSnapshot?.task_id
  const seed = props.initialSnapshot?.task_id === taskId ? props.initialSnapshot : undefined
  // A linked snapshot can bind an alias to its source without changing the task.
  const sameTask = !!taskId && snapshot.value?.task_id === taskId && snapshot.value.request_model === props.requestModel
  const sameScope = !!previous && previous[1] === accountId && (previous[2] === props.requestModel || sameTask)
  const localTaskId = accountId ? intelligenceRunForRequest(accountId, props.requestModel)?.taskId || intelligenceRunForUpstream(accountId, props.upstreamModel)?.taskId : undefined
  const knownTaskId = sameScope ? snapshot.value?.task_id || observedTaskId || localTaskId : undefined
  const switchingTask = !!taskId && !!knownTaskId && taskId !== knownTaskId
  // Route hints and projection binding can change while this task is connected.
  if (sameScope && visible && previous?.[0] && observation && knownTaskId && !switchingTask) return
  release()
  if (!sameScope || switchingTask) {
    snapshot.value = undefined
    observedTaskId = undefined
    state.value = 'loading'
  }
  if (!visible || !accountId) return
  const run = generation
  let refreshedTask = ''
  let previousStatus = props.status
  let scope = props.snapshotScope
  let announcedTask = ''
  const announceTerminal = (value: IntelligenceTaskSnapshot) => {
    if (run !== generation || announcedTask === value.task_id) return
    announcedTask = value.task_id
    previousStatus = props.status
    scope = props.snapshotScope
    emit('terminal-pending', accountId, scope, previousStatus)
  }
  const terminalCallback = props.terminalCallback
  const refreshTerminal = (value: IntelligenceTaskSnapshot, account?: Account) => {
    if (refreshedTask === value.task_id) return
    // Pending delivery was reserved before the terminal removed this observer.
    if (!announcedTask) announceTerminal(value)
    refreshedTask = value.task_id
    if (terminalCallback) terminalCallback(accountId, account, scope, previousStatus)
    else if (run === generation) emit('terminal', accountId, account, scope, previousStatus)
  }
  observedTaskId = taskId || knownTaskId
  observation = acquireIntelligenceObserver({ accountId, requestModel: snapshot.value?.request_model || props.requestModel, upstreamModel: snapshot.value?.upstream_model || props.upstreamModel,
    taskId: observedTaskId, initialSnapshot: seed || snapshot.value,
    linkedSource: props.status?.models.filter(model => (model.request_model || model.model) === props.requestModel).flatMap(intelligenceLinkedSources).find(source => source.is_member),
    onTerminalPending: announceTerminal, onTerminal: refreshTerminal,
  })
  const current = observation
  stop = watch([current.state, current.snapshot], ([connection, value]) => {
    state.value = connection
    snapshot.value = value
    if (value) { observedTaskId = value.task_id; emit('snapshot', value) }
    else if (connection === 'ended') emit('snapshot', undefined)
    if (value && value.status !== 'running') announceTerminal(value)
    if (connection === 'ended') emit('refresh', accountId)
  }, { immediate: true, flush: 'sync' })
  now.value = Date.now()
  clock = setInterval(() => { now.value = Date.now() }, 1000)
}, { immediate: true })
onBeforeUnmount(release)
const taskConclusion = computed(() => intelligenceTaskResult(snapshot.value))
const taskEnded = computed(() => !!snapshot.value && snapshot.value.status !== 'running')
const endingReason = computed(() => snapshot.value && taskEnded.value ? intelligenceTaskReason(snapshot.value) : undefined)
const terminalStatus = computed(() => taskEnded.value ? intelligenceTaskStatusLabel(snapshot.value) : snapshot.value ? `progress${snapshot.value.status[0]!.toUpperCase()}${snapshot.value.status.slice(1)}` : '')
const samples = computed(() => snapshot.value?.samples || [])
const finished = computed(() => samples.value.filter(sample => sample.status === 'completed' || sample.status === 'failed'))
const valid = computed(() => finished.value.filter(sample => sample.status === 'completed' && sample.valid && sample.reason !== 'invalid_sample').length)
const current = computed(() => samples.value.find(sample => sample.status === 'running') || samples.value.find(sample => sample.status === 'pending' || sample.status === 'queued'))
const elapsed = computed(() => {
  const value = snapshot.value
  if (!value) return ''
  const start = Date.parse(value.started_at)
  const end = value.status === 'running' ? now.value : Date.parse(value.updated_at)
  if (!Number.isFinite(start) || !Number.isFinite(end)) return ''
  const seconds = Math.max(0, Math.floor((end - start) / 1000))
  return `${String(Math.floor(seconds / 60)).padStart(2, '0')}:${String(seconds % 60).padStart(2, '0')}`
})
const phase = computed(() => {
  if (taskEnded.value) {
    const result = taskConclusion.value
    return result ? `${text(intelligenceResultView(result).label)} · ${text('tooltipSamples')}: ${intelligenceResultView(result).samples ?? '—'}` : diagnostic(endingReason.value || (snapshot.value?.status === 'cancelled' ? 'cancelled' : 'unknown'))
  }
  if (state.value === 'ended') return text('progressEnded')
  const value = snapshot.value
  if (!value) return text(state.value === 'unavailable' ? 'progressUnavailable' : 'progressLoading')
  if (value.status !== 'running') return text(`progress${value.status[0]!.toUpperCase()}${value.status.slice(1)}`)
  if (!samples.value.length) return text('progressPreparing')
  if (current.value) return t(`admin.accounts.intelligence.${current.value.status === 'running' ? 'progressSampling' : 'progressQueued'}`, { current: current.value.index, total: value.total })
  return text('progressWaiting')
})
</script>

<template>
  <div v-if="snapshot?.discarded !== true && snapshot?.result?.discarded !== true" role="status" class="space-y-1 tabular-nums" data-testid="intelligence-running-progress">
    <p v-if="snapshot" data-testid="intelligence-progress-status">{{ text(taskEnded ? terminalStatus : state === 'ended' ? 'progressEnded' : snapshot.status === 'running' ? 'detecting' : terminalStatus) }} · {{ text(intelligenceTaskSourceLabel(snapshot.source)) }}</p>
    <p data-testid="intelligence-progress-phase">{{ phase }}</p>
    <p v-if="taskConclusion && endingReason" data-testid="intelligence-progress-reason">{{ text('endingReason') }}: {{ diagnostic(endingReason) }}</p>
    <p v-if="snapshot?.snapshot_expired" data-testid="intelligence-snapshot-expired">{{ text('linkedSnapshotExpired') }}</p>
    <p v-if="taskEnded && snapshot && !snapshot.snapshot_expired" data-testid="intelligence-progress-save-status">{{ text(snapshot.saved ? 'saved' : 'notSaved') }}</p>
    <IntelligenceSampleProgress v-if="samples.length" :samples="samples" compact />
    <p v-if="snapshot && !snapshot.snapshot_expired">{{ t('admin.accounts.intelligence.progressCounts', { completed: finished.length, valid }) }}</p>
    <p v-if="elapsed">{{ t('admin.accounts.intelligence.progressElapsed', { elapsed }) }}</p>
    <p v-if="state === 'reconnecting'">{{ text('progressReconnecting') }}</p>
    <template v-if="state === 'unavailable'">
      <p v-if="snapshot">{{ text('progressUnavailable') }}</p>
      <button type="button" class="text-primary-600 underline" data-testid="intelligence-progress-retry" @click.stop="observation?.retry()">{{ text('progressRetry') }}</button>
    </template>
  </div>
</template>
