import { type KeyboardEventHandler, type PointerEventHandler } from 'react'

export interface EditorPaneResizerProps {
  orientation?: 'vertical' | 'horizontal'
  active?: boolean
  controls?: string
  label: string
  title?: string
  min: number
  max: number
  now: number
  className?: string
  onPointerDown: PointerEventHandler<HTMLDivElement>
  onKeyDownCapture?: KeyboardEventHandler<HTMLDivElement>
  onDoubleClick?: () => void
}

/** Shared accessible drag/keyboard/double-click resizer for Script Editor workbench panes. */
export function EditorPaneResizer({
  orientation = 'vertical',
  active = false,
  controls,
  label,
  title = label,
  min,
  max,
  now,
  className = '',
  onPointerDown,
  onKeyDownCapture,
  onDoubleClick,
}: EditorPaneResizerProps) {
  return (
    <div
      className={`editor-pane-resizer editor-pane-resizer--${orientation}${active ? ' active resizing' : ''}${className ? ` ${className}` : ''}`}
      role="separator"
      tabIndex={0}
      aria-orientation={orientation}
      aria-controls={controls}
      aria-label={label}
      title={title}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={now}
      onPointerDown={onPointerDown}
      onKeyDownCapture={onKeyDownCapture}
      onDoubleClick={onDoubleClick}
    />
  )
}
