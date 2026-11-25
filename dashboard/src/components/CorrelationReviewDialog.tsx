import { useRef, useState } from 'react'
import { createPortal } from 'react-dom'

import { useModalDialog } from '../hooks/useModalDialog'
import type { ScriptExtractorDefinition } from '../types/scripts'
import type { ValueUse } from './responseSelectionModel'
import DialogLayer from './ux/DialogLayer'
import './ActionChecks.css'

const NAME = /^[A-Za-z_][A-Za-z0-9_]*$/

/**
 * Review before a value replaces its recorded copies: the value is saved on
 * the step that received it, and each chosen later use reads it instead.
 */
export default function CorrelationReviewDialog({
  value,
  sourceName,
  suggestedName,
  taken,
  uses,
  extractorPreview,
  producerSurfaceLabel,
  allowExtractorOnly = false,
  extractorOnlyNote,
  onApply,
  onClose,
}: {
  value: string
  sourceName: string
  suggestedName: string
  /** Names the script already uses for variables. */
  taken: ReadonlySet<string>
  uses: ValueUse[]
  extractorPreview?: Pick<ScriptExtractorDefinition, 'source' | 'type' | 'expression' | 'on_miss' | 'convert'>
  producerSurfaceLabel?: string
  allowExtractorOnly?: boolean
  extractorOnlyNote?: string
  onApply: (name: string, uses: ValueUse[]) => void
  onClose: () => void
}) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const nameRef = useRef<HTMLInputElement | null>(null)
  useModalDialog({ dialogRef, initialFocusRef: nameRef, onClose })
  const [name, setName] = useState(suggestedName)
  const [chosen, setChosen] = useState<boolean[]>(() => uses.map(() => true))
  const trimmedName = name.trim()
  const problem = !NAME.test(trimmedName) ? 'Use a letter or underscore, then letters, numbers or underscores.' : taken.has(trimmedName) ? `The script already uses ${trimmedName}.` : ''
  const count = chosen.filter(Boolean).length
  const preview = value.length > 60 ? `${value.slice(0, 60)}…` : value
  const extractorOnlyApply = allowExtractorOnly && count === 0
  const applyDisabled = Boolean(problem) || (count === 0 && !allowExtractorOnly)
  const applyLabel = extractorOnlyApply
    ? 'Add extractor only'
    : `Replace ${count} ${count === 1 ? 'use' : 'uses'}`
  const summaryLead = preview
    ? `Save “${preview}” from ${sourceName}${producerSurfaceLabel ? ` (${producerSurfaceLabel})` : ''} each time it runs, and send it where later steps send the recorded value.`
    : `Add an extractor on ${sourceName}${producerSurfaceLabel ? ` (${producerSurfaceLabel})` : ''} and store it in {{var.${trimmedName || 'name'}}}.`

  return createPortal(<DialogLayer><div className="modal-overlay"><div ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby="correlation-review-title" className="modal correlation-review-dialog">
    <h3 id="correlation-review-title">Use this value in later steps</h3>
    <p>{summaryLead}</p>
    {extractorPreview && (
      <dl className="correlation-review-extractor-spec" aria-label="Extractor configuration preview">
        <dt>Producer step</dt>
        <dd>{sourceName}{producerSurfaceLabel ? ` · ${producerSurfaceLabel}` : ''}</dd>
        <dt>Source &amp; type</dt>
        <dd>{extractorPreview.source || 'body'} · {extractorPreview.type}</dd>
        <dt>Expression</dt>
        <dd><code>{extractorPreview.expression}</code></dd>
        <dt>On miss</dt>
        <dd>{extractorPreview.on_miss || 'fail'}</dd>
        {extractorPreview.convert && (
          <>
            <dt>Convert</dt>
            <dd>{extractorPreview.convert}</dd>
          </>
        )}
      </dl>
    )}
    <label>Save as<input ref={nameRef} value={name} aria-invalid={Boolean(problem)} aria-describedby={problem ? 'correlation-review-problem' : undefined} onChange={event => setName(event.target.value)} /></label>
    {problem && <p id="correlation-review-problem" role="alert">{problem}</p>}
    {uses.length === 0 && allowExtractorOnly ? (
      <>
        <p className="correlation-review-extractor-only-note">
          {extractorOnlyNote || `This adds the extractor to ${sourceName} only. Later steps either already use {{var.${trimmedName || 'name'}}} or require manual replacement.`}
        </p>
        <p role="status">No literal copies will be replaced automatically. Undo removes the added extractor.</p>
      </>
    ) : (
      <>
        <fieldset className="correlation-review-uses"><legend>Replace with <code>{`{{var.${trimmedName || 'name'}}}`}</code></legend>
          {uses.map((use, at) => <label key={at} className="correlation-review-use">
            <input type="checkbox" checked={chosen[at]} onChange={event => setChosen(chosen.map((val, index) => index === at ? event.target.checked : val))} />
            <span><strong>{use.stepName}</strong> · {use.fieldLabel}: <code>{use.before}<mark>{value}</mark>{use.after}</code></span>
          </label>)}
        </fieldset>
        <p role="status">
          {extractorOnlyApply
            ? '0 literal uses selected; only the extractor will be added. Undo puts the script back.'
            : `${count} of ${uses.length} ${uses.length === 1 ? 'use' : 'uses'} will read the saved value. Undo puts the recorded value back.`}
        </p>
      </>
    )}
    <div className="author-edit-toolbar">
      <button type="button" className="btn btn-secondary" onClick={onClose}>Cancel</button>
      <button type="button" className="btn btn-primary" disabled={applyDisabled} onClick={() => onApply(trimmedName, uses.filter((_use, at) => chosen[at]))}>{applyLabel}</button>
    </div>
  </div></div></DialogLayer>, document.body)
}
