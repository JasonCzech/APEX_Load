import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

import { BLOCK_STAGE_WIDTH, lightThemeProperties, stageSettled } from './blockStageModel'
import StageErrorBoundary from './StageErrorBoundary'
import './BlockStage.css'

interface Props {
  /** Fixed width in CSS pixels. */
  width?: number
  /** Called once with the stage element after fonts and layout have settled. */
  onReady: (host: HTMLElement) => void
  /** Called when the Stage throws or its chunk fails to load. */
  onError: (error: Error) => void
  children: ReactNode
}

/**
 * A hidden, fixed-width container a block's Stage is drawn in for capture
 * (EX3.2): off screen, out of the accessibility tree and inert, in the light
 * palette, with animation and transitions off. The caller unmounts it once
 * the capture is done.
 */
export default function BlockStage({ width = BLOCK_STAGE_WIDTH, onReady, onError, children }: Props) {
  const [host, setHost] = useState<HTMLDivElement | null>(null)
  const ready = useRef(onReady)
  useLayoutEffect(() => {
    ready.current = onReady
  })
  useLayoutEffect(() => {
    const node = document.createElement('div')
    node.className = 'report-block-stage'
    node.setAttribute('aria-hidden', 'true')
    node.setAttribute('inert', '')
    node.setAttribute('data-theme', 'light')
    node.setAttribute('data-testid', 'report-block-stage')
    node.style.width = `${width}px`
    for (const [name, value] of lightThemeProperties()) node.style.setProperty(name, value)
    node.style.setProperty('color-scheme', 'light')
    document.body.appendChild(node)
    setHost(node)
    return () => {
      node.remove()
      setHost(null)
    }
  }, [width])
  useEffect(() => {
    if (!host) return undefined
    let live = true
    void stageSettled().then(() => {
      if (live) ready.current(host)
    })
    return () => {
      live = false
    }
  }, [host])
  // The Stage is loaded before the stage mounts, so nothing here suspends; the
  // boundary catches a Stage that throws while it renders.
  return host ? createPortal(<StageErrorBoundary onError={onError}>{children}</StageErrorBoundary>, host) : null
}
