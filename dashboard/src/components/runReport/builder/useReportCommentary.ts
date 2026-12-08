import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { ApiError } from '../../../hooks/apiClient'
import { useApi } from '../../../hooks/useApi'
import type { ReportAnnotations, ReportCommentarySection, ReportFinding, TestNote } from '../../../types'
import { getErrorMessage } from '../../../utils/errorUtils'
import type { DraftBaseProfile } from '../blocks/draftStore'
import { appendText, commentaryFromAnnotations, commentaryInput, commentarySnapshot, firstNoteLine, type ReportCommentary } from './commentaryModel'

export interface ReportCommentaryState {
  /** The audience whose commentary is held: the draft's base profile. */
  profile: DraftBaseProfile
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
  save: () => Promise<boolean>
  reload: () => Promise<void>
}

/** A save the server refused because the commentary or the shared verdict changed since it was loaded. */
function isConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409
}

/**
 * The analyst commentary of the draft's audience, loaded from and saved
 * through the annotations routes the composer used (EX6.2). A viewer reads
 * it; only an editor of the run's project saves it.
 */
export function useReportCommentary({ testId, profile, population, canSave, onSaved }: {
  testId: string
  profile: DraftBaseProfile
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
  const [conflict, setConflict] = useState(false)
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [notes, setNotes] = useState<TestNote[]>([])
  const [notesError, setNotesError] = useState('')
  const populationRef = useRef(population)
  populationRef.current = population
  const onSavedRef = useRef(onSaved)
  onSavedRef.current = onSaved
  const generation = useRef(0)

  const apply = useCallback((annotations: ReportAnnotations) => {
    const next = commentaryFromAnnotations(annotations)
    setLoadedAnnotations(annotations)
    setValue(next)
    setSavedSnapshot(commentarySnapshot(next))
  }, [])

  const load = useCallback(async () => {
    const request = ++generation.current
    setLoadError('')
    setConflict(false)
    setError('')
    try {
      const response = await api.getTestReportAnnotations(testId, profile, { population: populationRef.current })
      if (request !== generation.current) return
      setSections(response.sections || [])
      apply(response.annotations)
    } catch (reason) {
      if (request !== generation.current) return
      setLoadedAnnotations(null)
      setSavedSnapshot(null)
      setLoadError(getErrorMessage(reason, 'The report commentary could not be loaded.'))
    }
  }, [api, apply, profile, testId])

  useEffect(() => {
    setLoadedAnnotations(null)
    setSavedSnapshot(null)
    setStatus('')
    void load()
    return () => { generation.current += 1 }
  }, [load])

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

  const valueRef = useRef(value)
  valueRef.current = value
  const save = useCallback(async (): Promise<boolean> => {
    if (!canSave || !loadedAnnotations) return false
    const requestProfile = profile
    setSaving(true)
    setStatus('')
    setError('')
    try {
      const response = await api.saveTestReportAnnotations(testId, requestProfile, commentaryInput(valueRef.current, loadedAnnotations, populationRef.current))
      setSections(response.sections || sections)
      apply(response.annotations)
      setConflict(false)
      setStatus('Commentary saved.')
      onSavedRef.current?.(response.annotations, requestProfile)
      return true
    } catch (reason) {
      if (isConflict(reason)) {
        setConflict(true)
        setError(`The commentary was changed elsewhere since it was loaded (${getErrorMessage(reason, 'conflict').replace(/\.$/, '')}). Reload it to see the latest; your edits here are replaced.`)
      } else {
        setError(`The commentary was not saved: ${getErrorMessage(reason, 'Save failed').replace(/\.$/, '')}.`)
      }
      return false
    } finally {
      setSaving(false)
    }
  }, [api, apply, canSave, loadedAnnotations, profile, sections, testId])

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
    save,
    reload: load,
  }), [addFinding, appendNote, conflict, dirty, error, load, loadError, loadedAnnotations, noteToFinding, notes, notesError, profile, removeFinding, save, saving, sections, setComment, status, update, updateFinding, value])
}
