import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import type { ScriptDebugTrimmedCounts } from '../types/replay'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import { formatTrimmedEvidenceNotice, utf8ByteLength } from './savedDebugRunModel'

export interface DebugSaveRunConfig {
  canSave: boolean
  disabledReason?: string
  defaultName: string
  disclosureText: string
  savedRunName?: string | null
  onSave: (input: { name: string; note: string }) => Promise<{ name: string }>
  onViewSavedRuns?: () => void
}

export interface DebugSavedRunBannerData {
  name: string
  note?: string
  createdAt?: string
  createdBy?: string
  expiresAt?: string
  evidenceTrimmed?: boolean
  trimmedCounts?: ScriptDebugTrimmedCounts | null
  trimmedNotice?: string
  onCloseSaved?: () => void
}

export function DebugSaveRunTrigger({
  saveRun,
  formOpen,
  onToggleForm,
  savedName,
}: {
  saveRun: DebugSaveRunConfig
  formOpen: boolean
  onToggleForm: () => void
  savedName: string | null
}) {
  if (savedName) {
    return (
      <span className="debug-saved-status-chip" role="status">
        <span>Saved: {savedName}</span>
        {saveRun.onViewSavedRuns && (
          <button type="button" className="link-button debug-saved-status-link" onClick={saveRun.onViewSavedRuns}>
            View saved runs
          </button>
        )}
      </span>
    )
  }
  return (
    <button
      type="button"
      className="btn btn-secondary"
      disabled={!saveRun.canSave}
      aria-expanded={saveRun.canSave ? formOpen : undefined}
      title={!saveRun.canSave ? saveRun.disabledReason : 'Save this run for project editors for 90 days'}
      onClick={onToggleForm}
    >
      Save run
    </button>
  )
}

export function DebugSaveRunForm({
  saveRun,
  onCancel,
  onSaved,
}: {
  saveRun: DebugSaveRunConfig
  onCancel: () => void
  onSaved: (name: string) => void
}) {
  const nameId = useId()
  const nameErrorId = useId()
  const noteId = useId()
  const noteErrorId = useId()
  const disclosureId = useId()
  const nameInputRef = useRef<HTMLInputElement>(null)
  const noteInputRef = useRef<HTMLTextAreaElement>(null)
  const [name, setName] = useState(saveRun.defaultName)
  const [note, setNote] = useState('')
  const [nameError, setNameError] = useState('')
  const [noteError, setNoteError] = useState('')
  const [submitError, setSubmitError] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    nameInputRef.current?.focus()
  }, [])

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (saving) return
    const trimmedName = name.trim()
    const trimmedNote = note.trim()
    if (!trimmedName) {
      setNameError('Enter a name for this saved run.')
      nameInputRef.current?.focus()
      return
    }
    if (utf8ByteLength(trimmedName) > 256) {
      setNameError('Run name must be 256 bytes or fewer.')
      nameInputRef.current?.focus()
      return
    }
    if (utf8ByteLength(trimmedNote) > 4096) {
      setNameError('')
      setNoteError('Note must be 4,096 bytes or fewer.')
      noteInputRef.current?.focus()
      return
    }
    setNameError('')
    setNoteError('')
    setSubmitError('')
    setSaving(true)
    try {
      const saved = await saveRun.onSave({ name: trimmedName, note: trimmedNote })
      onSaved(saved.name || trimmedName)
    } catch (err: unknown) {
      setSubmitError(err instanceof Error && err.message ? err.message : 'Failed to save debug run.')
    } finally {
      setSaving(false)
    }
  }

  return (
    <form className="debug-save-run-form" onSubmit={event => { void handleSubmit(event) }} noValidate aria-label="Save debug run">
      <div className="debug-save-run-fields">
        <div className="debug-save-run-field">
          <label htmlFor={nameId}>Run name</label>
          <input
            id={nameId}
            ref={nameInputRef}
            type="text"
            maxLength={256}
            value={name}
            disabled={saving}
            aria-invalid={nameError ? 'true' : 'false'}
            aria-describedby={nameError ? nameErrorId : disclosureId}
            onChange={event => {
              setName(event.target.value)
              if (nameError) setNameError('')
            }}
          />
          {nameError && (
            <p id={nameErrorId} role="alert" className="debug-save-run-field-error">
              {nameError}
            </p>
          )}
        </div>
        <div className="debug-save-run-field">
          <label htmlFor={noteId}>Note (optional)</label>
          <textarea
            id={noteId}
            ref={noteInputRef}
            rows={2}
            maxLength={4096}
            value={note}
            disabled={saving}
            aria-invalid={noteError ? 'true' : 'false'}
            aria-describedby={noteError ? noteErrorId : undefined}
            placeholder="What you changed or observed in this run"
            onChange={event => {
              setNote(event.target.value)
              if (noteError) setNoteError('')
            }}
          />
          {noteError && (
            <p id={noteErrorId} role="alert" className="debug-save-run-field-error">
              {noteError}
            </p>
          )}
        </div>
      </div>
      <p id={disclosureId} className="debug-save-run-disclosure">
        {saveRun.disclosureText}
      </p>
      {submitError && (
        <p role="alert" className="error-message">
          {submitError}
        </p>
      )}
      <div className="debug-save-run-actions">
        <button type="submit" className="btn btn-primary" disabled={saving}>
          {saving ? 'Saving…' : 'Save'}
        </button>
        <button type="button" className="btn btn-ghost" disabled={saving} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  )
}

export function DebugSavedRunBanner({ savedRun }: { savedRun: DebugSavedRunBannerData }) {
  const details: string[] = []
  if (savedRun.createdBy) details.push(`Saved by ${savedRun.createdBy}`)
  if (savedRun.createdAt) details.push(formatDisplayDateTime(savedRun.createdAt, { milliseconds: false }))
  if (savedRun.expiresAt) details.push(`Expires ${formatDisplayDateTime(savedRun.expiresAt, { milliseconds: false })}`)

  return (
    <div className="debug-saved-run-banners">
      <div className="debug-saved-run-banner" role="status">
        <div className="debug-saved-run-banner-copy">
          <div className="debug-saved-run-banner-title">
            <span className="ux-type-chip">Saved run</span>
            <strong>{savedRun.name}</strong>
          </div>
          {savedRun.note && <p className="debug-saved-run-banner-note">{savedRun.note}</p>}
          {details.length > 0 && <p className="debug-saved-run-banner-meta">{details.join(' · ')}</p>}
        </div>
        {savedRun.onCloseSaved && (
          <button type="button" className="btn btn-secondary" onClick={savedRun.onCloseSaved}>
            Close saved run
          </button>
        )}
      </div>
      {savedRun.evidenceTrimmed && (
        <p className="warning-message" role="status">
          {savedRun.trimmedNotice || formatTrimmedEvidenceNotice(savedRun.trimmedCounts)}
        </p>
      )}
    </div>
  )
}
