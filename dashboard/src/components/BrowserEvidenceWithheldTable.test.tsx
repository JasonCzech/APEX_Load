// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import BrowserEvidenceWithheldTable from './BrowserEvidenceWithheldTable'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('BrowserEvidenceWithheldTable', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('lists both withheld-evidence codes with readable text', () => {
    act(() => root.render(<BrowserEvidenceWithheldTable rows={[
      { code: 'browser_har_unavailable_har_runtime_secrets', message: '', sessions: 2 },
      { code: 'browser_screenshot_unavailable_runtime_secrets', message: '', sessions: 3 },
    ]} />))
    const cells = Array.from(container.querySelectorAll('tbody tr')).map(row => Array.from(row.querySelectorAll('td')).map(cell => cell.textContent))
    expect(cells).toEqual([
      ['No HAR was recorded: this run uses secrets (a project secret or a typed override credential stored as a run secret).', 'browser_har_unavailable_har_runtime_secrets', '2'],
      ['Screenshots were not kept: this run uses secrets (a project secret or a typed override credential stored as a run secret).', 'browser_screenshot_unavailable_runtime_secrets', '3'],
    ])
  })

  it('falls back to the server text for an unknown code', () => {
    act(() => root.render(<BrowserEvidenceWithheldTable rows={[{ code: 'browser_other', message: 'Other evidence was withheld.', sessions: 1 }]} />))
    expect(container.querySelector('tbody td')?.textContent).toBe('Other evidence was withheld.')
  })

  it('renders nothing without withheld evidence', () => {
    act(() => root.render(<BrowserEvidenceWithheldTable rows={[]} />))
    expect(container.innerHTML).toBe('')
  })
})
