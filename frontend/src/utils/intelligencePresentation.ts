import type { IntelligenceModelStatus, IntelligenceResult, IntelligenceSchedulingState, IntelligenceStatus, IntelligenceTaskSnapshot } from '@/types'
import { formatCostFixed } from '@/utils/format'
import { findIntelligenceEngine, intelligenceHasComparison, intelligenceResultEngine } from './intelligenceEngine'
import { intelligenceCurrentModels, intelligenceHistoryContext, intelligenceLinkedSources, intelligenceModelHistoryView, intelligenceSharedHistorySource } from './intelligenceHistory'

export type { IntelligenceResult } from '@/types'
export const intelligenceTaskSourceLabel = (source?: IntelligenceTaskSnapshot['source']) => source === 'condition' ? 'progressCondition' : source === 'background' ? 'progressBackground' : 'progressManual'

/** Native evidence is projected only by its owning engine. */
export function intelligenceResultView(result: IntelligenceResult, locale = 'en') { return intelligenceResultEngine(result).view(result, locale) }
export function intelligenceConfidence(result: IntelligenceResult, probability?: number | null, locale = 'en') { return intelligenceResultEngine(result).confidence(result, probability, locale) }

export function intelligenceResultAppearance(result: IntelligenceResult) {
  const { conclusion } = intelligenceResultView(result)
  return conclusion === 'match' ? { symbol: '✓', color: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400' }
    : conclusion === 'mismatch' ? { symbol: '×', color: 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400' }
    : conclusion === 'prediction_only' ? { symbol: '≈', color: 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-400' }
    : { symbol: '!', color: 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400' }
}

/** Server blocking takes priority; otherwise the displayed comparison determines the state. */
export function intelligencePolicyAppearance(schedulingState?: IntelligenceSchedulingState, displayResult?: IntelligenceResult) {
  const conclusion = displayResult ? intelligenceResultView(displayResult).conclusion : undefined
  const state = schedulingState === 'blocked' ? 'blocked' : conclusion === 'match' ? 'normal' : conclusion === 'mismatch' ? 'degraded' : 'unknown'
  const color = state === 'normal' ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
    : state === 'degraded' ? 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400'
    : state === 'blocked' ? 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'
    : 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-400'
  return { state, label: state === 'degraded' ? 'degraded' : `policyStates.${state}`, color }
}

/** Each row displays its latest scorable round from its own confirmed source. */
export function intelligenceModelSummary(status: IntelligenceStatus | undefined, requestModel: string, locale = 'en') {
  const reads = intelligenceHistoryContext(status)
  const models = intelligenceCurrentModels(reads.visible.filter(model => (model.request_model || model.model) === requestModel))
  const sharedSource = intelligenceSharedHistorySource(status, requestModel, reads)
  const historyView = intelligenceModelHistoryView(status, requestModel, undefined, reads)
  const historyCounts = findIntelligenceEngine(status?.engine)?.historySummary(historyView.entries.map(entry => entry.item)).entries || []
  const currentModels = models.map(item => {
    const sources = intelligenceLinkedSources(item)
    // A request-wide candidate is display evidence only for the source row or its actual members.
    const shared = sharedSource && (sharedSource.source.request_model === (item.request_model || item.model) && sharedSource.source.upstream_model === item.model || sources.some(source => source.is_member && source.group_id === sharedSource.source.group_id && source.request_model === sharedSource.source.request_model && source.upstream_model === sharedSource.source.upstream_model)) ? sharedSource : undefined
    const validSource = !sources.some(source => source.is_member) || !!shared
    const request = shared?.source.request_model || item.request_model || item.model
    const upstream = shared?.source.upstream_model || item.model
    const records = shared ? historyView.sourceEntries : intelligenceModelHistoryView(status, request, upstream, reads).entries
    const belongs = (result?: IntelligenceResult): result is IntelligenceResult => !!result && !!findIntelligenceEngine(result.engine)?.accepts(result) && result.engine === status?.engine && result.request_model === request && result.upstream_model === upstream && !result.require_compact
    const results = validSource ? [...records].reverse().map(entry => entry.item).filter(belongs) : []
    const latest = validSource ? (shared ? [shared.model.latest, shared.source.latest] : [item.latest, ...sources.filter(source => source.request_model === request && source.upstream_model === upstream).map(source => source.latest)]).filter(belongs).sort((a, b) => (Date.parse(b.checked_at) || 0) - (Date.parse(a.checked_at) || 0)) : []
    const displayResult = results.find(intelligenceHasComparison) || latest.find(intelligenceHasComparison) || results[0] || latest[0]
    const view = displayResult ? intelligenceResultView(displayResult, locale) : undefined
    const color = displayResult && !['unknown', 'prediction_only'].includes(view!.conclusion) ? intelligenceResultAppearance(displayResult).color : 'bg-gray-200 text-gray-600 dark:bg-gray-700 dark:text-gray-400'
    return { request: displayResult ? request : item.request_model || item.model, model: item.model, displayResult,
      source: !!displayResult && request !== (item.request_model || item.model), blocked: item.scheduling_state === 'blocked',
      appearance: intelligencePolicyAppearance(item.scheduling_state, displayResult), view, color, reason: item.paused_reason }
  })
  const rows = [...new Map(currentModels.map(item => [JSON.stringify([requestModel, item.model]), item])).values()]
  return { historyView, historyCounts, sharedSource, models: currentModels, rows }
}

export function intelligenceTaskResult(snapshot?: IntelligenceTaskSnapshot): IntelligenceResult | undefined {
  return snapshot ? findIntelligenceEngine(snapshot.engine)?.taskResult(snapshot) : undefined
}

export function intelligenceTaskStatusLabel(snapshot?: IntelligenceTaskSnapshot) {
  if (snapshot?.snapshot_expired && snapshot.status === 'completed') return 'progressCompleted'
  return snapshot ? findIntelligenceEngine(snapshot.engine)?.taskStatusLabel(snapshot) || 'noValidResult' : 'noValidResult'
}

export function intelligenceModelCooldowns(status?: IntelligenceStatus, now = Date.now()) {
  return (status ? findIntelligenceEngine(status.engine)?.models(status) : undefined)?.filter((model): model is IntelligenceModelStatus & { cooldown_until: string } =>
    model.blocked === true && model.cooldown_reason === 'intelligence_degraded' &&
    typeof model.cooldown_until === 'string' && Date.parse(model.cooldown_until) > now
  ) ?? []
}

export function intelligenceCost(value?: number | null) {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return '—'
  if (value === 0) return '0'
  // Match currency precision, retaining sub-micro-dollar observations.
  if (value < 0.000001) return String(value)
  return formatCostFixed(value, value < 0.01 ? 6 : 2)
}

export function intelligenceConclusion(snapshot?: IntelligenceTaskSnapshot) { return intelligenceTaskResult(snapshot) }

export function intelligenceTaskReason(snapshot: IntelligenceTaskSnapshot) { return findIntelligenceEngine(snapshot.engine)?.taskReason(snapshot) }
export function intelligenceTaskNativeResult(snapshot: IntelligenceTaskSnapshot) { return findIntelligenceEngine(snapshot.engine)?.readTaskResult(snapshot) }

export function intelligenceTooltipRows(result: IntelligenceResult, request: string, locale: string) {
  const view = intelligenceResultView(result)
  const number = (value?: number) => typeof value === 'number' && Number.isFinite(value) && value >= 0 ? String(value) : '—'
  const duration = number(result.duration_ms) === '—' ? '—' : `${intelligenceSeconds(result.duration_ms!, locale)}s`
  const date = new Date(result.checked_at)
  const pad = (value: number) => String(value).padStart(2, '0')
  const checkedAt = Number.isNaN(date.getTime()) ? '—' : `${date.getFullYear()}/${date.getMonth() + 1}/${date.getDate()} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
  // Missing catalog cost remains unknown; token counts cannot establish a price.
  return [
    { key: 'models', value: request },
    ...(result.expected_model_id && result.expected_model_id !== request ? [{ key: 'expectedModel', value: result.expected_model_id }] : []),
    ...(result.prediction && view.showPrediction && ![request, result.expected_model_id].includes(result.prediction) ? [{ key: 'prediction', value: result.prediction }] : []),
    ...(result.upstream_model && ![request, result.expected_model_id].includes(result.upstream_model) ? [{ key: 'upstreamModel', value: result.upstream_model }] : []),
    ...(result.response_model && ![request, result.expected_model_id, result.upstream_model, result.prediction].includes(result.response_model) ? [{ key: 'responseModel', value: result.response_model }] : []),
    { key: 'tooltipDuration', value: duration },
    { key: 'tooltipSamples', value: number(view.samples) },
    { key: 'tooltipUsage', value: `↑${number(result.usage?.input_tokens)} ↓${number(result.usage?.output_tokens)} $${intelligenceCost(result.total_cost)}` },
    { key: 'tooltipCheckedAt', value: checkedAt },
  ]
}

export const intelligenceWeight = (value?: number) =>
  typeof value === 'number' && Number.isFinite(value) ? value.toFixed(4) : '—'

export function intelligenceTime(value: string, locale: string) {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '—' : date.toLocaleString(locale)
}

export function intelligenceSeconds(value: number, locale: string) {
  return (value / 1000).toLocaleString(locale, { maximumFractionDigits: 1 })
}

export function intelligenceDiagnostic(reason: string | undefined, text: (key: string) => string, exists: (key: string) => boolean) {
  if (!reason) return text('diagnosticUnavailable')
  if (exists(`reasons.${reason}`)) return text(`reasons.${reason}`)
  if (['not_model', 'unscorable'].includes(reason)) return text(`lmDetector.${reason}`)
  if (/^http_\d{3}$/.test(reason)) return `${text('reasons.http_error')} · HTTP ${reason.slice(5)}`
  return ['unsupported', 'configurationInvalid', 'disabled'].includes(reason) ? text(reason) : text('diagnosticUnavailable')
}
