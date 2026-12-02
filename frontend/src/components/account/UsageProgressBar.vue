<template>
  <div
    @pointerover="trackPointerInput"
    @pointerdown.passive="startTouchSelection"
    @pointermove.passive="moveTouchSelection"
    @pointerup.passive="finishTouchSelection"
    @pointercancel.passive="cancelTouchSelection"
    @click="activateSource"
  >
    <UsageWindowStats :window-stats="windowStats" :show-empty-stats="showEmptyStats" />

    <!-- Progress bar row -->
    <div
      data-testid="usage-progress-content"
      class="flex items-center gap-1"
      :class="{ 'w-fit': sourceSelectable }"
      @mouseover="hoverSource"
      @mousemove="hoverSource"
    >
      <!-- Label badge: minimum width by default, with optional truncation. -->
      <span
        data-testid="usage-progress-label"
        :class="[labelSizeClass, labelClass, sourceFocusClass]"
        :tabindex="sourceSelectable ? 0 : undefined"
        :role="sourceSelectable ? 'button' : undefined"
        :aria-label="sourceSelectable ? sourceLabel : undefined"
        :aria-pressed="sourceSelectable ? sourceActive : undefined"
        :aria-controls="sourceSelectable ? sourceControls : undefined"
        @focus="focusSource"
        @keydown.enter.prevent="activateSource"
        @keydown.space.prevent="activateSource"
      >
        {{ label }}
      </span>

      <!-- Progress bar container -->
      <div
        data-testid="usage-progress-track"
        class="h-1.5 w-16 shrink-0 overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700"
        :class="sourceFocusClass"
        :tabindex="sourceSelectable ? 0 : undefined"
        :role="sourceSelectable ? 'button' : undefined"
        :aria-label="sourceSelectable ? sourceLabel : undefined"
        :aria-pressed="sourceSelectable ? sourceActive : undefined"
        :aria-controls="sourceSelectable ? sourceControls : undefined"
        @focus="focusSource"
        @keydown.enter.prevent="activateSource"
        @keydown.space.prevent="activateSource"
      >
        <div
          :class="['h-full transition-all duration-300', barClass]"
          :style="{ width: barWidth }"
        ></div>
      </div>

      <!-- Percentage -->
      <span data-testid="usage-progress-percentage" :class="['w-[32px] shrink-0 text-right text-[10px] font-medium', textClass]">
        {{ displayPercent }}
      </span>

      <!-- Reset time -->
      <span v-if="shouldShowResetTime" data-testid="usage-progress-reset" class="shrink-0 text-[10px] text-gray-400" :title="formatDateTime(resetsAt) || undefined">
        {{ formatResetTime }}
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import type { WindowStats } from '@/types'
import { formatDateTime } from '@/utils/format'
import UsageWindowStats from './UsageWindowStats.vue'

const props = withDefaults(
  defineProps<{
    label: string
    utilization: number // Percentage (0-100+)
    utilizationUnknown?: boolean
    resetsAt?: string | null
    color: 'indigo' | 'emerald' | 'purple' | 'amber'
    windowStats?: WindowStats | null
    showEmptyStats?: boolean
    showNowWhenIdle?: boolean
    remainingCapacity?: boolean
    sourceSelectable?: boolean
    sourceLabel?: string
    sourceActive?: boolean
    sourceControls?: string
    /** fixed: 最小宽度居中徽章；auto: 限宽截断左对齐（监控页组合标签） */
    labelWidth?: 'fixed' | 'auto'
    truncateLabel?: boolean
    precisePercent?: boolean
  }>(),
  { labelWidth: 'fixed', showEmptyStats: false }
)

const { t } = useI18n()
const emit = defineEmits<{
  'source-select': [intent: 'hover' | 'focus' | 'touch', event?: MouseEvent]
  'source-activate': [origin: HTMLElement]
}>()
// Compatibility mouse events from a touch must not activate desktop history navigation.
let touchInput = false
let touchGesture: { id: number; x: number; y: number; startedAt: number; valid: boolean; ended: boolean } | null = null
const firesTouchEvents = (event: Event) => Boolean(
  (event as Event & { sourceCapabilities?: { firesTouchEvents?: boolean } }).sourceCapabilities?.firesTouchEvents
)
const isTouchPointer = (event: PointerEvent) => event.pointerType === 'touch' || event.pointerType === 'pen'
const trackPointerInput = (event: PointerEvent) => {
  if (!props.sourceSelectable) return
  if (isTouchPointer(event)) touchInput = true
  else if (event.pointerType === 'mouse' && !firesTouchEvents(event)) {
    touchInput = false
    touchGesture = null
  }
}
const startTouchSelection = (event: PointerEvent) => {
  trackPointerInput(event)
  if (!props.sourceSelectable || !isTouchPointer(event)) return
  if (event.isPrimary === false) {
    touchGesture = null
    return
  }
  touchGesture = { id: event.pointerId, x: event.clientX, y: event.clientY, startedAt: Date.now(), valid: true, ended: false }
}
const moveTouchSelection = (event: PointerEvent) => {
  if (touchGesture?.id !== event.pointerId) return
  if (Math.hypot(event.clientX - touchGesture.x, event.clientY - touchGesture.y) > 10) touchGesture.valid = false
}
const finishTouchSelection = (event: PointerEvent) => {
  if (touchGesture?.id !== event.pointerId) return
  moveTouchSelection(event)
  touchGesture.ended = true
}
const cancelTouchSelection = (event: PointerEvent) => {
  if (touchGesture?.id === event.pointerId) touchGesture.valid = false
}
const hoverSource = (event: MouseEvent) => {
  if (props.sourceSelectable && !touchInput && !firesTouchEvents(event)) emit('source-select', 'hover', event)
}
const focusSource = (event: FocusEvent) => {
  if (!props.sourceSelectable) return
  if (touchInput && (!(event.target instanceof HTMLElement) || !event.target.matches(':focus-visible'))) return
  touchInput = false
  touchGesture = null
  emit('source-select', 'focus')
}
const activateSource = (event: KeyboardEvent | MouseEvent) => {
  if (!props.sourceSelectable || !(event.currentTarget instanceof HTMLElement)) return
  const touchClick = event instanceof MouseEvent && (
    isTouchPointer(event as PointerEvent) || firesTouchEvents(event) || (touchInput && event.detail > 0)
  )
  if (touchClick) {
    if (touchGesture?.valid && touchGesture.ended && Date.now() - touchGesture.startedAt < 800) {
      emit('source-select', 'touch')
    }
    touchGesture = null
    return
  }
  touchInput = false
  touchGesture = null
  const target = event.target instanceof HTMLElement ? event.target : null
  const source = target?.closest<HTMLElement>('[data-testid="usage-progress-label"], [data-testid="usage-progress-track"]')
  const content = target?.closest<HTMLElement>('[data-testid="usage-progress-content"]')
  const origin = source || content?.querySelector<HTMLElement>('[data-testid="usage-progress-label"]')
  if (origin && event.currentTarget.contains(origin)) emit('source-activate', origin)
}
const sourceFocusClass = computed(() => props.sourceSelectable
  ? 'cursor-pointer focus:outline-none focus-visible:outline focus-visible:outline-1 focus-visible:-outline-offset-1 focus-visible:outline-gray-500 dark:focus-visible:outline-gray-400'
  : undefined)

// Reactive clock for countdown — only runs when a reset time is shown,
// to avoid creating many idle timers across large account lists.
const now = ref(new Date())
const { pause: pauseClock, resume: resumeClock } = useIntervalFn(
  () => {
    now.value = new Date()
  },
  60_000,
  { immediate: false },
)
if (props.resetsAt) resumeClock()
const refreshClockWhenVisible = () => {
  if (!document.hidden && props.resetsAt) now.value = new Date()
}
onMounted(() => document.addEventListener('visibilitychange', refreshClockWhenVisible))
onUnmounted(() => document.removeEventListener('visibilitychange', refreshClockWhenVisible))
watch(
  () => props.resetsAt,
  (val) => {
    if (val) {
      now.value = new Date()
      resumeClock()
    } else {
      pauseClock()
    }
  },
)

// Label background colors
const labelClass = computed(() => {
  const colors = {
    indigo: 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-300',
    emerald: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300',
    purple: 'bg-purple-100 text-purple-700 dark:bg-purple-900/40 dark:text-purple-300',
    amber: 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300'
  }
  return colors[props.color]
})

// Keep short labels aligned and allow longer labels to grow unless truncation is requested.
const labelSizeClass = computed(() => {
  if (props.truncateLabel) {
    return 'w-[44px] shrink-0 whitespace-nowrap truncate rounded px-1 text-center text-[10px] font-medium'
  }
  if (props.labelWidth === 'auto') {
    return 'max-w-[72px] shrink-0 truncate rounded px-1 text-left text-[10px] font-medium'
  }
  return 'min-w-[44px] shrink-0 whitespace-nowrap rounded px-1 text-center text-[10px] font-medium'
})

// Progress bar color based on utilization
const barClass = computed(() => {
  if (props.remainingCapacity) {
    if (props.utilization <= 20) {
      return 'bg-red-500'
    } else if (props.utilization <= 50) {
      return 'bg-amber-500'
    }
    return 'bg-green-500'
  }
  if (props.utilization >= 90) {
    return 'bg-red-500'
  } else if (props.utilization >= 75) {
    return 'bg-amber-500'
  } else {
    return 'bg-green-500'
  }
})

// Text color based on utilization
const textClass = computed(() => {
  if (props.remainingCapacity) {
    if (props.utilization <= 20) {
      return 'text-red-600 dark:text-red-400'
    } else if (props.utilization <= 50) {
      return 'text-amber-600 dark:text-amber-400'
    }
    return 'text-gray-600 dark:text-gray-400'
  }
  if (props.utilization >= 90) {
    return 'text-red-600 dark:text-red-400'
  } else if (props.utilization >= 75) {
    return 'text-amber-600 dark:text-amber-400'
  } else {
    return 'text-gray-600 dark:text-gray-400'
  }
})

// Bar width (capped at 100%)
const barWidth = computed(() => {
  if (props.utilizationUnknown) return '0%'
  return `${Math.min(Math.max(props.utilization, 0), 100)}%`
})

// Display percentage (cap at 999% for readability)
const displayPercent = computed(() => {
  if (props.utilizationUnknown) return '—'
  if (props.precisePercent && props.utilization > 0 && props.utilization < 100) {
    return props.utilization < 0.01 ? '<0.01%' : `${props.utilization.toFixed(2)}%`
  }
  const percent = Math.round(
    props.remainingCapacity
      ? Math.min(Math.max(props.utilization, 0), 100)
      : props.utilization
  )
  return percent > 999 ? '>999%' : `${percent}%`
})

const shouldShowResetTime = computed(() => {
  if (props.utilizationUnknown) return false
  if (props.resetsAt) return true
  return Boolean(props.showNowWhenIdle && props.utilization <= 0)
})

// Format reset time
const formatResetTime = computed(() => {
  if (!props.resetsAt) {
    // Idle rolling window without a known reset time: treat as immediately available.
    return props.showNowWhenIdle && props.utilization <= 0 ? t('usage.resetNow') : '-'
  }

  const date = new Date(props.resetsAt)
  const diffMs = date.getTime() - now.value.getTime()
  if (!Number.isFinite(diffMs)) return '-'

  // resetsAt 已过期：utilization>0 说明后端窗口数据还没刷新（active poll 没回写），
  // 显示「待刷新」以区别于真正可用的「现在」。
  if (diffMs <= 0) {
    return props.utilization > 0 ? t('usage.resetPending') : t('usage.resetNow')
  }

  const diffHours = Math.floor(diffMs / (1000 * 60 * 60))
  const diffMins = Math.floor((diffMs % (1000 * 60 * 60)) / (1000 * 60))

  if (diffHours >= 24) {
    const days = Math.floor(diffHours / 24)
    return `${days}d ${diffHours % 24}h`
  } else if (diffHours > 0) {
    return `${diffHours}h ${diffMins}m`
  } else {
    return `${diffMins}m`
  }
})

</script>
