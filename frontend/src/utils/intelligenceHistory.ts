import type { IntelligenceLinkedSource, IntelligenceModelStatus, IntelligenceResult, IntelligenceStatus, IntelligenceTaskSnapshot } from '@/types'
import { findIntelligenceEngine, intelligenceHasComparison, intelligenceResultEngine } from './intelligenceEngine'

// The server's latest field contains published policy; attempts never establish it.
const publishedPolicy = (result: IntelligenceResult) => intelligenceHasComparison(result) && (result.policy?.linked_cooldown_applied === true || ['', 'applied', 'observe_only', 'condition_healthy', 'condition_recovered', 'condition_degraded'].includes(result.policy?.reason || ''))

const unsupportedModelReasons = ['compact_unsupported', 'unsupported_account', 'unsupported_model']

export function intelligenceRuntimeModels(status?: IntelligenceStatus) { return status ? findIntelligenceEngine(status.engine)?.models(status) || [] : [] }

/** Cross-model task admission requires an explicit server-confirmed request. */
export function intelligenceSnapshotForRequest(snapshot: IntelligenceTaskSnapshot, request: string): boolean {
  return snapshot.request_model === request || !!snapshot.linked_group_id && snapshot.linked_request_model === request
}

export function intelligenceLinkedSources(model?: IntelligenceModelStatus): IntelligenceLinkedSource[] {
  return (model?.linked_sources ?? []).filter(source => !!source.group_id && !!source.request_model)
}

export function intelligenceLinkedResult(source: IntelligenceLinkedSource | undefined, field: 'latest' | 'latest_attempt' = 'latest_attempt', status?: IntelligenceStatus, context?: IntelligenceHistoryContext) {
  let result = source?.[field]
  if (!source) return undefined
  if (source.period?.config_valid === false) {
    if (field !== 'latest' || !status) return undefined
    const all = context?.visible || intelligenceRuntimeModels(status).filter(isVisibleIntelligenceModel)
    const targets = intelligenceCurrentModels(all.filter(model => (model.request_model || model.model) === source.request_model && model.model === source.upstream_model && !model.require_compact))
    const current = targets.length === 1 && targets[0]!.paused_reason !== 'configuration_changed' ? targets[0] : undefined
    const sources = all.flatMap(intelligenceLinkedSources)
    if (!current?.evidence_key || new Set(sources.filter(item => item.group_id === source.group_id).map(item => JSON.stringify([item.request_model, item.upstream_model]))).size !== 1 || new Set(sources.filter(item => item.request_model === source.request_model).map(item => item.group_id)).size !== 1) return undefined
    const confirmed = (value?: IntelligenceResult) => value && value.engine === status.engine && value.evidence_key === current.evidence_key && value.request_model === source.request_model && value.upstream_model === source.upstream_model && !value.require_compact && publishedPolicy(value)
    result = intelligenceModelLatest(status, current)
    if (!confirmed(result)) return undefined
  }
  if (!result || !findIntelligenceEngine(result.engine)?.accepts(result)) return undefined
  if (status && result.engine !== status.engine) return undefined
  if (status && result.evidence_key) {
    const models = intelligenceCurrentModels((context?.models || intelligenceRuntimeModels(status)).filter(model => (model.request_model || model.model) === source.request_model && model.model === source.upstream_model && !model.require_compact))
    if (models.length !== 1 || result.evidence_key !== models[0]!.evidence_key) return undefined
  }
  if (field === 'latest' && !publishedPolicy(result)) return undefined
  return result.request_model === source.request_model && result.upstream_model === source.upstream_model && !result.require_compact ? result : undefined
}

/** Period records outlive sample snapshots; keep their original task identity. */
export function intelligencePeriodSnapshot(accountId: number, request: string, source: IntelligenceLinkedSource, engine: IntelligenceStatus['engine']): IntelligenceTaskSnapshot | undefined {
  const period = source.period
  if (!period || period.group_id !== source.group_id || period.request_model !== source.request_model || period.upstream_model !== source.upstream_model || !period.task_id) return undefined
  return { engine, account_id: accountId, task_id: period.task_id, version: 1, request_model: period.request_model, upstream_model: period.upstream_model,
    expected_model_id: '', mode: '', source: period.source, total: 3, status: period.status, samples: [], saved: false, reason: period.reason,
    started_at: period.started_at, updated_at: period.started_at, linked_group_id: period.group_id, linked_request_model: request,
    trigger_request_model: period.trigger_request_model, next_allowed_at: period.next_allowed_at, reused: true, snapshot_expired: true }
}

export function intelligenceCurrentModels<T extends { paused_reason?: string }>(models: T[]) {
  const current = models.filter(model => model.paused_reason !== 'configuration_changed')
  return current.length ? current : models
}

type IntelligenceHistoryEntries = Array<{ item: IntelligenceResult; key: string }>
type IntelligenceModelHistoryView = { entries: IntelligenceHistoryEntries; sourceEntries: IntelligenceHistoryEntries; available: boolean }

/** One synchronous projection shares reads without retaining status between updates. */
export function intelligenceHistoryContext(status?: IntelligenceStatus) {
  const models = intelligenceRuntimeModels(status)
  const visible = models.filter(isVisibleIntelligenceModel)
  const grouped = new Map<string, IntelligenceModelStatus[]>()
  for (const model of visible) {
    const request = model.request_model || model.model
    const group = grouped.get(request) || []
    group.push(model); grouped.set(request, group)
  }
  const groups = new Map([...grouped].map(([request, group]) => [request, intelligenceCurrentModels(group)]))
  return { models, visible, groups, sources: [...groups.values()].flatMap(group => group.flatMap(intelligenceLinkedSources)),
    sharedSources: new Map<string, { source: IntelligenceLinkedSource; model: IntelligenceModelStatus } | undefined>(),
    historyViews: new Map<string, IntelligenceModelHistoryView>() }
}
type IntelligenceHistoryContext = ReturnType<typeof intelligenceHistoryContext>

/** Results are facts about one complete target; merged histories never establish policy. */
function modelResult(status: IntelligenceStatus | undefined, model: IntelligenceModelStatus | undefined, field: 'latest' | 'latest_attempt') {
  const result = model?.[field]
  if (!status || !model || !result || !findIntelligenceEngine(status.engine)?.accepts(result)) return undefined
  if (result.evidence_key && result.evidence_key !== model.evidence_key) return undefined
  if (field === 'latest' && !publishedPolicy(result)) return undefined
  return result.engine === status.engine && result.request_model === (model.request_model || model.model) && result.upstream_model === model.model && !!result.require_compact === !!model.require_compact ? result : undefined
}
export const intelligenceModelLatest = (status: IntelligenceStatus | undefined, model: IntelligenceModelStatus | undefined) => modelResult(status, model, 'latest')
export const intelligenceModelAttempt = (status: IntelligenceStatus | undefined, model: IntelligenceModelStatus | undefined) => modelResult(status, model, 'latest_attempt')
export function sameIntelligenceRound(first?: IntelligenceResult, second?: IntelligenceResult) {
  return !!first && !!second && !!first.round_id && first.round_id === second.round_id && first.engine === second.engine && first.request_model === second.request_model && first.upstream_model === second.upstream_model && !!first.require_compact === !!second.require_compact
}

export function intelligenceResultHistory(status: IntelligenceStatus | undefined, request: string, upstream?: string, badge?: { running: boolean }, context?: IntelligenceHistoryContext): IntelligenceHistoryEntries {
  if (!status) return []
  const adapter = findIntelligenceEngine(status.engine)
  if (!adapter) return []
  const history = (context?.visible || adapter.models(status).filter(isVisibleIntelligenceModel)).filter(model => (model.request_model || model.model) === request && (!upstream || model.model === upstream)).flatMap(model => {
    const attempt = intelligenceModelAttempt(status, model)
    const stored = adapter.history(model)
    const repeatedLegacy = attempt && !attempt.round_id && stored.some(item => canonical(item) === canonical(attempt))
    return [...(attempt && !repeatedLegacy ? [attempt] : []), ...stored]
  })
  return intelligenceHistory(history, status.history_count, badge ? { badge } : undefined)
}

/** Select the same unique, current sampling source used by linked model rows. */
export function intelligenceSharedHistorySource(status: IntelligenceStatus | undefined, request: string, context?: IntelligenceHistoryContext) {
  if (!status) return undefined
  const reads = context || intelligenceHistoryContext(status)
  if (reads.sharedSources.has(request)) return reads.sharedSources.get(request)
  reads.sharedSources.set(request, undefined)
  const { groups, sources: all } = reads
  const sources = (models: IntelligenceModelStatus[]) => models.flatMap(intelligenceLinkedSources).filter(source => source.is_member)
  const key = (source: IntelligenceLinkedSource) => JSON.stringify([source.group_id, source.request_model, source.upstream_model])
  const unique = (values: IntelligenceLinkedSource[]) => values.length > 0 && new Set(values.map(key)).size === 1 && values.every(source => !!source.upstream_model && (source.period?.config_valid !== false || !!intelligenceLinkedResult(source, 'latest', status, reads)))
  const own = groups.get(request)
  const ownMembers = own ? sources(own) : []
  const members = ownMembers.length ? ownMembers : all.filter(source => source.is_member && source.request_model === request && own?.some(model => model.model === source.upstream_model))
  if (!unique(members)) return undefined
  const source = members[0]!
  if (new Set(all.filter(item => item.group_id === source.group_id).map(item => JSON.stringify([item.request_model, item.upstream_model]))).size !== 1) return undefined
  if (new Set(all.filter(item => item.request_model === source.request_model).map(item => item.group_id)).size !== 1) return undefined
  const origin = groups.get(source.request_model)
  if (!origin || origin.some(model => unsupportedModelReasons.includes(model.paused_reason || ''))) return undefined
  const originSources = sources(origin)
  if (originSources.length && (!unique(originSources) || key(originSources[0]!) !== key(source))) return undefined
  const matched = origin.filter(model => model.model === source.upstream_model && !model.require_compact && model.paused_reason !== 'configuration_changed')
  if (matched.length !== 1) return undefined
  const shared = { source, model: matched[0]! }
  reads.sharedSources.set(request, shared)
  return shared
}

/** Read known history without turning attempts or shared evidence into policy. */
export function intelligenceModelHistoryView(status: IntelligenceStatus | undefined, request: string, upstream?: string, context?: IntelligenceHistoryContext): IntelligenceModelHistoryView {
  if (!status || !findIntelligenceEngine(status.engine)) return { entries: [], sourceEntries: [], available: false }
  const reads = context || intelligenceHistoryContext(status)
  const key = JSON.stringify([request, upstream])
  const cached = reads.historyViews.get(key)
  if (cached) return cached
  const models = reads.visible.filter(model => (model.request_model || model.model) === request && (!upstream || model.model === upstream))
  const current = intelligenceCurrentModels(models)
  const own = intelligenceResultHistory(status, request, upstream, undefined, reads).filter(({ item }) => item.engine === status.engine && !item.require_compact && (!upstream || item.request_model === request && item.upstream_model === upstream))
  const memberSources = current.flatMap(intelligenceLinkedSources).filter(source => source.is_member)
  const incomingSources = reads.visible.flatMap(intelligenceLinkedSources).filter(source => source.is_member && source.request_model === request && current.some(model => model.model === source.upstream_model))
  const shared = intelligenceSharedHistorySource(status, request, reads)
  let sourceEntries: typeof own = []
  let available = status.history_available !== false && current.every(model => model.latest_available !== false && model.latest_attempt_available !== false)
  if ((memberSources.length || incomingSources.length) && !shared) available = false
  if (shared) {
    const { source, model } = shared
    const history = findIntelligenceEngine(status.engine)!.history(model).filter(item => item.engine === status.engine && item.request_model === source.request_model && item.upstream_model === source.upstream_model && !item.require_compact)
    const modelAttempt = intelligenceModelAttempt(status, model)
    if (modelAttempt && (modelAttempt.round_id || !history.some(item => canonical(item) === canonical(modelAttempt)))) history.unshift(modelAttempt)
    const attempt = model.latest_attempt_available !== false && modelAttempt ? modelAttempt : intelligenceLinkedResult(source)
    // A point-in-time attempt needs current evidence; historical rounds retain
    // their original evidence identity and never establish current policy.
    const validAttempt = attempt && attempt.engine === status.engine && (!attempt.evidence_key || attempt.evidence_key === model.evidence_key) ? attempt : undefined
    if (source.latest_attempt && !validAttempt) available = false
    if (validAttempt && (validAttempt.round_id || !history.some(item => canonical(item) === canonical(validAttempt)))) history.unshift(validAttempt)
    sourceEntries = intelligenceHistory(history, status.history_count)
    available = available && [model.latest_available, model.latest_attempt_available, source.latest_available, source.latest_attempt_available].every(value => value !== false)
  }
  // Each origin keeps its own archive budget; a member's newer facts cannot
  // displace the source rounds that its linked row already exposes.
  const ownOnly = shared ? own.filter(({ item }) => item.request_model !== shared.source.request_model || item.upstream_model !== shared.source.upstream_model) : own
  const entries = intelligenceHistory([...ownOnly, ...sourceEntries].map(entry => entry.item), status.history_count, { limit: false })
  const view = { entries, sourceEntries, available }
  reads.historyViews.set(key, view)
  return view
}

export function hasVisibleIntelligenceStatus(status?: IntelligenceStatus): status is IntelligenceStatus {
  return !!status && (findIntelligenceEngine(status.engine)?.hasVisibleStatus(status, intelligenceRuntimeModels(status).filter(isVisibleIntelligenceModel)) === true || intelligenceRuntimeModels(status).some(model => !model.require_compact && intelligenceLinkedSources(model).length > 0))
}

export function isVisibleIntelligenceModel(model: IntelligenceModelStatus): boolean {
  return !model.require_compact && (intelligenceLinkedSources(model).length > 0 || !unsupportedModelReasons.includes(model.paused_reason || ''))
}

// Failed reads retain their own historical facts, never stale execution ownership.
export function preserveIntelligenceHistory(next: IntelligenceStatus | undefined, previous: IntelligenceStatus | undefined): IntelligenceStatus | undefined {
  if (!next || !previous || !findIntelligenceEngine(next.engine) || next.engine !== previous.engine) return next
  const historyUnavailable = next.history_available === false
  const resultsUnavailable = next.models.some(model => model.latest_available === false || model.latest_attempt_available === false)
  if (!historyUnavailable && !resultsUnavailable) return next
  const key = (model: IntelligenceModelStatus) => JSON.stringify([model.request_model || model.model, model.model, !!model.require_compact])
  const retained = new Map(previous.models.map(model => [key(model), model]))
  const supports = (model: IntelligenceModelStatus) => next.supported_models?.some(pattern => {
    const request = model.request_model || model.model
    return pattern === request || (pattern.endsWith('*') && request.startsWith(pattern.slice(0, -1)))
  }) ?? true
  const models = next.models.map(model => {
    const old = retained.get(key(model))
    retained.delete(key(model))
    const current = supports(model) ? model : { ...model, paused_reason: 'unsupported_model' }
    if (!old) return current
    const sameEvidence = !!model.evidence_key && model.evidence_key === old.evidence_key
    const retainedResult = (field: 'latest' | 'latest_attempt') => {
      const result = field === 'latest' ? intelligenceModelLatest(previous, old) : intelligenceModelAttempt(previous, old)
      const age = Date.now() - Date.parse(result?.checked_at || '')
      const unavailable = field === 'latest' ? model.latest_available === false : model.latest_attempt_available === false
      return unavailable && sameEvidence && age >= 0 && age < 14 * 24 * 60 * 60 * 1000 ? result : undefined
    }
    const retainedAttempt = retainedResult('latest_attempt')
    return { ...current, history: historyUnavailable ? old.history : model.history,
      last_attempt_at: model.last_attempt_at || (retainedAttempt ? old.last_attempt_at || retainedAttempt.checked_at : undefined),
      latest: model.latest || retainedResult('latest'), latest_attempt: model.latest_attempt || retainedAttempt }
  })
  for (const old of retained.values()) {
    if (!historyUnavailable || !old.history?.length) continue
    const routed = next.models.some(model => (model.request_model || model.model) === (old.request_model || old.model) && !!model.require_compact === !!old.require_compact && model.model !== old.model && model.paused_reason !== 'configuration_changed')
    const paused_reason = !supports(old) ? 'unsupported_model' : unsupportedModelReasons.includes(old.paused_reason || '') ? old.paused_reason : routed || old.paused_reason === 'configuration_changed' ? 'configuration_changed' : 'configuration_unavailable'
    models.push({ model: old.model, request_model: old.request_model, require_compact: old.require_compact,
      blocked: false, paused_reason, history: old.history, last_attempt_at: old.last_attempt_at })
  }
  return { ...next, models }
}

function canonical(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(canonical).join(',')}]`
  if (value && typeof value === 'object') return `{${Object.entries(value).filter(([, item]) => item !== undefined).sort(([a], [b]) => a.localeCompare(b)).map(([key, item]) => `${JSON.stringify(key)}:${canonical(item)}`).join(',')}}`
  return JSON.stringify(value) ?? 'null'
}

export function intelligenceHistory<T extends IntelligenceResult>(history: T[], count: number, options?: { badge?: { running: boolean }; limit?: false }) {
  const failed = (item: T) => intelligenceResultEngine(item).view(item, 'en').failed
  const seen = new Set<string>()
  const occurrences = new Map<string, number>()
  const ordered = history.filter(item => {
    if (!findIntelligenceEngine(item.engine)?.accepts(item)) return false
    if (!item.round_id) return true
    const identity = JSON.stringify([item.engine, item.request_model, item.upstream_model, !!item.require_compact, item.round_id])
    if (seen.has(identity)) return false
    seen.add(identity)
    return true
  }).sort((a, b) => (Date.parse(a.checked_at) || 0) - (Date.parse(b.checked_at) || 0))
  const roundCounts = new Map<string, number>()
  for (const item of ordered) if (item.round_id) roundCounts.set(item.round_id, (roundCounts.get(item.round_id) || 0) + 1)
  const badge = options?.badge
  const visible = badge ? ordered.filter((item, index) => !failed(item) || (!badge.running && index === ordered.length - 1)) : ordered
  const limit = options?.limit === false ? visible.length : Math.min(10, Math.max(1, count || 5))
  return visible.slice(-limit).reverse().map(item => {
    const content = canonical(item)
    const occurrence = occurrences.get(content) || 0
    occurrences.set(content, occurrence + 1)
    const roundKey = item.round_id && (roundCounts.get(item.round_id)! > 1 ? JSON.stringify([item.engine, item.request_model, item.upstream_model, !!item.require_compact, item.round_id]) : item.round_id)
    return { item, key: roundKey || `legacy:${content}:${occurrence}` }
  }).reverse()
}
