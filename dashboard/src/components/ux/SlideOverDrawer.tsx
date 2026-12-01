import { type CSSProperties, type ReactNode, useCallback, useId, useRef } from 'react'
import { useModalDialog } from '../../hooks/useModalDialog'
import { dialogBackdropProps } from '../dialogBackdropProps'
import { confirmAction } from './confirmAction'
import DialogLayer from './DialogLayer'

export interface SlideOverDrawerProps {
  open: boolean
  title: ReactNode
  subtitle?: ReactNode
  headerTag?: 'h2' | 'h3'
  widthPx?: number
  busy?: boolean
  hasUnsavedChanges?: boolean
  discardMessage?: string
  discardTitle?: string
  discardConfirmLabel?: string
  returnFocusSelector?: string
  onClose: () => void
  headerActions?: ReactNode
  footer?: ReactNode
  className?: string
  bodyClassName?: string
  closeLabel?: string
  children: ReactNode
}

/** Right-docked native slide-over drawer inside zoom-aware DialogLayer. */
export default function SlideOverDrawer({
  open,
  title,
  subtitle,
  headerTag = 'h2',
  widthPx = 520,
  busy = false,
  hasUnsavedChanges = false,
  discardMessage = 'Discard unsaved changes and close this drawer?',
  discardTitle = 'Discard changes',
  discardConfirmLabel = 'Discard',
  returnFocusSelector,
  onClose,
  headerActions,
  footer,
  className = '',
  bodyClassName = '',
  closeLabel = 'Close',
  children,
}: SlideOverDrawerProps) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const closeButtonRef = useRef<HTMLButtonElement | null>(null)
  const titleId = useId()
  const subtitleId = useId()
  const openRef = useRef(open)
  const busyRef = useRef(busy)
  const dirtyRef = useRef(hasUnsavedChanges)
  const onCloseRef = useRef(onClose)
  openRef.current = open
  busyRef.current = busy
  dirtyRef.current = hasUnsavedChanges
  onCloseRef.current = onClose

  const requestClose = useCallback(async () => {
    if (!openRef.current || busyRef.current) return
    if (dirtyRef.current) {
      const confirmed = await confirmAction(discardMessage, {
        title: discardTitle,
        confirmLabel: discardConfirmLabel,
        destructive: true,
      })
      if (!confirmed || !openRef.current || busyRef.current) return
    }
    onCloseRef.current()
  }, [discardConfirmLabel, discardMessage, discardTitle])

  useModalDialog({
    dialogRef,
    enabled: open,
    initialFocusRef: closeButtonRef,
    returnFocusSelector,
    onClose: () => { void requestClose() },
  })

  if (!open) return null

  const Heading = headerTag

  return (
    <DialogLayer>
      <div className="ux-slide-over-backdrop" {...dialogBackdropProps(() => { void requestClose() })}>
        <div
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={subtitle ? subtitleId : undefined}
          aria-busy={busy || undefined}
          className={`ux-slide-over-drawer${className ? ` ${className}` : ''}`}
          style={{ '--drawer-width': `${widthPx}px` } as CSSProperties}
        >
          <header className="ux-slide-over-header">
            <div className="ux-modal-heading">
              <Heading id={titleId} className="ux-modal-title">{title}</Heading>
              {subtitle && <p id={subtitleId} className="ux-modal-subtitle">{subtitle}</p>}
            </div>
            <div className="ux-modal-header-actions">
              {headerActions}
              <button
                ref={closeButtonRef}
                type="button"
                className="btn btn-sm btn-ghost"
                disabled={busy}
                aria-label={closeLabel}
                onClick={() => { void requestClose() }}
              >
                {closeLabel}
              </button>
            </div>
          </header>
          <div className={`ux-slide-over-body${bodyClassName ? ` ${bodyClassName}` : ''}`}>
            {children}
          </div>
          {footer && (
            <footer className="ux-slide-over-footer">
              {footer}
            </footer>
          )}
        </div>
      </div>
    </DialogLayer>
  )
}
