// @vitest-environment jsdom

import { Component, Suspense, lazy, useState, type ReactNode } from 'react'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import LazyLoadBoundary from './LazyLoadBoundary'

const appSources = import.meta.glob<string>([
  '/src/**/*.tsx',
  '!/src/**/*.{test,spec}.tsx',
  '!/src/test/**',
  // MarkdownRenderer degrades individual code/ER blocks to inline <pre> source inside article pages.
  '!/src/components/MarkdownRenderer.tsx',
], { query: '?raw', import: 'default', eager: true })

vi.unmock('./ux/DialogLayer')

class ThrowingChild extends Component<{ fail: boolean; children?: ReactNode }> {
  render() {
    if (this.props.fail) throw new Error('chunk unavailable')
    return this.props.children || <span>Loaded</span>
  }
}

describe('LazyLoadBoundary', () => {
  let container: HTMLDivElement
  let root: Root
  const suppressExpectedRenderError = (event: ErrorEvent) => {
    if (event.error instanceof Error && event.error.message === 'chunk unavailable') {
      event.preventDefault()
    }
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    window.addEventListener('error', suppressExpectedRenderError)
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    window.removeEventListener('error', suppressExpectedRenderError)
    container.remove()
    document.querySelectorAll('.ux-dialog-layer').forEach(node => node.remove())
    document.body.style.overflow = ''
    vi.restoreAllMocks()
  })

  it('keeps the surrounding application mounted and offers a retry action', async () => {
    const retry = vi.fn()
    await act(async () => {
      root.render(
        <div>
          <span>Application shell</span>
          <LazyLoadBoundary title="Authoring tools could not be loaded." onRetry={retry}>
            <ThrowingChild fail />
          </LazyLoadBoundary>
        </div>,
      )
    })

    expect(container.textContent).toContain('Application shell')
    expect(container.textContent).toContain('Authoring tools could not be loaded.')
    const button = container.querySelector<HTMLButtonElement>('button')
    await act(async () => button?.click())
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('renders its fallback as a table row when it sits directly in a table body', async () => {
    await act(async () => {
      root.render(
        <table>
          <tbody>
            <LazyLoadBoundary title="Rows could not be loaded." tableRowColSpan={2}>
              <ThrowingChild fail />
            </LazyLoadBoundary>
          </tbody>
        </table>,
      )
    })

    const row = container.querySelector('tbody > tr')
    const cell = row?.querySelector('td')
    expect(row).toBeTruthy()
    expect(cell?.getAttribute('colspan')).toBe('2')
    expect(cell?.querySelector('[role="alert"]')).toBeTruthy()
    expect(cell?.textContent).toContain('Rows could not be loaded.')
    expect(container.querySelector('tbody > div')).toBeNull()
  })

  it('keeps unsaved sibling form state mounted and allows dismissing when a React.lazy child rejects', async () => {
    const FailingDialog = lazy(() => Promise.reject(new Error('chunk unavailable')))
    function EditorHarness() {
      const [draft, setDraft] = useState('unsaved edit')
      const [open, setOpen] = useState(true)
      return (
        <div>
          <input aria-label="Unsaved script draft" value={draft} onChange={event => setDraft(event.target.value)} />
          {open && (
            <LazyLoadBoundary title="The shared assets dialog could not be loaded." onDismiss={() => setOpen(false)}>
              <Suspense fallback={null}>
                <FailingDialog />
              </Suspense>
            </LazyLoadBoundary>
          )}
        </div>
      )
    }

    await act(async () => {
      root.render(<EditorHarness />)
      await Promise.resolve()
      await Promise.resolve()
    })

    const input = container.querySelector<HTMLInputElement>('input[aria-label="Unsaved script draft"]')!
    expect(input.value).toBe('unsaved edit')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('The shared assets dialog could not be loaded.')
    const dismissButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Dismiss')!
    expect(dismissButton).toBeTruthy()
    await act(async () => { dismissButton.click() })
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Unsaved script draft"]')!.value).toBe('unsaved edit')
  })

  it('portals a modal alertdialog fallback with focus management, Escape, and Dismiss when dialog is set', async () => {
    const FailingDialog = lazy(() => Promise.reject(new Error('chunk unavailable')))
    function ModalHarness() {
      const [draft, setDraft] = useState('unsaved edit')
      const [open, setOpen] = useState(true)
      return (
        <div>
          <input aria-label="Unsaved script draft" value={draft} onChange={event => setDraft(event.target.value)} />
          <button type="button" onClick={() => setOpen(true)}>Reopen dialog</button>
          {open && (
            <LazyLoadBoundary dialog title="The link data pool dialog could not be loaded." onDismiss={() => setOpen(false)}>
              <Suspense fallback={null}>
                <FailingDialog />
              </Suspense>
            </LazyLoadBoundary>
          )}
        </div>
      )
    }

    await act(async () => {
      root.render(<ModalHarness />)
      await Promise.resolve()
      await Promise.resolve()
    })
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const dialog = document.body.querySelector<HTMLElement>('.ux-dialog-layer .modal-overlay [role="alertdialog"][aria-modal="true"]')!
    expect(dialog).toBeTruthy()
    expect(dialog.classList.contains('lazy-load-error')).toBe(true)
    expect(dialog.classList.contains('editor-dialog')).toBe(false)
    expect(container.hasAttribute('inert')).toBe(true)
    const labelledBy = dialog.getAttribute('aria-labelledby')
    const describedBy = dialog.getAttribute('aria-describedby')
    expect(labelledBy && document.getElementById(labelledBy)?.textContent).toBe('The link data pool dialog could not be loaded.')
    expect(describedBy && document.getElementById(describedBy)?.textContent).toBe('The application may have been updated while this page was open.')
    expect(dialog.contains(document.activeElement)).toBe(true)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    })

    expect(document.body.querySelector('[role="alertdialog"]')).toBeNull()
    expect(container.hasAttribute('inert')).toBe(false)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Unsaved script draft"]')!.value).toBe('unsaved edit')

    const reopenButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Reopen dialog')!
    await act(async () => {
      reopenButton.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const reopenedDialog = document.body.querySelector<HTMLElement>('[role="alertdialog"][aria-modal="true"]')!
    expect(reopenedDialog).toBeTruthy()
    const dismissButton = Array.from(reopenedDialog.querySelectorAll('button')).find(button => button.textContent === 'Dismiss')!
    await act(async () => { dismissButton.click() })
    expect(document.body.querySelector('[role="alertdialog"]')).toBeNull()
    expect(container.hasAttribute('inert')).toBe(false)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Unsaved script draft"]')!.value).toBe('unsaved edit')
  })

  it('guards every Suspense mount across application TSX sources with LazyLoadBoundary', () => {
    const findTagEnd = (source: string, openTagStart: number): number => {
      let braceDepth = 0
      let quote: string | null = null
      for (let i = openTagStart; i < source.length; i += 1) {
        const ch = source[i]
        if (quote) {
          if (ch === '\\') { i += 1; continue }
          if (ch === quote) quote = null
          continue
        }
        if (ch === '"' || ch === "'" || ch === '`') { quote = ch; continue }
        if (ch === '{') braceDepth += 1
        else if (ch === '}') braceDepth -= 1
        else if (ch === '>' && braceDepth === 0) return i
      }
      return -1
    }
    const precedingLazyBoundaryTag = (source: string, index: number): string | null => {
      const start = Math.max(0, index - 1000)
      const slice = source.slice(start, index).trimEnd()
      if (!slice.endsWith('>')) return null
      const openIdx = slice.lastIndexOf('<LazyLoadBoundary')
      if (openIdx < 0) return null
      const endIdx = findTagEnd(slice, openIdx + '<LazyLoadBoundary'.length)
      return endIdx === slice.length - 1 ? slice.slice(openIdx) : null
    }
    let totalSuspenseCount = 0
    for (const [file, source] of Object.entries(appSources).sort(([a], [b]) => a.localeCompare(b))) {
      const matches = Array.from(source.matchAll(/<Suspense\b/g))
      totalSuspenseCount += matches.length
      for (const match of matches) {
        const offset = match.index ?? 0
        const tag = precedingLazyBoundaryTag(source, offset)
        expect(tag, `${file}: expected LazyLoadBoundary directly wrapping <Suspense> at offset ${offset}`).not.toBeNull()
        if (tag && /\bonDismiss\s*=/.test(tag)) {
          expect(tag, `${file}: expected dialog prop alongside onDismiss`).toMatch(/\bdialog\b/)
        }
        const suspenseTagEnd = findTagEnd(source, offset + '<Suspense'.length)
        expect(suspenseTagEnd, `${file}: expected closing > on <Suspense>`).toBeGreaterThan(offset)
        const childMatch = source.slice(suspenseTagEnd + 1).match(/^(?:\s|\{\/\*[\s\S]*?\*\/\})*<([A-Z][A-Za-z0-9_]*)\b/)
        const childName = childMatch?.[1] || ''
        if (
          /^(?:[A-Z][A-Za-z0-9_]*(?:Dialog|Dialogs|Modal|Drawer)|ReportComposer|TestExecutionScenarioEditor)$/.test(childName)
          && childName !== 'ParameterDataDialog'
        ) {
          expect(tag, `${file}: modal ${childName} requires dialog prop`).toMatch(/\bdialog\b/)
          expect(tag, `${file}: modal ${childName} requires onDismiss prop`).toMatch(/\bonDismiss\s*=/)
        }
      }
    }
    expect(totalSuspenseCount).toBeGreaterThan(50)
  })
})
