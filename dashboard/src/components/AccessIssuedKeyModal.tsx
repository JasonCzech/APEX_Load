import './Access.css'
import { API_ORIGIN } from '../hooks/apiClient'
import DialogLayer from './ux/DialogLayer'
import { useEffect, useId, useLayoutEffect, useRef, useState, type SyntheticEvent } from 'react'
import type { IssuedKeyState } from './accessTypes'

type AccessIssuedKeyModalProps = {
  issuedKey: IssuedKeyState
  copyMessage: string
  onCopy: () => Promise<void>
  onClose: () => void
}

const FALLBACK_RETURN_FOCUS_SELECTORS = [
  '#access-account-details button:not(:disabled)',
  '.access-accounts-table button:not(:disabled)',
  '[data-access-section-heading]',
  '.access-page button:not(:disabled)',
] as const

function isElementHiddenOrInert(element: HTMLElement): boolean {
  if (element.closest('[hidden], [inert]')) return true
  for (let node: HTMLElement | null = element; node; node = node.parentElement) {
    const style = window.getComputedStyle(node)
    if (style.display === 'none' || style.visibility === 'hidden') return true
  }
  return false
}

function isBlockedByExternalModal(dialog: HTMLDialogElement): boolean {
  if (dialog.closest('[inert]')) return true
  for (const modal of Array.from(document.querySelectorAll<HTMLElement>(
    'dialog[open], [role="dialog"][aria-modal="true"]:not(dialog), [role="alertdialog"][aria-modal="true"]:not(dialog)',
  ))) {
    if (modal === dialog || dialog.contains(modal) || modal.contains(dialog)) continue
    if (!isElementHiddenOrInert(modal)) return true
  }
  return false
}

function isVisibleConnected(element: HTMLElement | null | undefined): element is HTMLElement {
  if (
    !element
    || !element.isConnected
    || element === document.body
    || isElementHiddenOrInert(element)
    || element.matches(':disabled')
  ) {
    return false
  }
  return true
}

function tryRestoreFocus(element: HTMLElement | null | undefined): boolean {
  if (!isVisibleConnected(element)) return false
  element.focus()
  return document.activeElement === element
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
  const dialogRef = useRef<HTMLDialogElement>(null)
  const copyButtonRef = useRef<HTMLButtonElement>(null)
  const confirmCloseButtonRef = useRef<HTMLButtonElement>(null)
  const demotedRef = useRef(false)
  const intentionalCloseRef = useRef(false)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose
  const [confirmingUncopiedClose, setConfirmingUncopiedClose] = useState(false)
  const titleId = useId()
  const confirmCloseDescId = useId()
  const hasCopiedKey = copyMessage === 'Copied'
  const copyUnavailable = Boolean(copyMessage) && !hasCopiedKey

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

  const handleCancel = (event: SyntheticEvent<HTMLDialogElement>) => {
    if (!event.cancelable) {
      return
    }
    event.preventDefault()
    if (hasCopiedKey) {
      onClose()
      return
    }
    if (confirmingUncopiedClose) {
      setConfirmingUncopiedClose(false)
      copyButtonRef.current?.focus()
      return
    }
    requestClose()
  }

  const handleNativeClose = () => {
    if (intentionalCloseRef.current || demotedRef.current || dialogRef.current?.open) {
      return
    }
    onCloseRef.current()
  }

  useLayoutEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return undefined
    intentionalCloseRef.current = false
    const previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null

    if (isBlockedByExternalModal(dialog)) {
      demotedRef.current = true
      dialog.setAttribute('open', '')
    } else {
      if (!dialog.open) {
        dialog.showModal()
      }
      copyButtonRef.current?.focus()
    }

    // If an external modal (e.g. UnsavedChangesModal) marks ancestors inert or
    // opens in a separate body portal, demote out of top layer so it stays interactive.
    const syncTopLayerWithExternalModal = () => {
      const blockedByExternal = isBlockedByExternalModal(dialog)
      if (blockedByExternal && !demotedRef.current && dialog.open) {
        demotedRef.current = true
        intentionalCloseRef.current = true
        dialog.close()
        dialog.setAttribute('open', '')
      } else if (!blockedByExternal && demotedRef.current) {
        demotedRef.current = false
        intentionalCloseRef.current = false
        dialog.removeAttribute('open')
        dialog.showModal()
        ;(confirmCloseButtonRef.current || copyButtonRef.current)?.focus()
      }
    }

    const observer = typeof MutationObserver !== 'undefined'
      ? new MutationObserver(syncTopLayerWithExternalModal)
      : null
    observer?.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ['inert', 'open', 'hidden', 'aria-modal', 'style', 'class'],
    })

    return () => {
      observer?.disconnect()
      intentionalCloseRef.current = true
      if (demotedRef.current) {
        demotedRef.current = false
        dialog.removeAttribute('open')
      } else if (dialog.open) {
        dialog.close()
      }
      if (!tryRestoreFocus(previouslyFocused)) {
        for (const selector of FALLBACK_RETURN_FOCUS_SELECTORS) {
          let restored = false
          for (const fallback of Array.from(document.querySelectorAll<HTMLElement>(selector))) {
            if (tryRestoreFocus(fallback)) {
              restored = true
              break
            }
          }
          if (restored) break
        }
      }
    }
  }, [])

  useEffect(() => {
    setConfirmingUncopiedClose(false)
    const dialog = dialogRef.current
    if (dialog && !demotedRef.current && !dialog.open && !isBlockedByExternalModal(dialog)) {
      intentionalCloseRef.current = false
      dialog.showModal()
    }
    if (!demotedRef.current) {
      copyButtonRef.current?.focus()
    }
  }, [issuedKey.key])

  useEffect(() => {
    if (demotedRef.current) return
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
    <DialogLayer>
      <dialog
        ref={dialogRef}
        className="access-issued-modal"
        aria-labelledby={titleId}
        onCancel={handleCancel}
        onClose={handleNativeClose}
      >
        <div className="access-modal-header">
          <div>
            <h3 id={titleId}>{issuedKey.mode === 'created' ? 'API key created' : 'API key rotated'}</h3>
            <p>Copy this key now. APEX Load stores only a hash after this dialog closes.</p>
          </div>
          <button className="btn btn-ghost btn-sm" type="button" onClick={requestClose}>Close</button>
        </div>
        <div className="access-issued-key-box">
          <span>{issuedKey.accountName}</span>
          <code>{issuedKey.key}</code>
          <button ref={copyButtonRef} className="btn btn-secondary btn-sm" type="button" onClick={onCopy}>
            {hasCopiedKey ? 'Copied' : 'Copy key'}
          </button>
          <span
            className={`access-copy-status${copyUnavailable ? ' is-error' : ''}`}
            role="status"
            aria-live="polite"
          >
            {hasCopiedKey ? <span className="sr-only">{copyMessage}</span> : copyMessage}
          </span>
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
            <h4>MCP server</h4>
            <pre><code>{mcpExample}</code></pre>
          </div>
        </div>
      </dialog>
    </DialogLayer>
  )
}
