import { useCallback, useRef, useState } from 'react'

/** The run report charts draw in real pixels so their text never scales. */
export const DEFAULT_CHART_WIDTH = 640
const MIN_CHART_WIDTH = 240

/** The next "nice" axis maximum at or above value: 1, 2, 2.5 or 5 times a power of ten. */
export function niceCeil(value: number): number {
  if (!(value > 0) || !Number.isFinite(value)) return 1
  const power = 10 ** Math.floor(Math.log10(value))
  const step = [1, 2, 2.5, 5, 10].find(candidate => value <= candidate * power * (1 + 1e-9)) ?? 10
  return step * power
}

export function finiteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

/** An SVG path through the points; a missing value breaks the line instead of drawing zero. */
export function linePath(points: ReadonlyArray<readonly [number, number | null]>): string {
  let path = ''
  let open = false
  for (const [x, y] of points) {
    if (y === null || !Number.isFinite(y)) { open = false; continue }
    path += `${open ? 'L' : 'M'}${round(x)} ${round(y)}`
    open = true
  }
  return path
}

/** Points with no drawn neighbour on either side: linePath draws nothing for them, so they get a dot. */
export function isolatedPoints(points: ReadonlyArray<readonly [number, number | null]>): [number, number][] {
  const present = (index: number) => index >= 0 && index < points.length && points[index][1] !== null && Number.isFinite(points[index][1])
  return points.flatMap(([x, y], index) => present(index) && !present(index - 1) && !present(index + 1) ? [[x, y as number] as [number, number]] : [])
}

export function round(value: number): number {
  return Math.round(value * 10) / 10
}

/**
 * The container's width in pixels: a callback ref, so a chart that mounts
 * later or switches back from its table is measured again. The default until
 * measured (and always in jsdom).
 */
export function useChartWidth(fallback = DEFAULT_CHART_WIDTH) {
  const [width, setWidth] = useState(fallback)
  const observer = useRef<ResizeObserver | null>(null)
  const ref = useCallback((element: Element | null) => {
    observer.current?.disconnect()
    observer.current = null
    if (!element || typeof ResizeObserver === 'undefined') return
    observer.current = new ResizeObserver(entries => {
      const measured = Math.round(entries[0]?.contentRect.width ?? 0)
      if (measured > 0) setWidth(Math.max(MIN_CHART_WIDTH, measured))
    })
    observer.current.observe(element)
  }, [])
  return [ref, width] as const
}
