import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { RemoveSubTransactionsMode } from './outlineTransactionEdits'
import { dashboardZoom, placeAtPoint } from './ux/floatingPlacement'

interface Props {
  kind: 'transaction' | 'subtransaction'
  label: string
  /** Where it opens, in viewport pixels (the menu row's position). */
  point: { x: number; y: number }
  subTransactions: number
  nestedTransactions: number
  onConfirm: (subTransactions: RemoveSubTransactionsMode) => void
  /** `returnFocus`: closed by Escape or Cancel, so the opener takes focus back. */
  onCancel: (returnFocus: boolean) => void
}

const countLabel = (count: number, singular: string, plural: string) => `${count} ${count === 1 ? singular : plural}`

/**
 * A small confirmation dialog beside the outline when removing a transaction
 * that contains sub-transactions or nested transactions: lets the user remove
 * only this transaction (keeping child transactions) or remove both, while
 * reassuring that contained actions always stay.
 */
export default function TransactionRemoveDialog({
  kind,
  label,
  point,
  subTransactions,
  nestedTransactions,
  onConfirm,
  onCancel,
}: Props) {
  const id = useId()
  const panelRef = useRef<HTMLFormElement>(null)
  const keepRadioRef = useRef<HTMLInputElement>(null)
  const [mode, setMode] = useState<RemoveSubTransactionsMode>('keep')
  const [zoom, setZoom] = useState(dashboardZoom)
  const [place, setPlace] = useState<{ left: number; top: number } | null>(null)
  const onCancelRef = useRef(onCancel)
  onCancelRef.current = onCancel

  useLayoutEffect(() => {
    const placeDialog = () => {
      const panel = panelRef.current
      if (panel) setPlace(placeAtPoint(point, panel.getBoundingClientRect()))
    }
    placeDialog()
    window.addEventListener('resize', placeDialog)
    return () => window.removeEventListener('resize', placeDialog)
  }, [point, zoom])

  const focused = useRef(false)
  useEffect(() => {
    if (!place || focused.current) return
    focused.current = true
    keepRadioRef.current?.focus({ preventScroll: true })
  }, [place])

  useEffect(() => {
    const onPointerDown = (event: PointerEvent) => {
      if (!panelRef.current?.contains(event.target as Node)) onCancelRef.current(false)
    }
    const onZoomChange = () => setZoom(dashboardZoom())
    const zoomObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(onZoomChange)
    zoomObserver?.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    window.addEventListener('pointerdown', onPointerDown, true)
    return () => {
      zoomObserver?.disconnect()
      window.removeEventListener('pointerdown', onPointerDown, true)
    }
  }, [])

  // Escape closes (and goes no further); Tab keeps focus inside the dialog.
  useEffect(() => {
    const panel = panelRef.current
    if (!panel) return undefined
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        onCancelRef.current(true)
        return
      }
      if (event.key !== 'Tab') return
      const focusable = Array.from(panel.querySelectorAll<HTMLElement>('input[type="radio"]:checked, button:not(:disabled)'))
      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault()
        last?.focus()
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault()
        first?.focus()
      }
    }
    panel.addEventListener('keydown', onKeyDown)
    return () => panel.removeEventListener('keydown', onKeyDown)
  }, [])

  const groupWord = kind === 'subtransaction' ? 'sub-transaction' : 'transaction'
  const total = subTransactions + nestedTransactions
  const childSummaryParts: string[] = []
  if (subTransactions > 0) childSummaryParts.push(countLabel(subTransactions, 'sub-transaction', 'sub-transactions'))
  if (nestedTransactions > 0) childSummaryParts.push(countLabel(nestedTransactions, 'nested transaction', 'nested transactions'))
  const childSummaryText = childSummaryParts.join(' and ')

  const keepDescription = kind === 'subtransaction'
    ? `Keeps all actions and moves ${childSummaryText} up a level.`
    : subTransactions > 0 && nestedTransactions > 0
      ? `Keeps all actions and ${childSummaryText} (sub-transactions become standalone transactions).`
      : subTransactions > 0
        ? `Keeps all actions; ${countLabel(subTransactions, 'sub-transaction becomes a standalone transaction', 'sub-transactions become standalone transactions')}.`
        : `Keeps all actions and ${countLabel(nestedTransactions, 'nested transaction', 'nested transactions')}.`

  const removeOptionLabel = subTransactions > 0 && nestedTransactions === 0
    ? `Remove ${groupWord} and sub-transactions`
    : subTransactions === 0 && nestedTransactions > 0
      ? `Remove ${groupWord} and nested transactions`
      : `Remove ${groupWord} and all sub-transactions`

  const removeDescription = `Keeps all actions as plain steps; removes ${total === 1 ? 'the 1 wrapper' : `all ${total} wrappers`} inside it.`

  return createPortal(
    <form
      ref={panelRef}
      role="dialog"
      aria-modal="false"
      aria-labelledby={`${id}-title`}
      className="txn-name-dialog txn-remove-dialog"
      style={{ left: (place?.left ?? point.x) / zoom, top: (place?.top ?? point.y) / zoom, zoom, visibility: place ? undefined : 'hidden' }}
      onSubmit={event => {
        event.preventDefault()
        onConfirm(mode)
      }}
    >
      <h3 id={`${id}-title`}>{kind === 'subtransaction' ? 'Remove sub-transaction' : 'Remove transaction'}</h3>
      <p className="txn-name-summary">Remove “{label}”? Actions inside are kept.</p>
      <fieldset className="txn-remove-options">
        <legend className="sr-only">Sub-transaction handling</legend>
        <label className="txn-remove-option">
          <input
            ref={keepRadioRef}
            type="radio"
            name={`${id}-mode`}
            value="keep"
            checked={mode === 'keep'}
            onChange={() => setMode('keep')}
          />
          <span className="txn-remove-option-body">
            <span className="txn-remove-option-title">Remove {groupWord} only</span>
            <small className="txn-remove-option-hint">{keepDescription}</small>
          </span>
        </label>
        <label className="txn-remove-option">
          <input
            type="radio"
            name={`${id}-mode`}
            value="remove"
            checked={mode === 'remove'}
            onChange={() => setMode('remove')}
          />
          <span className="txn-remove-option-body">
            <span className="txn-remove-option-title">{removeOptionLabel}</span>
            <small className="txn-remove-option-hint">{removeDescription}</small>
          </span>
        </label>
      </fieldset>
      <div className="txn-name-actions">
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => onCancel(true)}>Cancel</button>
        <button type="submit" className="btn btn-primary btn-sm">Remove</button>
      </div>
    </form>,
    document.body,
  )
}
