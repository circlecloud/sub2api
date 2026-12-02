<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useTemplateRef, nextTick, useId, watch } from 'vue'
import { getTooltipPosition } from '@/utils/floatingPanel'
import { getConstrainedTooltipPosition, getTooltipViewport } from '@/utils/floatingTooltip'

const props = withDefaults(defineProps<{
  content?: string
  trigger?: 'hover' | 'click' | 'both'
  widthClass?: string
  triggerClass?: string
  constrainToViewport?: boolean
  interactive?: boolean
}>(), {
  trigger: 'hover',
  widthClass: 'w-64',
  triggerClass: 'ml-1 inline-flex items-center align-middle',
  constrainToViewport: false,
  interactive: false,
})

const emit = defineEmits<{ 'visibility-change': [visible: boolean] }>()
const show = ref(false)
watch(show, visible => emit('visibility-change', visible), { flush: 'sync' })
const triggerRef = useTemplateRef<HTMLElement>('trigger')
const tooltipRef = useTemplateRef<HTMLElement>('tooltip')
const tooltipStyle = ref({ top: '0px', left: '0px' })
// 上方放不下时翻到图标下方；箭头始终对准图标中心
const tooltipPlacement = ref<'top' | 'bottom'>('top')
const arrowLeft = ref('50%')
const constrainedMaxHeight = ref<number>()
const constrainedMaxWidth = ref<number>()
let visualViewport: VisualViewport | null = null
const constrainedOverflow = ref(false)
const tooltipId = useId()
let passiveOpenSuppressed = false
let dismissed = false
let pinned = false
let leaveTimer: ReturnType<typeof setTimeout> | undefined
let resizeObserver: ResizeObserver | undefined

function cancelLeave() {
  clearTimeout(leaveTimer)
}

// Touch compatibility mouse/focus events must not reopen a dismissed popover.
function onTouch() {
  if (props.interactive) passiveOpenSuppressed = true
}

function onPointerEnter(event: PointerEvent) {
  if (event.pointerType === 'mouse' && !dismissed) passiveOpenSuppressed = false
  else if (event.pointerType === 'touch') onTouch()
}

function onPointerMove(event: PointerEvent) {
  if (!props.interactive || event.pointerType !== 'mouse' || !dismissed) return
  // Layout/focus changes can synthesize enter events; movement is fresh hover intent.
  dismissed = false
  passiveOpenSuppressed = false
  onEnter()
}

function onPointerDown(event: PointerEvent) {
  if (event.pointerType === 'touch') onTouch()
}

function openTooltip() {
  cancelLeave()
  show.value = true
  nextTick(updatePosition)
}

function closeTooltip() {
  cancelLeave()
  pinned = false
  show.value = false
}

async function closeAndRestoreFocus() {
  dismissed = props.interactive
  passiveOpenSuppressed = true
  closeTooltip()
  triggerRef.value?.querySelector<HTMLButtonElement>('button')?.focus()
  await nextTick()
}

function togglePopover() {
  if (pinned) {
    passiveOpenSuppressed = true
    closeTooltip()
  } else {
    dismissed = false
    pinned = true
    openTooltip()
  }
}

function containsTarget(target: EventTarget | null) {
  return target instanceof Node && (triggerRef.value?.contains(target) || tooltipRef.value?.contains(target))
}

function onFocusIn() {
  if (props.trigger !== 'both') return
  if (props.interactive && passiveOpenSuppressed) return
  openTooltip()
}

function onFocusOut(event: FocusEvent) {
  if (props.trigger !== 'both') return
  if (props.interactive && containsTarget(event.relatedTarget)) return
  closeTooltip()
}

function onEnter() {
  cancelLeave()
  if (props.trigger === 'click' || (props.interactive && passiveOpenSuppressed)) return
  openTooltip()
}

function isInside(container: HTMLElement | null, target: EventTarget | null): boolean {
  return target instanceof Node && !!container?.contains(target)
}

function onLeave(event: MouseEvent) {
  if (props.trigger === 'click') return
  if (pinned || ((props.trigger === 'both' || props.interactive) && containsTarget(document.activeElement))) return
  if (props.interactive) {
    // Allow the pointer to cross the gap into the teleported action panel.
    leaveTimer = setTimeout(closeTooltip, 150)
    return
  }
  if (isInside(tooltipRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onTooltipLeave(event: MouseEvent) {
  if (props.interactive) {
    onLeave(event)
    return
  }
  if (props.trigger === 'click') return
  if (isInside(triggerRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onClick(event: MouseEvent) {
  if (props.interactive || props.trigger === 'hover') return
  event.stopPropagation()
  if (props.trigger === 'both') {
    openTooltip()
    return
  }
  if (show.value) {
    closeTooltip()
    return
  }
  openTooltip()
}

function onDocumentClick(event: MouseEvent) {
  if (props.trigger === 'hover' || !show.value) return
  const target = event.target as Node | null
  if (!target) return
  if (triggerRef.value?.contains(target) || tooltipRef.value?.contains(target)) return
  closeTooltip()
}

function onDocumentKeydown(event: KeyboardEvent) {
  if (props.interactive && event.key === 'Tab') {
    const modal = event.target instanceof Element ? event.target.closest('[aria-modal="true"]') : null
    // Tabbing inside the details modal is not an intent to reopen its background trigger.
    if (modal && !modal.contains(triggerRef.value)) return
    dismissed = false
    passiveOpenSuppressed = false
    if (show.value && !event.shiftKey && triggerRef.value?.contains(event.target as Node)) {
      const action = tooltipRef.value?.querySelector<HTMLButtonElement>('button')
      if (action) {
        event.preventDefault()
        action.focus()
      }
    } else if (show.value && event.shiftKey && event.target === tooltipRef.value?.querySelector('button')) {
      event.preventDefault()
      triggerRef.value?.querySelector<HTMLButtonElement>('button')?.focus()
    }
  }
  if (props.trigger === 'hover') return
  if (event.key === 'Escape') {
    if (props.interactive && show.value && containsTarget(document.activeElement)) {
      event.preventDefault()
      void closeAndRestoreFocus()
    } else {
      closeTooltip()
    }
  }
}

function onViewportChange() {
  if (!show.value) return
  updatePosition()
}

function updatePosition() {
  const el = triggerRef.value
  const tip = tooltipRef.value
  if (!el || !tip) return
  const rect = el.getBoundingClientRect()
  if (props.constrainToViewport) {
    constrainedMaxWidth.value = Math.max(0, getTooltipViewport().width - 16)
    // Apply the width before measuring wrapped content, including after pinch zoom.
    tip.style.maxWidth = `${constrainedMaxWidth.value}px`
    const width = tip.offsetWidth
    const height = tip.scrollHeight + tip.offsetHeight - tip.clientHeight
    const position = getConstrainedTooltipPosition(rect, { width, height })
    tooltipPlacement.value = position.placement
    arrowLeft.value = `${rect.left + rect.width / 2 - position.x + width / 2}px`
    constrainedMaxHeight.value = position.maxHeight
    constrainedOverflow.value = height > position.maxHeight
    tooltipStyle.value = { top: `${position.y}px`, left: `${position.x}px` }
    return
  }
  const { width, height } = tip.getBoundingClientRect()
  const { left, top } = getTooltipPosition(
    rect,
    { width, height },
    document.documentElement.clientWidth || window.innerWidth,
    window.innerHeight
  )
  tooltipPlacement.value = top >= rect.bottom ? 'bottom' : 'top'
  arrowLeft.value = `${rect.left + rect.width / 2 - left}px`
  tooltipStyle.value = { top: `${top}px`, left: `${left}px` }
}

onMounted(() => {
  if (typeof ResizeObserver !== 'undefined' && tooltipRef.value) {
    resizeObserver = new ResizeObserver(onViewportChange)
    resizeObserver.observe(tooltipRef.value)
  }
  document.addEventListener('click', onDocumentClick, true)
  document.addEventListener('keydown', onDocumentKeydown)
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
  visualViewport = window.visualViewport
  visualViewport?.addEventListener('resize', onViewportChange)
  visualViewport?.addEventListener('scroll', onViewportChange)
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  closeTooltip()
  document.removeEventListener('click', onDocumentClick, true)
  document.removeEventListener('keydown', onDocumentKeydown)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
  visualViewport?.removeEventListener('resize', onViewportChange)
  visualViewport?.removeEventListener('scroll', onViewportChange)
})
</script>

<template>
  <div
    ref="trigger"
    :class="['group relative', props.triggerClass]"
    @pointerenter="onPointerEnter"
    @pointermove="onPointerMove"
    @pointerdown="onPointerDown"
    @touchstart.passive="onTouch"
    @mouseenter="onEnter"
    @mouseleave="onLeave"
    @click="onClick"
    @focusin="onFocusIn"
    @focusout="onFocusOut"
  >
    <!-- Trigger Icon -->
    <slot name="trigger" :expanded="show" :tooltip-id="tooltipId" :toggle="togglePopover" :close="closeAndRestoreFocus">
      <svg
        class="h-4 w-4 cursor-help text-gray-400 transition-colors hover:text-primary-600 dark:text-gray-500 dark:hover:text-primary-400"
        fill="none"
        viewBox="0 0 24 24"
        stroke="currentColor"
        stroke-width="2"
      >
        <path
          stroke-linecap="round"
          stroke-linejoin="round"
          d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"
        />
      </svg>
    </slot>

    <!-- Teleport to body to escape modal overflow clipping -->
    <Teleport to="body">
      <!-- before: 伪元素朝触发图标延伸一段透明区域，盖住提示框与图标之间的空隙，让指针能连续移入提示框。 -->
      <div
        ref="tooltip"
        v-show="show"
        :id="tooltipId"
        :role="props.interactive ? 'dialog' : 'tooltip'"
        :tabindex="props.interactive ? -1 : undefined"
        :aria-labelledby="props.interactive ? `${tooltipId}-trigger` : undefined"
        @mouseenter="props.interactive && cancelLeave()"
        @mouseleave="onTooltipLeave"
        @focusin="props.interactive && cancelLeave()"
        @focusout="props.interactive && onFocusOut($event)"
        :class="[
          'fixed z-[99999] max-w-[calc(100vw-1rem)] break-words rounded-lg border border-gray-200 bg-white p-3 text-xs leading-relaxed text-gray-700 shadow-xl ring-1 ring-black/5 selection:bg-primary-200 selection:text-gray-900 before:absolute before:inset-x-0 before:h-3 dark:border-dark-700 dark:bg-dark-800 dark:text-gray-200 dark:ring-white/10 dark:selection:bg-primary-200 dark:selection:text-gray-900',
          tooltipPlacement === 'bottom' ? 'before:bottom-full' : 'before:top-full',
          props.widthClass,
        ]"
        :style="props.constrainToViewport ? { top: tooltipStyle.top, left: tooltipStyle.left, transform: 'translateX(-50%)', maxWidth: constrainedMaxWidth === undefined ? undefined : `${constrainedMaxWidth}px`, maxHeight: constrainedMaxHeight === undefined ? undefined : `${constrainedMaxHeight}px`, overflowY: constrainedOverflow ? 'auto' : undefined } : tooltipStyle"
      >
        <button
          v-if="props.trigger === 'click'"
          type="button"
          class="absolute right-1.5 top-1.5 rounded p-1 text-gray-400 transition-colors hover:bg-gray-100 hover:text-gray-700 dark:text-gray-400 dark:hover:bg-white/10 dark:hover:text-white"
          aria-label="Close"
          @click.stop="closeTooltip"
        >
          <svg class="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
            <path stroke-linecap="round" stroke-linejoin="round" d="M6 18L18 6M6 6l12 12" />
          </svg>
        </button>
        <div class="whitespace-pre-line"><slot :close="closeAndRestoreFocus">{{ content }}</slot></div>
        <div
          data-testid="help-tooltip-arrow"
          class="absolute h-2 w-2 -translate-x-1/2 rotate-45 border-gray-200 bg-white dark:border-dark-700 dark:bg-dark-800"
          :class="tooltipPlacement === 'bottom' ? '-top-1 border-l border-t' : '-bottom-1 border-b border-r'"
          :style="{ left: arrowLeft }"
        ></div>
      </div>
    </Teleport>
  </div>
</template>
