import { useCallback } from 'react'

import ModalDialog from './ux/ModalDialog'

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
  const requestCancel = useCallback(() => {
    if (!applying) onCancel()
  }, [applying, onCancel])

  return (
    <ModalDialog
      open
      busy={applying}
      title="Unapplied parameterization changes"
      subtitle={(
        <>
          {count === 1
            ? '1 selected parameterization suggestion has not been applied to the script yet.'
            : `${count} selected parameterization suggestions have not been applied to the script yet.`}
          {clearsVerification
            ? ' Applying selected changes updates the script and clears replay verification so you can verify again or save as an unverified draft.'
            : verificationWasCleared
              ? ' Replay verification was already cleared by earlier applied changes; applying the remaining changes returns to review so you can verify again or save as an unverified draft.'
              : ' Choose whether to apply them before saving or save the current script without applying them.'}
        </>
      )}
      headerTag="h3"
      size="md"
      className="unapplied-parameterization-modal"
      dataTestId="unapplied-parameterization-modal"
      onClose={requestCancel}
      footer={(
        <>
          <button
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
        </>
      )}
    >
      {error && <p className="form-error" role="alert">{error}</p>}
    </ModalDialog>
  )
}
