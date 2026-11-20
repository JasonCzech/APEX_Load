import './codemirrorJsdomPolyfill'

// React 18 uses this flag to distinguish a test harness that supports act().
// Keep it in the shared setup so every jsdom suite gets the same behavior.
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// jsdom omits HTMLDialogElement.prototype.showModal / .close; install a lightweight
// top-layer & inert-isolation fallback when native methods are absent.
if (typeof HTMLDialogElement !== 'undefined' && typeof HTMLDialogElement.prototype.showModal !== 'function') {
  interface PolyfillModalRecord {
    dialog: HTMLDialogElement
    opener: HTMLElement | null
    markedInert: HTMLElement[]
    onKeyDown: (event: KeyboardEvent) => void
  }

  const modalStack: PolyfillModalRecord[] = []
  const returnValues = new WeakMap<HTMLDialogElement, string>()
  const deferredInertCleanup = new Set<HTMLElement>()
  let deferredObserver: MutationObserver | null = null

  const isIsolatedByActiveModal = (candidate: HTMLElement): boolean => {
    for (const modal of Array.from(document.querySelectorAll<HTMLElement>(
      'dialog[open], [role="dialog"][aria-modal="true"]:not(dialog), [role="alertdialog"][aria-modal="true"]:not(dialog)',
    ))) {
      for (let branch: HTMLElement | null = modal; branch?.parentElement; branch = branch.parentElement) {
        if (branch.parentElement === candidate.parentElement && branch !== candidate) {
          return true
        }
        if (branch.parentElement === document.body) break
      }
    }
    return false
  }

  const flushDeferredInertCleanup = () => {
    for (const el of Array.from(deferredInertCleanup)) {
      if (!el.isConnected) {
        deferredInertCleanup.delete(el)
        continue
      }
      if (!isIsolatedByActiveModal(el)) {
        el.removeAttribute('inert')
        deferredInertCleanup.delete(el)
      }
    }
    if (deferredInertCleanup.size === 0) {
      deferredObserver?.disconnect()
      deferredObserver = null
    }
  }

  const scheduleDeferredInertCleanup = (el: HTMLElement) => {
    deferredInertCleanup.add(el)
    if (!deferredObserver && typeof MutationObserver !== 'undefined') {
      deferredObserver = new MutationObserver(flushDeferredInertCleanup)
      deferredObserver.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        attributeFilter: ['open', 'aria-modal'],
      })
    }
  }

  const isDialogFocusable = (element: HTMLElement) => (
    !element.hasAttribute('disabled')
    && !element.closest('[hidden], [inert]')
    && element.getAttribute('tabindex') !== '-1'
  )

  const focusableInDialog = (dialog: HTMLDialogElement): HTMLElement[] => (
    Array.from(dialog.querySelectorAll<HTMLElement>(
      'a[href], area[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    )).filter(isDialogFocusable)
  )

  if (!Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, 'returnValue')) {
    Object.defineProperty(HTMLDialogElement.prototype, 'returnValue', {
      configurable: true,
      get() {
        return returnValues.get(this) ?? ''
      },
      set(value: string) {
        returnValues.set(this, String(value))
      },
    })
  }

  const markSiblingBranchesInert = (dialog: HTMLDialogElement): HTMLElement[] => {
    const marked: HTMLElement[] = []
    for (let branch: HTMLElement | null = dialog; branch?.parentElement; branch = branch.parentElement) {
      for (const sibling of Array.from(branch.parentElement.children)) {
        if (sibling === branch || !(sibling instanceof HTMLElement)) continue
        if (!sibling.hasAttribute('inert')) {
          sibling.setAttribute('inert', '')
          marked.push(sibling)
        }
      }
      if (branch.parentElement === document.body) break
    }
    return marked
  }

  HTMLDialogElement.prototype.showModal = function showModal(this: HTMLDialogElement) {
    if (this.hasAttribute('open')) {
      throw new DOMException("Failed to execute 'showModal' on 'HTMLDialogElement': The element already has an 'open' attribute.", 'InvalidStateError')
    }
    const opener = document.activeElement instanceof HTMLElement ? document.activeElement : null
    this.setAttribute('open', '')
    const markedInert = markSiblingBranchesInert(this)
    const onKeyDown = (event: KeyboardEvent) => {
      if (modalStack[modalStack.length - 1]?.dialog !== this) return
      if (event.key === 'Escape') {
        if (event.defaultPrevented) return
        const cancelEvent = new Event('cancel', { bubbles: false, cancelable: true })
        this.dispatchEvent(cancelEvent)
        if (!cancelEvent.defaultPrevented && this.hasAttribute('open')) {
          this.close()
        }
        return
      }
      if (event.key === 'Tab') {
        const focusable = focusableInDialog(this)
        if (focusable.length === 0) {
          event.preventDefault()
          return
        }
        const active = document.activeElement
        if (!(active instanceof HTMLElement) || !this.contains(active)) {
          event.preventDefault()
          ;(event.shiftKey ? focusable[focusable.length - 1] : focusable[0]).focus()
        } else if (event.shiftKey && active === focusable[0]) {
          event.preventDefault()
          focusable[focusable.length - 1].focus()
        } else if (!event.shiftKey && active === focusable[focusable.length - 1]) {
          event.preventDefault()
          focusable[0].focus()
        }
      }
    }
    modalStack.push({ dialog: this, opener, markedInert, onKeyDown })
    document.addEventListener('keydown', onKeyDown)

    const initialFocus = this.querySelector<HTMLElement>('[autofocus]:not([disabled])') || focusableInDialog(this)[0]
    initialFocus?.focus()
  }

  HTMLDialogElement.prototype.close = function close(this: HTMLDialogElement, returnValue?: string) {
    if (!this.hasAttribute('open')) return
    if (returnValue !== undefined) {
      this.returnValue = String(returnValue)
    }
    this.removeAttribute('open')
    const index = modalStack.findIndex(entry => entry.dialog === this)
    if (index >= 0) {
      const [record] = modalStack.splice(index, 1)
      document.removeEventListener('keydown', record.onKeyDown)
      for (const el of record.markedInert) {
        if (isIsolatedByActiveModal(el)) {
          scheduleDeferredInertCleanup(el)
        } else {
          el.removeAttribute('inert')
        }
      }
      // Re-isolate any underlying modal dialog still open in the stack.
      const nextTop = modalStack[modalStack.length - 1]
      if (nextTop) {
        const refreshedInert = markSiblingBranchesInert(nextTop.dialog)
        for (const el of refreshedInert) deferredInertCleanup.delete(el)
        nextTop.markedInert = [...new Set([...nextTop.markedInert, ...refreshedInert])]
      }
      if (record.opener?.isConnected && record.opener !== document.body && !record.opener.closest('[inert]')) {
        record.opener.focus()
      }
    }
    this.dispatchEvent(new Event('close', { bubbles: false, cancelable: false }))
  }
}

// Component suites exercise their own dialog contents in their local render root.
// Real body-level layering is covered by DialogLayer.test and browser workflows.
import { vi } from 'vitest'
vi.mock('../components/ux/DialogLayer', () => ({ default: ({ children }: { children: import('react').ReactNode }) => children }))
// Existing component suites control the decision; the shared asynchronous dialog
// has its own unmocked focus, cancellation, and concurrency coverage.
vi.mock('../components/ux/confirmAction', () => {
  let pending = false
  return { confirmAction: async (message: string) => {
    if (pending) return false
    pending = true
    try { return await Promise.resolve(window.confirm(message)) } finally { pending = false }
  } }
})
