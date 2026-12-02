import { afterEach, describe, expect, it, vi } from 'vitest'
import { getCenteredTooltipPosition, getConstrainedTooltipPosition, getTooltipViewport } from '../floatingTooltip'

function rect(left: number, top: number): DOMRect {
  return { left, top, right: left + 20, bottom: top + 20, width: 20, height: 20, x: left, y: top, toJSON: () => ({}) }
}

afterEach(() => vi.unstubAllGlobals())

describe('constrained tooltip viewport', () => {
  it('falls back to the layout viewport without visualViewport', () => {
    vi.stubGlobal('visualViewport', undefined)
    vi.stubGlobal('innerWidth', 320)
    vi.stubGlobal('innerHeight', 568)
    expect(getTooltipViewport()).toEqual({ left: 0, top: 0, width: 320, height: 568 })
    expect(getConstrainedTooltipPosition(rect(300, 540), { width: 304, height: 1200 })).toEqual({
      x: 160, y: 8, placement: 'top', maxHeight: 524,
    })
  })

  it.each([
    [rect(50, 105), 'bottom', 133, 259],
    [rect(330, 370), 'top', 108, 254],
  ] as const)('constrains zoomed and keyboard-reduced visible bounds', (anchor, placement, y, maxHeight) => {
    vi.stubGlobal('visualViewport', { offsetLeft: 50, offsetTop: 100, width: 240, height: 300 })
    const position = getConstrainedTooltipPosition(anchor, { width: 320, height: 1200 })
    expect(position).toEqual({ x: 170, y, placement, maxHeight })
    expect(position.y).toBeGreaterThanOrEqual(108)
    expect(position.y + position.maxHeight).toBeLessThanOrEqual(392)
  })

  it('preserves explicit dimensions and unconstrained callers', () => {
    vi.stubGlobal('visualViewport', { offsetLeft: 50, offsetTop: 100, width: 240, height: 300 })
    vi.stubGlobal('innerWidth', 320)
    const anchor = rect(300, 540)
    expect(getConstrainedTooltipPosition(anchor, { width: 304, height: 1200, viewportWidth: 320, viewportHeight: 568 })).toEqual({
      x: 160, y: 8, placement: 'top', maxHeight: 524,
    })
    expect(getCenteredTooltipPosition(anchor, { width: 304 })).toEqual({ x: 160, y: 540 })
  })
})
