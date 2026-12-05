import { type FormEventHandler, type ReactNode, type RefObject, useCallback, useId, useRef } from 'react'
import { useModalDialog } from '../../hooks/useModalDialog'
import { dialogBackdropProps } from '../dialogBackdropProps'
import { confirmAction } from './confirmAction'
import DialogLayer from './DialogLayer'

export type ModalDialogSize = 'sm' | 'md' | 'lg' | 'xl'

export interface ModalDialogProps {
  open: boolean
  title: ReactNode
  subtitle?: ReactNode
  headerTag?: 'h2' | 'h3'
  size?: ModalDialogSize
  busy?: boolean
  hasUnsavedChanges?: boolean
  discardMessage?: string
  discardTitle?: string
  discardConfirmLabel?: string
  returnFocusSelector?: string
  initialFocusRef?: RefObject<HTMLElement | null>
  ariaLabel?: string
  dataTestId?: string
  onSubmit?: FormEventHandler<HTMLFormElement>
  /** Skips the browser's own field checks, for a form that lists its own problems. */
  noValidate?: boolean
  onClose: () => void
  footer?: ReactNode
  headerActions?: ReactNode
  className?: string
  bodyClassName?: string
  closeLabel?: string
  children: ReactNode
}

/** Shared native dialog modal inside zoom-aware DialogLayer. */
export default function ModalDialog({
  open,
  title,
  subtitle,
  headerTag = 'h2',
  size = 'md',
  busy = false,
  hasUnsavedChanges = false,
  discardMessage = 'Discard unsaved changes and close this dialog?',
  discardTitle = 'Discard changes',
  discardConfirmLabel = 'Discard',
  returnFocusSelector,
  initialFocusRef,
  ariaLabel,
  dataTestId,
  onSubmit,
  noValidate,
  onClose,
  footer,
  headerActions,
  className = '',
  bodyClassName = '',
  closeLabel = 'Close',
  children,
}: ModalDialogProps) {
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
    initialFocusRef: initialFocusRef ?? closeButtonRef,
    returnFocusSelector,
    onClose: () => { void requestClose() },
  })

  if (!open) return null

  const Heading = headerTag

  const content = (
    <>
      <header className="ux-modal-header">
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
      <div className={`ux-modal-body${bodyClassName ? ` ${bodyClassName}` : ''}`}>
        {children}
      </div>
      {footer && (
        <footer className="ux-modal-footer">
          {footer}
        </footer>
      )}
    </>
  )

  return (
    <DialogLayer>
      <div className="ux-modal-backdrop" {...dialogBackdropProps(() => { void requestClose() })}>
        <div
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          aria-label={ariaLabel || undefined}
          aria-labelledby={ariaLabel ? undefined : titleId}
          aria-describedby={subtitle ? subtitleId : undefined}
          aria-busy={busy || undefined}
          data-testid={dataTestId}
          className={`ux-modal-dialog ux-modal-dialog--${size}${className ? ` ${className}` : ''}`}
        >
          {onSubmit ? (
            <form className="ux-modal-form" onSubmit={onSubmit} noValidate={noValidate}>
              {content}
            </form>
          ) : (
            content
          )}
        </div>
      </div>
    </DialogLayer>
  )
}
