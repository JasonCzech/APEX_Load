import { useEffect, useId, useRef, useState } from 'react'

import type { ReportFinding } from '../../../types'
import type { DraftBaseProfile } from '../blocks/draftStore'
import { BASE_PROFILE_LABELS } from './builderModel'
import { firstNoteLine, summaryLabel, VERDICT_OPTIONS, type CommentaryField } from './commentaryModel'
import type { ReportCommentaryState } from './useReportCommentary'

const SEVERITIES: ReadonlyArray<{ value: ReportFinding['severity']; label: string }> = [
  { value: 'major', label: 'Major' },
  { value: 'minor', label: 'Minor' },
  { value: 'info', label: 'Info' },
]

const FINDING_TEXT: ReadonlyArray<{ key: 'observed' | 'evidence' | 'root_cause' | 'impact'; label: string }> = [
  { key: 'observed', label: 'Observed' },
  { key: 'evidence', label: 'Evidence' },
  { key: 'root_cause', label: 'Root cause' },
  { key: 'impact', label: 'Impact' },
]

const VIEWER_COMMENTARY_REASON = 'Only editors of this project change the commentary. It prints as saved.'

const ASSESSMENT_READONLY_REASON = 'Only reviewers who sign off the run change the analyst assessment, in Review & sign-off.'

const AUDIENCES: readonly DraftBaseProfile[] = ['executive', 'engineer', 'audit']

/** The curated findings (F-0n): empty keeps the findings derived from the run. */
function FindingsEditor({ commentary }: { commentary: ReportCommentaryState }) {
  const { findings } = commentary.value
  const rootRef = useRef<HTMLDivElement>(null)
  const addRef = useRef<HTMLButtonElement>(null)
  // A removed finding's focus moves to the finding now in its place, the one
  // before it, or "Add finding" when none is left.
  const focusAfterRemove = useRef<number | null>(null)
  useEffect(() => {
    const index = focusAfterRemove.current
    if (index === null) return
    focusAfterRemove.current = null
    const titles = rootRef.current?.querySelectorAll<HTMLInputElement>('input[data-finding-title]') ?? []
    const target = titles.length ? titles[Math.min(index, titles.length - 1)] : addRef.current
    target?.focus()
  }, [findings.length])
  const remove = (index: number) => {
    focusAfterRemove.current = index
    commentary.removeFinding(index)
  }
  return (
    <div ref={rootRef} className="rb-findings">
      <span className="rb-commentary-label">Findings</span>
      <p className="rb-muted">Leave empty to use the findings derived from the run. Entries you add replace that list; ids are filled in when saved.</p>
      {findings.map((finding, index) => {
        const number = index + 1
        return (
          <div key={index} className="rb-finding" data-testid="report-commentary-finding">
            <div className="rb-finding-head">
              <span className="rb-finding-id">{finding.id || `F-${String(number).padStart(2, '0')}`}</span>
              <input type="text" data-finding-title aria-label={`Finding ${number} title`} placeholder="Finding title" value={finding.title} onChange={event => commentary.updateFinding(index, { title: event.currentTarget.value })} />
              <select aria-label={`Finding ${number} severity`} value={finding.severity} onChange={event => commentary.updateFinding(index, { severity: event.currentTarget.value as ReportFinding['severity'] })}>
                {SEVERITIES.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
              <button type="button" className="btn btn-ghost btn-sm" aria-label={`Remove finding ${number}`} onClick={() => remove(index)}>Remove</button>
            </div>
            {FINDING_TEXT.map(field => (
              <label key={field.key}>
                {field.label}
                <textarea rows={2} aria-label={`Finding ${number} ${field.label.toLowerCase()}`} value={finding[field.key] || ''} onChange={event => commentary.updateFinding(index, { [field.key]: event.currentTarget.value })} />
              </label>
            ))}
          </div>
        )
      })}
      <button ref={addRef} type="button" className="btn btn-secondary btn-sm" onClick={() => commentary.addFinding()}>Add finding</button>
    </div>
  )
}

/**
 * One commentary field's editor. The analyst assessment is shown read-only
 * unless `canEditAssessment` (the reviewer's sign-off permission).
 */
function FieldEditor({ field, commentary, canEditAssessment }: { field: CommentaryField; commentary: ReportCommentaryState; canEditAssessment: boolean }) {
  const { value } = commentary
  if (field === 'findings') return <FindingsEditor commentary={commentary} />
  if (field === 'narrative') {
    return (
      <label>
        {summaryLabel(commentary.profile ?? 'executive')}
        <textarea rows={4} value={value.executive_narrative} placeholder="Summarize the outcome of this run for the readers of this report." onChange={event => commentary.update({ executive_narrative: event.currentTarget.value })} />
      </label>
    )
  }
  if (field === 'verdict' && !canEditAssessment) {
    const assessment = VERDICT_OPTIONS.find(option => option.value === value.verdict_override)?.label ?? value.verdict_override
    return (
      <div className="rb-commentary-assessment" data-testid="report-commentary-assessment">
        <span className="rb-commentary-label">Analyst assessment</span>
        <p>{assessment}</p>
        {value.verdict_explanation && <p>{value.verdict_explanation}</p>}
        <p className="rb-muted">{ASSESSMENT_READONLY_REASON}</p>
      </div>
    )
  }
  if (field === 'verdict') {
    return (
      <>
        <label>
          Analyst assessment
          <select value={value.verdict_override} onChange={event => commentary.update({ verdict_override: event.currentTarget.value })}>
            {VERDICT_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
        <label>
          Verdict explanation
          <textarea rows={2} value={value.verdict_explanation} placeholder="Explain the analyst assessment." onChange={event => commentary.update({ verdict_explanation: event.currentTarget.value })} />
        </label>
        <p className="rb-muted">The analyst assessment is shared by every audience and recorded beside the computed acceptance; it does not change it.</p>
      </>
    )
  }
  const sectionId = field.slice('comment:'.length)
  const label = commentary.sections.find(section => section.id === sectionId)?.label ?? sectionId
  return (
    <label>
      {label}
      <textarea rows={3} value={value.section_comments[sectionId] || ''} onChange={event => commentary.setComment(sectionId, event.currentTarget.value)} />
    </label>
  )
}

/**
 * The commentary a block's server section prints, edited beside the block in
 * the tray. `reasonId` names the text saying why a viewer cannot edit it.
 */
export function BlockCommentary({ fields, commentary, canSave, canEditAssessment = false, reasonId }: { fields: readonly CommentaryField[]; commentary: ReportCommentaryState; canSave: boolean; canEditAssessment?: boolean; reasonId?: string }) {
  if (!fields.length || !commentary.loaded) return null
  return (
    <fieldset className="rb-commentary" disabled={!canSave || commentary.saving} aria-describedby={canSave ? undefined : reasonId} data-testid="report-block-commentary">
      <legend>Commentary printed in this block</legend>
      {fields.map(field => <FieldEditor key={field} field={field} commentary={commentary} canEditAssessment={canEditAssessment} />)}
    </fieldset>
  )
}

/** Inserts the run's test notes into the narrative, a commentary section or a finding. */
function NotesSource({ commentary }: { commentary: ReportCommentaryState }) {
  const [noteId, setNoteId] = useState('')
  const [target, setTarget] = useState('')
  const note = commentary.notes.find(item => item.id === noteId) ?? commentary.notes[0]
  const sectionTarget = target || (commentary.sections[0] ? `comment:${commentary.sections[0].id}` : '')
  if (commentary.notesError) return <p className="rb-muted" role="alert">{commentary.notesError}</p>
  if (!commentary.notes.length) return <p className="rb-muted">No test notes are available for this run.</p>
  return (
    <div className="rb-notes">
      <label>
        Test note
        <select value={note?.id ?? ''} onChange={event => setNoteId(event.currentTarget.value)}>
          {commentary.notes.map(item => <option key={item.id} value={item.id}>{firstNoteLine(item.body)}</option>)}
        </select>
      </label>
      {note && <p className="rb-note-preview">{note.body}</p>}
      <span className="rb-template-actions">
        <button type="button" className="btn btn-secondary btn-sm" disabled={!note} onClick={() => note && commentary.appendNote(note, 'narrative')}>Append to {summaryLabel(commentary.profile ?? 'executive')}</button>
        <button type="button" className="btn btn-secondary btn-sm" disabled={!note} onClick={() => note && commentary.noteToFinding(note)}>Convert to info finding</button>
      </span>
      {commentary.sections.length > 0 && (
        <span className="rb-template-actions">
          <select aria-label="Commentary section" value={sectionTarget} onChange={event => setTarget(event.currentTarget.value)}>
            {commentary.sections.map(section => <option key={section.id} value={`comment:${section.id}`}>{section.label}</option>)}
          </select>
          <button type="button" className="btn btn-secondary btn-sm" disabled={!note || !sectionTarget} onClick={() => note && commentary.appendNote(note, sectionTarget as `comment:${string}`)}>Append to section</button>
        </span>
      )}
    </div>
  )
}

/**
 * The report's own commentary (EX6.2): the audience it belongs to (chosen
 * apart from the report's base), its title and author, the save state, and
 * any commentary no block shown in this report prints. Commentary of another
 * audience than the report's base is edited here whole: this report does not
 * print it.
 */
export function CommentaryHeader({ commentary, unplaced, canSave, canEditAssessment = false, reportBase, reasonId, audienceDisabled, onAudienceChange, onUseAsBase }: {
  commentary: ReportCommentaryState
  unplaced: readonly CommentaryField[]
  canSave: boolean
  /** May change the analyst assessment (sign off the run); otherwise it is shown read-only. */
  canEditAssessment?: boolean
  /** The draft's base profile: the audience whose commentary the report prints. */
  reportBase: DraftBaseProfile
  /** The id of the viewer reason, shared with the blocks' commentary. */
  reasonId: string
  /** The audience cannot change now (a compose in flight). */
  audienceDisabled?: boolean
  onAudienceChange: (profile: DraftBaseProfile) => void
  /** Builds the report on the commentary's audience, keeping its blocks. */
  onUseAsBase: () => void
}) {
  const saveHintId = useId()
  const profile = commentary.profile
  const audience = profile ? BASE_PROFILE_LABELS[profile] : ''
  const baseLabel = BASE_PROFILE_LABELS[reportBase]
  const otherAudience = profile !== null && profile !== reportBase
  const disabled = !canSave || commentary.saving || !commentary.loaded
  const saveHint = commentary.saving || commentary.dirty ? '' : 'Nothing to save: the commentary is as saved.'
  return (
    <section className="rb-commentary-header" aria-label="Report commentary" data-testid="report-commentary">
      <h3>{audience ? `${audience} commentary` : 'Commentary'}</h3>
      <label className="rb-commentary-audience">
        Commentary for
        {/* Held, not disabled, during a save: disabling the focused select would drop focus to the page. */}
        <select
          value={profile ?? ''}
          disabled={!profile || audienceDisabled}
          aria-disabled={commentary.saving || undefined}
          onChange={event => { if (!commentary.saving) onAudienceChange(event.currentTarget.value as DraftBaseProfile) }}
        >
          {!profile && <option value="">Choosing…</option>}
          {AUDIENCES.map(item => <option key={item} value={item}>{BASE_PROFILE_LABELS[item]}{item === reportBase ? ' (this report)' : ''}</option>)}
        </select>
      </label>
      {otherAudience && (
        <div className="rb-commentary-other" role="note">
          <p className="rb-muted">This report is built on the {baseLabel} base and prints the {baseLabel} commentary. The {audience} commentary is saved here and printed by the standard {audience} export.</p>
          <button type="button" className="btn btn-secondary btn-sm" disabled={audienceDisabled} onClick={onUseAsBase}>Build this report for {audience}</button>
        </div>
      )}
      {commentary.loadError && (
        <p className="rb-error" role="alert">
          {commentary.loadError}{' '}
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => void commentary.reload()}>Try again</button>
        </p>
      )}
      {!commentary.loaded && !commentary.loadError && <p className="rb-muted" role="status">Loading the commentary…</p>}
      {commentary.loaded && (
        <fieldset className="rb-commentary rb-commentary--report" disabled={disabled} aria-describedby={canSave ? undefined : reasonId}>
          <legend className="sr-only">{audience} report commentary</legend>
          <label>
            Report title
            <input type="text" value={commentary.value.title} placeholder="The run's name" onChange={event => commentary.update({ title: event.currentTarget.value })} />
          </label>
          <label>
            Prepared by
            <input type="text" value={commentary.value.prepared_by} placeholder="Analyst name" onChange={event => commentary.update({ prepared_by: event.currentTarget.value })} />
          </label>
          {otherAudience
            ? unplaced.map(field => <FieldEditor key={field} field={field} commentary={commentary} canEditAssessment={canEditAssessment} />)
            : unplaced.length > 0 && (
              <details className="rb-commentary-unplaced">
                <summary>Commentary no shown block prints ({unplaced.length})</summary>
                <p className="rb-muted">Saved with the {audience} commentary and printed by the standard {audience} export; this report prints it only if you add the block that holds it.</p>
                {unplaced.map(field => <FieldEditor key={field} field={field} commentary={commentary} canEditAssessment={canEditAssessment} />)}
              </details>
            )}
          {canSave && (
            <details className="rb-commentary-notes">
              <summary>Insert from test notes</summary>
              <NotesSource commentary={commentary} />
            </details>
          )}
        </fieldset>
      )}
      {!canSave && <p id={reasonId} className="rb-muted" role="note">{VIEWER_COMMENTARY_REASON}</p>}
      {canSave && commentary.loaded && (
        <div className="rb-commentary-actions">
          {/* aria-disabled, not disabled: the button keeps focus while it saves and once nothing is left to save. */}
          <button
            type="button"
            className="btn btn-primary btn-sm rb-commentary-save"
            aria-disabled={!commentary.dirty || commentary.saving}
            aria-describedby={saveHint ? saveHintId : undefined}
            onClick={() => { if (commentary.dirty && !commentary.saving) void commentary.save() }}
          >
            {commentary.saving ? 'Saving…' : 'Save commentary'}
          </button>
          {saveHint && <span id={saveHintId} className="sr-only">{saveHint}</span>}
          {commentary.conflict && <button type="button" className="btn btn-secondary btn-sm" onClick={() => void commentary.reload()}>Reload commentary</button>}
          <span className="rb-muted" role="status">
            {commentary.dirty ? 'Unsaved commentary. Preview and downloads save it first.' : commentary.status || (commentary.updatedBy ? `Last edited by ${commentary.updatedBy}.` : '')}
          </span>
        </div>
      )}
      {commentary.error && <p className="rb-error" role="alert">{commentary.error}</p>}
    </section>
  )
}
