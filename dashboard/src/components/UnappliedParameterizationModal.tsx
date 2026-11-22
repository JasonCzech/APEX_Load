import { useCallback, useId, useRef } from 'react'

import { useModalDialog } from '../hooks/useModalDialog'
import DialogLayer from './ux/DialogLayer'

interface Props {
  count: number
  clearsVerification?: boolean
  verificationWasCleared?: boolean
  applying?: boolean
  error?: string | null
  onApplyChanges: () => void
  onSaveWithoutApplying: () => void
  onCancel: () => void
}

export default function UnappliedParameterizationModal({
  count,
  clearsVerification = false,
  verificationWasCleared = false,
  applying = false,
  error,
  onApplyChanges,
  onSaveWithoutApplying,
  onCancel,
}: Props) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const cancelRef = useRef<HTMLButtonElement | null>(null)
  const titleId = useId()
  const descriptionId = useId()
  const requestCancel = useCallback(() => {
    if (!applying) onCancel()
  }, [applying, onCancel])

  useModalDialog({
    dialogRef,
    initialFocusRef: cancelRef,
    onClose: applying ? undefined : requestCancel,
  })

  return (
    <DialogLayer>
      <div
        className="modal-overlay"
        role="presentation"
        onPointerDown={event => {
          if (event.target === event.currentTarget) requestCancel()
        }}
      >
        <div
          ref={dialogRef}
          className="modal unapplied-parameterization-modal"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={descriptionId}
          data-testid="unapplied-parameterization-modal"
        >
          <div className="modal-header">
            <div>
              <h3 id={titleId}>Unapplied parameterization changes</h3>
              <p id={descriptionId} className="page-subtitle">
                {count === 1
                  ? '1 selected parameterization suggestion has not been applied to the script yet.'
                  : `${count} selected parameterization suggestions have not been applied to the script yet.`}
                {clearsVerification
                  ? ' Applying selected changes updates the script and clears replay verification so you can verify again or save as an unverified draft.'
                  : verificationWasCleared
                    ? ' Replay verification was already cleared by earlier applied changes; applying the remaining changes returns to review so you can verify again or save as an unverified draft.'
                    : ' Choose whether to apply them before saving or save the current script without applying them.'}
              </p>
            </div>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              aria-label="Close unapplied parameterization dialog"
              onClick={requestCancel}
              disabled={applying}
            >
              Close
            </button>
          </div>

          {error && <p className="form-error" role="alert">{error}</p>}

          <div className="modal-actions">
            <button
              ref={cancelRef}
              type="button"
              className="btn btn-secondary"
              onClick={requestCancel}
              disabled={applying}
            >
              Cancel
            </button>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={onSaveWithoutApplying}
              disabled={applying}
            >
              Save without applying
            </button>
            <button
              type="button"
              className="btn btn-primary"
              onClick={onApplyChanges}
              disabled={applying}
            >
              {applying ? 'Applying…' : 'Apply selected changes'}
            </button>
          </div>
        </div>
      </div>
    </DialogLayer>
  )
}
