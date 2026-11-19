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

  it('focuses Copy key on mount rather than Close', async () => {
    await renderModal()
    const copyButton = buttonByText('Copy key')
    expect(copyButton).not.toBeNull()
    expect(document.activeElement).toBe(copyButton)

    // Focus must remain on Copy key after useModalDialog's deferred focus timer runs.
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

  it('keeps the uncopied close guard when clipboard copy failed', async () => {
    const onClose = vi.fn()
    await renderModal({ copyMessage: 'Copy unavailable', onClose })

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
    expect(document.activeElement).toBe(document.body.querySelector('.access-issued-key-box button'))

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
})
