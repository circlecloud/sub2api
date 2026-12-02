import { cancelIntelligence, testIntelligence } from '@/api/admin/accounts'
import type { IntelligenceEngine, IntelligenceLinkedSource, IntelligenceModelStatus, IntelligenceStatus, IntelligenceTestEvent, IntelligenceTaskSnapshot } from '@/types'
import { type beginIntelligenceRun, isIntelligenceTaskDiscarded, recordIntelligenceTerminal } from './intelligenceRuntime'
import { findIntelligenceEngine } from './intelligenceEngine'
import { intelligenceSnapshotForRequest } from './intelligenceHistory'

// These reasons govern automatic scheduling, independently of manual admission.
export function intelligenceManualReason(reason?: string) {
  return reason && !['no_history', 'disabled', 'account_disabled', 'model_disabled', 'unschedulable', 'observe_only'].includes(reason) ? reason : ''
}

export function intelligenceManualEligibility(status: IntelligenceStatus | undefined, model: IntelligenceModelStatus | undefined, linkedSource?: IntelligenceLinkedSource, sourceModel?: IntelligenceModelStatus) {
  if (!status?.applicable || !model || model.require_compact) return 'unsupported'
  if (status.mode_valid === false) return 'configurationInvalid'
  if (linkedSource) {
    const reason = intelligenceManualReason(linkedSource.paused_reason)
    if (reason) return reason
    if (!sourceModel) return 'configurationInvalid'
  }
  return intelligenceManualReason((linkedSource ? sourceModel : model)?.paused_reason)
}

// The POST stream is only an admission channel. Continue through the existing observer.
export async function launchIntelligence(accountId: number, requestModel: string, controller: AbortController,
  receive: (event: IntelligenceTestEvent) => void, attach: (snapshot: IntelligenceTaskSnapshot) => void,
  accepts: (snapshot: IntelligenceTaskSnapshot) => boolean,
  ownership: { slot: NonNullable<ReturnType<typeof beginIntelligenceRun>>; upstreamModel: string; engine?: IntelligenceEngine }) {
  // The view controller only gates callbacks. Admission must survive navigation,
  // but is bounded even when the server never sends its first frame.
  const admission = new AbortController()
  let stopWaiting!: () => void
  const stopped = new Promise<void>(resolve => { stopWaiting = resolve })
  admission.signal.addEventListener('abort', stopWaiting, { once: true })
  const timer = setTimeout(() => admission.abort(), 30_000)
  const reject = (reason: string) => {
    if (['busy', 'already_running'].includes(reason)) ownership.slot.busy()
    else ownership.slot.finish()
  }
  const route: [string] = [ownership.upstreamModel]
  try {
    await Promise.race([testIntelligence(accountId, requestModel, admission.signal, event => {
      if (admission.signal.aborted) return
      const owned = ownership.slot.current()
      if (event.event === 'snapshot') {
        const value = event.data
        if (!findIntelligenceEngine(value.engine) || (ownership.engine && value.engine !== ownership.engine)) return
        // Routing is resolved during admission. The response owns the actual
        // upstream identity; the clicked route was only an estimate.
        if (value.account_id !== accountId || !intelligenceSnapshotForRequest(value, requestModel) || typeof value.task_id !== 'string' || !value.task_id || typeof value.upstream_model !== 'string' || !value.upstream_model || !Number.isSafeInteger(value.version) || value.version < 1 || !['running', 'completed', 'failed', 'cancelled'].includes(value.status)) return
        if ((value.discarded !== undefined && typeof value.discarded !== 'boolean') || (value.discarded === true && value.status !== 'completed')) return
        if (isIntelligenceTaskDiscarded(accountId, value.task_id, value.engine)) {
          event = { event: 'done', data: { discarded: true, saved: false } }
          ownership.slot.finish()
        } else {
          ownership.slot.bind(value.task_id, value.request_model, value.upstream_model, value.linked_group_id || null)
          if (value.discarded === true) event = { event: 'snapshot', data: { ...value, samples: [], result: undefined, saved: false, next_allowed_at: undefined, snapshot_expired: undefined } }
        }
      } else if (event.event === 'result' || event.event === 'done') {
        if (event.data.discarded !== undefined && typeof event.data.discarded !== 'boolean') return
        if (event.data.discarded === true) {
          ownership.slot.finish()
          event = { event: 'done', data: { ...event.data, result: undefined } }
        } else if (event.event === 'done') reject(event.data.reason || 'request_failed')
      }
      const discarded = (event.event === 'snapshot' || event.event === 'result' || event.event === 'done') && event.data.discarded === true
      if (!controller.signal.aborted && (!discarded || owned)) {
        receive(event)
        if (event.event === 'snapshot' && accepts(event.data)) attach(event.data)
      }
      if (event.event === 'snapshot' && event.data.status !== 'running' && (controller.signal.aborted || event.data.discarded === true)) recordIntelligenceTerminal(event.data)
      if (event.event === 'snapshot' || event.event === 'done') {
        admission.abort()
        controller.abort()
      }
    }, ...route), stopped])
  } catch (error) {
    const reason = error instanceof Error ? error.message : ''
    if (['busy', 'already_running', 'concurrency_full', 'execution_unavailable', 'forbidden', 'unauthorized', 'not_found', 'invalid_request', 'invalid_account_id', 'service_unavailable'].includes(reason)) reject(reason)
    throw error
  } finally {
    clearTimeout(timer)
    admission.signal.removeEventListener('abort', stopWaiting)
  }
}

export async function requestIntelligenceCancellation(accountId: number, taskId: string,
  confirmed: () => void, failed: () => void) {
  try {
    await cancelIntelligence(accountId, taskId)
    // An acknowledgement is not a terminal snapshot.
    confirmed()
  } catch { failed() }
}
