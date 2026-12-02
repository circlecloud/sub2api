import { shallowRef, watch, type ShallowRef } from 'vue'
import { getById, observeIntelligence } from '@/api/admin/accounts'
import { beginIntelligenceRun, intelligenceRunForRequest, intelligenceRunForUpstream, isIntelligenceTaskDiscarded, onIntelligenceTaskDiscard, recordIntelligenceTerminal, releaseIntelligenceRun } from './intelligenceRuntime'
import type { Account, IntelligenceLinkedSource, IntelligenceTaskSnapshot } from '@/types'
import { activeIntelligenceEngine, findIntelligenceEngine, onIntelligenceEngineChange } from './intelligenceEngine'
import { intelligenceLinkedSources, intelligencePeriodSnapshot, intelligenceRuntimeModels, intelligenceSnapshotForRequest } from './intelligenceHistory'

export type IntelligenceObservationState = 'loading' | 'connecting' | 'connected' | 'reconnecting' | 'unavailable' | 'terminal' | 'ended'
export interface IntelligenceObserverOptions {
  accountId: number
  requestModel: string
  upstreamModel?: string
  taskId?: string
  initialSnapshot?: IntelligenceTaskSnapshot
  linkedSource?: IntelligenceLinkedSource
  onAccount?: (account: Account) => void
  onTerminalPending?: (snapshot: IntelligenceTaskSnapshot) => void
  onTerminal?: (snapshot: IntelligenceTaskSnapshot, account?: Account) => void
}
export interface IntelligenceObserver {
  state: Readonly<ShallowRef<IntelligenceObservationState>>
  snapshot: Readonly<ShallowRef<IntelligenceTaskSnapshot | undefined>>
  account: Readonly<ShallowRef<Account | undefined>>
  retry: () => void
  release: () => void
}

const accountRequests = new Map<number, Promise<Account>>()
/** Only concurrent reads are cached; a later refresh always checks the server. */
export function refreshIntelligenceAccount(accountId: number): Promise<Account> {
  const existing = accountRequests.get(accountId)
  if (existing) return existing
  const request = getById(accountId).finally(() => {
    if (accountRequests.get(accountId) === request) accountRequests.delete(accountId)
  })
  accountRequests.set(accountId, request)
  return request
}

/** A terminal result needs a read initiated after it, not an older discovery. */
async function refreshTerminalAccount(accountId: number): Promise<Account> {
  const previous = accountRequests.get(accountId)
  if (previous) {
    try { await previous } catch { /* A failed earlier read does not replace the terminal refresh. */ }
  }
  return refreshIntelligenceAccount(accountId)
}

interface Listener {
  update: (entry: Entry) => void
  expired: (taskId: string) => void
  pending: (snapshot: IntelligenceTaskSnapshot) => void
  terminal: (snapshot: IntelligenceTaskSnapshot, account?: Account, committed?: boolean) => void
}
interface Entry {
  key: string
  accountId: number
  taskId: string
  upstreamModel: string
  requestModel: string
  linkedGroupId?: string
  state: IntelligenceObservationState
  snapshot?: IntelligenceTaskSnapshot
  listeners: Set<Listener>
  generation: number
  controller?: AbortController
  timer?: ReturnType<typeof setTimeout>
  terminalAccount?: Account
  terminalReady?: boolean
  expired?: boolean
}
const entries = new Map<string, Entry>()
// Closing a tooltip releases the stream immediately; a short, bounded cache
// preserves its last snapshot when focus moves to the details dialog.
const snapshots = new Map<string, { value: IntelligenceTaskSnapshot; expires: number }>()
onIntelligenceTaskDiscard(snapshot => {
  const key = JSON.stringify([snapshot.account_id, snapshot.task_id])
  snapshots.delete(key)
  const entry = entries.get(key)
  if (entry) acceptSnapshot(entry, snapshot)
})
onIntelligenceEngineChange(() => {
  for (const entry of entries.values()) { stop(entry); entry.listeners.clear() }
  entries.clear()
  snapshots.clear()
  accountRequests.clear()
})
function cachedSnapshot(key: string) {
  for (const [cachedKey, cached] of snapshots) {
    if (cached.expires <= Date.now()) snapshots.delete(cachedKey)
  }
  return snapshots.get(key)?.value
}
function remember(entry: Entry) {
  if (!entry.snapshot || entry.expired || entry.snapshot.discarded === true || isIntelligenceTaskDiscarded(entry.accountId, entry.taskId, entry.snapshot.engine)) return
  cachedSnapshot(entry.key)
  snapshots.delete(entry.key)
  snapshots.set(entry.key, { value: entry.snapshot, expires: Date.now() + 60_000 })
  while (snapshots.size > 32) snapshots.delete(snapshots.keys().next().value!)
}
const expiredReasons = new Set(['task_expired', 'task_not_found', 'not_found'])
const unavailableReasons = new Set(['execution_unavailable', 'forbidden', 'unauthorized'])
const notify = (entry: Entry) => {
  for (const listener of [...entry.listeners]) {
    if (entry.listeners.has(listener)) listener.update(entry)
  }
}
function stop(entry: Entry) {
  ++entry.generation
  clearTimeout(entry.timer)
  entry.timer = undefined
  entry.controller?.abort()
  entry.controller = undefined
}
function expire(entry: Entry) {
  stop(entry)
  releaseIntelligenceRun(entry.accountId, entry.taskId, entry.upstreamModel)
  entry.expired = true
  snapshots.delete(entry.key)
  entry.state = 'unavailable'
  notify(entry)
  for (const listener of [...entry.listeners]) {
    if (entry.listeners.has(listener)) listener.expired(entry.taskId)
  }
}
async function complete(entry: Entry) {
  stop(entry)
  entry.state = 'terminal'
  const snapshot = entry.snapshot!
  // Reserve delivery before publishing runtime changes can remove a running view.
  // An accepted terminal owns its account refresh independently of observation.
  const recipients = [...entry.listeners]
  for (const listener of recipients) listener.pending(snapshot)
  const refresh = refreshTerminalAccount(entry.accountId)
  recordIntelligenceTerminal(snapshot)
  notify(entry)
  try {
    const updated = await refresh
    if (entry.snapshot !== snapshot) return
    if (updated.id === entry.accountId) entry.terminalAccount = updated
  } catch { /* The terminal snapshot remains authoritative. */ }
  if (entry.snapshot !== snapshot) return
  entry.terminalReady = true
  for (const listener of new Set([...recipients, ...entry.listeners])) listener.terminal(snapshot, entry.terminalAccount, recipients.includes(listener))
  if (!entry.listeners.size) {
    remember(entry)
    if (entries.get(entry.key) === entry) entries.delete(entry.key)
  }
}
function acceptSnapshot(entry: Entry, snapshot: IntelligenceTaskSnapshot) {
  if (!findIntelligenceEngine(snapshot.engine) || (activeIntelligenceEngine.value && snapshot.engine !== activeIntelligenceEngine.value)) return
  if (snapshot.account_id !== entry.accountId || snapshot.task_id !== entry.taskId || !Number.isSafeInteger(snapshot.version) || snapshot.version < 1) return
  if (!['running', 'completed', 'failed', 'cancelled'].includes(snapshot.status)) return
  if (snapshot.discarded !== undefined && typeof snapshot.discarded !== 'boolean') return
  if (snapshot.discarded === true ? snapshot.status !== 'completed' : isIntelligenceTaskDiscarded(snapshot.account_id, snapshot.task_id, snapshot.engine)) return
  if (snapshot.request_model !== entry.requestModel || (entry.linkedGroupId && (snapshot.linked_group_id !== entry.linkedGroupId || snapshot.upstream_model !== entry.upstreamModel))) return
  if (entry.snapshot?.linked_group_id !== undefined && snapshot.linked_group_id !== entry.snapshot.linked_group_id) return
  // Current routing is only a discovery hint. Once accepted, the task owns its
  // original identity, including when another alias now maps to this route.
  if (entry.snapshot && (snapshot.upstream_model !== entry.snapshot.upstream_model || snapshot.request_model !== entry.snapshot.request_model)) return
  const expiredReference = snapshot.discarded !== true && snapshot.snapshot_expired === true && !!snapshot.linked_group_id && snapshot.linked_group_id === (entry.linkedGroupId || entry.snapshot?.linked_group_id)
  const upgradesReference = entry.snapshot?.snapshot_expired === true && entry.snapshot.discarded !== true && snapshot.snapshot_expired !== true && snapshot.discarded !== true && snapshot.status !== 'running' && snapshot.engine === entry.snapshot.engine
  if (entry.state === 'terminal' && !upgradesReference || (!expiredReference && entry.snapshot && snapshot.version < entry.snapshot.version)) return
  if (!expiredReference && !upgradesReference && entry.snapshot?.version === snapshot.version) {
    entry.state = 'connected'
    notify(entry)
    return
  }
  if (upgradesReference) {
    entry.terminalReady = false
    entry.terminalAccount = undefined
  }
  entry.snapshot = snapshot.discarded === true ? { ...snapshot, samples: [], result: undefined, saved: false, next_allowed_at: undefined, snapshot_expired: undefined } : snapshot
  entry.upstreamModel = snapshot.upstream_model
  if (snapshot.status !== 'running') void complete(entry)
  else if (snapshot.snapshot_expired) {
    stop(entry)
    releaseIntelligenceRun(entry.accountId, entry.taskId, entry.upstreamModel)
    entry.state = 'unavailable'
    notify(entry)
  } else {
    beginIntelligenceRun(snapshot.account_id, { model: snapshot.upstream_model, request_model: snapshot.request_model, blocked: false, history: [] }, snapshot.task_id)?.bind(snapshot.task_id, snapshot.request_model, snapshot.upstream_model)
    entry.state = 'connected'
    notify(entry)
  }
}
async function connect(entry: Entry, attempt = 0) {
  stop(entry)
  const generation = entry.generation
  const controller = new AbortController()
  entry.controller = controller
  entry.state = attempt ? 'reconnecting' : 'connecting'
  notify(entry)
  const current = () => entry.generation === generation && entry.listeners.size > 0 && !controller.signal.aborted
  if (!current()) return
  let reason = ''
  try {
    await observeIntelligence(entry.accountId, entry.taskId, controller.signal, event => {
      if (!current()) return
      if (event.event === 'observation_error') {
        reason = event.data.reason
        if (expiredReasons.has(reason)) expire(entry)
        else {
          stop(entry)
          entry.state = 'unavailable'
          notify(entry)
        }
        return
      }
      if ((event.event === 'result' || event.event === 'done') && event.data.discarded === true && entry.snapshot?.status === 'running') {
        // A manual envelope on this stream inherits its verified task identity.
        acceptSnapshot(entry, { ...entry.snapshot, version: entry.snapshot.version + 1, status: 'completed', discarded: true, saved: false, samples: [], result: undefined, reason: event.data.reason })
        return
      }
      if (event.event !== 'snapshot') return
      acceptSnapshot(entry, event.data)
    })
  } catch (error) {
    reason = error instanceof Error ? error.message : ''
  }
  if (!current()) return
  entry.controller = undefined
  if (expiredReasons.has(reason)) { expire(entry); return }
  if (unavailableReasons.has(reason) || attempt >= 2) {
    entry.state = 'unavailable'
    notify(entry)
    return
  }
  entry.state = 'reconnecting'
  notify(entry)
  entry.timer = setTimeout(() => {
    if (current()) void connect(entry, attempt + 1)
  }, 1000 * (attempt + 1))
}

/** A handle owns only an observation reference, never the server-side task. */
export function acquireIntelligenceObserver(options: IntelligenceObserverOptions): IntelligenceObserver {
  const state = shallowRef<IntelligenceObservationState>('loading')
  const snapshot = shallowRef<IntelligenceTaskSnapshot>()
  const account = shallowRef<Account>()
  let released = false
  let generation = 0
  let entry: Entry | undefined
  let terminalNotified = ''
  let discoveryTimer: ReturnType<typeof setTimeout> | undefined
  const localRun = () => intelligenceRunForRequest(options.accountId, options.requestModel) || intelligenceRunForUpstream(options.accountId, options.upstreamModel)
  const stopLocalWatch = watch(() => [localRun()?.pending, localRun()?.taskId], () => {
    if (!released && !entry) void discover()
  })
  function retryPending() {
    clearTimeout(discoveryTimer)
    if (localRun()?.pending) discoveryTimer = setTimeout(() => void discover(), 1000)
  }
  function retryPeriod(nextAllowedAt?: string) {
    clearTimeout(discoveryTimer)
    const remaining = Date.parse(nextAllowedAt || '') - Date.now()
    discoveryTimer = setTimeout(() => void discover(), remaining > 0 ? Math.min(5000, remaining) : 5000)
  }
  const listener: Listener = {
    update(next) {
      if (released || entry !== next) return
      // Invalidate discovery reads before notifying reactive consumers. An older
      // account response must not detach this listener or replace a terminal.
      if (next.state === 'terminal') ++generation
      state.value = next.state
      snapshot.value = next.snapshot
      if (next.snapshot?.snapshot_expired && next.snapshot.status === 'running') retryPeriod(next.snapshot.next_allowed_at)
      else clearTimeout(discoveryTimer)
    },
    expired(taskId) { void discover(taskId) },
    pending(value) { options.onTerminalPending?.(value) },
    terminal(value, updated, committed = false) {
      if ((!committed && (released || entry?.taskId !== value.task_id)) || terminalNotified === value.task_id) return
      terminalNotified = value.task_id
      if (!released && updated) { account.value = updated; options.onAccount?.(updated) }
      options.onTerminal?.(value, updated)
    }
  }
  function detach() {
    if (!entry) return
    const previous = entry
    entry = undefined
    previous.listeners.delete(listener)
    if (!previous.listeners.size) {
      remember(previous)
      if (previous.state !== 'terminal' || previous.terminalReady) {
        stop(previous)
        if (entries.get(previous.key) === previous) entries.delete(previous.key)
      }
    }
  }
  function attach(taskId: string, upstreamModel = '', authorized?: IntelligenceTaskSnapshot, requestIdentity?: string) {
    const linkedSeed = options.linkedSource?.is_member ? intelligencePeriodSnapshot(options.accountId, options.requestModel, options.linkedSource, 'lm-detector') : undefined
    const candidate = authorized || options.initialSnapshot || (linkedSeed?.task_id === taskId ? linkedSeed : undefined)
    const seed = candidate?.account_id === options.accountId && candidate.task_id === taskId && intelligenceSnapshotForRequest(candidate, options.requestModel) ? candidate : undefined
    const requestModel = seed?.request_model || requestIdentity || options.requestModel
    const linkedGroupId = seed?.linked_group_id
    const key = JSON.stringify([options.accountId, taskId])
    const cached = cachedSnapshot(key)
    if (cached && seed && (cached.engine !== seed.engine || cached.request_model !== seed.request_model || cached.upstream_model !== seed.upstream_model || cached.linked_group_id !== seed.linked_group_id)) { state.value = 'unavailable'; return }
    const existing = entries.get(key)
    if (isIntelligenceTaskDiscarded(options.accountId, taskId, seed?.engine) || existing?.snapshot?.discarded === true) {
      detach()
      snapshots.delete(key)
      snapshot.value = undefined
      state.value = 'ended'
      return
    }
    if (existing && (existing.requestModel !== requestModel || linkedGroupId && existing.linkedGroupId && existing.linkedGroupId !== linkedGroupId)) { state.value = 'unavailable'; return }
    if (entry?.key !== key) {
      detach()
      snapshot.value = undefined
      entry = existing || { key, accountId: options.accountId, taskId, upstreamModel: linkedGroupId ? seed!.upstream_model : upstreamModel, requestModel, linkedGroupId, state: 'connecting', listeners: new Set(), generation: 0 }
      entries.set(key, entry)
      entry.listeners.add(listener)
    }
    const attached = entry!
    const current = () => !released && entry === attached
    if (cached && !attached.snapshot) acceptSnapshot(attached, cached)
    if (!current()) return
    if (options.initialSnapshot) acceptSnapshot(attached, options.initialSnapshot)
    if (!current()) return
    listener.update(attached)
    if (!current()) return
    if (attached.terminalReady) listener.terminal(attached.snapshot!, attached.terminalAccount)
    else if (!attached.controller && !attached.timer && attached.state !== 'terminal') void connect(attached)
  }
  async function discover(expiredTaskId?: string) {
    if (released || entry?.state === 'terminal') return
    clearTimeout(discoveryTimer)
    const knownTaskId = localRun()?.taskId
    const run = ++generation
    if (!snapshot.value) state.value = 'loading'
    try {
      const updated = await refreshIntelligenceAccount(options.accountId)
      if (released || generation !== run) return
      if (updated.id !== options.accountId) { state.value = 'unavailable'; return }
      account.value = updated
      options.onAccount?.(updated)
      if (released || generation !== run) return
      const status = updated.intelligence_status
      if (activeIntelligenceEngine.value && status?.engine !== activeIntelligenceEngine.value) { state.value = 'ended'; return }
      const availableModels = intelligenceRuntimeModels(status)
      const model = availableModels?.find(candidate => (candidate.request_model || candidate.model) === options.requestModel && (!options.upstreamModel || candidate.model === options.upstreamModel) && !candidate.require_compact && candidate.paused_reason !== 'compact_unsupported')
      const linked = intelligenceLinkedSources(model).find(source => source.is_member && source.period)
      const periodSnapshot = linked ? intelligencePeriodSnapshot(options.accountId, options.requestModel, linked, status!.engine) : undefined
      // Account projections may change or omit this model. They cannot replace
      // an accepted task or discard its last versioned snapshot.
      if (entry) {
        if (entry.expired || entry.snapshot?.snapshot_expired && entry.snapshot.status === 'running') {
          if (periodSnapshot && periodSnapshot.task_id === entry.taskId && periodSnapshot.linked_group_id === (entry.linkedGroupId || entry.snapshot?.linked_group_id) && periodSnapshot.request_model === entry.requestModel && periodSnapshot.upstream_model === entry.upstreamModel) {
            entry.expired = false
            acceptSnapshot(entry, periodSnapshot)
          } else if (entry.snapshot?.snapshot_expired) {
            const sourceRunning = availableModels.some(candidate => (candidate.request_model || candidate.model) === entry!.requestModel && candidate.model === entry!.upstreamModel && !candidate.require_compact && candidate.running && (!candidate.task_id || candidate.task_id === entry!.taskId))
            if (status?.runtime_available === true && !sourceRunning) {
              stop(entry)
              releaseIntelligenceRun(entry.accountId, entry.taskId, entry.upstreamModel)
              entry.snapshot = undefined
              entry.expired = true
              entry.state = 'ended'
              notify(entry)
            } else {
              entry.state = 'unavailable'
              notify(entry)
              retryPeriod(entry.snapshot.next_allowed_at)
            }
          } else {
            entry.state = status?.runtime_available !== true || model?.running ? 'unavailable' : 'ended'
            notify(entry)
          }
        }
        return
      }
      if (periodSnapshot && periodSnapshot.task_id !== expiredTaskId && !isIntelligenceTaskDiscarded(options.accountId, periodSnapshot.task_id, status?.engine)) { attach(periodSnapshot.task_id, periodSnapshot.upstream_model, periodSnapshot); return }
      if (knownTaskId && knownTaskId !== expiredTaskId && !isIntelligenceTaskDiscarded(options.accountId, knownTaskId, status?.engine)) { attach(knownTaskId, localRun()?.upstreamModel || options.upstreamModel); return }
      if (status?.runtime_available !== true) { state.value = 'unavailable'; return }
      if (!model) { state.value = 'unavailable'; return }
      if (isIntelligenceTaskDiscarded(options.accountId, model.task_id, status?.engine)) { state.value = 'ended'; return }
      if (!model.running) {
        state.value = localRun()?.pending ? 'loading' : 'ended'
        retryPending()
        return
      }
      if (!model.task_id || model.task_id === expiredTaskId || (model.task_upstream_model && model.task_upstream_model !== model.model)) {
        detach(); state.value = 'unavailable'; return
      }
      // Bind discovery too, so reopening can follow this task after routing edits.
      // Before a task is known, discovery still matches the current target.
      beginIntelligenceRun(options.accountId, model, model.task_id)?.bind(model.task_id, model.task_request_model || options.requestModel, model.task_upstream_model || model.model)
      attach(model.task_id, model.model, undefined, model.task_request_model)
    } catch {
      if (!released && generation === run) {
        if (entry?.snapshot?.snapshot_expired && entry.snapshot.status === 'running') {
          state.value = 'unavailable'
          retryPeriod(entry.snapshot.next_allowed_at)
        } else if (!entry || entry.expired) { state.value = 'unavailable'; retryPending() }
      }
    }
  }
  // Explicit or locally accepted task IDs remain valid after rule or route edits.
  if (options.taskId) attach(options.taskId, options.upstreamModel)
  else {
    const known = localRun()
    const active = [...entries.values()].filter(candidate => candidate.accountId === options.accountId && candidate.upstreamModel === options.upstreamModel && candidate.state !== 'terminal' && !candidate.expired)
    if (known?.taskId) attach(known.taskId, known.upstreamModel || options.upstreamModel)
    else if (active.length === 1) attach(active[0]!.taskId, active[0]!.upstreamModel)
    void discover()
  }
  return {
    state, snapshot, account,
    retry() {
      if (released || state.value === 'terminal') return
      if (['loading', 'connecting', 'reconnecting', 'connected'].includes(state.value)) return
      if (entry && !entry.expired && !entry.snapshot?.snapshot_expired) void connect(entry)
      else void discover()
    },
    release() {
      if (released) return
      released = true
      stopLocalWatch()
      clearTimeout(discoveryTimer)
      ++generation
      detach()
    }
  }
}
