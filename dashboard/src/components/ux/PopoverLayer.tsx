import { type ReactNode, useLayoutEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import './ux.css'

/** A body-level popover layer scaled with --dashboard-zoom and reciprocal viewport bounds. */
const MODAL_HOST_SELECTOR = 'dialog[open][aria-modal="true"], [role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"], .ux-dialog-layer'

export default function PopoverLayer({ anchor, children }: { anchor?: Element | null; children: ReactNode }) {
  const [host] = useState(() => {
    const node = document.createElement('div')
    node.className = 'ux-popover-layer'
    return node
  })
  const [portalTarget, setPortalTarget] = useState<Element | null>(null)
  useLayoutEffect(() => {
    const modalHost = anchor?.closest(MODAL_HOST_SELECTOR) ?? null
    if (modalHost) {
      setPortalTarget(modalHost)
      return
    }
    document.body.appendChild(host)
    setPortalTarget(host)
    return () => host.remove()
  }, [anchor, host])
  return portalTarget ? createPortal(children, portalTarget) : null
}
