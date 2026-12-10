// Placing a floating panel (a context menu, a small popover dialog) that
// lives on document.body, outside the zoomed app layout.

const MARGIN = 8
const isCssSet = (value: string) => Boolean(value) && value !== 'none'

/** The dashboard's zoom (App.css zooms .app-layout); a panel on document.body applies it itself. */
export function dashboardZoom(): number {
  if (typeof document === 'undefined') return 1
  const parsed = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--dashboard-zoom'))
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 1
}

/**
 * The box a fixed-position panel is placed in: the nearest ancestor that
 * creates a containing block for fixed descendants (a transformed dialog, or a
 * glass panel or modal backdrop with a backdrop filter), or the viewport.
 */
export function fixedOrigin(element: HTMLElement, zoom: number) {
  for (let node = element.parentElement; node && node !== document.body; node = node.parentElement) {
    const style = getComputedStyle(node)
    const backdrop = style.backdropFilter || style.getPropertyValue('-webkit-backdrop-filter')
    if (isCssSet(style.transform) || isCssSet(style.filter) || isCssSet(backdrop) || isCssSet(style.perspective)
      || /paint|layout|strict|content/.test(style.contain || '') || /transform|filter|perspective/.test(style.willChange || '')) {
      const rect = node.getBoundingClientRect()
      const left = rect.left + (node.clientLeft - node.scrollLeft) * zoom
      const top = rect.top + (node.clientTop - node.scrollTop) * zoom
      return { left, top, right: left + node.clientWidth * zoom, bottom: top + node.clientHeight * zoom }
    }
  }
  return { left: 0, top: 0, right: window.innerWidth, bottom: window.innerHeight }
}

/**
 * Where a panel of `size` opens at `point` (viewport pixels): down and to the
 * right of it, flipped left or up where that would leave the viewport, and
 * never closer than 8px to an edge.
 */
export function placeAtPoint(point: { x: number; y: number }, size: { width: number; height: number }): { left: number; top: number } {
  const width = size.width || 200
  const height = size.height || 200
  const viewportWidth = window.innerWidth || 1024
  const viewportHeight = window.innerHeight || 768
  let left = point.x
  let top = point.y
  if (left + width > viewportWidth - MARGIN) left = Math.min(point.x - width, viewportWidth - width - MARGIN)
  if (top + height > viewportHeight - MARGIN) top = Math.min(point.y - height, viewportHeight - height - MARGIN)
  return { left: Math.max(MARGIN, left), top: Math.max(MARGIN, top) }
}
