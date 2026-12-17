import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { ApiError } from '../../../hooks/apiClient'
import { useApi } from '../../../hooks/useApi'
import type { ReportAnnotations, ReportCommentarySection, ReportFinding, ReportGeneratedBasis, TestNote } from '../../../types'
import { getErrorMessage } from '../../../utils/errorUtils'
import type { DraftBaseProfile } from '../blocks/draftStore'
import { expectedVerdictRevision, isVerdictConflict, isVerdictConflictCommentarySaved, withSavedVerdict } from '../verdictRevision'
import { appendText, commentaryFromAnnotations, commentaryInput, commentarySnapshot, firstNoteLine, onlyVerdictEdited, type ReportCommentary } from './commentaryModel'

export interface ReportCommentaryState {
  /** The audience whose commentary is held, chosen apart from the draft's base; null until it is decided. */
  profile: DraftBaseProfile | null
  value: ReportCommentary
  sections: ReportCommentarySection[]
  loaded: boolean
  loadError: string
  saving: boolean
  dirty: boolean
  /** Saved elsewhere since it was loaded: reload before saving. */
  conflict: boolean
  /** What the last save, insert or load said. */
  status: string
  error: string
  updatedBy: string
  notes: TestNote[]
  notesError: string
  update: (patch: Partial<ReportCommentary>) => void
  setComment: (sectionId: string, text: string) => void
  addFinding: (finding?: Partial<ReportFinding>) => void
  updateFinding: (index: number, patch: Partial<ReportFinding>) => void
  removeFinding: (index: number) => void
  appendNote: (note: TestNote, target: 'narrative' | `comment:${string}`) => void
  noteToFinding: (note: TestNote) => void
  getLatestValue: () => ReportCommentary
  /** Saves the commentary; a save already in flight is joined, never sent twice. */
  save: () => Promise<boolean>
  /**
   * Waits for a save in flight, then saves edits still unsaved: true when
   * nothing unsaved is left (or the user cannot save), false when a save failed.
   */
  settle: () => Promise<boolean>
  reload: () => Promise<void>
}

/** Whose commentary is held: the run and the audience. */
function commentaryKey(testId: string, profile: DraftBaseProfile): string {
  return `${testId}\u0000${profile}`
}

/** A save the server refused because the commentary or the shared verdict changed since it was loaded. */
function isConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409
}

/** The commentary still holds the verdict it loaded: the user did not edit it (or cannot). */
function verdictUnedited(commentary: ReportCommentary, loaded: ReportAnnotations): boolean {
  return commentary.verdict_override === (loaded.verdict_override || '')
    && commentary.verdict_explanation.trim() === (loaded.verdict_explanation || '').trim()
}

/**
 * The analyst commentary of one audience, loaded from and saved through the
 * annotations routes the composer used (EX6.2). A viewer reads it; only an
 * editor of the run's project saves it. Nothing loads while `profile` is null.
 */
export function useReportCommentary({ testId, profile, population, canSave, onSaved }: {
  testId: string
  profile: DraftBaseProfile | null
  /** The population the page shows: a generated narrative states it, and an edited one was written for it. */
  population?: string
  canSave: boolean
  onSaved?: (annotations: ReportAnnotations, profile: DraftBaseProfile) => void
}): ReportCommentaryState {
  const api = useApi()
  const [loadedAnnotations, setLoadedAnnotations] = useState<ReportAnnotations | null>(null)
  const [value, setValue] = useState<ReportCommentary>(() => commentaryFromAnnotations(null))
  const [savedSnapshot, setSavedSnapshot] = useState<string | null>(null)
  const [sections, setSections] = useState<ReportCommentarySection[]>([])
  const [loadError, setLoadError] = useState('')
  const [saving, setSaving] = useState(false)
  const [conflict, setConflictState] = useState(false)
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [notes, setNotes] = useState<TestNote[]>([])
  const [notesError, setNotesError] = useState('')
  const populationRef = useRef(population)
  populationRef.current = population
  const onSavedRef = useRef(onSaved)
  onSavedRef.current = onSaved
  const generation = useRef(0)
  // The latest commentary, kept current outside renders: a caller awaiting a
  // save reads whether edits are left before the next render.
  const valueRef = useRef(value)
  const loadedRef = useRef<ReportAnnotations | null>(null)
  // The generated basis of the read or save loadedRef came from, sent back
  // with the next commentary save (null from a server that sends none).
  const basisRef = useRef<ReportGeneratedBasis | null>(null)
  // Whose commentary loadedRef holds (run and audience): the first render
  // after a switch still holds the old one until the effect forgets it.
  const loadedKeyRef = useRef('')
  const savedSnapshotRef = useRef<string | null>(null)
  const inflight = useRef<{ key: string; promise: Promise<boolean> } | null>(null)
  const saveRef = useRef<() => Promise<boolean>>(() => Promise.resolve(false))
  // Read by save, outside renders: a conflict refuses every save until a reload.
  const conflictRef = useRef(false)
  const setConflict = useCallback((next: boolean) => {
    conflictRef.current = next
    setConflictState(next)
  }, [])

  const apply = useCallback((annotations: ReportAnnotations, key: string, basis: ReportGeneratedBasis | null | undefined) => {
    const next = commentaryFromAnnotations(annotations)
    const snapshot = commentarySnapshot(next)
    valueRef.current = next
    loadedRef.current = annotations
    basisRef.current = basis ?? null
    loadedKeyRef.current = key
    savedSnapshotRef.current = snapshot
    setLoadedAnnotations(annotations)
    setValue(next)
    setSavedSnapshot(snapshot)
    // A save refused while this audience was loading ("has not loaded
    // yet") no longer applies once it has.
    setError('')
  }, [])
  const forget = useCallback(() => {
    loadedRef.current = null
    basisRef.current = null
    loadedKeyRef.current = ''
    savedSnapshotRef.current = null
    setLoadedAnnotations(null)
    setSavedSnapshot(null)
  }, [])

  const load = useCallback(async () => {
    const request = ++generation.current
    if (!profile) return
    setLoadError('')
    setError('')
    try {
      const response = await api.getTestReportAnnotations(testId, profile, { population: populationRef.current })
      if (request !== generation.current) return
      setSections(response.sections || [])
      apply(response.annotations, commentaryKey(testId, profile), response.generated_basis)
      // The conflict holds until the latest revision is applied: a save made
      // while a reload is in flight would still send the revision replaced.
      setConflict(false)
    } catch (reason) {
      if (request !== generation.current) return
      forget()
      setLoadError(getErrorMessage(reason, 'The report commentary could not be loaded.'))
    }
  }, [api, apply, forget, profile, setConflict, testId])

  useEffect(() => {
    // Another run or audience: its conflict does not carry over, and with
    // nothing loaded no save is sent until it has.
    forget()
    setConflict(false)
    setStatus('')
    void load()
    return () => { generation.current += 1 }
  }, [forget, load, setConflict])

  // Test notes can be inserted into the commentary by those who save it.
  useEffect(() => {
    if (!canSave) return undefined
    let cancelled = false
    api.listTestNotes(testId)
      .then(response => { if (!cancelled) { setNotes(response.notes || []); setNotesError('') } })
      .catch((reason: unknown) => { if (!cancelled) setNotesError(getErrorMessage(reason, 'Unable to load test notes')) })
    return () => { cancelled = true }
  }, [api, canSave, testId])

  const dirty = savedSnapshot !== null && commentarySnapshot(value) !== savedSnapshot

  valueRef.current = value
  const save = useCallback((): Promise<boolean> => {
    const key = profile ? commentaryKey(testId, profile) : ''
    // A second save sent while one is in flight would carry the same
    // expected revision and be refused as a conflict: it joins the first.
    // Another audience's (or run's) save is waited for, then this one is sent.
    if (inflight.current) return inflight.current.key === key ? inflight.current.promise : inflight.current.promise.then(() => saveRef.current(), () => saveRef.current())
    const loaded = loadedRef.current
    if (!canSave || !profile) return Promise.resolve(false)
    // A save refused as a conflict stays refused until the latest revision is
    // reloaded: sending again against the revision loaded cannot succeed, and
    // after a commentary saved without its verdict it would resend the
    // refused verdict. The conflict's error (which says to reload) stays.
    if (conflictRef.current) return Promise.resolve(false)
    // Never send one audience's commentary as another's. A save chained
    // behind another audience's can run before this audience has loaded:
    // say it was not sent rather than fail silently.
    if (!loaded || loadedKeyRef.current !== key) {
      setError('The commentary was not saved: this audience\'s commentary has not loaded yet. Save again once it has loaded.')
      return Promise.resolve(false)
    }
    const requestProfile = profile
    const request = generation.current
    setSaving(true)
    setStatus('')
    setError('')
    const isCurrent = () => request === generation.current
    const basis = basisRef.current
    const saved = (annotations: ReportAnnotations, message: string, savedBasis: ReportGeneratedBasis | null | undefined) => {
      onSavedRef.current?.(annotations, requestProfile)
      // Another audience loaded meanwhile: the saved one is not shown.
      if (!isCurrent()) return
      apply(annotations, key, savedBasis)
      setConflict(false)
      setStatus(message)
    }
    const latestRead = () => api.getTestReportAnnotations(testId, requestProfile, { population: populationRef.current })
    // The commentary last sent: a save the server kept while refusing only
    // the verdict holds it.
    let sent = valueRef.current
    // Whether the save sent was the assessment alone: its failure is told as
    // the assessment's, not the commentary's.
    let verdictOnly = false
    const run = (async () => {
      try {
        // Only the assessment changed: it is saved alone. The commentary is
        // not resent, so the save cannot conflict with its revision, store
        // generated text or wait on the run's archive.
        if (onlyVerdictEdited(valueRef.current, loaded, savedSnapshotRef.current)) {
          verdictOnly = true
          sent = valueRef.current
          const verdict = await api.saveTestReportVerdict(testId, requestProfile, {
            verdict_override: sent.verdict_override,
            verdict_explanation: sent.verdict_explanation.trim(),
            expected_verdict_updated_at: expectedVerdictRevision(loaded.verdict_updated_at),
          })
          // The commentary shown is the one loaded: its basis still applies.
          saved(withSavedVerdict(loaded, verdict.annotations), 'Analyst assessment saved.', basis)
          return true
        }
        let response: Awaited<ReturnType<typeof api.saveTestReportAnnotations>>
        try {
          sent = valueRef.current
          response = await api.saveTestReportAnnotations(testId, requestProfile, commentaryInput(sent, loaded, populationRef.current, basis))
        } catch (reason) {
          // A verdict set elsewhere refuses a save that did not touch it (a
          // user without sign-off cannot): resend once against the latest
          // verdict, keeping the commentary edits, when this audience's
          // commentary is still at the revision loaded. A verdict-only save
          // leaves that revision alone (the server keeps the row), so a moved
          // revision means the commentary changed: that stays a conflict.
          if (!isCurrent() || !isVerdictConflict(reason) || isVerdictConflictCommentarySaved(reason) || !verdictUnedited(valueRef.current, loaded)) throw reason
          let latest: ReportAnnotations
          try {
            latest = (await latestRead()).annotations
          } catch {
            throw reason
          }
          if (!isCurrent() || latest.updated_at !== loaded.updated_at) {
            // Not resent; the page still learns the verdict the server holds.
            onSavedRef.current?.(latest, requestProfile)
            throw reason
          }
          const verdict = { verdict_override: latest.verdict_override || '', verdict_explanation: latest.verdict_explanation || '' }
          sent = { ...valueRef.current, ...verdict }
          // The same commentary revision: the row is unchanged since it loaded.
          response = await api.saveTestReportAnnotations(testId, requestProfile, commentaryInput(sent, { ...loaded, ...verdict, verdict_updated_at: latest.verdict_updated_at }, populationRef.current, basis))
          saved(response.annotations, 'Commentary saved. The analyst assessment was changed elsewhere; the latest is shown.', response.generated_basis)
          if (isCurrent() && response.sections) setSections(response.sections)
          return true
        }
        if (isCurrent() && response.sections) setSections(response.sections)
        saved(response.annotations, 'Commentary saved.', response.generated_basis)
        return true
      } catch (reason) {
        if (!isCurrent()) return false
        if (isVerdictConflictCommentarySaved(reason)) {
          // The commentary is saved; only the verdict was refused. Reload so
          // the page and the next save start from the saved revision.
          try {
            const read = await latestRead()
            const latest = read.annotations
            onSavedRef.current?.(latest, requestProfile)
            if (!isCurrent()) return false
            apply(latest, key, read.generated_basis)
            setConflict(false)
            setError('The commentary was saved, but the analyst assessment was changed elsewhere at the same time and yours was not. The latest assessment is shown; set it again if it still applies.')
          } catch {
            if (!isCurrent()) return false
            // The commentary sent is saved, the verdict sent is not: the
            // verdict stays unsaved (the builder still shows it as an edit),
            // and the conflict refuses any save against the revision replaced.
            const snapshot = commentarySnapshot({ ...sent, verdict_override: loaded.verdict_override || '', verdict_explanation: loaded.verdict_explanation || '' })
            savedSnapshotRef.current = snapshot
            setSavedSnapshot(snapshot)
            setConflict(true)
            setError('The commentary was saved, but the analyst assessment was changed elsewhere at the same time and yours was not. Reload to see the latest assessment.')
          }
          return false
        }
        if (isVerdictConflict(reason)) {
          setConflict(true)
          setError(`The analyst assessment was changed elsewhere since it was loaded (${getErrorMessage(reason, 'conflict').replace(/\.$/, '')}). Reload it to see the latest; your edits here are replaced.`)
        } else if (isConflict(reason)) {
          setConflict(true)
          setError(`The commentary was changed elsewhere since it was loaded (${getErrorMessage(reason, 'conflict').replace(/\.$/, '')}). Reload it to see the latest; your edits here are replaced.`)
        } else {
          setError(`${verdictOnly ? 'The analyst assessment' : 'The commentary'} was not saved: ${getErrorMessage(reason, 'Save failed').replace(/\.$/, '')}.`)
        }
        return false
      } finally {
        inflight.current = null
        setSaving(false)
      }
    })()
    inflight.current = { key, promise: run }
    return run
  }, [api, apply, canSave, profile, setConflict, testId])
  saveRef.current = save

  const settle = useCallback(async (): Promise<boolean> => {
    if (!canSave) return true
    if (inflight.current && !(await inflight.current.promise)) return false
    const snapshot = savedSnapshotRef.current
    if (snapshot === null || commentarySnapshot(valueRef.current) === snapshot) return true
    return save()
  }, [canSave, save])

  // A reload waits for a save in flight: read before that save's write, it
  // would install the revision the save replaces, and the next save would
  // conflict with the user's own change.
  const reload = useCallback(async (): Promise<void> => {
    const pending = inflight.current
    if (pending) await pending.promise.catch(() => false)
    await load()
  }, [load])

  const update = useCallback((patch: Partial<ReportCommentary>) => setValue(current => ({ ...current, ...patch })), [])
  const setComment = useCallback((sectionId: string, text: string) => setValue(current => ({ ...current, section_comments: { ...current.section_comments, [sectionId]: text } })), [])
  const addFinding = useCallback((finding: Partial<ReportFinding> = {}) => setValue(current => ({ ...current, findings: [...current.findings, { id: '', title: '', severity: 'minor', ...finding }] })), [])
  const updateFinding = useCallback((index: number, patch: Partial<ReportFinding>) => setValue(current => ({ ...current, findings: current.findings.map((finding, at) => (at === index ? { ...finding, ...patch } : finding)) })), [])
  const removeFinding = useCallback((index: number) => setValue(current => ({ ...current, findings: current.findings.filter((_, at) => at !== index) })), [])
  const appendNote = useCallback((note: TestNote, target: 'narrative' | `comment:${string}`) => {
    setValue(current => target === 'narrative'
      ? { ...current, executive_narrative: appendText(current.executive_narrative, note.body) }
      : { ...current, section_comments: { ...current.section_comments, [target.slice('comment:'.length)]: appendText(current.section_comments[target.slice('comment:'.length)] || '', note.body) } })
    setStatus('Inserted the note.')
  }, [])
  const noteToFinding = useCallback((note: TestNote) => {
    setValue(current => ({ ...current, findings: [...current.findings, { id: '', title: firstNoteLine(note.body), severity: 'info', observed: note.body }] }))
    setStatus('Inserted the note as an info finding.')
  }, [])

  const getLatestValue = useCallback(() => valueRef.current, [])

  return useMemo(() => ({
    profile,
    value,
    sections,
    loaded: loadedAnnotations !== null,
    loadError,
    saving,
    dirty,
    conflict,
    status,
    error,
    updatedBy: loadedAnnotations?.updated_by || '',
    notes,
    notesError,
    update,
    setComment,
    addFinding,
    updateFinding,
    removeFinding,
    appendNote,
    noteToFinding,
    getLatestValue,
    save,
    settle,
    reload,
  }), [addFinding, appendNote, conflict, dirty, error, getLatestValue, loadError, loadedAnnotations, noteToFinding, notes, notesError, profile, reload, removeFinding, save, saving, sections, setComment, settle, status, update, updateFinding, value])
}
