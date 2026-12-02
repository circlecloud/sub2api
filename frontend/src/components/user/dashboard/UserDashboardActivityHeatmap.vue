<template>
  <section
    ref="heatmapElement"
    class="activity-heatmap card relative overflow-hidden p-4 sm:p-5"
    :style="calendarStyle"
    data-test="dashboard-activity-heatmap"
  >
    <div class="mb-4 flex flex-wrap items-start justify-between gap-2">
      <h2 class="text-sm font-semibold text-gray-900 dark:text-white">
        {{ t('dashboard.activity.title') }}
      </h2>
      <div class="min-w-0 max-w-full text-right">
        <div class="flex max-w-full flex-wrap items-center justify-end gap-x-3 gap-y-1 text-xs text-gray-500 dark:text-gray-400">
          <p class="whitespace-nowrap" data-test="activity-active-days">
            {{ t('dashboard.activity.activeDays', { count: calendar.activeDays }) }}
          </p>
          <p class="whitespace-nowrap" data-test="activity-summary-tokens">
            {{ t('dashboard.activity.tokens') }} <span class="text-gray-700 dark:text-gray-200">{{ activitySummary.tokens }}</span>
          </p>
          <p class="whitespace-nowrap" data-test="activity-summary-requests">
            {{ t('dashboard.activity.requests') }} <span class="text-gray-700 dark:text-gray-200">{{ activitySummary.requests }} {{ t('dashboard.activity.requestUnit') }}</span>
          </p>
          <p class="whitespace-nowrap" data-test="activity-summary-cost">
            {{ t('dashboard.activity.cost') }} <span class="text-gray-700 dark:text-gray-200">{{ activitySummary.cost }}</span>
          </p>
        </div>
        <p v-if="error" class="mt-1 text-xs text-rose-600 dark:text-rose-400" role="status">
          {{ error }}
        </p>
      </div>
    </div>

    <div
      ref="scrollContainer"
      class="activity-scroll max-w-full overflow-x-auto pb-2"
      data-test="activity-scroll"
    >
      <div class="activity-layout">
        <div class="weekday-labels" aria-hidden="true">
          <span
            v-for="label in weekdayLabels"
            :key="label.index"
            :style="{ gridRow: String(label.index + 2) }"
          >
            {{ label.text }}
          </span>
        </div>

        <div
          class="activity-grid"
          role="grid"
          :aria-label="t('dashboard.activity.gridLabel')"
          @pointerover="onGridPointerOver"
          @pointermove="onGridPointerMove"
          @pointerdown="onGridPointerDown"
          @pointercancel="onGridPointerCancel"
          @click="onGridClick"
          @pointerleave="onGridPointerLeave"
          @focusin="onGridFocusIn"
          @focusout="onGridFocusOut"
          @keydown="onGridKeyDown"
        >
          <span
            v-for="(month, monthIndex) in calendar.months"
            :key="month.key"
            class="month-label"
            :class="{ 'month-label-last': monthIndex === calendar.months.length - 1 }"
            :style="{ gridColumn: String(month.weekIndex + 1) }"
            aria-hidden="true"
          >
            {{ formatMonthLabel(month.dateValues) }}
          </span>

          <span
            v-for="day in calendar.days"
            :key="day.date"
            role="gridcell"
            class="activity-cell"
            :class="[
              levelClass(day.level),
              { 'activity-cell-active': tooltipVisible && activeDay?.date === day.date },
            ]"
            :data-date="day.date"
            :data-level="day.level"
            :aria-label="formatAriaLabel(day)"
            :aria-describedby="tooltipVisible && activeDay?.date === day.date ? tooltipId : undefined"
            :tabindex="keyboardDayDate === day.date ? 0 : -1"
            :style="{
              gridColumn: String(day.weekIndex + 1),
              gridRow: String(day.weekdayIndex + 2),
            }"
          />
        </div>
      </div>
    </div>

    <div class="mt-2 flex items-center justify-end gap-1.5 text-[11px] text-gray-500 dark:text-gray-400">
      <span>{{ t('dashboard.activity.less') }}</span>
      <span
        v-for="level in legendLevels"
        :key="level"
        class="activity-cell static-cell"
        :class="levelClass(level)"
        aria-hidden="true"
      />
      <span>{{ t('dashboard.activity.more') }}</span>
    </div>

    <div
      v-if="showDelayedLoading"
      class="absolute inset-0 z-10 flex items-center justify-center bg-white/70 backdrop-blur-[1px] dark:bg-dark-800/75"
      data-test="activity-loading-overlay"
    >
      <div class="flex items-center gap-3 rounded-xl bg-white/90 px-4 py-3 text-sm font-medium text-gray-700 shadow-sm ring-1 ring-gray-200 dark:bg-dark-900/90 dark:text-gray-200 dark:ring-dark-700">
        <LoadingSpinner size="sm" />
        <span>{{ t('dashboard.activity.calculating') }}</span>
      </div>
    </div>

    <Teleport to="body">
      <div
        v-show="tooltipVisible"
        ref="tooltipElement"
        :id="tooltipId"
        role="tooltip"
        class="activity-tooltip fixed z-[99999] w-max max-w-[calc(100vw-1rem)] rounded-lg border border-gray-200 bg-white px-3 py-2 text-xs leading-relaxed text-gray-700 shadow-xl ring-1 ring-black/5 dark:border-dark-700 dark:bg-dark-800 dark:text-gray-200 dark:ring-white/10"
        style="pointer-events: none"
        :style="tooltipStyle"
        data-test="activity-tooltip"
      >
        <p class="font-semibold text-gray-900 dark:text-white">{{ activeDay ? formatDate(activeDay) : '' }}</p>
        <p class="mt-1">{{ activeDay ? formatTokenLine(activeDay) : '' }}</p>
        <p>{{ activeDay ? formatRequestLine(activeDay) : '' }}</p>
        <p>{{ activeDay ? formatCostLine(activeDay) : '' }}</p>
      </div>
    </Teleport>
  </section>
</template>

<script setup lang="ts">
import {
  computed,
  nextTick,
  onBeforeUnmount,
  onMounted,
  ref,
  watch,
} from 'vue'
import { useI18n } from 'vue-i18n'

import type { DashboardActivityResponse } from '@/api/usage'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import {
  buildDashboardActivityCalendar,
  type DashboardActivityCalendarDay,
} from '@/utils/dashboardActivityHeatmap'

const LOADING_OVERLAY_DELAY_MS = 180
const MIN_CELL_SIZE = 11
const MAX_CELL_SIZE = 24
const GRID_GAP = 4
const GRID_RIGHT_GUTTER = 4
const LABEL_WIDTH = 34
const LABEL_HEIGHT = 16
const TOOLTIP_MARGIN = 8
const TOOLTIP_GAP = 8
const LIGHT_COLOR_ANCHORS = [[204, 251, 241], [94, 234, 212], [20, 184, 166], [15, 118, 110]]
const DARK_COLOR_ANCHORS = [[48, 73, 96], [69, 101, 128], [99, 131, 154], [135, 164, 183]]

const props = withDefaults(
  defineProps<{
    data: DashboardActivityResponse | null
    loading?: boolean
    error?: string
  }>(),
  {
    loading: false,
    error: '',
  },
)

const { t, locale } = useI18n()
const heatmapElement = ref<HTMLElement | null>(null)
const scrollContainer = ref<HTMLElement | null>(null)
const tooltipElement = ref<HTMLElement | null>(null)
const activeDay = ref<DashboardActivityCalendarDay | null>(null)
const tooltipVisible = ref(false)
const tooltipStyle = ref<Record<string, string>>({ left: '0px', top: '0px' })
const keyboardDayDate = ref('')
const tooltipId = 'dashboard-activity-tooltip'
const showDelayedLoading = ref(false)
const cellSize = ref(MIN_CELL_SIZE)
let loadingTimer: number | undefined
let resizeObserver: ResizeObserver | undefined
let tooltipFrame: number | undefined
let activeCell: HTMLElement | null = null
let pendingAnchor: HTMLElement | null = null
let pinnedCell: HTMLElement | null = null
let tooltipScrollElement: HTMLElement | null = null
let lastPointerCell: HTMLElement | null = null
let lastPointerType = ''
let isMounted = false

const calendar = computed(() => buildDashboardActivityCalendar(props.data))
const legendLevels = computed(() => Array.from({ length: calendar.value.levelCount }, (_, level) => level))
const levelColors = computed(() => {
  const colors: Record<string, string> = {}
  for (const [theme, anchors] of [['light', LIGHT_COLOR_ANCHORS], ['dark', DARK_COLOR_ANCHORS]] as const) {
    for (const level of legendLevels.value.slice(1)) {
      const position = (level - 1) / (calendar.value.levelCount - 2) * (anchors.length - 1)
      const lower = Math.floor(position)
      const upper = Math.min(lower + 1, anchors.length - 1)
      const fraction = position - lower
      const channels = anchors[lower].map((channel, index) =>
        Math.round(channel + (anchors[upper][index] - channel) * fraction),
      )
      colors[`--activity-level-${level}-${theme}-color`] = `rgb(${channels.join(' ')})`
    }
  }
  return colors
})
const activityDaysByDate = computed(
  () => new Map(calendar.value.days.map((day) => [day.date, day])),
)
const calendarStyle = computed(() => ({
  '--activity-week-count': String(calendar.value.weekCount),
  '--activity-cell-size': `${cellSize.value}px`,
  '--activity-column-gap': `${GRID_GAP}px`,
  '--activity-row-gap': `${GRID_GAP}px`,
  '--activity-grid-right-gutter': `${GRID_RIGHT_GUTTER}px`,
  '--activity-label-width': `${LABEL_WIDTH}px`,
  '--activity-label-height': `${LABEL_HEIGHT}px`,
  '--activity-level-0-light-color': 'rgb(229 231 235)',
  '--activity-level-0-dark-color': 'rgb(30 41 59)',
  ...levelColors.value,
}))
const isChinese = computed(() => String(locale.value).toLowerCase().startsWith('zh'))
const activitySummary = computed(() => {
  const totals = calendar.value.days.reduce((sum, day) => ({
    tokens: sum.tokens + day.total_tokens,
    requests: sum.requests + day.requests,
    cost: sum.cost + day.actual_cost,
  }), { tokens: 0, requests: 0, cost: 0 })
  const tokens = new Intl.NumberFormat(locale.value, {
    notation: 'compact',
    compactDisplay: 'long',
    maximumFractionDigits: 2,
  }).format(totals.tokens)

  return {
    tokens: isChinese.value ? tokens.replace(/\s+/g, '') : tokens,
    requests: new Intl.NumberFormat(locale.value, { maximumFractionDigits: 0 }).format(totals.requests),
    cost: `$${totals.cost.toFixed(2)}`,
  }
})
const weekdayLabels = computed(() =>
  [1, 3, 5].map((index) => {
    const matchingDay = calendar.value.days.find((day) => day.weekdayIndex === index)
    return {
      index,
      text: matchingDay
        ? new Intl.DateTimeFormat(locale.value, { weekday: 'short' }).format(matchingDay.dateValue)
        : '',
    }
  }),
)

function levelClass(level: number): string {
  return `activity-level-${level}`
}

function formatMonth(date: Date): string {
  return new Intl.DateTimeFormat(locale.value, { month: 'short' }).format(date)
}

function formatMonthLabel(dates: Date[]): string {
  return dates.map(formatMonth).join(' / ')
}

function formatDate(day: DashboardActivityCalendarDay): string {
  if (isChinese.value) {
    const weekday = new Intl.DateTimeFormat(locale.value, { weekday: 'long' }).format(day.dateValue)
    return `${day.date} ${weekday}`
  }

  return new Intl.DateTimeFormat(locale.value, {
    year: 'numeric',
    month: 'long',
    day: 'numeric',
    weekday: 'long',
  }).format(day.dateValue)
}

function formatTokens(value: number): string {
  const formatted = new Intl.NumberFormat(locale.value, {
    notation: 'compact',
    compactDisplay: 'long',
    maximumFractionDigits: 1,
  }).format(value)
  return isChinese.value ? formatted.replace(/\s+/g, '').replace(/([\d.])([\p{Script=Han}])/u, '$1 $2') : formatted
}

function formatRequests(value: number): string {
  if (isChinese.value) return String(Math.round(value))
  return new Intl.NumberFormat(locale.value, { maximumFractionDigits: 0 }).format(value)
}

function formatCost(value: number): string {
  if (isChinese.value) {
    return `$${new Intl.NumberFormat(locale.value, {
      maximumFractionDigits: 4,
      useGrouping: false,
    }).format(value)}`
  }
  return new Intl.NumberFormat(locale.value, {
    style: 'currency',
    currency: 'USD',
    maximumFractionDigits: 4,
  }).format(value)
}

function formatTokenLine(day: DashboardActivityCalendarDay): string {
  return `${t('dashboard.activity.tokens')}: ${formatTokens(day.total_tokens)}`
}

function formatRequestLine(day: DashboardActivityCalendarDay): string {
  return `${t('dashboard.activity.requests')}: ${formatRequests(day.requests)} ${t('dashboard.activity.requestUnit')}`.trim()
}

function formatCostLine(day: DashboardActivityCalendarDay): string {
  return `${t('dashboard.activity.cost')}: ${formatCost(day.actual_cost)}`
}

function formatAriaLabel(day: DashboardActivityCalendarDay): string {
  return [formatDate(day), formatTokenLine(day), formatRequestLine(day), formatCostLine(day)].join(', ')
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), Math.max(min, max))
}

function updateTooltipPosition(): void {
  tooltipFrame = undefined
  const anchor = pendingAnchor
  pendingAnchor = null
  if (!isMounted || !anchor || anchor !== activeCell || !tooltipVisible.value) return

  const tooltip = tooltipElement.value
  if (!tooltip) return

  const rect = anchor.getBoundingClientRect()
  const tooltipWidth = tooltip.offsetWidth
  const tooltipHeight = tooltip.offsetHeight
  const viewportWidth = window.innerWidth || document.documentElement.clientWidth || 0
  const centeredLeft = rect.left + (rect.width - tooltipWidth) / 2
  const left = clamp(
    centeredLeft,
    TOOLTIP_MARGIN,
    viewportWidth - tooltipWidth - TOOLTIP_MARGIN,
  )
  const aboveTop = rect.top - tooltipHeight - TOOLTIP_GAP
  const top = aboveTop >= TOOLTIP_MARGIN ? aboveTop : rect.bottom + TOOLTIP_GAP

  tooltipStyle.value = {
    left: `${Math.round(left)}px`,
    top: `${Math.round(top)}px`,
  }
}

function scheduleTooltipPosition(anchor = activeCell): void {
  if (!isMounted || !anchor || !tooltipVisible.value) return
  pendingAnchor = anchor
  if (tooltipFrame !== undefined) return

  void nextTick(() => {
    if (!isMounted || tooltipFrame !== undefined || !pendingAnchor || !tooltipVisible.value) return
    tooltipFrame = window.requestAnimationFrame(updateTooltipPosition)
  })
}

function getActivityCell(event: Event): HTMLElement | null {
  if (!(event.target instanceof Element) || !(event.currentTarget instanceof HTMLElement)) return null
  const cell = event.target.closest<HTMLElement>('.activity-cell[data-date]')
  return cell && event.currentTarget.contains(cell) ? cell : null
}

function showTooltip(cell: HTMLElement): void {
  const day = activityDaysByDate.value.get(cell.dataset.date ?? '')
  if (!day) return

  activeCell = cell
  activeDay.value = day
  tooltipVisible.value = true
  scheduleTooltipPosition(cell)
}

function activatePointerCell(event: PointerEvent): void {
  if (event.pointerType === 'touch' || event.pointerType === 'pen' || pinnedCell) return
  const cell = getActivityCell(event)
  if (!cell || cell === activeCell) return
  showTooltip(cell)
}

function onGridPointerOver(event: PointerEvent): void {
  activatePointerCell(event)
}

function onGridPointerMove(event: PointerEvent): void {
  activatePointerCell(event)
}

function onGridPointerDown(event: PointerEvent): void {
  const cell = getActivityCell(event)
  if ((event.pointerType !== 'touch' && event.pointerType !== 'pen') || !cell) {
    lastPointerType = ''
    lastPointerCell = null
    return
  }

  lastPointerType = event.pointerType
  lastPointerCell = cell
}

function onGridPointerCancel(): void {
  lastPointerType = ''
  lastPointerCell = null
}

function onGridPointerLeave(event: PointerEvent): void {
  if (event.pointerType === 'touch' || pinnedCell) return
  hideTooltip()
}

function onGridClick(event: MouseEvent): void {
  const pointerType = lastPointerType
  const pointerCell = lastPointerCell
  lastPointerType = ''
  lastPointerCell = null
  if (pointerType !== 'touch' && pointerType !== 'pen') return

  const cell = getActivityCell(event)
  if (!cell || cell !== pointerCell) return

  keyboardDayDate.value = cell.dataset.date ?? ''
  if (pinnedCell === cell) {
    hideTooltip()
    return
  }

  pinnedCell = cell
  showTooltip(cell)
}

function onGridFocusIn(event: FocusEvent): void {
  const cell = getActivityCell(event)
  if (!cell) return
  keyboardDayDate.value = cell.dataset.date ?? ''
  showTooltip(cell)
}

function onGridFocusOut(event: FocusEvent): void {
  if (pinnedCell || !(event.currentTarget instanceof HTMLElement)) return
  if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
  hideTooltip()
}

function focusDayAtOffset(cell: HTMLElement, offset: number): void {
  const currentIndex = calendar.value.days.findIndex((day) => day.date === cell.dataset.date)
  if (currentIndex < 0) return
  const nextIndex = clamp(currentIndex + offset, 0, calendar.value.days.length - 1)
  const date = calendar.value.days[nextIndex]?.date
  if (!date) return

  keyboardDayDate.value = date
  const grid = cell.closest<HTMLElement>('.activity-grid')
  grid?.querySelector<HTMLElement>(`.activity-cell[data-date="${date}"]`)?.focus()
}

function onGridKeyDown(event: KeyboardEvent): void {
  const cell = getActivityCell(event)
  if (!cell) return

  const offsets: Partial<Record<string, number>> = {
    ArrowUp: -1,
    ArrowDown: 1,
    ArrowLeft: -7,
    ArrowRight: 7,
  }
  const offset = offsets[event.key]
  if (offset !== undefined) {
    event.preventDefault()
    focusDayAtOffset(cell, offset)
    return
  }

  if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    if (pinnedCell === cell) hideTooltip()
    else {
      pinnedCell = cell
      showTooltip(cell)
    }
  }
}

function cancelTooltipFrame(): void {
  pendingAnchor = null
  if (tooltipFrame === undefined) return
  window.cancelAnimationFrame(tooltipFrame)
  tooltipFrame = undefined
}

function hideTooltip(): void {
  cancelTooltipFrame()
  tooltipVisible.value = false
  activeCell = null
  activeDay.value = null
  pinnedCell = null
}

function onDocumentPointerDown(event: PointerEvent): void {
  if (!pinnedCell || !(event.target instanceof Node) || heatmapElement.value?.contains(event.target)) return
  hideTooltip()
}

function onDocumentKeyDown(event: KeyboardEvent): void {
  if (event.key === 'Escape' && tooltipVisible.value) hideTooltip()
}

function repositionVisibleTooltip(): void {
  if (isMounted && tooltipVisible.value) scheduleTooltipPosition()
}

function updateCalendarLayout(containerWidth: number): void {
  const weekCount = Math.max(1, calendar.value.weekCount)
  const availableGridWidth = Math.max(0, containerWidth - LABEL_WIDTH - GRID_RIGHT_GUTTER)
  const fluidCellSize = (availableGridWidth - (weekCount - 1) * GRID_GAP) / weekCount

  cellSize.value = clamp(fluidCellSize, MIN_CELL_SIZE, MAX_CELL_SIZE)
}

function scrollToRecentDate(): void {
  const element = scrollContainer.value
  if (!element || element.scrollWidth <= element.clientWidth) return
  element.scrollLeft = element.scrollWidth - element.clientWidth
}

function clearLoadingTimer(): void {
  if (loadingTimer === undefined) return
  window.clearTimeout(loadingTimer)
  loadingTimer = undefined
}

function syncLoadingOverlay(): void {
  clearLoadingTimer()
  showDelayedLoading.value = false
  if (!props.loading || props.data || typeof window === 'undefined') return
  loadingTimer = window.setTimeout(() => {
    showDelayedLoading.value = props.loading && !props.data
  }, LOADING_OVERLAY_DELAY_MS)
}

watch(() => [props.loading, props.data] as const, syncLoadingOverlay, { immediate: true })
watch(() => props.data, hideTooltip)
watch(
  () => `${calendar.value.startDate}:${calendar.value.endDate}`,
  () => {
    keyboardDayDate.value = calendar.value.days.at(-1)?.date ?? ''
    updateCalendarLayout(scrollContainer.value?.clientWidth ?? 0)
    nextTick(scrollToRecentDate)
  },
  { immediate: true },
)

onMounted(() => {
  isMounted = true
  syncLoadingOverlay()
  window.addEventListener('resize', repositionVisibleTooltip)
  window.addEventListener('scroll', repositionVisibleTooltip, { passive: true })
  document.addEventListener('pointerdown', onDocumentPointerDown)
  document.addEventListener('keydown', onDocumentKeyDown)
  const element = scrollContainer.value
  if (!element) return
  tooltipScrollElement = element
  element.addEventListener('scroll', repositionVisibleTooltip, { passive: true })
  updateCalendarLayout(element.clientWidth)
  if (typeof ResizeObserver === 'undefined') return
  resizeObserver = new ResizeObserver((entries) => {
    const entry = entries[0]
    updateCalendarLayout(entry?.contentRect.width ?? element.clientWidth)
    void nextTick(() => {
      scrollToRecentDate()
      repositionVisibleTooltip()
    })
  })
  resizeObserver.observe(element)
})

onBeforeUnmount(() => {
  isMounted = false
  hideTooltip()
  lastPointerType = ''
  clearLoadingTimer()
  resizeObserver?.disconnect()
  resizeObserver = undefined
  window.removeEventListener('resize', repositionVisibleTooltip)
  window.removeEventListener('scroll', repositionVisibleTooltip)
  tooltipScrollElement?.removeEventListener('scroll', repositionVisibleTooltip)
  tooltipScrollElement = null
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('keydown', onDocumentKeyDown)
})
</script>

<style scoped>
.activity-heatmap {
  --activity-level-0-color: var(--activity-level-0-light-color);
  --activity-level-1-color: var(--activity-level-1-light-color);
  --activity-level-2-color: var(--activity-level-2-light-color);
  --activity-level-3-color: var(--activity-level-3-light-color);
  --activity-level-4-color: var(--activity-level-4-light-color);
  --activity-level-5-color: var(--activity-level-5-light-color);
  --activity-level-6-color: var(--activity-level-6-light-color);
  --activity-level-7-color: var(--activity-level-7-light-color);
  --activity-level-8-color: var(--activity-level-8-light-color);
  --activity-level-9-color: var(--activity-level-9-light-color);
  --activity-cell-border-color: rgb(0 0 0 / 4%);
  --activity-hover-outline-color: rgb(13 148 136);
  --activity-hover-shadow-color: rgb(255 255 255);
}

.activity-layout {
  display: grid;
  grid-template-columns: var(--activity-label-width) max-content;
  width: max-content;
  padding-right: var(--activity-grid-right-gutter);
}

.weekday-labels,
.activity-grid {
  display: grid;
  grid-template-rows: var(--activity-label-height) repeat(7, var(--activity-cell-size));
  row-gap: var(--activity-row-gap);
}

.weekday-labels {
  grid-template-columns: 1fr;
  padding-right: 6px;
  font-size: 10px;
  color: rgb(107 114 128);
}

.weekday-labels span {
  align-self: center;
  line-height: 1;
}

.activity-grid {
  grid-template-columns: repeat(var(--activity-week-count), var(--activity-cell-size));
  column-gap: var(--activity-column-gap);
  width: max-content;
}

.month-label {
  align-self: start;
  overflow: visible;
  white-space: nowrap;
  font-size: 10px;
  line-height: 12px;
  color: rgb(107 114 128);
}

.month-label-last {
  justify-self: end;
}

.activity-cell {
  width: var(--activity-cell-size);
  height: var(--activity-cell-size);
  min-width: var(--activity-cell-size);
  border: 1px solid var(--activity-cell-border-color);
  border-radius: 3px;
  padding: 0;
}

.activity-grid .activity-cell:hover,
.activity-grid .activity-cell:focus-visible,
.activity-grid .activity-cell-active {
  position: relative;
  z-index: 1;
  outline: 2px solid var(--activity-hover-outline-color);
  outline-offset: 1px;
  box-shadow: 0 0 0 1px var(--activity-hover-shadow-color);
}

.static-cell {
  display: inline-block;
}

.activity-level-0 {
  background-color: var(--activity-level-0-color);
}
.activity-level-1 {
  background-color: var(--activity-level-1-color);
}
.activity-level-2 {
  background-color: var(--activity-level-2-color);
}
.activity-level-3 {
  background-color: var(--activity-level-3-color);
}
.activity-level-4 {
  background-color: var(--activity-level-4-color);
}
.activity-level-5 {
  background-color: var(--activity-level-5-color);
}
.activity-level-6 {
  background-color: var(--activity-level-6-color);
}
.activity-level-7 {
  background-color: var(--activity-level-7-color);
}
.activity-level-8 {
  background-color: var(--activity-level-8-color);
}
.activity-level-9 {
  background-color: var(--activity-level-9-color);
}

.activity-tooltip {
  pointer-events: none;
}

:global(.dark .activity-heatmap) {
  --activity-level-0-color: var(--activity-level-0-dark-color);
  --activity-level-1-color: var(--activity-level-1-dark-color);
  --activity-level-2-color: var(--activity-level-2-dark-color);
  --activity-level-3-color: var(--activity-level-3-dark-color);
  --activity-level-4-color: var(--activity-level-4-dark-color);
  --activity-level-5-color: var(--activity-level-5-dark-color);
  --activity-level-6-color: var(--activity-level-6-dark-color);
  --activity-level-7-color: var(--activity-level-7-dark-color);
  --activity-level-8-color: var(--activity-level-8-dark-color);
  --activity-level-9-color: var(--activity-level-9-dark-color);
  --activity-cell-border-color: rgb(255 255 255 / 5%);
  --activity-hover-outline-color: rgb(45 212 191);
  --activity-hover-shadow-color: rgb(30 41 59);
}

:global(.dark .weekday-labels),
:global(.dark .month-label) {
  color: rgb(156 163 175);
}
</style>
