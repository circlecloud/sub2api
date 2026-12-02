<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import IntelligenceResultView from '@/components/account/IntelligenceResultView.vue'
import IntelligenceSampleProgress from '@/components/account/IntelligenceSampleProgress.vue'
import { activeIntelligenceEngine, findIntelligenceEngine } from '@/utils/intelligenceEngine'
import { intelligenceManualEligibility, launchIntelligence, requestIntelligenceCancellation } from '@/utils/intelligenceActions'
import { acquireIntelligenceObserver, refreshIntelligenceAccount } from '@/utils/intelligenceObserver'
import { beginIntelligenceRun, intelligenceRun, intelligenceRunForRequest, intelligenceRunForUpstream, isIntelligenceTaskDiscarded, reconcileIntelligenceRuns, useIntelligenceProjection } from '@/utils/intelligenceRuntime'
import { intelligenceCurrentModels, intelligenceHistory, intelligenceLinkedResult, intelligenceLinkedSources, intelligenceModelAttempt, intelligenceSnapshotForRequest, intelligenceModelLatest, intelligenceModelHistoryView, intelligenceResultHistory, intelligenceRuntimeModels, intelligenceSharedHistorySource, preserveIntelligenceHistory, sameIntelligenceRound } from '@/utils/intelligenceHistory'
import { intelligenceDiagnostic, intelligenceTaskSourceLabel, intelligenceTaskResult, intelligenceTaskStatusLabel, intelligenceResultView, intelligenceTaskReason, intelligenceTime, type IntelligenceResult } from '@/utils/intelligencePresentation'
import type { Account, IntelligenceLinkedSource, IntelligenceTestEvent, IntelligenceTestSample, IntelligenceTaskSnapshot } from '@/types'

const props = defineProps<{ show: boolean; account: Account | null; requestModel: string; selectedRound?: IntelligenceResult; initialSnapshot?: IntelligenceTaskSnapshot; upstreamModel?: string; snapshotScope?: number }>()
const emit = defineEmits<{ close: []; 'open-source': [requestModel: string, upstreamModel: string]; saved: [accountId: number]; refresh: [accountId: number]; 'terminal-pending': [accountId: number, scope: number | undefined, previous: Account['intelligence_status']]; terminal: [accountId: number, account: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']] }>()
const { t, te, locale } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const active = ref(false)
const taskStatus = ref<IntelligenceTaskSnapshot['status']>()
const taskSnapshot = shallowRef<IntelligenceTaskSnapshot>()
const taskConclusion = computed(() => period.value?.task_id === taskSnapshot.value?.task_id && period.value?.config_valid === false ? undefined : intelligenceTaskResult(taskSnapshot.value))
const adapter = computed(() => findIntelligenceEngine(statusAccount.value?.intelligence_status?.engine))
const route = ref(props.upstreamModel || '')
const taskEnded = computed(() => !!taskSnapshot.value && taskSnapshot.value.status !== 'running')
const refreshing = ref(false)
const connection = ref('')
const cancelling = ref(false)
const taskId = ref('')
const taskIdentity = ref<{ request_model: string; upstream_model: string; expected_model_id?: string }>()
const displayedRequestModel = computed(() => viewingHistory.value ? summary.value?.request_model || props.requestModel : taskIdentity.value?.request_model || linkedSource.value?.request_model || props.requestModel)
const refreshedAccount = ref<Account>()
let retryTimer: ReturnType<typeof setTimeout> | undefined
let lastVersion = 0
let taskTerminal = false
let admissionRejected = false
const outputTruncated = ref(false)
let slot: ReturnType<typeof beginIntelligenceRun>
const statusAccount = computed(() => refreshedAccount.value || props.account)
const admissionNotice = ref('')
const running = computed(() => (!taskStatus.value || taskStatus.value === 'running') && (active.value || !!localRun.value || projectedRuns.value.length > 0))
const localRun = computed(() => props.account ? (taskIdentity.value ? intelligenceRunForUpstream(props.account.id, taskIdentity.value.upstream_model) : undefined) || intelligenceRunForRequest(props.account.id, props.requestModel) || intelligenceRun(props.account.id, primary.value) : undefined)
const started = ref(false)
const saved = ref<boolean | null>(null)
const failure = ref('')
const current = ref(0)
const result = ref<IntelligenceResult>()
type Card = Partial<Omit<IntelligenceTestSample, 'status'>> & { state: 'notRun' | 'queued' | 'pending' | 'running' | 'completed' | 'failed' }
const cards = ref<Card[]>([])
let generation = 0
let controller: AbortController | undefined
let observation: ReturnType<typeof acquireIntelligenceObserver> | undefined
let stopObservation: (() => void) | undefined
function releaseObservation() {
  stopObservation?.()
  stopObservation = undefined
  observation?.release()
  observation = undefined
}
const targets = computed(() => intelligenceRuntimeModels(statusAccount.value?.intelligence_status).filter(model => (model.request_model || model.model) === props.requestModel))
const currentTargets = computed(() => intelligenceCurrentModels(targets.value.filter(model => !model.require_compact)))
const primary = computed(() => currentTargets.value.find(model => model.model === route.value) || currentTargets.value[0])
const linkedSources = computed(() => intelligenceLinkedSources(primary.value))
const linkedSource = computed(() => linkedSources.value.find(source => source.is_member))
const sourceModel = computed(() => linkedSource.value ? intelligenceRuntimeModels(statusAccount.value?.intelligence_status).find(item => (item.request_model || item.model) === linkedSource.value!.request_model && item.model === linkedSource.value!.upstream_model && !item.require_compact) : primary.value)
const period = computed(() => {
  const value = linkedSource.value?.period
  return value && !isIntelligenceTaskDiscarded(props.account?.id ?? 0, value.task_id, statusAccount.value?.intelligence_status?.engine) ? value : undefined
})
const projectedRuns = useIntelligenceProjection(() => primary.value ? [primary.value] : [], () => {
  if (props.show && props.account) emit('refresh', props.account.id)
}, () => props.account?.id)
const eligibility = computed(() => intelligenceManualEligibility(statusAccount.value?.intelligence_status, primary.value, linkedSource.value, sourceModel.value))
const historyView = computed(() => intelligenceModelHistoryView(statusAccount.value?.intelligence_status, props.requestModel))
const history = computed(() => historyView.value.entries)
type Tab = 'overview' | 'history'
const activeTab = ref<Tab>('overview')
const tabs = ref<HTMLElement>()
const selectedHistory = ref<IntelligenceResult>()
const selectedRoundKey = ref<string>()
const followLatestHistory = ref(true)
const reversedHistory = computed(() => [...history.value].reverse())
const historyMissing = computed(() => !!selectedRoundKey.value && !history.value.some(entry => entry.key === selectedRoundKey.value))
const overviewSummary = computed(() => {
  if (started.value) return taskConclusion.value
  if (linkedSource.value && !ownLinkedSource.value) return historyView.value.sourceEntries.at(-1)?.item
  return intelligenceModelAttempt(statusAccount.value?.intelligence_status, primary.value)
    || intelligenceLinkedResult(linkedSource.value, 'latest_attempt', statusAccount.value?.intelligence_status)
    || (primary.value ? intelligenceResultHistory(statusAccount.value?.intelligence_status, props.requestModel, primary.value.model).at(-1)?.item : undefined)
    || historyView.value.sourceEntries.filter(({ item }) => item.request_model === props.requestModel && item.upstream_model === primary.value?.model).at(-1)?.item
})
const summary = computed(() => activeTab.value === 'history' ? selectedHistory.value : overviewSummary.value)
const policyModel = computed(() => {
  const identity = viewingHistory.value ? summary.value : taskIdentity.value || primary.value && { request_model: primary.value.request_model || primary.value.model, upstream_model: primary.value.model, require_compact: primary.value.require_compact }
  return identity ? targets.value.find(model => (model.request_model || model.model) === identity.request_model && model.model === identity.upstream_model && !!model.require_compact === !!('require_compact' in identity && identity.require_compact)) : undefined
})
const ownLinkedSource = computed(() => !!linkedSource.value && linkedSource.value.request_model === (primary.value?.request_model || primary.value?.model) && linkedSource.value.upstream_model === primary.value?.model)
const currentPolicy = computed(() => !viewingHistory.value && linkedSource.value
  ? (ownLinkedSource.value ? intelligenceModelLatest(statusAccount.value?.intelligence_status, primary.value) : undefined) || intelligenceLinkedResult(linkedSource.value, 'latest', statusAccount.value?.intelligence_status)
  : intelligenceModelLatest(statusAccount.value?.intelligence_status, policyModel.value))
const showCurrentPolicy = computed(() => currentPolicy.value && (!sameIntelligenceRound(currentPolicy.value, summary.value) || ownLinkedSource.value && !!linkedSource.value?.latest && !sameIntelligenceRound(currentPolicy.value, linkedSource.value.latest)))
const summaryIdentity = computed(() => summary.value ? JSON.stringify([summary.value.engine, summary.value.round_id, summary.value.checked_at, summary.value.request_model, summary.value.upstream_model]) : '')
const presentationKey = ref(0)
const openHelp = ref(new Set<string>())
function helpVisibility(id: string, visible: boolean) {
  const next = new Set(openHelp.value)
  if (visible) next.add(id)
  else next.delete(id)
  openHelp.value = next
}
function dismissLinkedInfo(event: KeyboardEvent, expanded: boolean, closeInfo: () => void) {
  if (!expanded) return
  event.stopPropagation()
  event.preventDefault()
  closeInfo()
}
function resetPresentation() { openHelp.value = new Set(); presentationKey.value++ }
watch([() => props.show, () => props.account?.id, () => props.requestModel, activeTab, () => activeTab.value === 'history' ? selectedRoundKey.value : undefined, summaryIdentity], resetPresentation, { flush: 'sync' })
const samplesOpen = ref(false)
watch([running, presentationKey], () => { samplesOpen.value = running.value }, { flush: 'sync', immediate: true })
const viewingHistory = computed(() => activeTab.value === 'history')
const summaryReason = computed(() => !viewingHistory.value && taskConclusion.value ? failure.value : undefined)
const policyTarget = computed(() => {
  const shared = intelligenceSharedHistorySource(statusAccount.value?.intelligence_status, props.requestModel)
  // Restriction flags belong to this member and route; incoming references are
  // valid history sources but never establish another member's current policy.
  const source = shared && linkedSources.value.find(source => source.is_member && source.group_id === shared.source.group_id && source.request_model === shared.source.request_model && source.upstream_model === shared.source.upstream_model)
  if (!source) return policyModel.value || primary.value
  if (viewingHistory.value) {
    const selected = summary.value
    const memberRoute = selected?.request_model === props.requestModel && selected?.upstream_model === primary.value?.model
    const sourceRoute = selected?.request_model === source.request_model && selected?.upstream_model === source.upstream_model
    if (!selected || selected.engine !== statusAccount.value?.intelligence_status?.engine || selected.require_compact || !memberRoute && !sourceRoute) return policyModel.value || primary.value
  }
  const blocked = primary.value?.blocked === true
  const ownUntil = Date.parse(primary.value?.cooldown_until || '')
  const sharedUntil = Date.parse(source.cooldown_until || '')
  const effective = blocked && (!source.blocked || !Number.isFinite(sharedUntil) || Number.isFinite(ownUntil) && ownUntil >= sharedUntil) ? primary.value : source
  return { ...effective, blocked: blocked || source.blocked }
})
const cooldownUntil = computed(() => policyTarget.value?.cooldown_until && Number.isFinite(Date.parse(policyTarget.value.cooldown_until)) ? checkedAt(policyTarget.value.cooldown_until) : '')
const diagnostic = (reason?: string) => intelligenceDiagnostic(reason, text, key => te(`admin.accounts.intelligence.${key}`))
const checkedAt = (value: string) => intelligenceTime(value, locale.value)
const linkedTask = (source: IntelligenceLinkedSource) => taskSnapshot.value?.linked_group_id === source.group_id ? taskSnapshot.value : source.period
const linkedTriggerModel = (source: IntelligenceLinkedSource) => linkedTask(source)?.trigger_request_model || props.requestModel
const linkedConfigurationChanged = (source: IntelligenceLinkedSource) => source.period?.config_valid === false && source.period.task_id === linkedTask(source)?.task_id
function linkedInfo(source: IntelligenceLinkedSource) {
  const task = linkedTask(source)
  const nextAllowed = task?.next_allowed_at || (source.period?.task_id === task?.task_id ? source.period?.next_allowed_at : undefined)
  return [
    t(`admin.accounts.intelligence.${source.blocked ? 'linkedBlocked' : 'linkedResult'}`, { model: source.request_model }),
    linkedConfigurationChanged(source) ? text('linkedConfigurationChanged') : '',
    source.paused_reason && source.paused_reason !== 'no_history' ? `${text('reason')}: ${diagnostic(source.paused_reason)}` : '',
    task?.trigger_request_model ? t('admin.accounts.intelligence.linkedTrigger', { trigger: task.trigger_request_model, model: source.request_model }) : '',
    nextAllowed ? t('admin.accounts.intelligence.nextAllowed', { time: checkedAt(nextAllowed) }) : '',
  ].filter(Boolean).join('\n')
}
function selectHistory(item: IntelligenceResult, key?: string) {
  selectedHistory.value = item
  selectedRoundKey.value = key || history.value.find(entry => entry.item === item || sameIntelligenceRound(entry.item, item))?.key || intelligenceHistory([item], 1)[0]?.key
  followLatestHistory.value = false
}
function openTab(tab: Tab) {
  activeTab.value = tab
  if (tab === 'history' && !selectedHistory.value && history.value.length) {
    const latest = history.value.at(-1)!
    selectHistory(latest.item, latest.key)
    followLatestHistory.value = true
  }
}
async function navigateTabs(event: KeyboardEvent) {
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return
  event.preventDefault()
  openTab(event.key === 'Home' ? 'overview' : event.key === 'End' ? 'history' : activeTab.value === 'overview' ? 'history' : 'overview')
  await nextTick()
  tabs.value?.querySelector<HTMLButtonElement>(`[data-testid="intelligence-tab-${activeTab.value}"]`)?.focus()
}
watch(() => props.account, () => { refreshedAccount.value = undefined })
function suspend() {
  releaseObservation()
  ++generation
  controller?.abort()
  controller = undefined
  clearTimeout(retryTimer)
  refreshing.value = false
  cancelling.value = false
}
function clear() {
  suspend()
  refreshedAccount.value = undefined
  refreshing.value = false
  connection.value = ''
  cancelling.value = false
  taskId.value = ''
  taskIdentity.value = undefined
  lastVersion = 0
  taskTerminal = false
  taskStatus.value = undefined
  taskSnapshot.value = undefined
  admissionRejected = false
  outputTruncated.value = false
  slot = undefined
  active.value = false
  admissionNotice.value = ''
  started.value = false
  saved.value = null
  failure.value = ''
  current.value = 0
  result.value = undefined
  selectedHistory.value = undefined
  selectedRoundKey.value = undefined
  activeTab.value = 'overview'
  cards.value = Array.from({ length: 3 }, () => ({ state: 'notRun' }))
}
function close() { resetPresentation(); suspend(); emit('close') }
async function cancel() {
  if (!props.account || !taskId.value || cancelling.value) return
  const run = generation
  cancelling.value = true
  try {
    await requestIntelligenceCancellation(props.account.id, taskId.value, () => {
      if (run === generation && !taskTerminal && !controller) {
        observation?.retry()
        if (!observation) attachObservation(run)
      }
    }, () => { if (run === generation) connection.value = 'cancelUnavailable' })
  } finally {
    if (run === generation) cancelling.value = false
  }
}
function restoreRunningSnapshot() {
  const initial = props.initialSnapshot
  if (!initial || initial.status !== 'running' || props.selectedRound) return false
  if (initial.account_id !== props.account?.id || initial.engine !== statusAccount.value?.intelligence_status?.engine || !initial.task_id || !Number.isSafeInteger(initial.version) || initial.version < 1 || props.upstreamModel && initial.upstream_model !== props.upstreamModel || !intelligenceSnapshotForRequest(initial, props.requestModel) || initial.discarded === true || initial.result?.discarded === true) {
    connection.value = 'observationUnavailable'
    return true
  }
  attachObservation(generation, initial)
  return true
}
function restoreInitialSnapshot() {
  const initial = props.initialSnapshot
  if (!props.show || props.selectedRound || !initial || initial.status === 'running' || props.upstreamModel && initial.upstream_model !== props.upstreamModel) return false
  if (taskSnapshot.value && taskSnapshot.value.task_id !== initial.task_id) return false
  receive({ event: 'snapshot', data: initial }, generation)
  return taskTerminal && (initial.discarded === true || taskSnapshot.value?.task_id === initial.task_id)
}
watch([() => props.account?.id, () => props.requestModel, () => props.upstreamModel, () => props.initialSnapshot], () => {
  clear()
  route.value = props.upstreamModel || ''
  if (props.show && (props.selectedRound)) {
    selectHistory(props.selectedRound!)
    activeTab.value = 'history'
  } else followLatestHistory.value = true
  if (props.show && props.account && !restoreRunningSnapshot()) void refreshAndAttach(generation, !restoreInitialSnapshot())
}, { immediate: true, flush: 'sync' })
watch(() => props.show, show => {
  suspend()
  if (!show || !props.account) return
  if (props.selectedRound) {
    selectHistory(props.selectedRound!)
    activeTab.value = 'history'
  }
  if (!restoreRunningSnapshot()) void refreshAndAttach(generation, !restoreInitialSnapshot())
}, { flush: 'sync' })
watch(() => primary.value?.model, () => {
  // Configuration changes only affect discovery before a task is accepted.
  if (!props.show || !props.account || props.initialSnapshot?.status === 'running' || taskId.value || localRun.value?.taskId || controller) return
  suspend()
  void refreshAndAttach(generation)
})
watch(() => props.selectedRound, round => {
  if (!props.show) return
  if (round) {
    selectHistory(round)
    activeTab.value = 'history'
  } else openTab('overview')
}, { flush: 'sync' })
watch(history, () => {
  if (!props.show) return
  if (followLatestHistory.value) {
    const latest = history.value.at(-1)
    selectedHistory.value = latest?.item
    selectedRoundKey.value = latest?.key
  } else {
    selectedHistory.value = history.value.find(entry => entry.key === selectedRoundKey.value)?.item || selectedHistory.value
  }
})
watch(activeIntelligenceEngine, (version, previous) => { if (previous && version !== previous && props.show) { clear(); emit('close') } })
onBeforeUnmount(clear)
function attachObservation(run: number, initialSnapshot?: IntelligenceTaskSnapshot) {
  if (!props.account || run !== generation) return
  releaseObservation()
  const accountId = props.account.id
  let previousStatus = props.account.intelligence_status
  let scope = props.snapshotScope
  let announcedTask = ''
  const announceTerminal = (snapshot: IntelligenceTaskSnapshot) => {
    if (run !== generation || announcedTask === snapshot.task_id) return
    announcedTask = snapshot.task_id
    previousStatus = props.account?.intelligence_status
    scope = props.snapshotScope
    emit('terminal-pending', accountId, scope, previousStatus)
  }
  const observedTaskId = initialSnapshot?.task_id || taskId.value || localRun.value?.taskId || (primary.value?.running ? primary.value.task_id : undefined)
  if (observedTaskId) taskId.value = observedTaskId
  refreshing.value = true
  observation = acquireIntelligenceObserver({ accountId, requestModel: taskIdentity.value?.request_model || props.requestModel,
    upstreamModel: initialSnapshot?.upstream_model || taskIdentity.value?.upstream_model || localRun.value?.upstreamModel || primary.value?.model,
    taskId: observedTaskId, initialSnapshot: initialSnapshot || taskSnapshot.value, linkedSource: linkedSource.value,
    onAccount: account => {
      if (run !== generation) return
      refreshedAccount.value = { ...account, intelligence_status: preserveIntelligenceHistory(account.intelligence_status, statusAccount.value?.intelligence_status) }
      reconcileIntelligenceRuns(accountId, intelligenceRuntimeModels(account.intelligence_status), account.intelligence_status?.runtime_available === true)
    },
    onTerminalPending: announceTerminal,
    onTerminal: (snapshot, account) => {
      emit('terminal', accountId, account, scope, previousStatus)
      if (run !== generation) return
      announceTerminal(snapshot)
      if (snapshot.saved) emit('saved', accountId)
      if (!account) connection.value = 'refreshFailed'
      slot?.finish()
    },
  })
  const currentObservation = observation
  stopObservation = watch([currentObservation.state, currentObservation.snapshot], ([state, snapshot]) => {
    if (run !== generation) return
    refreshing.value = state === 'loading'
    if (snapshot) {
      if (snapshot.status !== 'running') announceTerminal(snapshot)
      receive({ event: 'snapshot', data: snapshot }, run, true)
    }
    if (!taskTerminal) connection.value = state === 'unavailable' ? 'observationUnavailable' : state === 'ended' ? 'progressEnded' : state === 'loading' ? 'progressLoading' : state
    if (state === 'ended') {
      active.value = false
      if (taskSnapshot.value?.snapshot_expired && taskSnapshot.value.status === 'running') {
        taskSnapshot.value = undefined
        taskStatus.value = undefined
        taskId.value = ''
        taskIdentity.value = undefined
        lastVersion = 0
        started.value = false
      }
      emit('refresh', accountId)
    }
  }, { immediate: true, flush: 'sync' })
}
async function refreshAndAttach(run: number, attach = true) {
  if (!props.account) return
  if (attach) { attachObservation(run); return }
  const accountId = props.account.id
  refreshing.value = true
  try {
    const account = await refreshIntelligenceAccount(accountId)
    if (run !== generation || account.id !== accountId) return
    refreshedAccount.value = { ...account, intelligence_status: preserveIntelligenceHistory(account.intelligence_status, statusAccount.value?.intelligence_status) }
    const available = account.intelligence_status?.runtime_available === true
    reconcileIntelligenceRuns(accountId, intelligenceRuntimeModels(account.intelligence_status), available)
    if (!available) {
      if (!taskTerminal) connection.value = 'observationUnavailable'
      return
    }
    if (!primary.value?.running) active.value = false
  } catch {
    if (run === generation) connection.value = 'refreshFailed'
  } finally {
    if (run === generation) refreshing.value = false
  }
}
function discardRound() {
  taskTerminal = true
  active.value = false
  started.value = false
  saved.value = null
  taskSnapshot.value = undefined
  taskStatus.value = undefined
  taskId.value = ''
  taskIdentity.value = undefined
  result.value = undefined
  cards.value = Array.from({ length: 3 }, () => ({ state: 'notRun' }))
  current.value = 0
  failure.value = ''
  admissionNotice.value = ''
  outputTruncated.value = false
  connection.value = ''
  slot?.finish()
  slot = undefined
}
function receive(message: IntelligenceTestEvent, run: number, observed = false) {
  if (run !== generation || taskTerminal) return
  if (message.event === 'observation_error') {
    connection.value = ['task_expired', 'task_not_found'].includes(message.data.reason) ? 'observationExpired' : 'observationUnavailable'
    void refreshAndAttach(run, false)
    return
  }
  if ((message.event === 'done' || message.event === 'result') && message.data.discarded === true) {
    discardRound()
    void refreshAndAttach(run, false)
    return
  }
  // Preflight rejections retain the existing test endpoint's done envelope.
  if (message.event === 'done' && !taskId.value) {
    admissionRejected = true
    active.value = false
    started.value = false
    const reason = message.data.reason || 'request_failed'
    if (['busy', 'already_running', 'concurrency_full'].includes(reason)) {
      admissionNotice.value = reason
      if (reason === 'concurrency_full') slot?.finish()
      else slot?.busy()
    } else {
      failure.value = reason
      slot?.finish()
    }
    void refreshAndAttach(run)
    return
  }
  if (message.event !== 'snapshot') return
  const snapshot = message.data
  if (snapshot.engine !== statusAccount.value?.intelligence_status?.engine) return
  if (snapshot.account_id !== props.account?.id || !snapshot.task_id || !Number.isSafeInteger(snapshot.version) || snapshot.version < 1) return
  if (!['running', 'completed', 'failed', 'cancelled'].includes(snapshot.status)) return
  if (taskId.value && snapshot.task_id !== taskId.value) return
  const sourcePeriod = linkedSource.value?.period
  const linkedIdentity = !!sourcePeriod && snapshot.task_id === sourcePeriod.task_id && snapshot.linked_group_id === sourcePeriod.group_id && snapshot.request_model === sourcePeriod.request_model && snapshot.upstream_model === sourcePeriod.upstream_model
  if (!observed && !taskSnapshot.value && !intelligenceSnapshotForRequest(snapshot, props.requestModel) && !linkedIdentity && snapshot.request_model !== taskIdentity.value?.request_model) return
  if (taskSnapshot.value && (snapshot.upstream_model !== taskSnapshot.value.upstream_model || snapshot.request_model !== taskSnapshot.value.request_model || snapshot.linked_group_id !== taskSnapshot.value.linked_group_id)) return
  if (snapshot.discarded === true || snapshot.result?.discarded === true) {
    discardRound()
    return
  }
  connection.value = 'connected'
  if (snapshot.version <= lastVersion && !snapshot.snapshot_expired) return
  taskId.value = snapshot.task_id
  lastVersion = Math.max(lastVersion, snapshot.version)
  taskIdentity.value = { request_model: snapshot.request_model, upstream_model: snapshot.upstream_model, expected_model_id: snapshot.expected_model_id }
  if (snapshot.status === 'running' && !snapshot.snapshot_expired) {
    slot ||= beginIntelligenceRun(snapshot.account_id, { model: snapshot.upstream_model, request_model: snapshot.request_model, blocked: false, history: [] }, snapshot.task_id)
    slot?.bind(snapshot.task_id, snapshot.request_model, snapshot.upstream_model)
  }
  started.value = true
  taskStatus.value = snapshot.status
  taskSnapshot.value = snapshot
  active.value = snapshot.status === 'running'
  connection.value = 'connected'
  outputTruncated.value = !!snapshot.truncated || (snapshot.samples || []).some(sample => sample.truncated)
  // The result belongs to this task's original identity, not the current route.
  result.value = period.value?.task_id === snapshot.task_id && period.value?.config_valid === false ? undefined : intelligenceTaskResult(snapshot)
  const samples = (snapshot.samples || []).filter(sample => Number.isInteger(sample.index) && sample.index >= 1 && sample.index <= 5)
  const lastSample = Math.max(0, ...samples.map(sample => sample.index))
  const detectorCompleted = snapshot.engine === 'lm-detector' && snapshot.status === 'completed'
  const nativeResult = result.value?.engine === 'lm-detector' ? result.value : undefined
  const completedSamples = nativeResult?.execution.completed_samples
  current.value = detectorCompleted
    ? typeof completedSamples === 'number' && Number.isInteger(completedSamples) && completedSamples >= 0 ? completedSamples : samples.filter(sample => ['completed', 'failed'].includes(sample.status)).length
    : lastSample
  const total = Math.min(5, Math.max(3, lastSample, Number.isInteger(snapshot.total) ? snapshot.total : 3))
  slot?.progress(current.value, total)
  const nextCards: Card[] = Array.from({ length: Math.max(3, lastSample) }, () => ({ state: 'notRun' }))
  for (const sample of samples) {
    if (!['queued', 'pending', 'running', 'completed', 'failed'].includes(sample.status)) continue
    const completedRecord = nativeResult?.samples?.some(record => record.index === sample.index && ['completed', 'failed'].includes(record.status))
    const notRun = detectorCompleted && ['queued', 'pending'].includes(sample.status) && !sample.answer && !(sample.received_count && sample.received_count > 0) && !sample.truncated && !completedRecord
    nextCards[sample.index - 1] = { ...sample, answer: (sample.answer || '').slice(0, 256 << 10), state: notRun ? 'notRun' : sample.status }
  }
  cards.value = nextCards
  if (snapshot.status !== 'running') {
    taskTerminal = true
    active.value = false
    saved.value = snapshot.saved
    const completedSummary = detectorCompleted && snapshot.truncated && !result.value
    failure.value = intelligenceTaskReason(snapshot) || (intelligenceTaskResult(snapshot) || completedSummary ? '' : snapshot.status === 'cancelled' ? 'cancelled' : 'unknown')
    connection.value = ''
  }
}
async function subscribe(run: number, launch = false, attempt = 0) {
  if (!props.account || run !== generation) return
  if (!launch) { attachObservation(run); return }
  const accountId = props.account.id
  controller?.abort()
  const subscription = new AbortController()
  controller = subscription
  connection.value = attempt ? 'reconnecting' : 'connecting'
  try {
    await launchIntelligence(accountId, props.requestModel, subscription,
      event => receive(event, run), snapshot => attachObservation(run, snapshot),
      snapshot => run === generation && snapshot.task_id === taskId.value,
      { slot: slot!, upstreamModel: primary.value!.model, engine: statusAccount.value?.intelligence_status?.engine })
  } catch (error) {
    if (run !== generation || subscription.signal.aborted || taskTerminal) return
    const reason = error instanceof Error ? error.message : ''
    if (launch && ['busy', 'already_running', 'concurrency_full'].includes(reason)) {
      admissionNotice.value = reason
      active.value = false
      started.value = false
      if (reason === 'concurrency_full') slot?.finish()
      else slot?.busy()
      await refreshAndAttach(run)
      return
    }
    if (['task_expired', 'task_not_found', 'execution_unavailable', 'not_found', 'forbidden', 'unauthorized'].includes(reason)) {
      connection.value = 'observationExpired'
      await refreshAndAttach(run, false)
      return
    }
  } finally {
    if (controller === subscription) controller = undefined
  }
  if (run !== generation || subscription.signal.aborted || taskTerminal || (launch && admissionRejected)) return
  // A lost POST response may still have started a task. Discover it, never POST again.
  if (!taskId.value) {
    active.value = false
    await refreshAndAttach(run)
    if (run !== generation || taskId.value) return
  }
  if (connection.value === 'observationExpired') return
  if (!taskId.value || attempt >= 3 || connection.value === 'observationUnavailable') {
    connection.value = 'observationUnavailable'
    return
  }
  connection.value = 'reconnecting'
  retryTimer = setTimeout(() => void subscribe(run, false, attempt + 1), 1000 * (attempt + 1))
}
async function start() {
  if (linkedSources.value.length && !linkedSource.value && !primary.value?.mode) return
  if (refreshing.value || running.value || !props.show || !props.account || eligibility.value || !primary.value) return
  const acquired = beginIntelligenceRun(props.account.id, primary.value, undefined, intelligenceSharedHistorySource(statusAccount.value?.intelligence_status, props.requestModel)?.source)
  if (!acquired) return
  controller?.abort()
  releaseObservation()
  clearTimeout(retryTimer)
  ++generation
  slot = acquired
  taskId.value = ''
  taskIdentity.value = { request_model: props.requestModel, upstream_model: primary.value.model, expected_model_id: primary.value.expected_model_id }
  taskTerminal = false
  taskStatus.value = undefined
  taskSnapshot.value = undefined
  admissionRejected = false
  outputTruncated.value = false
  lastVersion = 0
  active.value = true
  started.value = true
  saved.value = null
  failure.value = ''
  admissionNotice.value = ''
  result.value = undefined
  cards.value = Array.from({ length: 3 }, () => ({ state: 'notRun' }))
  activeTab.value = 'overview'
  await subscribe(generation, true)
}
</script>

<template>
  <BaseDialog :show="show" :title="text('detailsTitle')" :close-on-escape="openHelp.size === 0" width="wide" :max-width="880" @close="close">
    <div class="intelligence-details min-w-0 space-y-4 text-sm text-gray-800 dark:text-gray-200" data-testid="intelligence-test-dialog">
      <div class="min-w-0 space-y-2" data-testid="intelligence-context">
        <div class="flex min-w-0 items-center gap-2 rounded-lg border border-gray-200 bg-gray-50/70 px-3 py-2 dark:border-dark-600 dark:bg-dark-900/40">
          <Icon v-if="account?.name" name="user" size="sm" class="shrink-0 text-gray-400 dark:text-gray-500" aria-hidden="true" />
          <span v-if="account?.name" class="min-w-0 flex-1 truncate text-xs font-medium text-gray-600 dark:text-gray-300" :title="account.name" data-testid="intelligence-account-context">{{ account.name }}</span>
          <span v-if="account?.name" aria-hidden="true" class="shrink-0 text-gray-300 dark:text-dark-500">·</span>
          <span class="min-w-0 max-w-[58%] truncate rounded-md bg-primary-50 px-2 py-1 text-xs font-semibold text-primary-700 dark:bg-primary-900/30 dark:text-primary-300" :title="displayedRequestModel" data-testid="intelligence-model-context">{{ displayedRequestModel }}</span>
        </div>
        <label v-if="currentTargets.length > 1" class="flex min-w-0 items-center gap-2 rounded-lg border border-gray-200 px-3 py-2 text-xs dark:border-dark-600">
          <span class="shrink-0 text-gray-500 dark:text-gray-400">{{ text('upstreamModel') }}</span>
          <select v-model="route" class="input min-w-0 flex-1 !py-1 text-xs" :disabled="running" data-testid="intelligence-route"><option disabled value="">{{ text('selectRoute') }}</option><option v-for="target in currentTargets" :key="target.model" :value="target.model">{{ target.model }}</option></select>
        </label>
      </div>
      <div class="sticky top-0 z-10 bg-white pt-1 dark:bg-dark-800">
        <div ref="tabs" role="tablist" :aria-label="text('detailsTitle')" class="flex border-b border-gray-200 dark:border-dark-600" @keydown="navigateTabs">
          <button v-for="tab in (['overview', 'history'] as const)" :id="`intelligence-tab-${tab}`" :key="tab" type="button" role="tab" :aria-selected="activeTab === tab" aria-controls="intelligence-panel" :tabindex="activeTab === tab ? 0 : -1" :data-testid="`intelligence-tab-${tab}`" class="min-w-0 flex-1 border-b-2 px-3 py-2.5 font-medium focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500" :class="activeTab === tab ? 'border-primary-500 text-primary-700 dark:text-primary-400' : 'border-transparent text-gray-500 dark:text-gray-400'" @click="openTab(tab)">{{ text(tab === 'overview' ? 'overview' : 'historyTab') }}<template v-if="tab === 'history'"> ({{ history.length }})</template></button>
        </div>
      </div>
      <div v-for="source in linkedSources" :key="source.group_id" role="group" :aria-label="t(`admin.accounts.intelligence.${source.blocked ? 'linkedBlocked' : 'linkedResult'}`, { model: source.request_model })" class="flex min-w-0 items-center gap-2 text-xs" :class="source.blocked && 'text-red-700 dark:text-red-400'" data-testid="intelligence-linked-summary">
        <div class="flex min-w-0 items-center gap-2" data-testid="intelligence-linked-models">
          <template v-if="linkedTriggerModel(source) !== source.request_model">
            <span class="min-w-0 truncate rounded-md bg-gray-100 px-2 py-1 font-medium dark:bg-dark-700" :title="linkedTriggerModel(source)">{{ linkedTriggerModel(source) }}</span>
            <svg class="h-3.5 w-3.5 shrink-0 text-gray-400" role="img" :aria-label="linkedTask(source)?.trigger_request_model ? t('admin.accounts.intelligence.linkedTrigger', { trigger: linkedTriggerModel(source), model: source.request_model }) : t('admin.accounts.intelligence.linkedResult', { model: source.request_model })" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.5"><path d="M4 10h12m-5-5 5 5-5 5" stroke-linecap="round" stroke-linejoin="round" /></svg>
          </template>
          <button v-if="!source.is_member" type="button" class="min-w-0 truncate rounded-md bg-primary-50 px-2 py-1 font-medium text-primary-700 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 dark:bg-primary-900/30 dark:text-primary-300" :title="t('admin.accounts.intelligence.viewSource', { model: source.request_model })" data-testid="intelligence-view-source" @click="emit('open-source', source.request_model, source.upstream_model)">{{ source.request_model }}</button>
          <span v-else class="min-w-0 truncate rounded-md bg-primary-50 px-2 py-1 font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300" :title="source.request_model">{{ source.request_model }}</span>
        </div>
        <HelpTooltip :key="`linked-${source.group_id}-${presentationKey}`" :content="linkedInfo(source)" trigger="both" interactive constrain-to-viewport trigger-class="inline-flex shrink-0 items-center" @visibility-change="helpVisibility(`linked-${source.group_id}`, $event)">
          <template #trigger="{ expanded, tooltipId, toggle, close: closeInfo }"><button :id="`${tooltipId}-trigger`" type="button" class="inline-flex min-h-6 min-w-6 shrink-0 items-center justify-center rounded text-gray-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 dark:text-gray-400" :class="linkedConfigurationChanged(source) && 'text-amber-700 dark:text-amber-400'" :aria-label="t('admin.accounts.intelligence.linkedModelInfo', { model: source.request_model })" aria-haspopup="dialog" :aria-controls="tooltipId" :aria-expanded="expanded" :aria-describedby="expanded ? tooltipId : undefined" data-testid="intelligence-linked-info" @click.stop="toggle" @keydown.esc="dismissLinkedInfo($event, expanded, closeInfo)"><svg class="h-4 w-4" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg></button></template>
        </HelpTooltip>
      </div>
      <p v-if="taskSnapshot?.snapshot_expired" role="status" data-testid="intelligence-snapshot-expired">{{ text('linkedSnapshotExpired') }}</p>
      <p v-if="policyTarget?.blocked" role="status" class="text-xs text-amber-700 dark:text-amber-400" data-testid="intelligence-active-restriction">{{ cooldownUntil ? t('admin.accounts.intelligence.degradedUntil', { time: cooldownUntil }) : text('degradedRestricted') }}</p>
      <p v-if="eligibility" role="status" data-testid="intelligence-ineligible">{{ diagnostic(eligibility) }}</p>
      <p v-if="!summary && primary?.mapping_warning" role="status">{{ diagnostic(primary.mapping_warning) }}</p>
      <p v-if="admissionNotice" role="status" data-testid="intelligence-admission">{{ diagnostic(admissionNotice) }}</p>
      <p v-if="connection" role="status" class="text-xs text-gray-500" data-testid="intelligence-connection">{{ text(connection) }}</p>
      <p v-if="running" class="font-semibold text-blue-700 dark:text-blue-300" role="status" data-testid="intelligence-progress">{{ text('detecting') }}<template v-if="localRun?.index && localRun?.total"> · {{ localRun.index }}/{{ localRun.total }}</template></p>
      <p v-if="taskIdentity && !viewingHistory && (!summary || !summary.upstream_model)" class="break-all text-xs" data-testid="intelligence-task-identity"><template v-if="taskIdentity.upstream_model !== displayedRequestModel">{{ text('upstreamModel') }}: {{ taskIdentity.upstream_model }}</template><template v-if="taskIdentity.expected_model_id && ![displayedRequestModel, taskIdentity.upstream_model].includes(taskIdentity.expected_model_id)"> · {{ text('expectedModel') }}: {{ taskIdentity.expected_model_id }}</template></p>
      <div id="intelligence-panel" role="tabpanel" :aria-labelledby="`intelligence-tab-${activeTab}`" :data-testid="`intelligence-panel-${activeTab}`" tabindex="0" class="min-w-0 gap-4 focus:outline-none" :class="viewingHistory ? 'grid md:grid-cols-[200px_minmax(0,1fr)]' : ''">
        <aside v-if="viewingHistory" class="min-w-0 space-y-2" data-testid="intelligence-history">
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ text('historySummaryOnly') }}</p>
          <p v-if="!history.length" class="rounded-lg border border-dashed border-gray-200 p-4 text-xs text-gray-500 dark:border-dark-600" data-testid="intelligence-history-empty">{{ text(!historyView.available ? 'historyUnavailable' : 'historyEmpty') }}</p>
          <button v-for="{ item, key } in reversedHistory" :key="key" type="button" :aria-pressed="selectedRoundKey === key" :data-round-key="key" class="block w-full space-y-1 rounded-lg border p-2.5 text-left text-xs focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500" :class="selectedRoundKey === key ? 'border-primary-400 bg-primary-50 dark:border-primary-500 dark:bg-primary-900/20' : 'border-gray-200 hover:bg-gray-50 dark:border-dark-600 dark:hover:bg-dark-700'" data-testid="intelligence-history-item" @click="selectHistory(item, key)">
            <span class="block text-gray-500 dark:text-gray-400">{{ checkedAt(item.checked_at) }}</span><span class="block font-semibold" :class="intelligenceResultView(item).conclusion === 'prediction_only' ? 'text-gray-600 dark:text-gray-400' : intelligenceResultView(item).conclusion === 'match' ? 'text-emerald-700 dark:text-emerald-400' : intelligenceResultView(item).conclusion === 'mismatch' ? 'text-red-700 dark:text-red-400' : 'text-amber-700 dark:text-amber-400'">{{ text(intelligenceResultView(item).label) }}</span><span v-if="item.prediction" class="block break-all">{{ item.prediction }}</span>
          </button>
        </aside>
        <div class="min-w-0 space-y-4">
          <p v-if="viewingHistory && historyMissing" role="status" class="rounded-lg bg-amber-50 p-3 text-xs text-amber-800 dark:bg-amber-900/20 dark:text-amber-300" data-testid="intelligence-history-missing">{{ text('historyMissing') }}</p>
          <p v-if="taskEnded && !viewingHistory" role="status" class="font-semibold" data-testid="intelligence-task-status">{{ text(intelligenceTaskStatusLabel(taskSnapshot)) }}</p>
          <p v-if="taskEnded && !viewingHistory && !summary && adapter?.id === 'lm-detector'" role="status" data-testid="intelligence-no-conclusion">{{ text('lmDetector.unknown') }}</p>
          <p v-if="outputTruncated && !viewingHistory" role="status" class="text-xs text-amber-700 dark:text-amber-400" data-testid="intelligence-truncated">{{ text('outputTruncated') }}</p>
          <p v-if="failure && !viewingHistory && !taskConclusion" role="alert" class="text-amber-700 dark:text-amber-400" data-testid="intelligence-failure">{{ diagnostic(failure) }}</p>
          <p v-if="saved === false && !viewingHistory && !taskSnapshot?.snapshot_expired" role="status" class="text-xs text-amber-700 dark:text-amber-400" data-testid="intelligence-save-status">{{ text('notSaved') }}</p>
          <p v-if="!summary && !started && !viewingHistory" class="rounded-xl border border-dashed border-gray-200 p-6 text-center text-gray-500 dark:border-dark-600" data-testid="intelligence-overview-empty">{{ text(!historyView.available ? 'historyUnavailable' : 'pending') }}</p>
          <p v-if="showCurrentPolicy && currentPolicy" class="text-xs font-semibold" data-testid="intelligence-current-result">{{ text('currentVerdict') }}: {{ text(intelligenceResultView(currentPolicy).label) }}<template v-if="intelligenceResultView(currentPolicy, locale).confidence !== undefined"> · {{ intelligenceResultView(currentPolicy, locale).confidence }}</template></p>
          <IntelligenceResultView v-if="summary" :key="`result-${presentationKey}`" :result="summary" :context-model="displayedRequestModel" :heading="viewingHistory ? 'selectedRound' : started ? 'currentRound' : 'latestRound'" :ending-reason="summaryReason" :show-samples="viewingHistory || !started" @help-visibility-change="helpVisibility">
            <template #technical>
              <p v-if="taskSnapshot && !viewingHistory" class="mt-2 text-gray-500 dark:text-gray-400" data-testid="intelligence-task-source">{{ text(intelligenceTaskSourceLabel(taskSnapshot.source)) }}</p>
              <section class="mt-3 space-y-2 border-t border-gray-200 pt-3 dark:border-dark-600" data-testid="intelligence-current-status">
                <h3 class="font-semibold text-gray-500 dark:text-gray-400">{{ text('currentPolicy') }}</h3>
                <p>{{ text(running ? 'detecting' : history.length || started || primary?.last_attempt_at ? 'idle' : 'pending') }}</p>
                <p>{{ text('detectionMode') }}: {{ sourceModel?.mode ? text(`modes.${sourceModel.mode}`) : text('modePending') }}</p>
                <p data-testid="intelligence-restriction" :class="policyTarget?.blocked ? 'text-red-700 dark:text-red-400' : ''">{{ policyTarget?.blocked ? (cooldownUntil ? t('admin.accounts.intelligence.degradedUntil', { time: cooldownUntil }) : text('degradedRestricted')) : text('notDegradedRestricted') }}</p>
              </section>
            </template>
          </IntelligenceResultView>
          <details v-if="started && !taskSnapshot?.snapshot_expired" v-show="!viewingHistory" :open="running || samplesOpen" class="group min-w-0 space-y-3 rounded-xl border border-gray-200 p-3 dark:border-dark-600" data-testid="intelligence-samples" @toggle="samplesOpen = ($event.target as HTMLDetailsElement).open">
            <summary class="flex items-center justify-between gap-2 font-semibold" :class="!running && 'cursor-pointer'" :aria-disabled="running || undefined" @click="running && $event.preventDefault()">{{ text('currentSamples') }}<svg v-if="!running" class="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" viewBox="0 0 20 20" fill="currentColor"><path d="m7 4 6 6-6 6" /></svg></summary>
            <IntelligenceSampleProgress :samples="cards.map((card, index) => ({ ...card, index: index + 1, status: card.state }))" />
          </details>
          <details v-if="!summary" :key="`policy-${presentationKey}`" class="group text-xs" data-testid="intelligence-policy-details">
            <summary class="flex cursor-pointer items-center justify-between gap-2 font-medium">{{ text('technicalInfo') }}<svg class="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" aria-hidden="true" viewBox="0 0 20 20" fill="currentColor"><path d="m7 4 6 6-6 6" /></svg></summary>
            <section class="mt-2 space-y-2" data-testid="intelligence-current-status">
              <h3 class="font-semibold">{{ text('currentPolicy') }}</h3>
              <p>{{ text('detectionMode') }}: {{ sourceModel?.mode ? text(`modes.${sourceModel.mode}`) : text('modePending') }}</p>
              <p data-testid="intelligence-restriction" :class="policyTarget?.blocked ? 'text-red-700 dark:text-red-400' : ''">{{ policyTarget?.blocked ? (cooldownUntil ? t('admin.accounts.intelligence.degradedUntil', { time: cooldownUntil }) : text('degradedRestricted')) : text('notDegradedRestricted') }}</p>
            </section>
          </details>
        </div>
      </div>
    </div>
    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-3" data-testid="intelligence-actions">
        <div class="min-w-0 flex-1">
          <HelpTooltip :key="`actions-${presentationKey}`" :content="text(linkedSource ? 'linkedCancelHint' : 'cancelHint')" trigger="both" interactive constrain-to-viewport trigger-class="inline-flex items-center" @visibility-change="helpVisibility('actions', $event)">
            <template #trigger="{ expanded, tooltipId, toggle }"><button :id="`${tooltipId}-trigger`" type="button" class="inline-flex min-h-6 min-w-6 items-center justify-center rounded text-gray-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500" :aria-label="text(linkedSource ? 'linkedCancelHint' : 'cancelHint')" aria-haspopup="dialog" :aria-controls="tooltipId" :aria-expanded="expanded" :aria-describedby="expanded ? tooltipId : undefined" data-testid="intelligence-actions-info" @click.stop="toggle"><svg class="h-4 w-4" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg></button></template>
          </HelpTooltip>
        </div>
        <button v-if="taskId && !taskTerminal" type="button" :disabled="cancelling" class="btn btn-danger shrink-0" data-testid="intelligence-cancel" @click="cancel">{{ text(linkedSource ? 'cancelRound' : 'cancel') }}</button>
        <button v-if="!linkedSources.length || linkedSource || primary?.mode" type="button" class="btn btn-primary shrink-0" :disabled="refreshing || running || !!eligibility" data-testid="intelligence-start" @click="start">{{ text(running ? 'detecting' : history.length || started || period ? 'restart' : 'start') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>
<style scoped>
.intelligence-details :deep(summary) { list-style: none; }
.intelligence-details :deep(summary::-webkit-details-marker) { display: none; }
</style>
