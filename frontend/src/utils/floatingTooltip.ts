export type SideTooltipPlacement = 'right' | 'left'

export interface CenteredTooltipPositionOptions {
  width?: number
  gap?: number
  margin?: number
  viewportWidth?: number
}

export interface SideTooltipPositionOptions {
  preferredWidth?: number
  gap?: number
  margin?: number
  viewportWidth?: number
}

export interface FloatingTooltipPosition {
  x: number
  y: number
}

export interface SideFloatingTooltipPosition extends FloatingTooltipPosition {
  placement: SideTooltipPlacement
}

const DEFAULT_MARGIN = 8
const DEFAULT_GAP = 8
const DEFAULT_SIDE_TOOLTIP_WIDTH = 320

function viewportWidth(): number {
  return window.innerWidth || document.documentElement.clientWidth || 0
}

function clamp(value: number, min: number, max: number): number {
  if (max < min) return min
  return Math.min(Math.max(value, min), max)
}

export function getCenteredTooltipPosition(
  rect: DOMRect,
  options: CenteredTooltipPositionOptions = {},
): FloatingTooltipPosition {
  const margin = options.margin ?? DEFAULT_MARGIN
  const gap = options.gap ?? DEFAULT_GAP
  const vw = options.viewportWidth ?? viewportWidth()
  const width = Math.max(0, Math.min(options.width ?? 0, Math.max(0, vw - margin * 2)))
  const anchorX = rect.left + rect.width / 2
  const minX = margin + width / 2
  const maxX = vw - margin - width / 2

  return {
    x: Math.round(clamp(anchorX, minX, maxX)),
    y: Math.round(Math.max(margin + gap, rect.top)),
  }
}

export function getTooltipViewport() {
  const viewport = window.visualViewport
  return {
    left: viewport?.offsetLeft ?? 0,
    top: viewport?.offsetTop ?? 0,
    width: viewport?.width ?? viewportWidth(),
    height: viewport?.height ?? (window.innerHeight || document.documentElement.clientHeight),
  }
}

export function getConstrainedTooltipPosition(
  rect: DOMRect,
  options: CenteredTooltipPositionOptions & { height: number; viewportHeight?: number; viewportLeft?: number; viewportTop?: number },
): FloatingTooltipPosition & { placement: 'top' | 'bottom'; maxHeight: number } {
  const margin = options.margin ?? DEFAULT_MARGIN
  const gap = options.gap ?? DEFAULT_GAP
  const viewport = getTooltipViewport()
  const vw = options.viewportWidth ?? viewport.width
  const vh = options.viewportHeight ?? viewport.height
  // Explicit dimensions retain the zero-origin coordinate system of existing callers.
  const left = options.viewportLeft ?? (options.viewportWidth === undefined ? viewport.left : 0)
  const top = options.viewportTop ?? (options.viewportHeight === undefined ? viewport.top : 0)
  const width = Math.max(0, Math.min(options.width ?? 0, Math.max(0, vw - margin * 2)))
  const height = Math.max(0, options.height)
  const above = Math.max(0, Math.min(top + vh - margin, rect.top - gap) - top - margin)
  const below = Math.max(0, top + vh - margin - Math.max(top + margin, rect.bottom + gap))
  const placement = height <= above || above >= below ? 'top' : 'bottom'
  const maxHeight = placement === 'top' ? above : below
  const visibleHeight = Math.min(height, maxHeight)
  const y = placement === 'top' ? rect.top - gap - visibleHeight : rect.bottom + gap
  return {
    x: Math.round(clamp(rect.left + rect.width / 2, left + margin + width / 2, left + vw - margin - width / 2)),
    y: clamp(y, top + margin, top + vh - margin - visibleHeight),
    placement,
    maxHeight,
  }
}

export function getSideTooltipPosition(
  rect: DOMRect,
  options: SideTooltipPositionOptions = {},
): SideFloatingTooltipPosition {
  const margin = options.margin ?? DEFAULT_MARGIN
  const gap = options.gap ?? DEFAULT_GAP
  const vw = options.viewportWidth ?? viewportWidth()
  const preferredWidth = options.preferredWidth ?? DEFAULT_SIDE_TOOLTIP_WIDTH
  const width = Math.max(0, Math.min(preferredWidth, Math.max(0, vw - margin * 2)))
  const y = Math.round(rect.top + rect.height / 2)
  const rightX = rect.right + gap
  const rightSpace = vw - margin - rightX
  const leftSpace = rect.left - gap - margin

  if (rightSpace >= width || rightSpace >= leftSpace) {
    const maxRightX = Math.max(margin, vw - margin - width)
    return {
      placement: 'right',
      x: Math.round(clamp(rightX, margin, maxRightX)),
      y,
    }
  }

  const minLeftX = Math.min(vw - margin, margin + width)
  return {
    placement: 'left',
    x: Math.round(clamp(rect.left - gap, minLeftX, vw - margin)),
    y,
  }
}
