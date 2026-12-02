import { onBeforeUnmount, onMounted, ref, watch, type CSSProperties, type Ref } from 'vue'
import { getFloatingPanelPosition } from '@/utils/floatingPanel'

/** Keep account toolbar menus anchored while constraining them to the viewport. */
export function useAccountDropdownPosition(
  open: Ref<boolean>,
  anchor: Ref<HTMLElement | null>,
  width: number | { mode: 'content'; menu: Ref<HTMLElement | null>; minWidthFromAnchor?: boolean },
  maxHeight = 480
) {
  const style = ref<CSSProperties>({})
  let visualViewport: VisualViewport | null = null
  let resizeObserver: ResizeObserver | undefined
  let disposed = false
  const updatePosition = () => {
    if (disposed || !open.value || !anchor.value) return
    const viewport = window.visualViewport
    const viewportWidth = viewport?.width ?? (document.documentElement.clientWidth || window.innerWidth)
    const viewportHeight = viewport?.height ?? window.innerHeight
    const offsetLeft = viewport?.offsetLeft ?? 0
    const offsetTop = viewport?.offsetTop ?? 0
    const availableWidth = Math.max(0, viewportWidth - 16)
    const maxWidth = `${availableWidth}px`
    const rect = anchor.value.getBoundingClientRect()
    const minWidth = typeof width !== 'number' && width.minWidthFromAnchor
      ? `${Math.min(rect.width, availableWidth)}px`
      : undefined
    const menu = typeof width === 'number' ? null : width.menu.value
    if (menu) {
      // Apply the current viewport cap before measuring, including after a resize.
      menu.style.width = 'max-content'
      menu.style.maxWidth = maxWidth
      if (minWidth !== undefined) menu.style.minWidth = minWidth
    }
    const measuredWidth = typeof width === 'number' ? width : (menu?.getBoundingClientRect().width ?? 0)
    const position = getFloatingPanelPosition(
      { top: rect.top - offsetTop, bottom: rect.bottom - offsetTop, right: rect.right - offsetLeft },
      viewportWidth,
      viewportHeight,
      { viewportPadding: 8, maxWidth: measuredWidth, mobileBreakpoint: 0 }
    )
    // An anchor can scroll outside the visible area. Clamp the chosen edge and
    // recompute the available height before translating back to fixed coordinates.
    const edge = Math.max(8, Math.min(position.top ?? position.bottom ?? 8, viewportHeight - 8))
    const availableHeight = Math.max(0, viewportHeight - edge - 8)
    const layoutHeight = document.documentElement.clientHeight || window.innerHeight
    const nextStyle: CSSProperties = {
      top: position.top == null ? 'auto' : `${offsetTop + edge}px`,
      bottom: position.top == null ? `${layoutHeight - offsetTop - viewportHeight + edge}px` : 'auto',
      left: `${offsetLeft + position.left}px`,
      width: typeof width === 'number' ? `${position.width}px` : 'max-content',
      maxWidth,
      ...(minWidth !== undefined ? { minWidth } : {}),
      maxHeight: `${Math.min(maxHeight, position.maxHeight, availableHeight)}px`
    }
    // ResizeObserver may run again after height constraints change; stable styles
    // must not trigger another render/measurement cycle.
    if (Object.keys(nextStyle).some(key => nextStyle[key as keyof CSSProperties] !== style.value[key as keyof CSSProperties])) {
      style.value = nextStyle
    }
  }
  const handleKeydown = (event: KeyboardEvent) => {
    if (event.key === 'Escape') open.value = false
  }
  watch(open, updatePosition, { flush: 'sync' })
  if (typeof width !== 'number') {
    watch([open, width.menu], ([isOpen, menu]) => {
      resizeObserver?.disconnect()
      if (!isOpen || !menu) return
      // Template refs are available after the menu has mounted with its sizing styles.
      updatePosition()
      if (typeof ResizeObserver !== 'undefined') {
        resizeObserver ??= new ResizeObserver(updatePosition)
        resizeObserver.observe(menu)
        if (width.minWidthFromAnchor && anchor.value) resizeObserver.observe(anchor.value)
      }
    }, { flush: 'post' })
  }
  onMounted(() => {
    visualViewport = window.visualViewport
    visualViewport?.addEventListener('resize', updatePosition)
    visualViewport?.addEventListener('scroll', updatePosition)
    updatePosition()
    window.addEventListener('scroll', updatePosition, true)
    window.addEventListener('resize', updatePosition)
    window.addEventListener('keydown', handleKeydown)
  })
  onBeforeUnmount(() => {
    disposed = true
    resizeObserver?.disconnect()
    visualViewport?.removeEventListener('resize', updatePosition)
    visualViewport?.removeEventListener('scroll', updatePosition)
    window.removeEventListener('scroll', updatePosition, true)
    window.removeEventListener('resize', updatePosition)
    window.removeEventListener('keydown', handleKeydown)
  })
  return style
}
