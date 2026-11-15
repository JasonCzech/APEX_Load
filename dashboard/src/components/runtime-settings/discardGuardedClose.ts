import { confirmAction } from '../ux/confirmAction'

/**
 * The close path of a runtime settings dialog (Escape, backdrop, Close and
 * Cancel): it closes at once while the draft matches what the dialog opened
 * with, and asks before it throws edits away.
 */
export function discardGuardedClose(isDirty: () => boolean, onClose: () => void, message = 'Discard the runtime settings changes you have not applied?'): () => void {
  return () => {
    if (!isDirty()) {
      onClose()
      return
    }
    void confirmAction(message, { title: 'Discard edits', confirmLabel: 'Discard edits', destructive: true })
      .then(discard => { if (discard) onClose() })
  }
}
