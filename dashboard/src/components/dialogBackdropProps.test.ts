import { describe, expect, it, vi } from 'vitest'

import { dialogBackdropProps } from './dialogBackdropProps'

describe('dialogBackdropProps', () => {
  it('dismisses only direct backdrop clicks', () => {
    const dismiss = vi.fn()
    const props = dialogBackdropProps(dismiss)
    const backdrop = {}
    props.onClick({ target: backdrop, currentTarget: backdrop } as never)
    props.onClick({ target: {}, currentTarget: backdrop } as never)
    expect(dismiss).toHaveBeenCalledTimes(1)
  })

  it('does not dismiss when a press that started inside the dialog is released over the backdrop', () => {
    const dismiss = vi.fn()
    const props = dialogBackdropProps(dismiss)
    const backdrop = {}
    const field = {}
    props.onPointerDown({ target: field, currentTarget: backdrop } as never)
    props.onClick({ target: backdrop, currentTarget: backdrop } as never)
    expect(dismiss).not.toHaveBeenCalled()
    // The next press on the backdrop itself dismisses as before, from a fresh props object too.
    const next = dialogBackdropProps(dismiss)
    next.onPointerDown({ target: backdrop, currentTarget: backdrop } as never)
    next.onClick({ target: backdrop, currentTarget: backdrop } as never)
    expect(dismiss).toHaveBeenCalledTimes(1)
  })

  it('is presentation only: not focusable and not announced as a button', () => {
    const props = dialogBackdropProps(vi.fn()) as Record<string, unknown>
    expect(props.role).toBe('presentation')
    expect(props.tabIndex).toBeUndefined()
    expect(props['aria-label']).toBeUndefined()
  })
})
