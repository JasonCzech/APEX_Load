// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { AccessIssuedKeyModal } from './AccessIssuedKeyModal'
import type { IssuedKeyState } from './accessTypes'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('AccessIssuedKeyModal', () => {
  let container: HTMLDivElement
  let root: Root
  const baseKey: IssuedKeyState = {
    accountName: 'ci-runner',
    key: 'apex_live_secret_123456',
    mode: 'created',
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  const renderModal = async (overrides: Partial<{
    issuedKey: IssuedKeyState
    copyMessage: string
    onCopy: () => Promise<void>
    onClose: () => void
  }> = {}) => {
    const props = {
      issuedKey: overrides.issuedKey ?? baseKey,
      copyMessage: overrides.copyMessage ?? '',
      onCopy: overrides.onCopy ?? vi.fn().mockResolvedValue(undefined),
      onClose: overrides.onClose ?? vi.fn(),
    }
    await act(async () => root.render(<AccessIssuedKeyModal {...props} />))
    return props
  }

  const buttonByText = (text: string) =>
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === text,
    ) ?? null

  it('renders native dialog semantics with sentence-case headings and focuses Copy key on mount rather than Close', async () => {
    await renderModal()
    const dialog = document.body.querySelector<HTMLDialogElement>('dialog.access-issued-modal')
    expect(dialog).not.toBeNull()
    expect(dialog?.open).toBe(true)
    expect(dialog?.hasAttribute('role')).toBe(false)
    expect(dialog?.hasAttribute('aria-modal')).toBe(false)
    const heading = document.getElementById(dialog!.getAttribute('aria-labelledby')!)
    expect(heading?.textContent).toBe('API key created')
    const copyButton = buttonByText('Copy key')
    expect(copyButton).not.toBeNull()
    expect(copyButton?.disabled).toBe(false)
    expect(document.activeElement).toBe(copyButton)

    // Focus must remain on Copy key after any initial effect settles.
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })
    expect(document.activeElement).toBe(copyButton)
  })

  it('requires confirmation before closing via Close or Escape when the key has not been copied', async () => {
    const onClose = vi.fn()
    await renderModal({ onClose })

    const closeButton = buttonByText('Close')
    expect(closeButton).not.toBeNull()
    await act(async () => closeButton?.click())

    expect(onClose).not.toHaveBeenCalled()
    const confirmButton = buttonByText('Close without copying')
    expect(confirmButton).not.toBeNull()
    expect(document.activeElement).toBe(confirmButton)
    const alert = document.body.querySelector('.access-issued-close-confirm')
    expect(alert?.textContent).toContain('only shown once')

    // Second Escape cancels close confirmation back to Copy key instead of dropping the secret.
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(onClose).not.toHaveBeenCalled()
    expect(buttonByText('Close without copying')).toBeNull()
    expect(document.activeElement).toBe(buttonByText('Copy key'))

    // Escape once more re-opens confirmation, and Close without copying dismisses.
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    const reOpenedConfirm = buttonByText('Close without copying')
    expect(reOpenedConfirm).not.toBeNull()
    await act(async () => reOpenedConfirm?.click())
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('closes immediately after the key has been copied', async () => {
    const onClose = vi.fn()
    await renderModal({ copyMessage: 'Copied', onClose })

    const closeButton = buttonByText('Close')
    await act(async () => closeButton?.click())
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(buttonByText('Close without copying')).toBeNull()
  })

  it('keeps the Copy key button enabled during Copied and Copy unavailable feedback without wiping close guard on failure', async () => {
    const onClose = vi.fn()
    await renderModal({ copyMessage: 'Copy unavailable', onClose })

    const retryCopyBtn = buttonByText('Copy key')
    expect(retryCopyBtn).not.toBeNull()
    expect(retryCopyBtn?.disabled).toBe(false)
    expect(document.body.querySelector('.access-copy-status')?.textContent).toBe('Copy unavailable')

    await act(async () => buttonByText('Close')?.click())
    expect(onClose).not.toHaveBeenCalled()
    expect(buttonByText('Close without copying')).not.toBeNull()
  })

  it('clears the close confirmation once copyMessage updates to Copied and keeps focus inside the dialog', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(<AccessIssuedKeyModal issuedKey={baseKey} copyMessage="" onCopy={vi.fn().mockResolvedValue(undefined)} onClose={onClose} />)
    })
    await act(async () => buttonByText('Close')?.click())
    const confirmBanner = document.body.querySelector('.access-issued-close-confirm')!
    const bannerCopyButton = Array.from(confirmBanner.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === 'Copy key',
    )!
    expect(bannerCopyButton).toBeTruthy()
    bannerCopyButton.focus()
    expect(document.activeElement).toBe(bannerCopyButton)

    await act(async () => {
      root.render(<AccessIssuedKeyModal issuedKey={baseKey} copyMessage="Copied" onCopy={vi.fn().mockResolvedValue(undefined)} onClose={onClose} />)
    })
    expect(buttonByText('Close without copying')).toBeNull()
    const copiedButton = document.body.querySelector<HTMLButtonElement>('.access-issued-key-box button')!
    expect(copiedButton.disabled).toBe(false)
    expect(copiedButton.textContent).toBe('Copied')
    expect(document.activeElement).toBe(copiedButton)

    // If focus somehow falls onto document.body, Tab wraps cleanly back into the dialog.
    ;(document.activeElement as HTMLElement).blur()
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }))
    })
    expect(document.body.querySelector('.access-issued-modal')?.contains(document.activeElement)).toBe(true)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('resets close confirmation and restores focus to Copy key if issuedKey.key changes while open', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(<AccessIssuedKeyModal issuedKey={baseKey} copyMessage="" onCopy={vi.fn().mockResolvedValue(undefined)} onClose={onClose} />)
    })
    await act(async () => buttonByText('Close')?.click())
    const confirmBtn = buttonByText('Close without copying')
    expect(document.activeElement).toBe(confirmBtn)

    await act(async () => {
      root.render(
        <AccessIssuedKeyModal
          issuedKey={{ ...baseKey, key: 'apex_rotated_secret_654321', mode: 'rotated' }}
          copyMessage=""
          onCopy={vi.fn().mockResolvedValue(undefined)}
          onClose={onClose}
        />,
      )
    })
    expect(document.querySelector('dialog.access-issued-modal h3')?.textContent).toBe('API key rotated')
    expect(buttonByText('Close without copying')).toBeNull()
    expect(document.activeElement).toBe(buttonByText('Copy key'))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('marks background siblings inert and restores focus to opener or inspector fallback on close', async () => {
    const sibling = document.createElement('div')
    sibling.id = 'access-account-details'
    const opener = document.createElement('button')
    opener.type = 'button'
    opener.textContent = 'Create account'
    const fallback = document.createElement('button')
    fallback.type = 'button'
    fallback.textContent = 'Edit'
    sibling.append(opener, fallback)
    document.body.appendChild(sibling)
    opener.focus()

    try {
      await renderModal()
      expect(sibling.hasAttribute('inert')).toBe(true)

      await act(async () => root.render(null))
      expect(sibling.hasAttribute('inert')).toBe(false)
      expect(document.activeElement).toBe(opener)

      // When Create account unmounts during tab transition, focus falls back to the inspector/table controls.
      opener.focus()
      await renderModal()
      opener.remove()
      await act(async () => root.render(null))
      expect(document.activeElement).toBe(fallback)
    } finally {
      sibling.remove()
    }
  })

  it('demotes and re-promotes top-layer modal state when an outer modal marks its layer inert', async () => {
    await renderModal()
    const dialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
    expect(dialog.open).toBe(true)
    const closeSpy = vi.spyOn(dialog, 'close')
    const showModalSpy = vi.spyOn(dialog, 'showModal')

    await act(async () => {
      container.setAttribute('inert', '')
      await Promise.resolve()
    })
    expect(closeSpy).toHaveBeenCalledTimes(1)
    expect(dialog.hasAttribute('open')).toBe(true)

    await act(async () => {
      container.removeAttribute('inert')
      await Promise.resolve()
    })
    expect(showModalSpy).toHaveBeenCalledTimes(1)
    expect(dialog.open).toBe(true)
    expect(document.activeElement).toBe(buttonByText('Copy key'))
  })

  it('syncs onClose on native dialog close / non-cancelable cancel (CloseWatcher Escape bypass) and keeps inert while outer modal stays open', async () => {
    const sibling = document.createElement('div')
    document.body.appendChild(sibling)
    const outerModal = document.createElement('div')
    outerModal.setAttribute('role', 'dialog')
    outerModal.setAttribute('aria-modal', 'true')
    const onClose = vi.fn()
    try {
      await renderModal({ onClose })
      const dialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
      expect(sibling.hasAttribute('inert')).toBe(true)

      // Simulated uncancelable browser CloseWatcher cancel followed by native close:
      await act(async () => {
        dialog.dispatchEvent(new Event('cancel', { bubbles: false, cancelable: false }))
        dialog.close()
      })
      expect(onClose).toHaveBeenCalledTimes(1)
      expect(sibling.hasAttribute('inert')).toBe(false)

      // If mounted under an already-inert ancestor, wait until unblocked before promoting via showModal.
      container.setAttribute('inert', '')
      await act(async () => root.render(null))
      await renderModal({ onClose })
      const demotedDialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
      expect(demotedDialog.hasAttribute('open')).toBe(true)
      const showSpy = vi.spyOn(demotedDialog, 'showModal')
      await act(async () => {
        container.removeAttribute('inert')
        await Promise.resolve()
      })
      expect(showSpy).toHaveBeenCalledTimes(1)

      // When another modal overlay (useModalDialog) opens above a native <dialog>, closing the dialog preserves background inertness until the outer overlay closes.
      await act(async () => root.render(null))
      await renderModal({ onClose })
      expect(sibling.hasAttribute('inert')).toBe(true)
      container.appendChild(outerModal)
      const stackedDialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
      await act(async () => {
        stackedDialog.close()
      })
      expect(sibling.hasAttribute('inert')).toBe(true)
      await act(async () => {
        outerModal.remove()
        await Promise.resolve()
      })
      expect(sibling.hasAttribute('inert')).toBe(false)
    } finally {
      outerModal.remove()
      sibling.remove()
    }
  })

  it('keeps fixed-row live region semantics without shifting modal status on Copied vs Copy unavailable', async () => {
    await renderModal({ copyMessage: 'Copied' })
    const status = document.body.querySelector<HTMLElement>('.access-copy-status')!
    expect(status.classList.contains('sr-only')).toBe(false)
    expect(status.querySelector('.sr-only')?.textContent).toBe('Copied')

    await renderModal({ copyMessage: 'Copy unavailable' })
    const errStatus = document.body.querySelector<HTMLElement>('.access-copy-status')!
    expect(errStatus.classList.contains('is-error')).toBe(true)
    expect(errStatus.textContent).toBe('Copy unavailable')
  })

  it('restores fallback focus by selector priority rather than DOM order and stays demoted while a non-inert body modal is open', async () => {
    const page = document.createElement('div')
    page.className = 'access-page'
    const navBtn = document.createElement('button')
    navBtn.type = 'button'
    navBtn.textContent = 'Earlier nav button'
    const transientOpener = document.createElement('button')
    transientOpener.type = 'button'
    transientOpener.textContent = 'Transient'
    const details = document.createElement('div')
    details.id = 'access-account-details'
    const detailsBtn = document.createElement('button')
    detailsBtn.type = 'button'
    detailsBtn.textContent = 'Rotate details button'
    details.appendChild(detailsBtn)
    page.append(navBtn, transientOpener, details)
    document.body.appendChild(page)

    const bodyPortalModal = document.createElement('div')
    bodyPortalModal.setAttribute('role', 'dialog')
    bodyPortalModal.setAttribute('aria-modal', 'true')
    const alertPortalModal = document.createElement('div')
    alertPortalModal.setAttribute('role', 'alertdialog')
    alertPortalModal.setAttribute('aria-modal', 'true')
    try {
      transientOpener.focus()
      await renderModal()
      transientOpener.remove()
      await act(async () => root.render(null))
      expect(document.activeElement).toBe(detailsBtn)

      // Separate non-inert body modal already open -> modal mounts demoted and promotes only when closed.
      document.body.appendChild(bodyPortalModal)
      await renderModal()
      const dialog = container.querySelector<HTMLDialogElement>('dialog.access-issued-modal')!
      expect(dialog.hasAttribute('open')).toBe(true)
      const promoteSpy = vi.spyOn(dialog, 'showModal')
      await act(async () => {
        bodyPortalModal.remove()
        await Promise.resolve()
      })
      expect(promoteSpy).toHaveBeenCalledTimes(1)
      expect(document.activeElement).toBe(buttonByText('Copy key'))

      // External alertdialog modal without inert also demotes native <dialog> until closed.
      await act(async () => {
        document.body.appendChild(alertPortalModal)
        await Promise.resolve()
      })
      expect(dialog.open).toBe(true)
      expect(dialog.hasAttribute('open')).toBe(true)
      await act(async () => {
        alertPortalModal.remove()
        await Promise.resolve()
      })
      expect(promoteSpy).toHaveBeenCalledTimes(2)
    } finally {
      alertPortalModal.remove()
      bodyPortalModal.remove()
      page.remove()
    }
  })
})
