import ModalDialog from './ux/ModalDialog'
import { ReactNode, useEffect, useRef } from 'react'

import './SnapshotBodyPreview.css'

interface Props {
  title: string
  open: boolean
  copied: boolean
  copyFailed?: boolean
  copyDisabled: boolean
  manualCopyText?: string
  additionalActions?: ReactNode
  onCopy: () => void
  onClose: () => void
  children: ReactNode
}

export default function SnapshotFullDialog({
  title,
  open,
  copied,
  copyFailed = false,
  copyDisabled,
  manualCopyText,
  additionalActions,
  onCopy,
  onClose,
  children,
}: Props) {
  const manualCopyRef = useRef<HTMLTextAreaElement | null>(null)

  useEffect(() => {
    if (!open || !copyFailed || !manualCopyText || typeof window === 'undefined') return

    const selectManualCopyText = () => {
      manualCopyRef.current?.focus()
      manualCopyRef.current?.select()
    }

    selectManualCopyText()

    if (typeof window.requestAnimationFrame === 'function') {
      window.requestAnimationFrame(selectManualCopyText)
    } else {
      window.setTimeout(selectManualCopyText, 0)
    }
  }, [copyFailed, manualCopyText, open])

  return (
    <ModalDialog
      open={open}
      title={title}
      headerTag="h3"
      size="xl"
      className="snapshot-full-dialog"
      bodyClassName="snapshot-full-dialog-body"
      onClose={onClose}
      headerActions={(
        <>
          {additionalActions}
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            onClick={onCopy}
            disabled={copyDisabled}
          >
            {copyFailed ? manualCopyText ? 'Text selected' : 'Copy failed' : copied ? 'Copied' : 'Copy'}
          </button>
        </>
      )}
    >
      {copyFailed && manualCopyText ? (
        <textarea
          ref={manualCopyRef}
          className="snapshot-full-dialog-copy-source"
          aria-label={`${title} copy text`}
          readOnly
          value={manualCopyText}
        />
      ) : children}
    </ModalDialog>
  )
}
