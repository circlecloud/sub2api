import { shallowRef } from 'vue'
import type { IntelligenceEngine, IntelligenceResult, IntelligenceStatus, IntelligenceTaskSnapshot, IntelligenceModelStatus, LMDetectorResult } from '@/types'
import type { IntelligenceBankStatus } from '@/api/admin/settings'

export interface IntelligenceCandidateView { model: string; name: string; probability?: number | null; rank: number }
export interface IntelligenceDetailView { label: string; value?: string; valueKey?: string; params?: Record<string, string | number> }
export interface IntelligenceResultView {
  conclusion: string
  label: string
  failed: boolean
  samples?: number
  reason?: string
  showPrediction: boolean
  candidates: IntelligenceCandidateView[]
  probabilityLabel: string
  probabilityHint: string
  confidence?: string
  technical: IntelligenceDetailView[]
  samplesDetail?: LMDetectorResult['samples']
  testIds: { result: string; conclusion?: string; cost: string; candidates?: string; technical: string }
}
export interface IntelligenceEngineAdapter {
  id: IntelligenceEngine
  name: IntelligenceEngine
  repository: string
  configKey: 'intelligence_detection_lm_detector_config'
  pendingLabel: string
  restrictionLabel: string
  restrictionUntilLabel: string
  testIds: { status: string; history: string }
  bank: {
    accept: string
    format: 'zip'
    importLabel: string
    uploadSourceLabel: string
    updateLabel: string
    notReadyLabel?: string
    updatedLabel: string
    samplingLabel: string
    showMetadata: boolean
    invalidLabel: string
    prepare(file: File): Promise<File>
    updatedAt(status?: IntelligenceBankStatus): string | null | undefined
    errorLabel(code: unknown): string | undefined
  }
  accepts(result: IntelligenceResult): boolean
  models(status: IntelligenceStatus): IntelligenceModelStatus[]
  history(model: IntelligenceModelStatus): IntelligenceResult[]
  readTaskResult(snapshot: IntelligenceTaskSnapshot): IntelligenceResult | undefined
  view(result: IntelligenceResult, locale: string): IntelligenceResultView
  confidence(result: IntelligenceResult, probability: number | null | undefined, locale: string): string
  taskResult(snapshot: IntelligenceTaskSnapshot): IntelligenceResult | undefined
  taskStatusLabel(snapshot: IntelligenceTaskSnapshot): string
  historySummary(history: IntelligenceResult[]): { label?: string; params?: Record<string, number>; entries?: Array<{ label: string; count: number }> }
  taskReason(snapshot: IntelligenceTaskSnapshot): string | undefined
  hasVisibleStatus(status: IntelligenceStatus, models: IntelligenceModelStatus[]): boolean
}

const supplemental = (reason?: string) => reason && !['match', 'mismatch', 'prediction_only'].includes(reason) ? reason : undefined
const cooldownReasons = new Set(['cooldown_apply_failed', 'cooldown_context_done', 'target_changed', 'superseded', 'evidence_expired', 'policy_unconfirmed'])
const detector = (result: IntelligenceResult): result is LMDetectorResult => result.engine === 'lm-detector'
/** Analysis and execution describe independent facts about the same round. */
export const intelligenceHasUsableAnalysis = (result: IntelligenceResult) => detector(result) &&
  ['scored', 'partial'].includes(result.analysis?.status) && Number.isInteger(result.analysis?.valid_samples) && result.analysis.valid_samples > 0 && result.analysis.valid_samples <= 3
export const intelligenceHasComparison = (result: IntelligenceResult) => intelligenceHasUsableAnalysis(result) && ['match', 'mismatch'].includes(result.comparison?.status)
const detectorConclusion = (result: LMDetectorResult) => {
  if (intelligenceHasComparison(result)) return result.comparison.status
  const execution = result.execution?.status
  if (execution === 'failed' || execution === 'cancelled') return execution
  return execution === 'completed' && intelligenceHasUsableAnalysis(result) && result.comparison?.status === 'prediction_only' ? 'prediction_only' : 'unknown'
}
const detectorEstimated = (result: LMDetectorResult) => result.analysis?.status === 'partial' && !result.analysis.calibrated && result.analysis.probability_status === 'partial_estimated'
const detectorConfidence = (result: LMDetectorResult, probability: number | null | undefined, locale: string) =>
  intelligenceHasUsableAnalysis(result) && ((result.analysis?.status === 'scored' && result.analysis.calibrated) || detectorEstimated(result)) && typeof probability === 'number' && Number.isFinite(probability) && probability >= 0 && probability <= 1
    ? new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 }).format(probability) : '—'
const nativeTaskResult = (snapshot: IntelligenceTaskSnapshot) => snapshot.status === 'running' || snapshot.discarded === true || snapshot.result?.discarded === true ? undefined : snapshot.result?.result
const zipBank: IntelligenceEngineAdapter['bank'] = {
  accept: 'application/zip,.zip', format: 'zip', importLabel: 'bankImportLMDetector', uploadSourceLabel: 'bankImportLMDetector', updateLabel: 'bankUpdateLMDetector', notReadyLabel: 'bankNotReadyLMDetector', updatedLabel: 'bankBuiltAt', samplingLabel: 'samplingCostLMDetector', showMetadata: true, invalidLabel: 'bankInvalidZIP',
  async prepare(file) { if (!/\.zip$/i.test(file.name) || !file.size || file.size > 128 * 1024 * 1024) throw new Error('bankInvalidZIP'); return file },
  updatedAt: status => status?.metadata?.built_at,
  errorLabel: code => ['bank_invalid_format', 'bank_too_large'].includes(String(code)) ? 'bankInvalidZIP' : undefined,
}
const lmDetectorAdapter: IntelligenceEngineAdapter = {
  id: 'lm-detector', name: 'lm-detector', repository: 'Ikaleio/lm-detector', configKey: 'intelligence_detection_lm_detector_config', pendingLabel: 'lmDetector.pending',
  restrictionLabel: 'admin.accounts.intelligence.lmDetector.restrictedShort', restrictionUntilLabel: 'admin.accounts.intelligence.lmDetector.restrictionUntil',
  testIds: { status: 'intelligence-status-lm-detector', history: 'intelligence-result-lm-detector' }, bank: zipBank, accepts: detector,
  models: status => status.engine === 'lm-detector' ? status.models : [],
  history: model => (model.history || []).filter(detector),
  readTaskResult: snapshot => snapshot.discarded !== true && snapshot.result?.discarded !== true && snapshot.result?.result && detector(snapshot.result.result) ? snapshot.result.result : undefined,
  view(result, locale): IntelligenceResultView {
    if (!detector(result)) throw new Error('lm-detector result required')
    const conclusion = detectorConclusion(result)
    const invalidOutput = ['not_model', 'unscorable'].includes(result.analysis?.status) ? result.analysis.status : undefined
    return { conclusion, label: `lmDetector.${conclusion}`, failed: ['failed', 'cancelled'].includes(conclusion), samples: result.analysis?.valid_samples, reason: result.execution?.reason || (result.policy?.reason === 'policy_unconfirmed' ? result.policy.reason : undefined) || invalidOutput,
      showPrediction: !invalidOutput,
      candidates: invalidOutput ? [] : [...(result.analysis?.candidates || [])].sort((a, b) => a.rank - b.rank).map(candidate => ({ model: candidate.model_id, name: candidate.model_name || candidate.model_id, probability: candidate.probability, rank: candidate.rank })),
      probabilityLabel: detectorEstimated(result) ? 'lmDetector.estimatedConfidence' : 'lmDetector.confidence', probabilityHint: detectorEstimated(result) ? 'lmDetector.uncalibratedConfidenceInfo' : 'lmDetector.confidenceInfo', confidence: detectorConfidence(result, result.analysis?.probability, locale),
      technical: [...Object.entries(result.source || {}).map(([key, value]) => ({ label: key, value: String(value ?? '—') })), { label: 'lmDetector.requests', value: String(result.execution?.requests ?? '—') }, ...(result.request_parameters ? [{ label: 'lmDetector.requestParameters', value: JSON.stringify(result.request_parameters) }] : []), ...(result.policy ? [{ label: 'lmDetector.roundPolicy', valueKey: result.policy.applied ? 'lmDetector.applied' : 'lmDetector.notApplied' }] : []), ...(result.policy?.reason ? [{ label: 'reason', value: result.policy.reason }] : []), ...(result.policy?.cooldown_until ? [{ label: 'cooldownUntil', value: new Date(result.policy.cooldown_until).toLocaleString(locale) }] : [])],
      samplesDetail: result.samples, testIds: { result: 'lm-detector-result', conclusion: 'lm-detector-conclusion', cost: 'lm-detector-cost', candidates: 'lm-detector-candidates', technical: 'lm-detector-source' } }
  },
  confidence: (result, probability, locale) => detector(result) ? detectorConfidence(result, probability, locale) : '—',
  taskResult(snapshot) {
    const result = nativeTaskResult(snapshot)
    if (!result || !detector(result)) return undefined
    // Preserve task termination without discarding the independent analysis.
    return snapshot.status === 'failed' || snapshot.status === 'cancelled'
      ? { ...result, execution: { ...result.execution, status: snapshot.status, reason: result.execution.reason || snapshot.reason || snapshot.result?.reason } }
      : result
  },
  taskStatusLabel: snapshot => snapshot.status !== 'completed' ? snapshot.status === 'cancelled' ? 'progressCancelled' : snapshot.status === 'failed' ? 'progressFailed' : 'detecting' : lmDetectorAdapter.taskResult(snapshot) || (snapshot.truncated && !snapshot.result?.result) ? 'progressCompleted' : 'noValidResult',
  historySummary(history) {
    const counts = new Map<string, number>()
    for (const result of history.filter(detector)) { const label = `lmDetector.${detectorConclusion(result)}`; counts.set(label, (counts.get(label) || 0) + 1) }
    return { entries: [...counts].map(([label, count]) => ({ label, count })) }
  },
  taskReason(snapshot) {
    if (snapshot.discarded === true || snapshot.result?.discarded === true) return undefined
    const result = snapshot.result?.result
    const native = result && detector(result) ? result : undefined
    if (snapshot.saved) {
      const policyReason = [snapshot.reason, snapshot.result?.reason, native?.policy?.reason].find(reason => !!reason && cooldownReasons.has(reason))
      if (policyReason) return policyReason
    }
    return (snapshot.status === 'failed' || snapshot.status === 'cancelled' ? supplemental(snapshot.reason) || supplemental(snapshot.result?.reason) : undefined) || supplemental(native?.execution?.reason) || supplemental(snapshot.reason) || supplemental(snapshot.result?.reason) || (native && ['not_model', 'unscorable'].includes(native.analysis?.status) ? native.analysis.status : undefined)
  },
  hasVisibleStatus: (status, models) => models.length > 0 && (status.applicable || models.some(model => model.history?.length || model.latest || model.latest_attempt || model.task_id)),
}

export const intelligenceEngines = [lmDetectorAdapter] as const
export function findIntelligenceEngine(engine: unknown): IntelligenceEngineAdapter | undefined { return engine === 'lm-detector' ? lmDetectorAdapter : undefined }
export function intelligenceEngine(engine: IntelligenceEngine): IntelligenceEngineAdapter {
  const adapter = findIntelligenceEngine(engine)
  if (!adapter) throw new Error('invalid_intelligence_engine')
  return adapter
}
export function intelligenceResultEngine(result: IntelligenceResult) { return intelligenceEngine(result.engine) }
export const activeIntelligenceEngine = shallowRef<IntelligenceEngine>('lm-detector')
export function selectedIntelligenceEngine() { return lmDetectorAdapter }
export function onIntelligenceEngineChange(_listener: () => void) { return () => {} }
export function setActiveIntelligenceEngine(engine: IntelligenceEngine = 'lm-detector') {
  intelligenceEngine(engine)
  activeIntelligenceEngine.value = 'lm-detector'
}
export function intelligenceAccountConfigKey(engine: IntelligenceEngine = 'lm-detector') { return intelligenceEngine(engine).configKey }
