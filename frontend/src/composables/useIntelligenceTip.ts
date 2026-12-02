import { onScopeDispose, shallowRef, useId, type InjectionKey } from 'vue'
import { onIntelligenceEngineChange } from '@/utils/intelligenceEngine'
import { sameIntelligenceRound } from '@/utils/intelligenceHistory'
import type { IntelligenceRun } from '@/utils/intelligenceRuntime'
import type { Account, IntelligenceResult, IntelligenceStatus, IntelligenceTaskSnapshot } from '@/types'

export interface IntelligenceTipTarget {
  trigger: HTMLElement
  accountId?: number
  request: string
  source: 'model' | 'waiting' | 'running' | 'history'
  round?: IntelligenceResult
  taskId?: string
  run?: IntelligenceRun
  upstreamModel?: string
  status: () => IntelligenceStatus | undefined
  scope: () => number | undefined
  details: (round?: IntelligenceResult, upstreamModel?: string, requestModel?: string, initialSnapshot?: IntelligenceTaskSnapshot) => void
  refresh: (id: number) => void
  pending: (id: number, scope: number | undefined, previous: Account['intelligence_status']) => void
  terminal: (id: number, account: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']) => void
}
export function sameIntelligenceTipTarget(first?: IntelligenceTipTarget, second?: IntelligenceTipTarget) {
  if (!first || !second) return first === second
  if (first.accountId !== second.accountId || first.request !== second.request || first.upstreamModel !== second.upstreamModel || first.source !== second.source) return false
  if (first.source === 'history') return first.round === second.round || sameIntelligenceRound(first.round, second.round)
  if (first.source === 'running') {
    const firstId = first.taskId || first.run?.taskId
    const secondId = second.taskId || second.run?.taskId
    return firstId || secondId ? !!firstId && firstId === secondId : first.run === second.run
  }
  return true
}
export function createIntelligenceTip() {
  const id = useId()
  const target = shallowRef<IntelligenceTipTarget>()
  let suppressPassive = false
  let suppressHover = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let pinned = false
  let interaction: 'hover' | 'focus' | 'click' = 'hover'
  let visibility = 0
  let switchTimer: ReturnType<typeof setTimeout> | undefined
  let pending: IntelligenceTipTarget | undefined
  function keep() { clearTimeout(timer); clearTimeout(switchTimer); pending = undefined }
  function close() { keep(); ++visibility; target.value = undefined; pinned = false }
  onScopeDispose(onIntelligenceEngineChange(close))
  return {
    id, target, keep, close,
    reanchor(trigger: HTMLElement) {
      if (target.value) target.value = { ...target.value, trigger }
    },
    selectRunning(trigger: HTMLElement, run: IntelligenceRun | undefined) {
      if (target.value) target.value = { ...target.value, trigger, source: 'running', round: undefined, taskId: undefined, run }
    },
    bindRunningTask(taskId: string) {
      if (target.value?.source === 'running') target.value = { ...target.value, taskId }
    },
    restoreTarget(previous: IntelligenceTipTarget, trigger: HTMLElement) {
      if (target.value) target.value = { ...target.value, trigger, source: previous.source, round: previous.round, upstreamModel: previous.upstreamModel, taskId: previous.taskId, run: previous.run }
    },
    release(owner: HTMLElement) {
      if (target.value && owner.contains(target.value.trigger)) close()
      else if (pending && owner.contains(pending.trigger)) { clearTimeout(switchTimer); pending = undefined }
    },
    touch() { suppressPassive = true },
    mouse() { const suppressed = suppressPassive || suppressHover; suppressPassive = false; suppressHover = false; return suppressed },
    finishRunning() {
      if (!target.value || interaction !== 'hover') return false
      suppressHover = true
      close()
      return true
    },
    open(value: IntelligenceTipTarget, click = false, focus = false) {
      if (!click && (suppressPassive || (!focus && suppressHover))) return
      if (!click && !focus && target.value?.trigger === value.trigger && target.value.source === 'running' && value.source !== 'running') { keep(); return }
      const same = target.value?.trigger === value.trigger && sameIntelligenceTipTarget(target.value, value)
      if (!click && same) { if (focus) interaction = 'focus'; keep(); return }
      keep()
      if (click && pinned && same) { close(); return }
      // Crossing another model on the way to the panel must not change its action target.
      if (!click && !focus && target.value && (target.value.accountId !== value.accountId || target.value.request !== value.request || target.value.upstreamModel !== value.upstreamModel)) {
        pending = value
        switchTimer = setTimeout(() => {
          pending = undefined
          if (!value.trigger.isConnected) return
          pinned = false
          interaction = 'hover'
          ++visibility
          target.value = value
        }, 200)
        return
      }
      pinned = click
      interaction = click ? 'click' : focus ? 'focus' : 'hover'
      ++visibility
      target.value = value
    },
    leave(trigger?: HTMLElement) {
      const leavingPending = !!trigger && trigger === pending?.trigger
      if (leavingPending) { clearTimeout(switchTimer); pending = undefined }
      if (pinned || (trigger && trigger !== target.value?.trigger && !leavingPending)) return
      keep()
      const current = visibility
      timer = setTimeout(() => { if (current === visibility) close() }, 150)
    },
  }
}
export const intelligenceTipKey: InjectionKey<ReturnType<typeof createIntelligenceTip>> = Symbol('intelligence-tip')
