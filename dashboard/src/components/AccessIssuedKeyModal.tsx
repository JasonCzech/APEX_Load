import './Access.css'
import { API_ORIGIN } from '../hooks/apiClient'
import { useModalDialog } from '../hooks/useModalDialog'
import DialogLayer from './ux/DialogLayer'
import { useEffect, useId, useRef, useState } from 'react'
import type { IssuedKeyState } from './accessTypes'

type AccessIssuedKeyModalProps = {
  issuedKey: IssuedKeyState
  copyMessage: string
  onCopy: () => Promise<void>
  onClose: () => void
}

export function AccessIssuedKeyModal({
  issuedKey,
  copyMessage,
  onCopy,
  onClose,
}: AccessIssuedKeyModalProps) {
  const endpoint = API_ORIGIN
  const curlExample = `curl -H "Authorization: Bearer ${issuedKey.key}" ${endpoint}/api/v1/projects`
  const mcpExample = `APEXLOAD_URL=${endpoint}/api/v1\nAPEXLOAD_API_KEY=${issuedKey.key}\npython3 mcp/server.py`
  const dialogRef = useRef<HTMLDivElement>(null)
  const copyButtonRef = useRef<HTMLButtonElement>(null)
  const confirmCloseButtonRef = useRef<HTMLButtonElement>(null)
  const [confirmingUncopiedClose, setConfirmingUncopiedClose] = useState(false)
  const confirmCloseDescId = useId()
  const hasCopiedKey = copyMessage === 'Copied'

  const requestClose = () => {
    if (hasCopiedKey) {
      onClose()
      return
    }
    if (confirmingUncopiedClose) {
      confirmCloseButtonRef.current?.focus()
      return
    }
    setConfirmingUncopiedClose(true)
  }

  const escapeHandlerRef = useRef<() => void>(() => undefined)
  escapeHandlerRef.current = () => {
    if (confirmingUncopiedClose) {
      setConfirmingUncopiedClose(false)
      copyButtonRef.current?.focus()
      return
    }
    requestClose()
  }

  // Register before the mount focus effect so useModalDialog captures the true opener element.
  useModalDialog({
    dialogRef,
    initialFocusRef: copyButtonRef,
    onClose: () => escapeHandlerRef.current(),
    returnFocusSelector: '#access-account-details button:not(:disabled), .access-accounts-table button:not(:disabled)',
  })

  useEffect(() => {
    setConfirmingUncopiedClose(false)
    copyButtonRef.current?.focus()
  }, [issuedKey.key])

  useEffect(() => {
    if (hasCopiedKey) {
      if (confirmingUncopiedClose) setConfirmingUncopiedClose(false)
      if (!dialogRef.current?.contains(document.activeElement)) {
        copyButtonRef.current?.focus()
      }
      return
    }
    if (confirmingUncopiedClose) {
      confirmCloseButtonRef.current?.focus()
    } else if (!dialogRef.current?.contains(document.activeElement)) {
      copyButtonRef.current?.focus()
    }
  }, [confirmingUncopiedClose, hasCopiedKey])

  return (
    <DialogLayer><div className="access-modal-overlay" role="presentation">
      <div className="access-issued-modal" role="dialog" aria-modal="true" aria-label="Issued API key" ref={dialogRef}>
        <div className="access-modal-header">
          <div>
            <h3>{issuedKey.mode === 'created' ? 'API Key Created' : 'API Key Rotated'}</h3>
            <p>Copy this key now. APEX Load stores only a hash after this dialog closes.</p>
          </div>
          <button className="btn btn-ghost btn-sm" type="button" onClick={requestClose}>Close</button>
        </div>
        <div className="access-issued-key-box">
          <span>{issuedKey.accountName}</span>
          <code>{issuedKey.key}</code>
          <button ref={copyButtonRef} className="btn btn-secondary btn-sm" type="button" onClick={onCopy}>{copyMessage || 'Copy key'}</button>
          <span className="access-copy-status" role="status" aria-live="polite">{copyMessage}</span>
        </div>
        {confirmingUncopiedClose && !hasCopiedKey && (
          <div className="access-alert warning access-issued-close-confirm" role="alert">
            <span id={confirmCloseDescId}>This API key is only shown once. Copy it before closing.</span>
            <div className="access-issued-close-confirm-actions">
              <button className="btn btn-secondary btn-sm" type="button" onClick={onCopy}>Copy key</button>
              <button
                ref={confirmCloseButtonRef}
                className="btn btn-danger btn-sm"
                type="button"
                aria-describedby={confirmCloseDescId}
                onClick={onClose}
              >
                Close without copying
              </button>
            </div>
          </div>
        )}
        <div className="access-issued-examples">
          <div>
            <h4>cURL</h4>
            <pre><code>{curlExample}</code></pre>
          </div>
          <div>
            <h4>MCP Server</h4>
            <pre><code>{mcpExample}</code></pre>
          </div>
        </div>
      </div>
    </div></DialogLayer>
  )
}
