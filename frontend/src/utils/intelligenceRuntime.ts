import { computed, onScopeDispose, reactive, ref, watch } from 'vue'
import type { IntelligenceEngine, IntelligenceLinkedSource, IntelligenceModelStatus, IntelligenceTaskSnapshot } from '@/types'
import { activeIntelligenceEngine, findIntelligenceEngine, onIntelligenceEngineChange } from './intelligenceEngine'

// Task ownership outlives configuration changes and the dialog. Task-specific
// completion, replacement or a bounded lease releases it; observation teardown never does.
export interface IntelligenceRun {
  index?: number
  total?: number
  external?: boolean
  pending?: boolean
  taskId?: string
  requestModel?: string
  upstreamModel?: string
  linkedSource?: Pick<IntelligenceLinkedSource, 'group_id' | 'request_model' | 'upstream_model'>
  linkedGroupId?: string | null
}
const runs = reactive(new Map<string, IntelligenceRun>())
const runTimers = new WeakMap<IntelligenceRun, ReturnType<typeof setTimeout>>()
const projectionDeadlines = new WeakMap<IntelligenceModelStatus, number>()
const terminalTasks = reactive(new Set<string>())
const discardedTasks = reactive(new Map<string, number>())
const discardedProjections = new WeakMap<IntelligenceModelStatus, string>()
const retainedDiscardedTasks = new Map<string, number>()
const discardLease = 600_000
const discardListeners = new Set<(snapshot: IntelligenceTaskSnapshot) => void>()
onIntelligenceEngineChange(() => {
  for (const run of runs.values()) clearTimeout(runTimers.get(run))
  runs.clear()
  terminalTasks.clear()
  discardedTasks.clear()
  retainedDiscardedTasks.clear()
})
const terminalKey = (accountId: number, taskId: string, upstream: string, engine = activeIntelligenceEngine.value || 'lm-detector') => JSON.stringify([accountId, engine, taskId, upstream])
const discardedKey = (accountId: number, taskId: string, engine = activeIntelligenceEngine.value || 'lm-detector') => JSON.stringify([accountId, engine, taskId])
/** Discarded task identities carry no samples or results and also cover linked aliases. */
export function isIntelligenceTaskDiscarded(accountId: number, taskId?: string, engine?: IntelligenceEngine) {
  if (!taskId) return false
  const key = discardedKey(accountId, taskId, engine)
  const expiry = discardedTasks.get(key)
  const retained = retainedDiscardedTasks.has(key)
  if (expiry !== undefined && expiry <= Date.now() && !retained) discardedTasks.delete(key)
  return expiry !== undefined && (expiry > Date.now() || retained)
}
const isDiscardedProjection = (accountId: number, model: IntelligenceModelStatus, taskId = model.task_id) => !!taskId && discardedProjections.get(model) === discardedKey(accountId, taskId)
export function onIntelligenceTaskDiscard(listener: (snapshot: IntelligenceTaskSnapshot) => void) {
  discardListeners.add(listener)
  return () => discardListeners.delete(listener)
}
/** A task-specific terminal or expiry must not release a replacement task. */
export function releaseIntelligenceRun(accountId: number, taskId: string, upstream: string) {
  const key = JSON.stringify([accountId, upstream])
  const run = runs.get(key)
  if (run?.taskId !== taskId) return
  clearTimeout(runTimers.get(run))
  runs.delete(key)
}
/** A verified terminal snapshot supersedes a stale running projection. */
export function recordIntelligenceTerminal(snapshot: IntelligenceTaskSnapshot) {
  if (!['completed', 'failed', 'cancelled'].includes(snapshot.status) || !findIntelligenceEngine(snapshot.engine) || (activeIntelligenceEngine.value && snapshot.engine !== activeIntelligenceEngine.value)) return
  if (!snapshot.task_id || !Number.isSafeInteger(snapshot.version) || snapshot.version < 1 || (snapshot.discarded !== undefined && typeof snapshot.discarded !== 'boolean') || (snapshot.discarded === true && snapshot.status !== 'completed')) return
  terminalTasks.add(terminalKey(snapshot.account_id, snapshot.task_id, snapshot.upstream_model, snapshot.engine))
  while (terminalTasks.size > 256) terminalTasks.delete(terminalTasks.values().next().value!)
  if (snapshot.discarded === true) {
    const key = discardedKey(snapshot.account_id, snapshot.task_id, snapshot.engine)
    const first = !isIntelligenceTaskDiscarded(snapshot.account_id, snapshot.task_id, snapshot.engine)
    discardedTasks.set(key, Date.now() + discardLease)
    for (const [taskKey, expiry] of discardedTasks) if (expiry <= Date.now() && !retainedDiscardedTasks.has(taskKey)) discardedTasks.delete(taskKey)
    for (const [runKey, run] of runs) {
      if (JSON.parse(runKey)[0] !== snapshot.account_id || run.taskId !== snapshot.task_id) continue
      clearTimeout(runTimers.get(run))
      runs.delete(runKey)
    }
    if (first) for (const listener of discardListeners) listener(snapshot)
  } else releaseIntelligenceRun(snapshot.account_id, snapshot.task_id, snapshot.upstream_model)
}
// A stale page snapshot cannot keep a target disabled beyond its lease. This is
// a local expiry timer, not polling; opening details refreshes the server view.
export function useIntelligenceProjection(models: () => IntelligenceModelStatus[], onExpire?: () => void, accountId?: () => number | undefined) {
  const now = ref(Date.now())
  let timer: ReturnType<typeof setTimeout> | undefined
  const deadline = (model: IntelligenceModelStatus) => {
    const expiry = Date.parse(model.running_until || '')
    if (Number.isFinite(expiry)) return expiry
    if (!projectionDeadlines.has(model)) projectionDeadlines.set(model, Date.now() + 600_000)
    return projectionDeadlines.get(model)!
  }
  const heldTasks = new Set<string>()
  const taskReferences = () => new Set(models().flatMap(model => [model.task_id, ...(model.linked_sources || []).map(source => source.period?.task_id)]).filter((id): id is string => !!id))
  function releaseTask(key: string) {
    heldTasks.delete(key)
    const remaining = (retainedDiscardedTasks.get(key) || 1) - 1
    if (remaining) retainedDiscardedTasks.set(key, remaining)
    else {
      retainedDiscardedTasks.delete(key)
      if ((discardedTasks.get(key) || Infinity) <= Date.now()) discardedTasks.delete(key)
    }
  }
  function retainTasks() {
    const owner = accountId?.()
    const references = taskReferences()
    const keys = new Set(owner ? [...references].map(taskId => discardedKey(owner, taskId)) : [])
    for (const key of heldTasks) if (!keys.has(key)) releaseTask(key)
    if (!owner) return
    for (const taskId of references) {
      const key = discardedKey(owner, taskId)
      if (!heldTasks.has(key) && isIntelligenceTaskDiscarded(owner, taskId)) {
        heldTasks.add(key)
        retainedDiscardedTasks.set(key, (retainedDiscardedTasks.get(key) || 0) + 1)
      }
    }
  }
  const stopDiscard = onIntelligenceTaskDiscard(snapshot => {
    if (accountId?.() !== snapshot.account_id) return
    retainTasks()
    for (const model of models()) {
      if (model.task_id === snapshot.task_id) discardedProjections.set(model, discardedKey(snapshot.account_id, snapshot.task_id, snapshot.engine))
    }
  })
  const discarded = (model: IntelligenceModelStatus) => {
    const owner = accountId?.()
    if (!owner || !model.task_id) return false
    if (isIntelligenceTaskDiscarded(owner, model.task_id)) discardedProjections.set(model, discardedKey(owner, model.task_id))
    return isDiscardedProjection(owner, model)
  }
  const running = computed(() => models().filter(model => model.running && deadline(model) > now.value && !discarded(model) && !(accountId?.() && model.task_id && terminalTasks.has(terminalKey(accountId()!, model.task_id, model.model)))))
  function schedule() {
    clearTimeout(timer)
    retainTasks()
    now.value = Date.now()
    const expires = Math.min(...running.value.map(deadline))
    if (Number.isFinite(expires)) timer = setTimeout(() => { schedule(); onExpire?.() }, Math.max(1, expires - Date.now()))
  }
  watch(() => [models(), accountId?.()], schedule, { immediate: true, deep: true })
  onScopeDispose(() => { clearTimeout(timer); stopDiscard(); for (const key of heldTasks) releaseTask(key) })
  return running
}
export function intelligenceRunKey(accountId: number, model: IntelligenceModelStatus): string {
  return JSON.stringify([accountId, model.model])
}
export function intelligenceRun(accountId: number | undefined, model: IntelligenceModelStatus | undefined) {
  return accountId && model ? runs.get(intelligenceRunKey(accountId, model)) : undefined
}
export function intelligenceRunForUpstream(accountId: number, upstreamModel?: string) {
  return upstreamModel ? runs.get(JSON.stringify([accountId, upstreamModel])) : undefined
}
export function intelligenceRunForRequest(accountId: number, requestModel: string) {
  const matching = [...runs.entries()].filter(([key, run]) => JSON.parse(key)[0] === accountId && run.requestModel === requestModel && !!run.taskId)
  return matching.length === 1 ? matching[0]![1] : undefined
}
/** Only a confirmed group identity can share admission before the task is known. */
export function intelligenceRunForLinkedSource(accountId: number | undefined, source: IntelligenceRun['linkedSource']) {
  if (!accountId || !source) return undefined
  const matching = [...runs.entries()].filter(([key, run]) => JSON.parse(key)[0] === accountId && run.linkedSource?.group_id === source.group_id && run.linkedSource.request_model === source.request_model && run.linkedSource.upstream_model === source.upstream_model && (run.pending || run.taskId && run.requestModel === source.request_model && run.upstreamModel === source.upstream_model))
  return matching.length === 1 ? matching[0]![1] : undefined
}
export function reconcileIntelligenceRuns(accountId: number | undefined, models: IntelligenceModelStatus[], available = true) {
  if (!accountId || !available) return
  for (const [key, run] of runs) {
    const [owner, upstream] = JSON.parse(key)
    if (owner === accountId && !run.taskId && !models.some(model => model.model === upstream && !model.require_compact && model.paused_reason !== 'compact_unsupported')) {
      clearTimeout(runTimers.get(run))
      runs.delete(key)
    }
  }
  for (const model of models) {
    if (isIntelligenceTaskDiscarded(accountId, model.task_id) || isDiscardedProjection(accountId, model)) continue
    const key = intelligenceRunKey(accountId, model)
    const run = runs.get(key)
    // Account projections carry no freshness/version proof. Once bound, only a
    // task terminal, a running replacement or the bounded lease releases ownership.
    if (run && ((!model.running && !run.pending && !run.taskId) || (model.running && model.task_id && run.taskId && model.task_id !== run.taskId))) runs.delete(key)
  }
}
export function beginIntelligenceRun(accountId: number, model: IntelligenceModelStatus, taskId?: string, linkedSource?: IntelligenceRun['linkedSource']) {
  if (taskId && (isIntelligenceTaskDiscarded(accountId, taskId) || isDiscardedProjection(accountId, model, taskId))) return undefined
  let key = intelligenceRunKey(accountId, model)
  const existing = runs.get(key)
  if (existing && (!taskId || (existing.taskId && existing.taskId !== taskId))) return undefined
  if (!existing) runs.set(key, { pending: !taskId, requestModel: model.request_model || model.model, upstreamModel: taskId ? undefined : model.model, linkedSource: linkedSource ? { group_id: linkedSource.group_id, request_model: linkedSource.request_model, upstream_model: linkedSource.upstream_model } : undefined })
  const run = runs.get(key)!
  if (taskId) { run.taskId = taskId; run.pending = false }
  const expireAfter = (delay: number) => {
    clearTimeout(runTimers.get(run))
    runTimers.set(run, setTimeout(() => { if (runs.get(key) === run) runs.delete(key) }, delay))
  }
  expireAfter(taskId ? 600_000 : 30_000)
  return {
    current() { return runs.get(key) === run },
    bind(id: string, requestModel: string, upstreamModel: string, linkedGroupId?: string | null) {
      if (runs.get(key) !== run) return
      if (isIntelligenceTaskDiscarded(accountId, id) || isDiscardedProjection(accountId, model, id)) {
        if (!run.taskId || run.taskId === id) {
          clearTimeout(runTimers.get(run))
          runs.delete(key)
        }
        return
      }
      if (run.taskId && (run.taskId !== id || (run.upstreamModel && run.upstreamModel !== upstreamModel))) return
      const actualKey = JSON.stringify([accountId, upstreamModel])
      if (actualKey !== key) {
        clearTimeout(runTimers.get(run))
        runs.delete(key)
        key = actualKey
        if (runs.has(key)) return
        runs.set(key, run)
      }
      if (run.linkedSource && (run.linkedSource.request_model !== requestModel || run.linkedSource.upstream_model !== upstreamModel || linkedGroupId !== undefined && run.linkedSource.group_id !== linkedGroupId)) delete run.linkedSource
      if (linkedGroupId !== undefined) run.linkedGroupId = linkedGroupId
      run.pending = false
      expireAfter(600_000)
      run.taskId = id
      run.requestModel = requestModel
      run.upstreamModel = upstreamModel
      run.external = false
    },
    progress(index: number, total: number) {
      if (runs.get(key) === run && Number.isInteger(index) && Number.isInteger(total) && index > 0 && index <= total) {
        run.index = index
        run.total = total
      }
    },
    busy() {
      run.pending = false
      run.external = true
      delete run.index
      delete run.total
      expireAfter(600_000)
    },
    finish() {
      if (runs.get(key) !== run || run.external) return
      clearTimeout(runTimers.get(run))
      runs.delete(key)
    }
  }
}
