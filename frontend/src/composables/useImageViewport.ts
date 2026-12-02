import { computed, onBeforeUnmount, reactive, ref, toRefs } from 'vue'

export function createImageViewport() {
  return reactive({ scale: 1, x: 0, y: 0 })
}
export type ImageViewport = ReturnType<typeof createImageViewport>

// Coordinates are relative to the stage, so differently sized paired images stay aligned.
export function useImageViewport(view = createImageViewport()) {
  const drag = ref<{ id: number; clientX: number; clientY: number; startX: number; startY: number; element: HTMLElement }>()
  let suppressClick = false
  const transform = computed(() => `translate(${view.x * 100}%, ${view.y * 100}%) scale(${view.scale})`)
  function clamp() {
    // Keep the transformed image box intersecting the stage, including at the initial scale.
    const limit = view.scale / 2
    view.x = Math.min(limit, Math.max(-limit, view.x))
    view.y = Math.min(limit, Math.max(-limit, view.y))
  }
  function stopDrag(event?: PointerEvent) {
    const current = drag.value
    if (event && (!current || current.id !== event.pointerId)) return
    if (event && current && Math.hypot(event.clientX - current.startX, event.clientY - current.startY) > 4) suppressClick = true
    if (event?.type === 'pointercancel' || event?.type === 'lostpointercapture') suppressClick = true
    drag.value = undefined
    if (current?.element.hasPointerCapture?.(current.id)) current.element.releasePointerCapture(current.id)
  }
  function reset() {
    stopDrag()
    view.scale = 1
    view.x = view.y = 0
  }
  function zoom(value: number, anchorX = 0, anchorY = 0) {
    const next = Math.min(8, Math.max(1, value))
    const ratio = next / view.scale
    view.x = anchorX - (anchorX - view.x) * ratio
    view.y = anchorY - (anchorY - view.y) * ratio
    view.scale = next
    if (next === 1) view.x = view.y = 0
    clamp()
  }
  function onWheel(event: WheelEvent) {
    const bounds = (event.currentTarget as HTMLElement).getBoundingClientRect()
    const delta = event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? bounds.height : 1)
    zoom(view.scale * Math.exp(-delta * 0.002),
      bounds.width ? (event.clientX - bounds.left) / bounds.width - 0.5 : 0,
      bounds.height ? (event.clientY - bounds.top) / bounds.height - 0.5 : 0)
  }
  function onPointerDown(event: PointerEvent) {
    if (event.button !== 0 || event.isPrimary === false) return
    stopDrag()
    suppressClick = false
    const element = event.currentTarget as HTMLElement
    drag.value = { id: event.pointerId, clientX: event.clientX, clientY: event.clientY, startX: event.clientX, startY: event.clientY, element }
    element.setPointerCapture?.(event.pointerId)
    event.preventDefault()
  }
  function onPointerMove(event: PointerEvent) {
    const current = drag.value
    if (!current || current.id !== event.pointerId) return
    if (Math.hypot(event.clientX - current.startX, event.clientY - current.startY) > 4) suppressClick = true
    const bounds = current.element.getBoundingClientRect()
    if (bounds.width && bounds.height) {
      view.x += (event.clientX - current.clientX) / bounds.width
      view.y += (event.clientY - current.clientY) / bounds.height
      clamp()
    }
    current.clientX = event.clientX
    current.clientY = event.clientY
  }
  function canOpen() {
    return !suppressClick
  }
  onBeforeUnmount(() => stopDrag())
  return { ...toRefs(view), transform, drag, reset, zoom, onWheel, onPointerDown, onPointerMove, stopDrag, canOpen }
}
