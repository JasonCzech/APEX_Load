import type { MouseEvent, PointerEvent } from 'react'

// Backdrops whose last pointer press started inside the dialog. A press that
// starts in a field and is released over the backdrop (a drag out of a text
// selection) dispatches its click to the backdrop, their common ancestor;
// that click is not a request to dismiss.
const pressedInside = new WeakSet<EventTarget>()

/**
 * Click-outside dismissal for a modal overlay. The backdrop is presentation
 * only: it is not focusable and does not wrap the dialog in a button, so screen
 * readers announce the dialog itself. Keyboard users close with Escape or the
 * dialog's own Close button.
 */
export function dialogBackdropProps(onDismiss: () => void) {
  return {
    role: 'presentation' as const,
    onPointerDown(event: PointerEvent<HTMLDivElement>) {
      if (event.target === event.currentTarget) pressedInside.delete(event.currentTarget)
      else pressedInside.add(event.currentTarget)
    },
    onClick(event: MouseEvent<HTMLDivElement>) {
      const startedInside = pressedInside.has(event.currentTarget)
      pressedInside.delete(event.currentTarget)
      if (event.target === event.currentTarget && !startedInside) onDismiss()
    },
  }
}
