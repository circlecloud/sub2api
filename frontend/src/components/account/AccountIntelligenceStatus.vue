<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import IntelligenceTip from './IntelligenceTip.vue'
import { findIntelligenceEngine } from '@/utils/intelligenceEngine'
import { createIntelligenceTip, intelligenceTipKey, sameIntelligenceTipTarget, type IntelligenceTipTarget } from '@/composables/useIntelligenceTip'
import { intelligenceRun, intelligenceRunForLinkedSource, intelligenceRunForRequest, reconcileIntelligenceRuns, useIntelligenceProjection, type IntelligenceRun } from '@/utils/intelligenceRuntime'
import type { Account, IntelligenceLinkedSource, IntelligenceStatus, IntelligenceTaskSnapshot } from '@/types'
import { hasVisibleIntelligenceStatus, intelligenceCurrentModels, intelligenceHistory, intelligenceLinkedResult, intelligenceLinkedSources, intelligenceModelLatest, intelligenceModelHistoryView, intelligenceSharedHistorySource, intelligenceResultHistory, intelligenceRuntimeModels, isVisibleIntelligenceModel, sameIntelligenceRound } from '@/utils/intelligenceHistory'
import { intelligenceResultAppearance, intelligenceResultView, type IntelligenceResult } from '@/utils/intelligencePresentation'
const props = defineProps<{ status?: IntelligenceStatus; accountId?: number; snapshotScope?: number }>()
const { t } = useI18n()
const text = (key: string) => t(`admin.accounts.intelligence.${key}`)
const emit = defineEmits<{ 'open-test': [requestModel: string, round?: IntelligenceResult, upstream?: string, initialSnapshot?: IntelligenceTaskSnapshot]; refresh: [accountId: number]; 'terminal-pending': [accountId: number, scope: number | undefined, previous: Account['intelligence_status']]; terminal: [accountId: number, account: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']] }>()
const shared = inject(intelligenceTipKey, undefined)
const tip = shared || createIntelligenceTip()
const models = computed(() => intelligenceRuntimeModels(props.status))
const projectedRuns = useIntelligenceProjection(() => models.value, undefined, () => props.accountId)
watch(() => props.status, () => reconcileIntelligenceRuns(props.accountId, models.value, props.status?.runtime_available === true))
const currentEngine = computed(() => props.status?.engine === 'lm-detector')
const adapter = computed(() => findIntelligenceEngine(props.status?.engine))
const sourceKey = (source: IntelligenceLinkedSource) => JSON.stringify([source.group_id, source.request_model, source.upstream_model])
const groups = computed(() => {
  const status = props.status
  if (!currentEngine.value || !hasVisibleIntelligenceStatus(status)) return []
  const visibleModels = models.value.filter(isVisibleIntelligenceModel)
  const requests = [...new Set(visibleModels.map(model => model.request_model || model.model))]
  return requests.map(request => {
    const group = visibleModels.filter(model => (model.request_model || model.model) === request)
    const current = intelligenceCurrentModels(group)
    const upstream = current[0]?.model
    const runningModel = group.find(model => {
      const run = intelligenceRun(props.accountId, model)
      return run?.requestModel === request || projectedRuns.value.includes(model)
    })
    // Admission can bind a new route before the account projection refreshes.
    const ownedRun = intelligenceRun(props.accountId, runningModel) || (props.accountId ? intelligenceRunForRequest(props.accountId, request) : undefined)
    const run = ownedRun?.requestModel === request ? ownedRun : undefined
    const running = !!runningModel || !!run
    const entries = intelligenceResultHistory(status, request, undefined, { running })
    const hasCurrentHistory = current.some(model => intelligenceModelLatest(status, model) || intelligenceResultHistory(status, request, model.model).length > 0)
    const reasons = current.map(model => model.paused_reason).filter(reason => hasCurrentHistory || !['disabled', 'account_disabled', 'model_disabled'].includes(reason || ''))
    const reason = reasons.find(reason => reason && reason !== 'no_history') || reasons.find(Boolean)
    const rawLinkedSources = current.flatMap(intelligenceLinkedSources)
    const linkedSources = rawLinkedSources.filter((source, index, all) => all.findIndex(item => sourceKey(item) === sourceKey(source)) === index)
    const waiting = !running && (!linkedSources.length && !hasCurrentHistory || !!reason && reason !== 'no_history')
    const limit = Math.min(10, Math.max(1, status.history_count || 5))
    const visibleHistory = running ? (limit > 1 ? entries.slice(-(limit - 1)) : []) : entries
    const policies = current.flatMap(model => {
      const latest = intelligenceModelLatest(status, model)
      return latest && !visibleHistory.some(entry => sameIntelligenceRound(entry.item, latest)) ? [latest] : []
    })
    return { key: request, request, upstream, current, rawLinkedSources, linkedSources, hasCurrentHistory, runningUpstream: run?.upstreamModel || runningModel?.model, run, runningTaskId: run?.taskId || runningModel?.task_id, running, waiting, reason, policies, unsupported: ['unsupported_model', 'unsupported_account', 'compact_unsupported'].includes(reason || ''), visibleHistory }
  })
})
type ModelGroup = typeof groups.value[number]
type Target = { request: string; upstream?: string; runningUpstream?: string; taskId?: string; run?: IntelligenceRun }
type Section = { key: string; groups: ModelGroup[]; source?: Target; sourceKey?: string; sourceRunning?: boolean; hasHistory?: boolean; history?: ReturnType<typeof intelligenceResultHistory> }
function memberSource(group: ModelGroup) {
  return intelligenceSharedHistorySource(props.status, group.request)?.source
}
const sections = computed<Section[]>(() => {
  const status = props.status
  if (!status) return []
  const all = groups.value
  const targets = new Map<string, Set<string>>()
  const owners = new Map<string, Set<string>>()
  for (const group of all) for (const source of group.rawLinkedSources) {
    const target = JSON.stringify([source.request_model, source.upstream_model])
    const groupTargets = targets.get(source.group_id) || new Set<string>()
    groupTargets.add(target); targets.set(source.group_id, groupTargets)
    const sourceGroups = owners.get(source.request_model) || new Set<string>()
    sourceGroups.add(source.group_id); owners.set(source.request_model, sourceGroups)
  }
  const links = new Map<string, { source: Target; groups: Set<ModelGroup>; running: boolean; hasHistory: boolean | undefined; history: ReturnType<typeof intelligenceResultHistory> }>()
  for (const group of all) {
    const source = memberSource(group)
    if (!source || targets.get(source.group_id)?.size !== 1 || owners.get(source.request_model)?.size !== 1) continue
    const origin = all.find(item => item.request === source.request_model)
    if (!origin || origin.unsupported) continue
    const ownSources = origin.rawLinkedSources.filter(item => item.is_member)
    const ownSource = memberSource(origin)
    if (ownSources.length && (!ownSource || sourceKey(ownSource) !== sourceKey(source))) continue
    const matched = origin.current.filter(model => model.model === source.upstream_model && !model.require_compact && model.paused_reason !== 'configuration_changed')
    if (matched.length !== 1) continue
    const key = sourceKey(source)
    let linked = links.get(key)
    if (!linked) {
      const owned = intelligenceRun(props.accountId, matched[0])
      const run = owned?.requestModel === source.request_model && owned.upstreamModel === source.upstream_model && (owned.linkedGroupId === undefined || owned.linkedGroupId === source.group_id) ? owned : intelligenceRunForLinkedSource(props.accountId, source)
      const projected = projectedRuns.value.includes(matched[0]!) && (!matched[0]!.task_request_model || matched[0]!.task_request_model === source.request_model) && (!matched[0]!.task_upstream_model || matched[0]!.task_upstream_model === source.upstream_model) && (!owned || owned.linkedGroupId === undefined || owned.linkedGroupId === source.group_id)
      const running = !!run || projected
      const historyView = intelligenceModelHistoryView(status, source.request_model, source.upstream_model)
      const known = historyView.entries.filter(({ item }) => item.request_model === source.request_model && item.upstream_model === source.upstream_model && !item.require_compact)
      const entries = intelligenceHistory(known.map(entry => entry.item), status.history_count, { badge: { running } })
      const limit = Math.min(10, Math.max(1, status.history_count || 5))
      const hasResults = !!intelligenceModelLatest(status, matched[0]) || !!intelligenceLinkedResult(source, 'latest', status) || known.length > 0
      const historyAvailable = historyView.available
      const hasHistory = hasResults ? true : historyAvailable ? false : undefined
      linked = { source: { request: source.request_model, upstream: source.upstream_model, taskId: run?.taskId || (projected ? matched[0]!.task_id : undefined), run }, groups: new Set(), running, hasHistory, history: running ? (limit > 1 ? entries.slice(-(limit - 1)) : []) : entries }
      links.set(key, linked)
    }
    linked.groups.add(origin)
    linked.groups.add(group)
  }
  const result: Section[] = []
  const placed = new Set<ModelGroup>()
  for (const group of all) {
    if (placed.has(group)) continue
    const linked = [...links.entries()].find(([, item]) => item.groups.size > 1 && item.groups.has(group))
    if (!linked) { result.push({ key: group.key, groups: [group] }); placed.add(group); continue }
    const [key, entry] = linked
    const members = all.filter(item => entry.groups.has(item))
    members.forEach(item => placed.add(item))
    result.push({ key: `linked:${key}`, groups: members, source: entry.source, sourceKey: key, sourceRunning: entry.running, hasHistory: entry.hasHistory, history: entry.history })
  }
  return result
})
function runningTargets(group: ModelGroup, section: Section): Target[] {
  const shared = section.sourceRunning ? section.source : undefined
  const own = group.running ? { request: group.request, upstream: group.runningUpstream, runningUpstream: group.runningUpstream, taskId: group.runningTaskId, run: group.run } : undefined
  const same = shared && own && (shared.run && shared.run === own.run || shared.taskId && shared.taskId === own.taskId || shared.request === own.request && shared.upstream === own.upstream)
  return [...(shared ? [shared] : []), ...(own && !same ? [own] : [])]
}
function visibleSources(group: ModelGroup, section: Section) {
  return group.linkedSources.filter(source => (source.blocked || source.is_member && source.request_model !== group.request) && sourceKey(source) !== section.sourceKey)
}
function sourceLabel(group: ModelGroup, source: IntelligenceLinkedSource) {
  return `${t('admin.accounts.intelligence.linkedModelInfo', { model: group.request })} · ${t(`admin.accounts.intelligence.${source.blocked ? 'linkedBlocked' : 'linkedResult'}`, { model: source.request_model })}`
}
function showWaiting(group: ModelGroup, section: Section) {
  if (!section.source || group.reason && group.reason !== 'no_history') return group.waiting
  return !section.sourceRunning && !group.running && !group.hasCurrentHistory && section.hasHistory === false
}
function visiblePolicies(group: ModelGroup, section: Section) {
  const history = section.history
  if (!history) return group.policies
  return group.current.flatMap(model => {
    const latest = intelligenceModelLatest(props.status, model)
    return latest && !history.some(entry => sameIntelligenceRound(entry.item, latest)) ? [latest] : []
  })
}
function targetIdentity(group: Target, source: IntelligenceTipTarget['source'], round?: IntelligenceResult) {
  return { accountId: props.accountId, request: group.request, upstreamModel: source === 'running' ? group.runningUpstream || group.upstream : group.upstream,
    source, round, taskId: source === 'running' ? group.taskId : undefined, run: source === 'running' ? group.run : undefined }
}
function open(event: Event, group: Target, source: IntelligenceTipTarget['source'] = 'model', round?: IntelligenceResult, click = false) {
  tip.open({ trigger: event.currentTarget as HTMLElement, ...targetIdentity(group, source, round),
    status: () => props.status, scope: () => props.snapshotScope,
    details: (selectedRound, selectedUpstream, selectedRequest, initialSnapshot) => {
      const request = selectedRequest || selectedRound?.request_model || group.request
      if (initialSnapshot) emit('open-test', request, selectedRound, selectedUpstream, initialSnapshot)
      else if (selectedUpstream) emit('open-test', request, selectedRound, selectedUpstream)
      else if (selectedRound) emit('open-test', request, selectedRound)
      else emit('open-test', request)
    },
    refresh: id => emit('refresh', id), pending: (id, scope, previous) => emit('terminal-pending', id, scope, previous),
    terminal: (id, account, scope, previous) => emit('terminal', id, account, scope, previous),
  }, click, event.type === 'focus')
}
function expanded(group: Target, testid: string, owner?: string, round?: IntelligenceResult) {
  const selected = tip.target.value
  if (!selected) return false
  const source = round ? 'history' : testid === 'intelligence-running' ? 'running' : testid === 'intelligence-waiting' ? 'waiting' : 'model'
  const same = sameIntelligenceTipTarget(selected, { ...selected, ...targetIdentity(group, source, round) })
  const anchorOwner = selected.trigger.dataset.runningOwner || selected.trigger.closest('[data-testid="intelligence-model-tag"]')?.querySelector('[data-testid="intelligence-model-name"]')?.textContent?.trim()
  return same && (source === 'running' ? !owner || anchorOwner === owner : selected.trigger.dataset.testid === testid)
}
function leave(event: Event) { tip.leave(event.currentTarget as HTMLElement) }
const container = ref<HTMLElement>()
const resultScrollTargets = computed(() => sections.value.flatMap(section => section.groups.map(group => ({
  key: JSON.stringify([props.accountId, group.key]),
  results: [...(section.history ?? group.visibleHistory).map(entry => entry.item), ...visiblePolicies(group, section)].map(item => JSON.stringify([item.engine, item.request_model, item.upstream_model, !!item.require_compact, item.round_id || item.checked_at])),
  runs: runningTargets(group, section),
}))))
const resultPositions = new Map<HTMLElement, { key: string; results: Set<string>; runs: Target[]; followEnd: boolean }>()
function sameScrollRun(current: Target, previous: Target) {
  if (current.run && previous.run) return current.run === previous.run
  return current.request === previous.request && current.upstream === previous.upstream && (!current.taskId || !previous.taskId || current.taskId === previous.taskId)
}
let resultObserver: ResizeObserver | undefined
function scrollToLatest(element: HTMLElement) {
  if (getComputedStyle(element).overflowX === 'auto') element.scrollLeft = Math.max(0, element.scrollWidth - element.clientWidth)
}
function keepResultPosition(event: Event) {
  const element = event.currentTarget as HTMLElement
  const position = resultPositions.get(element)
  if (position) position.followEnd = element.scrollWidth - element.clientWidth - element.scrollLeft <= 1
}
function updateResultPosition(element: HTMLElement, target: typeof resultScrollTargets.value[number]) {
  const previous = resultPositions.get(element)
  const sameTarget = previous?.key === target.key
  const results = sameTarget && previous ? previous.results : new Set<string>()
  const reposition = !sameTarget || target.results.some(key => !results.has(key)) || target.runs.some(run => !previous?.runs.some(old => sameScrollRun(run, old)))
  for (const key of target.results) { results.delete(key); results.add(key) }
  while (results.size > 64) results.delete(results.values().next().value!)
  resultPositions.set(element, { ...target, results, followEnd: reposition || !!previous?.followEnd })
  if (reposition) scrollToLatest(element)
}
watch([container, resultScrollTargets], () => {
  const elements = new Set(container.value?.querySelectorAll<HTMLElement>('.intelligence-model-content') || [])
  for (const element of resultPositions.keys()) if (!elements.has(element)) { resultObserver?.unobserve(element); resultPositions.delete(element) }
  if (!resultObserver && typeof ResizeObserver !== 'undefined') resultObserver = new ResizeObserver(entries => {
    for (const { target } of entries) if (resultPositions.get(target as HTMLElement)?.followEnd) scrollToLatest(target as HTMLElement)
  })
  let index = 0
  for (const element of elements) {
    if (!resultPositions.has(element)) resultObserver?.observe(element)
    updateResultPosition(element, resultScrollTargets.value[index++]!)
  }
}, { flush: 'post' })
onBeforeUnmount(() => { resultObserver?.disconnect(); resultPositions.clear(); if (container.value) tip.release(container.value) })
const buttonClass = 'inline-flex h-5 min-w-0 max-w-full items-center gap-1 px-1.5 py-0 text-[10px] font-medium leading-tight focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500'
const neutral = 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-400'
</script>
<template>
  <div v-if="groups.length" ref="container" class="intelligence-status grid min-w-0 max-w-full gap-0.5" :data-testid="adapter?.testIds.status">
    <div v-for="section in sections" :key="section.key" :class="section.source ? 'intelligence-linked-group' : 'contents'" :data-testid="section.source ? 'intelligence-linked-group' : undefined">
      <span v-if="section.source" aria-hidden="true" class="intelligence-linked-rail text-purple-700 dark:text-purple-400" :style="{ gridRow: `1 / span ${section.groups.length}` }" />
      <div v-for="(group, row) in section.groups" :key="group.key" class="intelligence-model-row grid min-w-0 max-w-full flex-nowrap items-stretch" :class="{ 'intelligence-linked-row': section.source }" :style="section.source ? { gridRow: row + 1 } : undefined" data-testid="intelligence-model-tag">
        <button type="button" aria-haspopup="dialog" :aria-controls="tip.id" @touchstart.passive="tip.touch" @pointermove="$event.pointerType === 'mouse' && tip.mouse() && open($event, group)" :aria-expanded="expanded(group, 'intelligence-model-name')" :class="[buttonClass, 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-400']" data-testid="intelligence-model-name" @mouseenter="open($event, group)" @mouseleave="leave" @focus="open($event, group)" @click.stop="open($event, group, 'model', undefined, true)"><svg aria-hidden="true" class="h-3 w-3 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.7"><path stroke-linecap="round" stroke-linejoin="round" d="M12 5a3 3 0 0 0-5.8-1A4 4 0 0 0 3 10a4 4 0 0 0 1 7 4 4 0 0 0 8 2V5Zm0 0a3 3 0 0 1 5.8-1A4 4 0 0 1 21 10a4 4 0 0 1-1 7 4 4 0 0 1-8 2" /></svg><span class="truncate">{{ group.request }}</span></button>
        <button v-if="section.source" type="button" aria-haspopup="dialog" :aria-controls="tip.id" :aria-label="t('admin.accounts.intelligence.viewSource', { model: section.source.request })" :class="[buttonClass, 'intelligence-linked-chain !p-0 text-purple-700 dark:text-purple-400']" :data-first="row === 0 ? '' : undefined" :data-last="row === section.groups.length - 1 ? '' : undefined" data-testid="intelligence-linked-chain" :aria-expanded="expanded(section.source, 'intelligence-linked-chain')" @touchstart.passive="tip.touch" @pointermove="$event.pointerType === 'mouse' && tip.mouse() && open($event, section.source)" @mouseenter="open($event, section.source)" @mouseleave="leave" @focus="open($event, section.source)" @click.stop="open($event, section.source, 'model', undefined, true)"><svg aria-hidden="true" class="h-3 w-3 shrink-0 opacity-[0.72]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" /><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" /></svg></button>
        <span class="intelligence-model-content" :class="{ 'intelligence-linked-content': section.source }" @scroll.passive="keepResultPosition">
          <button v-for="source in visibleSources(group, section)" :key="sourceKey(source)" type="button" aria-haspopup="dialog" :aria-controls="tip.id" :aria-label="sourceLabel(group, source)" :title="sourceLabel(group, source)" :class="[buttonClass, source.blocked ? 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400' : [neutral, 'h-5 w-5 shrink-0 justify-center !p-0']]" data-testid="intelligence-linked-source" :aria-expanded="expanded(group, 'intelligence-linked-source')" @click.stop="open($event, group, 'model', undefined, true)" @mouseenter="open($event, group)" @mouseleave="leave" @focus="open($event, group)"><template v-if="source.blocked">{{ t('admin.accounts.intelligence.linkedBlocked', { model: source.request_model }) }}</template><svg v-else aria-hidden="true" class="h-3 w-3 shrink-0 opacity-[0.72]" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" /><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" /></svg></button>
          <button v-if="showWaiting(group, section)" type="button" aria-haspopup="dialog" :aria-controls="tip.id" :aria-expanded="expanded(group, 'intelligence-waiting')" :aria-label="`${group.request}: ${group.unsupported ? text('unsupported') : group.reason && group.reason !== 'no_history' ? text('paused') : text(adapter?.pendingLabel || 'pending')}`" class="inline-flex h-5 shrink-0 items-center px-1.5 text-[10px] focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500" :class="neutral" data-testid="intelligence-waiting" @touchstart.passive="tip.touch" @pointermove="$event.pointerType === 'mouse' && tip.mouse() && open($event, group, 'waiting')" @mouseenter="open($event, group, 'waiting')" @mouseleave="leave" @focus="open($event, group, 'waiting')" @click.stop="open($event, group, 'waiting', undefined, true)">{{ group.unsupported ? text('unsupported') : group.reason && group.reason !== 'no_history' ? text('paused') : text(adapter?.pendingLabel || 'pending') }}</button>
          <button v-for="({ item, key }, index) in section.history ?? group.visibleHistory" :key="key" type="button" aria-haspopup="dialog" :aria-controls="tip.id" @touchstart.passive="tip.touch" @pointermove="$event.pointerType === 'mouse' && tip.mouse() && open($event, group, 'history', item)" :class="[buttonClass, 'h-5 w-5 shrink-0 justify-center !p-0', intelligenceResultAppearance(item).color]" :aria-label="`${section.source ? t('admin.accounts.intelligence.viewSource', { model: section.source.request }) : group.request}: ${t('admin.accounts.intelligence.probe', { index: index + 1 })} · ${text(intelligenceResultView(item).label)} (${item.checked_at})`" :data-testid="adapter?.testIds.history" :aria-expanded="expanded(group, adapter?.testIds.history || '', undefined, item)" @mouseenter="open($event, group, 'history', item)" @mouseleave="leave" @focus="open($event, group, 'history', item)" @click.stop="open($event, group, 'history', item, true)">{{ intelligenceResultAppearance(item).symbol }}</button>
          <button v-for="item in visiblePolicies(group, section)" :key="`policy:${item.upstream_model}:${item.round_id}`" type="button" aria-haspopup="dialog" :aria-controls="tip.id" :class="[buttonClass, 'h-5 w-5 shrink-0 justify-center !p-0', intelligenceResultAppearance(item).color]" :aria-label="`${group.request}: ${text('currentPolicy')} · ${text(intelligenceResultView(item).label)}`" data-testid="intelligence-current-result" :aria-expanded="expanded(group, 'intelligence-current-result', undefined, item)" @touchstart.passive="tip.touch" @pointermove="$event.pointerType === 'mouse' && tip.mouse() && open($event, group, 'history', item)" @mouseenter="open($event, group, 'history', item)" @mouseleave="leave" @focus="open($event, group, 'history', item)" @click.stop="open($event, group, 'history', item, true)">{{ intelligenceResultAppearance(item).symbol }}</button>
          <button v-for="running in runningTargets(group, section)" :key="`running:${running.request}:${running.upstream}`" type="button" aria-haspopup="dialog" :aria-controls="tip.id" :aria-label="`${text('detecting')} · ${running.request}`" :data-running-owner="group.request" @touchstart.passive="tip.touch" @pointermove="$event.pointerType === 'mouse' && tip.mouse() && open($event, running, 'running')" :class="[buttonClass, 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400']" :aria-expanded="expanded(running, 'intelligence-running', group.request)" data-testid="intelligence-running" @mouseenter="open($event, running, 'running')" @mouseleave="leave" @focus="open($event, running, 'running')" @click.stop="open($event, running, 'running', undefined, true)">{{ text('detecting') }}<template v-if="runningTargets(group, section).length > 1"> · {{ running.request }}</template></button>
        </span>
      </div>
    </div>
  </div>
  <IntelligenceTip v-if="!shared" :tip="tip" />
</template>
<style scoped>
.intelligence-status {
  grid-template-columns: max-content 20px max-content;
  column-gap: 0;
  width: max-content;
  margin-inline: auto;
}
.intelligence-model-row {
  grid-template-columns: subgrid;
  grid-column: 1 / -1;
  flex-wrap: nowrap;
  min-width: max-content;
  border-radius: 0;
}
.intelligence-linked-group {
  display: grid;
  grid-template-columns: subgrid;
  grid-column: 1 / -1;
  column-gap: 0;
  row-gap: 2px;
  align-items: stretch;
  position: relative;
}
.intelligence-linked-rail {
  grid-column: 2;
  position: relative;
  pointer-events: none;
}
.intelligence-linked-rail::before {
  content: '';
  position: absolute;
  inset: 0;
  background: currentColor;
  opacity: .08;
  border-radius: 0;
}
.intelligence-linked-row {
  position: relative;
}
.intelligence-model-row > [data-testid="intelligence-model-name"] {
  grid-column: 1;
  justify-self: end;
  justify-content: flex-start;
  align-self: center;
  border-radius: 6px 0 0 6px;
}
.intelligence-linked-chain {
  grid-column: 2;
  position: relative;
  width: 20px;
  height: 100%;
  min-height: 20px;
  justify-content: center;
}
.intelligence-linked-chain::before,
.intelligence-linked-chain::after {
  content: '';
  position: absolute;
  left: 9.5px;
  width: 1px;
  background: currentColor;
  opacity: .2;
  pointer-events: none;
}
.intelligence-linked-chain::before { top: -1px; bottom: calc(50% + 8px); }
.intelligence-linked-chain::after { top: calc(50% + 8px); bottom: -1px; }
.intelligence-linked-chain[data-first]::before,
.intelligence-linked-chain[data-last]::after { display: none; }
.intelligence-model-content {
  display: flex;
  flex-wrap: nowrap;
  grid-column: 2 / -1;
  justify-self: start;
  min-width: max-content;
  max-width: none;
  align-items: stretch;
  overflow: hidden;
  border-radius: 0 6px 6px 0;
}
.intelligence-linked-content { grid-column: 3; }
.intelligence-linked-content > [data-testid="intelligence-linked-source"] { order: 1; }
@media (max-width: 767px) {
  .intelligence-status {
    grid-template-columns: minmax(0, max-content) 20px minmax(0, max-content);
    width: max-content;
    margin-inline: auto 0;
  }
  .intelligence-model-row {
    min-width: 0;
    height: 1.25rem;
  }
  .intelligence-linked-group {
    min-width: 0;
    grid-auto-rows: 1.25rem;
  }
  .intelligence-linked-rail {
    position: absolute;
    inset: 0;
    width: 20px;
  }
  .intelligence-linked-chain {
    height: 1.25rem;
  }
  .intelligence-model-content {
    justify-self: stretch;
    min-width: 0;
    max-width: 100%;
    height: 1.25rem;
    align-items: center;
    overflow-x: auto;
    overflow-y: hidden;
    overscroll-behavior-x: contain;
    scrollbar-width: none;
  }
  .intelligence-model-content::-webkit-scrollbar {
    display: none;
  }
  .intelligence-model-content > button {
    flex-shrink: 0;
    max-width: none;
    white-space: nowrap;
  }
}
</style>
