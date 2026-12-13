// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ReportAnnotations } from '../../../types'
import { getReportDraft, type StoredReportDraft } from '../../../hooks/api/useReportDefinitionsApi'
import { addDraftBlock, clearReportDraftsForTest, enableReportDraftPersistence, MAX_DRAFT_BLOCKS, readReportDraft, resetReportDraft, saveDraftBlock } from './draftStore'
import ReportBlockFrame from './ReportBlockFrame'

const appendReportFindingMock = vi.fn()

vi.mock('../../../hooks/api/useReportDefinitionsApi', async importOriginal => ({
  ...await importOriginal<typeof import('../../../hooks/api/useReportDefinitionsApi')>(),
  getReportDraft: vi.fn(async (): Promise<StoredReportDraft> => ({ definition: null, revision: 0 })),
  saveReportDraft: vi.fn(async (_id: string, definition: StoredReportDraft['definition']) => ({ definition, revision: 1 })),
}))

vi.mock('../../rca/rcaActions', () => ({
  appendReportFinding: (...args: unknown[]) => appendReportFindingMock(...args),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function setInputValue(element: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(element, value)
  element.dispatchEvent(new Event('input', { bubbles: true }))
  element.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('ReportBlockFrame and AddToReportDialog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    appendReportFindingMock.mockReset()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    clearReportDraftsForTest()
  })

  const addButton = () => container.querySelector<HTMLButtonElement>('button[aria-label="Add Synchronized timeline to report"]')
  const dialog = () => document.body.querySelector<HTMLDialogElement>('dialog[data-testid="add-to-report-dialog"]')

  it('freezes the card view at click time, configures draft details & annotations, and submits primary action on Enter', async () => {
    let view: { graphs: string[]; from: number; to: number } = { graphs: ['vusers'], from: 0, to: 1000 }
    const onOpenBuilder = vi.fn()

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        testName="Checkout soak"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
        filterContext={{ populationLabel: 'Transactions', selectedItems: ['SubmitOrder'] }}
        onOpenBuilder={onOpenBuilder}
        getView={() => view}
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    view = { graphs: ['p95', 'throughput'], from: 2000, to: 12000 }
    await act(async () => addButton()!.click())

    // Mutating the live page view while the dialog is open must not alter the frozen view.
    view = { graphs: ['errors'], from: 50000, to: 60000 }

    const modal = dialog()!
    expect(modal).not.toBeNull()
    expect(modal.open).toBe(true)
    expect(modal.textContent).toContain('Destination: This run’s working report draft · Checkout soak')
    expect(modal.textContent).toContain('0:00:02–0:00:12 elapsed')
    expect(modal.textContent).toContain('P95 response time, Throughput')
    expect(modal.textContent).toContain('SubmitOrder')

    // Only the primary button is type="submit", so Enter key submission does not trigger "Add & open builder".
    const submitButtons = modal.querySelectorAll('button[type="submit"]')
    expect(submitButtons).toHaveLength(1)
    expect(submitButtons[0].getAttribute('data-submit-intent')).toBe('save')

    await act(async () => {
      setInputValue(modal.querySelector<HTMLInputElement>('input[name="draftName"]')!, 'Q4 checkout sign-off')
      modal.querySelector<HTMLInputElement>('input[name="baseProfile"][value="executive"]')!.click()
      setInputValue(modal.querySelector<HTMLInputElement>('input[name="blockTitle"]')!, 'Ramp-up P95 window')
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'P95 held under 320 ms throughout ramp-up.')
    })

    const form = modal.querySelector('form')!
    await act(async () => form.requestSubmit())

    expect(onOpenBuilder).not.toHaveBeenCalled()
    expect(dialog()).toBeNull()
    expect(readReportDraft('run-1')).toEqual({
      name: 'Q4 checkout sign-off',
      base_profile: 'executive',
      blocks: [
        {
          id: 'b1',
          block: 'card.timeline',
          title: 'Ramp-up P95 window',
          note: 'P95 held under 320 ms throughout ramp-up.',
          view: { graphs: ['p95', 'throughput'], from: 2000, to: 12000 },
        },
      ],
    })
    expect(container.querySelector('[data-testid="report-block-in-draft"]')?.textContent).toBe('In draft')
    expect(container.querySelector('[role="status"]')?.textContent).toBe(
      'Added to “Q4 checkout sign-off” (Executive report draft) — 1 block in report',
    )

    const openBuilderBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Open report builder')!
    await act(async () => openBuilderBtn.click())
    expect(onOpenBuilder).toHaveBeenCalledTimes(1)
  })

  it('syncs untouched draft name and base profile if the stored draft loads while the dialog is open', async () => {
    await act(async () => root.render(
      <ReportBlockFrame testId="run-1" block="card.timeline" label="Synchronized timeline" base="engineer" canSave>
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    expect(modal.querySelector<HTMLInputElement>('input[name="draftName"]')!.value).toBe('')
    expect(modal.querySelector<HTMLInputElement>('input[name="baseProfile"][value="engineer"]')!.checked).toBe(true)

    // Simulate server draft arriving while the dialog is open with untouched fields.
    await act(async () => {
      resetReportDraft('run-1', {
        name: 'Server-loaded report',
        base_profile: 'executive',
        blocks: [{ id: 'b1', block: 'section.verdict' }],
      })
    })

    expect(modal.querySelector<HTMLInputElement>('input[name="draftName"]')!.value).toBe('Server-loaded report')
    expect(modal.querySelector<HTMLInputElement>('input[name="baseProfile"][value="executive"]')!.checked).toBe(true)

    await act(async () => modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click())
    expect(readReportDraft('run-1')).toMatchObject({
      name: 'Server-loaded report',
      base_profile: 'executive',
    })
    expect(readReportDraft('run-1')?.blocks).toHaveLength(2)
  })

  it('preserves server base_profile and name when submitted through the dialog before initial draft load finishes', async () => {
    let resolveLoad!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveLoad = resolve }),
    )
    enableReportDraftPersistence('run-preload', true)

    await act(async () => root.render(
      <ReportBlockFrame testId="run-preload" block="card.timeline" label="Synchronized timeline" base="engineer" canSave>
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    // Submit while draft.loaded === false without touching Report draft name or Audience base.
    await act(async () => addButton()!.click())
    const modal = dialog()!
    await act(async () => {
      setInputValue(modal.querySelector<HTMLInputElement>('input[name="blockTitle"]')!, 'Pre-load block')
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(dialog()).toBeNull()

    // Server draft resolves on 'executive' with an existing name and block.
    await act(async () => {
      resolveLoad({
        definition: {
          name: 'Shared executive draft',
          base_profile: 'executive',
          blocks: [{ id: 'b1', block: 'section.verdict' }],
        },
        revision: 2,
      })
      await Promise.resolve()
    })

    expect(readReportDraft('run-preload')).toEqual({
      name: 'Shared executive draft',
      base_profile: 'executive',
      blocks: [
        { id: 'b1', block: 'section.verdict' },
        { id: 'b2', block: 'card.timeline', title: 'Pre-load block' },
      ],
    })
  })

  it('supports prepend, replace with existing title/note copy, and Add & open builder', async () => {
    saveDraftBlock('run-1', {
      block: 'card.kpi_scorecard',
      title: 'Scorecard',
    })
    saveDraftBlock('run-1', {
      block: 'card.timeline',
      title: 'Earlier timeline title',
      note: 'Earlier timeline note',
      view: { from: 0, to: 1000 },
    })
    const onOpenBuilder = vi.fn()

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
        onOpenBuilder={onOpenBuilder}
        getView={() => ({ from: 5000, to: 9000 })}
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    expect(container.querySelector('[data-testid="report-block-in-draft"]')?.textContent).toBe('In draft')
    await act(async () => addButton()!.click())
    let modal = dialog()!

    // Choose Replace and load the existing block's title and note.
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="placement"][value="replace"]')!.click()
    })
    const copyBtn = Array.from(modal.querySelectorAll('button')).find(btn => btn.textContent?.includes('Load existing title'))!
    await act(async () => copyBtn.click())
    expect(modal.querySelector<HTMLInputElement>('input[name="blockTitle"]')!.value).toBe('Earlier timeline title')
    expect(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!.value).toBe('Earlier timeline note')

    const openBuilderSubmit = modal.querySelector<HTMLButtonElement>('button[data-submit-intent="open-builder"]')!
    await act(async () => openBuilderSubmit.click())

    expect(onOpenBuilder).toHaveBeenCalledTimes(1)
    expect(readReportDraft('run-1')?.blocks).toEqual([
      { id: 'b1', block: 'card.kpi_scorecard', title: 'Scorecard' },
      {
        id: 'b2',
        block: 'card.timeline',
        title: 'Earlier timeline title',
        note: 'Earlier timeline note',
        view: { from: 5000, to: 9000 },
      },
    ])

    // Re-open and insert at top (block 1).
    await act(async () => addButton()!.click())
    modal = dialog()!
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="placement"][value="prepend"]')!.click()
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(readReportDraft('run-1')?.blocks.map(item => item.id)).toEqual(['b3', 'b1', 'b2'])
    expect(container.querySelector('[data-testid="report-block-in-draft"]')?.textContent).toBe('In draft (2)')
  })

  it('validates first blur and multi-byte UTF-8 caps, and never duplicates curated findings on retry', async () => {
    const onAnnotationsSaved = vi.fn()
    const savedAnnotations: ReportAnnotations = {
      test_id: 'run-1',
      profile: 'engineer',
      title: 'Engineer report',
      prepared_by: 'Analyst',
      executive_narrative: '',
      section_comments: {},
      findings: [{ id: 'F-01', title: 'DB pool saturation', severity: 'major', observed: 'Latency spiked at 40 VUsers.' }],
      updated_at: '2026-12-11T18:00:00Z',
      updated_by: 'analyst',
    }
    appendReportFindingMock
      .mockRejectedValueOnce(new Error('Archive temporarily busy'))
      .mockImplementationOnce(async () => {
        // Simulate a concurrent block removal during the finding PUT so saveBlock fails once after finding succeeds.
        resetReportDraft('run-1', { blocks: [] })
        return savedAnnotations
      })

    saveDraftBlock('run-1', { block: 'card.timeline', title: 'Old block' })

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
        population="script"
        onAnnotationsSaved={onAnnotationsSaved}
        getView={() => ({ from: 0, to: 4000 })}
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!

    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="placement"][value="replace"]')!.click()
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
    })

    // First blur on empty Analyst note shows validation immediately.
    const noteField = modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!
    await act(async () => {
      noteField.focus()
      noteField.dispatchEvent(new FocusEvent('blur', { bubbles: true }))
      noteField.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(noteField.getAttribute('aria-invalid')).toBe('true')

    // Multi-byte UTF-8 title exceeding 512 UTF-8 bytes (300 x 2-byte 'é' = 600 bytes <= 512 UTF-16 chars) is rejected.
    const titleField = modal.querySelector<HTMLInputElement>('input[name="blockTitle"]')!
    const submit = modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!
    await act(async () => {
      setInputValue(titleField, 'é'.repeat(300))
      setInputValue(noteField, 'Latency spiked at 40 VUsers.')
      submit.click()
    })
    expect(titleField.getAttribute('aria-invalid')).toBe('true')
    expect(appendReportFindingMock).not.toHaveBeenCalled()

    await act(async () => {
      setInputValue(titleField, 'DB pool saturation')
      modal.querySelector<HTMLInputElement>('input[name="findingSeverity"][value="major"]')!.click()
    })
    expect(titleField.getAttribute('aria-invalid')).toBeNull()

    // Attempt 1 fails in appendReportFinding: error shown, block untouched.
    await act(async () => submit.click())
    expect(dialog()).not.toBeNull()
    expect(modal.textContent).toContain('Archive temporarily busy')
    expect(readReportDraft('run-1')?.blocks[0].title).toBe('Old block')

    // Attempt 2: appendReportFinding succeeds, but concurrent draft change removed replace target -> saveBlock fails.
    await act(async () => submit.click())
    expect(dialog()).not.toBeNull()
    expect(appendReportFindingMock).toHaveBeenCalledTimes(2)
    expect(modal.textContent).toContain('Curated finding saved to Engineer commentary')

    // Attempt 3: placement automatically shifted to append since matchingBlocks became empty; submitting saves block WITHOUT calling appendReportFinding again!
    await act(async () => submit.click())
    expect(dialog()).toBeNull()
    expect(appendReportFindingMock).toHaveBeenCalledTimes(2)
    expect(onAnnotationsSaved).toHaveBeenCalledTimes(1)
    expect(onAnnotationsSaved).toHaveBeenCalledWith(savedAnnotations, 'engineer')
    expect(readReportDraft('run-1')?.blocks).toHaveLength(1)
    expect(container.querySelector('[role="status"]')?.textContent).toContain('recorded in Engineer findings')
  })

  it('defaults fail-closed to viewer mode and guards dirty close on both Cancel and Escape', async () => {
    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    // Omitting canSave defaults fail-closed to viewer mode.
    expect(modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.disabled).toBe(true)

    await act(async () => {
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'Unsaved observation')
    })

    // First Escape (cancel event) opens discard bar and prevents close; editing resets confirmingDiscard.
    await act(async () => {
      const firstEsc = new Event('cancel', { cancelable: true })
      modal.dispatchEvent(firstEsc)
      expect(firstEsc.defaultPrevented).toBe(true)
    })
    expect(dialog()).not.toBeNull()
    expect(modal.textContent).toContain('Discard your unsaved annotations and close?')

    // Typing clears confirmingDiscard so the next Escape prompts again instead of immediately discarding.
    await act(async () => {
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'Updated observation')
    })
    expect(modal.textContent).not.toContain('Discard your unsaved annotations and close?')

    await act(async () => {
      const escAfterEdit = new Event('cancel', { cancelable: true })
      modal.dispatchEvent(escAfterEdit)
      expect(escAfterEdit.defaultPrevented).toBe(true)
    })

    const keepBtn = Array.from(modal.querySelectorAll('button')).find(btn => btn.textContent === 'Keep editing')!
    await act(async () => keepBtn.click())
    expect(modal.textContent).not.toContain('Discard your unsaved annotations and close?')

    // First Escape shows confirmation; second Escape does NOT preventDefault, allowing native close.
    await act(async () => {
      const esc1 = new Event('cancel', { cancelable: true })
      modal.dispatchEvent(esc1)
      expect(esc1.defaultPrevented).toBe(true)
    })
    await act(async () => {
      const esc2 = new Event('cancel', { cancelable: true })
      modal.dispatchEvent(esc2)
      expect(esc2.defaultPrevented).toBe(false)
      modal.close()
    })
    expect(dialog()).toBeNull()
    expect(readReportDraft('run-1')).toBeUndefined()
  })

  it('disables the control at the 40-block cap when no block of the card can be replaced, but permits replace otherwise', async () => {
    for (let index = 0; index < MAX_DRAFT_BLOCKS; index += 1) addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await act(async () => root.render(
      <ReportBlockFrame testId="run-1" block="card.timeline" label="Synchronized timeline" base="engineer"><p>timeline</p></ReportBlockFrame>,
    ))
    expect(addButton()?.disabled).toBe(true)
    const reason = document.getElementById(addButton()!.getAttribute('aria-describedby')!)
    expect(reason?.textContent).toContain('40 blocks')

    // If the 40-block draft already includes card.timeline, the button stays enabled for replacement.
    for (let index = 0; index < MAX_DRAFT_BLOCKS; index += 1) {
      addDraftBlock('run-2', index === 0 ? 'card.timeline' : 'card.kpi_scorecard', undefined)
    }
    await act(async () => root.render(
      <ReportBlockFrame testId="run-2" block="card.timeline" label="Synchronized timeline" base="engineer"><p>timeline</p></ReportBlockFrame>,
    ))
    expect(addButton()?.disabled).toBe(false)
    await act(async () => addButton()!.click())
    expect(dialog()!.querySelector<HTMLInputElement>('input[name="placement"][value="replace"]')!.checked).toBe(true)
    expect(dialog()!.querySelector<HTMLInputElement>('input[name="placement"][value="append"]')!.disabled).toBe(true)
  })

  it('offers no control for a card with no data or a draft on the Audit base', async () => {
    await act(async () => root.render(
      <ReportBlockFrame testId="run-1" block="card.timeline" label="Synchronized timeline" base="engineer" unavailable><p>timeline</p></ReportBlockFrame>,
    ))
    expect(addButton()).toBeNull()
    resetReportDraft('run-2', { base_profile: 'audit' })
    await act(async () => root.render(
      <ReportBlockFrame testId="run-2" block="card.timeline" label="Synchronized timeline" base="engineer"><p>timeline</p></ReportBlockFrame>,
    ))
    expect(addButton()).toBeNull()
    expect(container.textContent).toContain('timeline')
  })

  it('keeps the finding baseProfile across server rebase when promoteFinding is submitted before initial draft load', async () => {
    let resolveLoad!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveLoad = resolve }),
    )
    appendReportFindingMock.mockResolvedValueOnce({
      test_id: 'run-preload-finding',
      profile: 'engineer',
      title: 'Engineer report',
      prepared_by: 'Analyst',
      executive_narrative: '',
      section_comments: {},
      findings: [{ id: 'F-01', title: 'Synchronized timeline', severity: 'minor', observed: 'Pre-load finding note.' }],
      updated_at: '2026-12-11T18:00:00Z',
      updated_by: 'analyst',
    } satisfies ReportAnnotations)

    enableReportDraftPersistence('run-preload-finding', true)

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-preload-finding"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    // Submit with promoteFinding checked while draft.loaded === false and without clicking baseProfile radios.
    await act(async () => addButton()!.click())
    const modal = dialog()!
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'Pre-load finding note.')
    })
    await act(async () => {
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(dialog()).toBeNull()
    expect(appendReportFindingMock).toHaveBeenCalledWith(
      'run-preload-finding',
      'engineer',
      expect.objectContaining({ observed: 'Pre-load finding note.' }),
      undefined,
      { checkExisting: false },
    )

    // Server draft resolves with a different base_profile ('executive'): rebase must keep 'engineer'
    // so the draft stays aligned with the commentary profile where the finding was saved.
    await act(async () => {
      resolveLoad({
        definition: {
          name: 'Server executive draft',
          base_profile: 'executive',
          blocks: [{ id: 'b1', block: 'section.verdict' }],
        },
        revision: 2,
      })
      await Promise.resolve()
    })

    expect(readReportDraft('run-preload-finding')).toEqual({
      name: 'Server executive draft',
      base_profile: 'engineer',
      blocks: [
        { id: 'b1', block: 'section.verdict' },
        { id: 'b2', block: 'card.timeline', note: 'Pre-load finding note.' },
      ],
    })
  })

  it('preserves > 4,096 UTF-8 byte noteError when unchecking promoteFinding while clearing empty-note error', async () => {
    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    const promoteCheckbox = modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!
    const noteField = modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!

    // 1. Empty note required error clears when promoteFinding is unchecked.
    await act(async () => promoteCheckbox.click())
    await act(async () => {
      noteField.focus()
      noteField.dispatchEvent(new FocusEvent('blur', { bubbles: true }))
      noteField.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(noteField.getAttribute('aria-invalid')).toBe('true')
    expect(modal.textContent).toContain('Enter an analyst note to record as the curated finding observation.')

    await act(async () => promoteCheckbox.click())
    expect(noteField.getAttribute('aria-invalid')).toBeNull()

    // 2. Oversized UTF-8 note error (1,100 x 4-byte emoji = 4,400 UTF-8 bytes > 4,096) remains when promoteFinding is unchecked.
    await act(async () => {
      promoteCheckbox.click()
      setInputValue(noteField, '🔥'.repeat(1100))
      noteField.focus()
      noteField.dispatchEvent(new FocusEvent('blur', { bubbles: true }))
      noteField.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(noteField.getAttribute('aria-invalid')).toBe('true')
    expect(modal.textContent).toContain('Analyst note must be at most 4,096 UTF-8 bytes.')

    await act(async () => promoteCheckbox.click())
    expect(promoteCheckbox.checked).toBe(false)
    expect(noteField.getAttribute('aria-invalid')).toBe('true')
    expect(modal.textContent).toContain('Analyst note must be at most 4,096 UTF-8 bytes.')
  })

  it('switches placementChoice from disabled append to replace when a 40-block draft with a matching block loads while open', async () => {
    saveDraftBlock('run-1', { block: 'card.kpi_scorecard', title: 'Initial block' })

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    expect(modal.querySelector<HTMLInputElement>('input[name="placement"][value="append"]')!.checked).toBe(true)

    // Server draft arrives with 40 blocks including a matching card.timeline block.
    const fortyBlocks = Array.from({ length: MAX_DRAFT_BLOCKS }, (_, index) => ({
      id: `b${index + 1}`,
      block: index === 5 ? 'card.timeline' : 'card.kpi_scorecard',
      title: index === 5 ? 'Existing timeline' : undefined,
    }))
    await act(async () => {
      resetReportDraft('run-1', {
        name: 'Full report',
        base_profile: 'engineer',
        blocks: fortyBlocks,
      })
    })

    expect(modal.querySelector<HTMLInputElement>('input[name="placement"][value="append"]')!.disabled).toBe(true)
    expect(modal.querySelector<HTMLInputElement>('input[name="placement"][value="replace"]')!.checked).toBe(true)

    // Submitting succeeds immediately by replacing b6.
    await act(async () => {
      setInputValue(modal.querySelector<HTMLInputElement>('input[name="blockTitle"]')!, 'Replaced timeline')
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(dialog()).toBeNull()
    expect(readReportDraft('run-1')?.blocks).toHaveLength(MAX_DRAFT_BLOCKS)
    expect(readReportDraft('run-1')?.blocks[5]).toMatchObject({
      id: 'b6',
      block: 'card.timeline',
      title: 'Replaced timeline',
    })
  })

  it('closes an open AddToReportDialog and clears statusNotice when testId changes', async () => {
    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-1"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    // Save once on run-1 so statusNotice is populated, then open the dialog again.
    await act(async () => addButton()!.click())
    await act(async () => {
      dialog()!.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Added to Engineer report draft')

    await act(async () => addButton()!.click())
    expect(dialog()).not.toBeNull()

    // Navigate to run-2 on the same mounted ReportBlockFrame instance.
    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-2"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    expect(dialog()).toBeNull()
    expect(container.querySelector('[role="status"]')?.textContent).toBe('')
  })

  it('prevents rapid synchronous double-submit before React re-renders for both sync and async finding saves', async () => {
    // 1. Synchronous save path (promoteFinding unchecked): two synchronous requestSubmit() calls save only 1 block.
    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-double-sync"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    let form = dialog()!.querySelector('form')!
    await act(async () => {
      form.requestSubmit()
      form.requestSubmit()
    })
    expect(dialog()).toBeNull()
    expect(readReportDraft('run-double-sync')?.blocks).toHaveLength(1)

    // 2. Async finding save path: two synchronous requestSubmit() calls invoke appendReportFinding once and save 1 block.
    let resolveFinding!: (annotations: ReportAnnotations) => void
    appendReportFindingMock.mockImplementationOnce(
      () => new Promise<ReportAnnotations>(resolve => { resolveFinding = resolve }),
    )

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-double-async"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'Single finding observation.')
    })

    form = modal.querySelector('form')!
    await act(async () => {
      form.requestSubmit()
      form.requestSubmit()
    })
    expect(appendReportFindingMock).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveFinding({
        test_id: 'run-double-async',
        profile: 'engineer',
        title: 'Engineer report',
        prepared_by: 'Analyst',
        executive_narrative: '',
        section_comments: {},
        findings: [{ id: 'F-01', title: 'Synchronized timeline', severity: 'minor', observed: 'Single finding observation.' }],
        updated_at: '2026-12-11T18:00:00Z',
        updated_by: 'analyst',
      })
      await Promise.resolve()
    })

    expect(dialog()).toBeNull()
    expect(appendReportFindingMock).toHaveBeenCalledTimes(1)
    expect(readReportDraft('run-double-async')?.blocks).toHaveLength(1)
  })

  it('checks for an already-saved finding on retry after a save with no answer, and a throwing onAnnotationsSaved does not report the finding unsaved', async () => {
    const saved: ReportAnnotations = {
      test_id: 'run-ambiguous',
      profile: 'engineer',
      title: '',
      prepared_by: '',
      executive_narrative: '',
      section_comments: {},
      findings: [{ id: 'F-01', title: 'Synchronized timeline', severity: 'minor', observed: 'Ambiguous note.' }],
      updated_at: '2026-12-11T18:00:00Z',
      updated_by: 'analyst',
    }
    appendReportFindingMock
      .mockRejectedValueOnce(Object.assign(new Error('timed out'), { status: 504 }))
      .mockResolvedValueOnce(saved)
    const onAnnotationsSaved = vi.fn(() => { throw new Error('page callback broke') })

    await act(async () => root.render(
      <ReportBlockFrame testId="run-ambiguous" block="card.timeline" label="Synchronized timeline" base="engineer" canSave onAnnotationsSaved={onAnnotationsSaved}>
        <p>timeline</p>
      </ReportBlockFrame>,
    ))
    await act(async () => addButton()!.click())
    const modal = dialog()!
    expect(modal.querySelector('[data-testid="add-to-report-finding-replaces-hint"]')).toBeNull()
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'Ambiguous note.')
    })
    expect(modal.querySelector('[data-testid="add-to-report-finding-replaces-hint"]')).not.toBeNull()

    await act(async () => { modal.querySelector<HTMLFormElement>('form')!.requestSubmit() })
    expect(modal.textContent).toContain('timed out')
    expect(appendReportFindingMock.mock.calls[0][4]).toEqual({ checkExisting: false })

    await act(async () => { modal.querySelector<HTMLFormElement>('form')!.requestSubmit() })
    expect(appendReportFindingMock.mock.calls[1][4]).toEqual({ checkExisting: true })
    // The callback threw after the finding was saved: the block still saves and the dialog closes.
    expect(dialog()).toBeNull()
    expect(readReportDraft('run-ambiguous')?.blocks).toHaveLength(1)
  })

  it('ignores in-flight appendReportFinding completion after navigating to a new testId', async () => {
    let resolveFinding!: (annotations: ReportAnnotations) => void
    appendReportFindingMock.mockImplementationOnce(
      () => new Promise<ReportAnnotations>(resolve => { resolveFinding = resolve }),
    )
    const onOpenBuilder = vi.fn()
    const onAnnotationsSaved = vi.fn()

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-old"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
        onOpenBuilder={onOpenBuilder}
        onAnnotationsSaved={onAnnotationsSaved}
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'In-flight observation.')
    })
    await act(async () => {
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="open-builder"]')!.click()
    })
    expect(appendReportFindingMock).toHaveBeenCalledTimes(1)

    // Navigate to run-new while appendReportFinding is still pending.
    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-new"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
        onOpenBuilder={onOpenBuilder}
        onAnnotationsSaved={onAnnotationsSaved}
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))
    expect(dialog()).toBeNull()

    // Resolve the stale in-flight finding request from run-old.
    await act(async () => {
      resolveFinding({
        test_id: 'run-old',
        profile: 'engineer',
        title: 'Engineer report',
        prepared_by: 'Analyst',
        executive_narrative: '',
        section_comments: {},
        findings: [{ id: 'F-01', title: 'Synchronized timeline', severity: 'minor', observed: 'In-flight observation.' }],
        updated_at: '2026-12-11T18:00:00Z',
        updated_by: 'analyst',
      })
      await Promise.resolve()
    })

    expect(readReportDraft('run-old')).toBeUndefined()
    expect(readReportDraft('run-new')).toBeUndefined()
    expect(onAnnotationsSaved).not.toHaveBeenCalled()
    expect(onOpenBuilder).not.toHaveBeenCalled()
    expect(container.querySelector('[role="status"]')?.textContent).toBe('')
  })

  it('does not overwrite baseProfile or misattribute committed finding status when an executive 40-block draft loads during finding save', async () => {
    let resolveLoad!: (stored: StoredReportDraft) => void
    vi.mocked(getReportDraft).mockImplementationOnce(
      () => new Promise<StoredReportDraft>(resolve => { resolveLoad = resolve }),
    )
    let resolveFinding!: (annotations: ReportAnnotations) => void
    appendReportFindingMock.mockImplementationOnce(
      () => new Promise<ReportAnnotations>(resolve => { resolveFinding = resolve }),
    )
    const onAnnotationsSaved = vi.fn()
    enableReportDraftPersistence('run-inflight-load', true)

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-inflight-load"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
        onAnnotationsSaved={onAnnotationsSaved}
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!
    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
      setInputValue(modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!, 'Engineer finding note.')
    })
    await act(async () => {
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(appendReportFindingMock).toHaveBeenCalledTimes(1)
    expect(appendReportFindingMock).toHaveBeenCalledWith(
      'run-inflight-load',
      'engineer',
      expect.objectContaining({ observed: 'Engineer finding note.' }),
      undefined,
      { checkExisting: false },
    )

    // While appendReportFinding('engineer') is in flight, the server draft loads on 'executive' with 40 blocks.
    const fortyBlocks = Array.from({ length: MAX_DRAFT_BLOCKS }, (_, index) => ({
      id: `b${index + 1}`,
      block: index === 0 ? 'card.timeline' : 'card.kpi_scorecard',
      title: index === 0 ? 'Existing timeline' : undefined,
    }))
    await act(async () => {
      resolveLoad({
        definition: {
          name: 'Executive 40-block draft',
          base_profile: 'executive',
          blocks: fortyBlocks,
        },
        revision: 3,
      })
      await Promise.resolve()
    })

    // baseProfile must remain 'engineer' while submitting.
    expect(modal.querySelector<HTMLInputElement>('input[name="baseProfile"][value="engineer"]')!.checked).toBe(true)

    // Now appendReportFinding resolves; initial append placement fails at 40-block cap, leaving dialog open with findingCommitted = true.
    await act(async () => {
      resolveFinding({
        test_id: 'run-inflight-load',
        profile: 'engineer',
        title: 'Engineer report',
        prepared_by: 'Analyst',
        executive_narrative: '',
        section_comments: {},
        findings: [{ id: 'F-01', title: 'Synchronized timeline', severity: 'minor', observed: 'Engineer finding note.' }],
        updated_at: '2026-12-11T18:00:00Z',
        updated_by: 'analyst',
      })
      await Promise.resolve()
    })

    expect(dialog()).not.toBeNull()
    expect(onAnnotationsSaved).toHaveBeenCalledWith(expect.anything(), 'engineer')
    expect(modal.querySelector<HTMLInputElement>('input[name="baseProfile"][value="engineer"]')!.checked).toBe(true)
    expect(modal.querySelector<HTMLInputElement>('input[name="baseProfile"][value="executive"]')!.checked).toBe(false)
    expect(modal.textContent).toContain('Curated finding saved to Engineer commentary.')
    expect(modal.textContent).not.toContain('Curated finding saved to Executive commentary.')

    // Placement automatically switched to replace on b1; retrying finishes saving on 'engineer' without duplicating the finding.
    await act(async () => {
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })
    expect(dialog()).toBeNull()
    expect(appendReportFindingMock).toHaveBeenCalledTimes(1)
    expect(readReportDraft('run-inflight-load')?.base_profile).toBe('engineer')
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Engineer report draft')
    expect(container.querySelector('[role="status"]')?.textContent).toContain('recorded in Engineer findings')
  })

  it('freezes filterContext when the dialog opens so live filter mutations do not alter the Captured view summary', async () => {
    const selectedItems = ['SubmitOrder']
    const selectedItemKeys = ['tx:submit']
    const groups = ['checkout-us']
    const addScoreboardButton = () => container.querySelector<HTMLButtonElement>('button[aria-label="Add SLA scoreboard to report"]')

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-frozen-filters"
        block="card.sla_scoreboard"
        label="SLA scoreboard"
        base="engineer"
        canSave
        filterContext={{
          populationLabel: 'Transactions',
          selectedItems,
          selectedItemKeys,
          vusersMin: 10,
          vusersMax: 50,
          groups,
          windowFromMs: 5000,
          windowToMs: 25000,
        }}
      >
        <p>scoreboard</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addScoreboardButton()!.click())
    const modal = dialog()!
    const viewSection = () => modal.querySelector('section[aria-label="Captured artifact view"]')!
    expect(viewSection().textContent).toContain('Transactions')
    expect(viewSection().textContent).toContain('SubmitOrder')
    expect(viewSection().textContent).toContain('10–50 VUsers')
    expect(viewSection().textContent).toContain('checkout-us')
    expect(viewSection().textContent).toContain('0:00:05–0:00:25 elapsed (page filter)')

    // Mutate original arrays in place AND re-render ReportBlockFrame with new filterContext props while open.
    selectedItems.push('CancelOrder')
    selectedItemKeys.push('tx:cancel')
    groups.push('checkout-eu')

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-frozen-filters"
        block="card.sla_scoreboard"
        label="SLA scoreboard"
        base="engineer"
        canSave
        filterContext={{
          populationLabel: 'HTTP requests',
          selectedItems: ['GET /health'],
          selectedItemKeys: ['req:health'],
          vusersMin: 100,
          vusersMax: 200,
          groups: ['admin-canary'],
          windowFromMs: 30000,
          windowToMs: 60000,
        }}
      >
        <p>scoreboard</p>
      </ReportBlockFrame>,
    ))

    const summaryAfterMutation = viewSection().textContent ?? ''
    expect(summaryAfterMutation).toContain('Transactions')
    expect(summaryAfterMutation).toContain('SubmitOrder')
    expect(summaryAfterMutation).toContain('10–50 VUsers')
    expect(summaryAfterMutation).toContain('checkout-us')
    expect(summaryAfterMutation).toContain('0:00:05–0:00:25 elapsed (page filter)')
    expect(summaryAfterMutation).not.toContain('CancelOrder')
    expect(summaryAfterMutation).not.toContain('checkout-eu')
    expect(summaryAfterMutation).not.toContain('HTTP requests')
    expect(summaryAfterMutation).not.toContain('GET /health')
    expect(summaryAfterMutation).not.toContain('100–200 VUsers')
    expect(summaryAfterMutation).not.toContain('admin-canary')
  })

  it('falls back to label when blockTitle contains only stripped characters and validates UTF-8 caps immediately on Load existing title & note', async () => {
    resetReportDraft('run-utf8-copy', {
      name: 'Oversized block draft',
      base_profile: 'engineer',
      blocks: [
        {
          id: 'b1',
          block: 'card.timeline',
          title: 'é'.repeat(300), // 600 UTF-8 bytes > 512
          note: '🔥'.repeat(1100), // 4,400 UTF-8 bytes > 4,096
        },
      ],
    })
    appendReportFindingMock.mockResolvedValueOnce({
      test_id: 'run-utf8-copy',
      profile: 'engineer',
      title: 'Engineer report',
      prepared_by: 'Analyst',
      executive_narrative: '',
      section_comments: {},
      findings: [{ id: 'F-01', title: 'Synchronized timeline', severity: 'minor', observed: 'Cleaned finding note.' }],
      updated_at: '2026-12-11T18:00:00Z',
      updated_by: 'analyst',
    } satisfies ReportAnnotations)

    await act(async () => root.render(
      <ReportBlockFrame
        testId="run-utf8-copy"
        block="card.timeline"
        label="Synchronized timeline"
        base="engineer"
        canSave
      >
        <p>timeline</p>
      </ReportBlockFrame>,
    ))

    await act(async () => addButton()!.click())
    const modal = dialog()!

    await act(async () => {
      modal.querySelector<HTMLInputElement>('input[name="placement"][value="replace"]')!.click()
    })
    const copyBtn = Array.from(modal.querySelectorAll('button')).find(btn => btn.textContent?.includes('Load existing title'))!
    await act(async () => copyBtn.click())

    const titleField = modal.querySelector<HTMLInputElement>('input[name="blockTitle"]')!
    const noteField = modal.querySelector<HTMLTextAreaElement>('textarea[name="blockNote"]')!
    expect(titleField.getAttribute('aria-invalid')).toBe('true')
    expect(noteField.getAttribute('aria-invalid')).toBe('true')
    expect(modal.textContent).toContain('Block title must be at most 512 UTF-8 bytes.')
    expect(modal.textContent).toContain('Analyst note must be at most 4,096 UTF-8 bytes.')

    // Enter a BOM/bidi-only blockTitle and BOM/bidi-wrapped draftName, then submit with promoteFinding.
    await act(async () => {
      setInputValue(modal.querySelector<HTMLInputElement>('input[name="draftName"]')!, '\uFEFF\u200ECleaned draft\u200F')
      setInputValue(titleField, '\uFEFF\u200E')
      setInputValue(noteField, 'Cleaned finding note.')
      modal.querySelector<HTMLInputElement>('input[name="promoteFinding"]')!.click()
    })
    expect(titleField.getAttribute('aria-invalid')).toBeNull()
    expect(noteField.getAttribute('aria-invalid')).toBeNull()

    await act(async () => {
      modal.querySelector<HTMLButtonElement>('button[data-submit-intent="save"]')!.click()
    })

    expect(dialog()).toBeNull()
    expect(appendReportFindingMock).toHaveBeenCalledWith(
      'run-utf8-copy',
      'engineer',
      expect.objectContaining({
        title: 'Synchronized timeline',
        observed: 'Cleaned finding note.',
      }),
      undefined,
      { checkExisting: false },
    )
    const statusText = container.querySelector('[role="status"]')?.textContent ?? ''
    expect(statusText).toContain('“Cleaned draft”')
    expect(statusText).not.toContain('\uFEFF')
    expect(statusText).not.toContain('\u200E')
    expect(statusText).not.toContain('\u200F')
  })
})
