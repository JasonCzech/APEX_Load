import { useCallback, useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { useModalDialog } from '../hooks/useModalDialog'
import type {
  ScriptDebugConcurrencyOptions,
  ScriptDebugConcurrencyPreflightResponse,
} from '../types/replay'
import { readStoredJSON, writeStoredJSON } from '../utils/browserStorage'
import {
  DEBUG_CONCURRENCY_STORAGE_KEY,
  DEFAULT_CONCURRENCY_DIALOG_DRAFT,
  concurrencyDialogDraftFromConfig,
  normalizeConcurrencyDialogDraft,
  toConcurrencyOptions,
  type ConcurrencyDialogDraft,
} from './debugConcurrencyModel'
import { dialogBackdropProps } from './dialogBackdropProps'
import DialogLayer from './ux/DialogLayer'
import FormErrorSummary, { type FormIssue } from './ux/FormErrorSummary'
import FormField from './ux/FormField'
import IntegerField from './ux/IntegerField'
import './ProjectModal.css'
import './DebugConcurrencyRunDialog.css'

export interface DebugConcurrencyRunDialogProps {
  scriptName: string
  protocol: string
  initialConfig?: ScriptDebugConcurrencyOptions | null
  onPreflight: (concurrency: ScriptDebugConcurrencyOptions) => Promise<ScriptDebugConcurrencyPreflightResponse>
  onStart: (concurrency: ScriptDebugConcurrencyOptions) => Promise<void>
  onClose: () => void
}

function attachIssueToField(issue: string): 'vusers' | 'stopValue' | 'rampUp' | 'sampled' | 'general' {
  const lower = issue.toLowerCase()
  const withoutMultiLabel = lower.replace(/multi[- ]vusers?/g, '')
  if (lower.includes('sampled_vusers') || lower.includes('full capture')) return 'sampled'
  if (lower.includes('ramp_up') || lower.includes('ramp-up') || lower.includes('ramp up')) return 'rampUp'
  if (lower.includes('duration_seconds') || lower.includes('iterations_per_vuser') || lower.includes('iterations')) return 'stopValue'
  if (
    lower.includes('concurrency.vusers')
    || /\bvusers?\b/.test(withoutMultiLabel)
    || withoutMultiLabel.includes('unique row')
  ) return 'vusers'
  return 'general'
}

export default function DebugConcurrencyRunDialog({
  scriptName,
  initialConfig,
  onPreflight,
  onStart,
  onClose,
}: DebugConcurrencyRunDialogProps) {
  const idPrefix = useId()
  const dialogRef = useRef<HTMLFormElement>(null)
  const initialFocusRef = useRef<HTMLInputElement>(null)
  const closeRef = useRef(false)
  const preflightSeqRef = useRef(0)

  const [draft, setDraft] = useState<ConcurrencyDialogDraft>(() => {
    const fromConfig = concurrencyDialogDraftFromConfig(initialConfig)
    if (fromConfig) {
      return normalizeConcurrencyDialogDraft(fromConfig, {
        max_vusers: 500,
        max_duration_seconds: 3600,
        max_iterations: 1000,
      })
    }
    const stored = readStoredJSON<unknown>(DEBUG_CONCURRENCY_STORAGE_KEY, null)
    return normalizeConcurrencyDialogDraft(stored, null)
  })
  const [preflight, setPreflight] = useState<ScriptDebugConcurrencyPreflightResponse | null>(null)
  const [preflightLoading, setPreflightLoading] = useState(true)
  const [preflightError, setPreflightError] = useState('')
  const [starting, setStarting] = useState(false)
  const [submitAttempted, setSubmitAttempted] = useState(false)

  const [vusersFieldError, setVusersFieldError] = useState('')
  const [stopValueFieldError, setStopValueFieldError] = useState('')
  const [rampUpFieldError, setRampUpFieldError] = useState('')
  const [sampledFieldError, setSampledFieldError] = useState('')

  const requestClose = useCallback(() => {
    if (starting) return
    closeRef.current = true
    onClose()
  }, [onClose, starting])

  useModalDialog({
    dialogRef,
    enabled: true,
    initialFocusRef: initialFocusRef as React.RefObject<HTMLElement>,
    onClose: requestClose,
  })

  const limits = preflight?.limits
  const maxVUsers = limits?.max_vusers ?? Math.max(50, initialConfig?.vusers ?? 50)
  const maxDurationSeconds = limits?.max_duration_seconds ?? Math.max(600, initialConfig?.stop.mode === 'duration' ? (initialConfig.stop.duration_seconds ?? 600) : 600)
  const maxIterations = limits?.max_iterations ?? Math.max(100, initialConfig?.stop.mode === 'iterations' ? (initialConfig.stop.iterations_per_vuser ?? 100) : 100)
  const maxSampled = Math.min(10, Math.max(1, draft.vusers))

  const rampExceedsDuration = draft.stopMode === 'duration' && draft.rampUpSeconds >= draft.durationSeconds
  const rampCrossError = rampExceedsDuration ? 'Ramp-up must be strictly less than duration.' : ''

  const options = useMemo(() => toConcurrencyOptions({
    ...draft,
    sampledVUsers: Math.min(maxSampled, Math.max(1, draft.sampledVUsers)),
  }), [draft, maxSampled])
  const optionsKey = useMemo(() => JSON.stringify(options), [options])
  const optionsRef = useRef(options)
  optionsRef.current = options
  const onPreflightRef = useRef(onPreflight)
  onPreflightRef.current = onPreflight

  const hasLocalInputErrors = Boolean(
    vusersFieldError || stopValueFieldError || rampUpFieldError || sampledFieldError || rampCrossError,
  )

  useEffect(() => {
    let cancelled = false
    const seq = ++preflightSeqRef.current
    setPreflightLoading(true)
    setPreflightError('')
    const timer = window.setTimeout(() => {
      void onPreflightRef.current(optionsRef.current)
        .then(res => {
          if (cancelled || closeRef.current || preflightSeqRef.current !== seq) return
          setPreflight(res)
        })
        .catch((cause: unknown) => {
          if (cancelled || closeRef.current || preflightSeqRef.current !== seq) return
          setPreflight(null)
          setPreflightError(cause instanceof Error && cause.message ? cause.message : 'Preflight check failed.')
        })
        .finally(() => {
          if (cancelled || closeRef.current || preflightSeqRef.current !== seq) return
          setPreflightLoading(false)
        })
    }, 150)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [optionsKey])

  const fieldIssues = useMemo(() => {
    const out: Record<'vusers' | 'stopValue' | 'rampUp' | 'sampled', string> = {
      vusers: '',
      stopValue: '',
      rampUp: rampCrossError,
      sampled: '',
    }
    for (const issue of preflight?.issues || []) {
      const slot = attachIssueToField(issue)
      if (slot !== 'general' && !out[slot]) out[slot] = issue
    }
    return out
  }, [preflight?.issues, rampCrossError])

  const summaryIssues = useMemo<FormIssue[]>(() => {
    const items: FormIssue[] = []
    const seen = new Set<string>()
    const add = (msg: string) => {
      const trimmed = msg.trim()
      if (!trimmed || seen.has(trimmed)) return
      seen.add(trimmed)
      items.push({ message: trimmed })
    }
    if (preflightError) add(preflightError)
    if (rampCrossError) add(rampCrossError)
    if (submitAttempted) {
      if (vusersFieldError) add(`VUsers: ${vusersFieldError}`)
      if (stopValueFieldError) add(`${draft.stopMode === 'duration' ? 'Duration' : 'Iterations per VUser'}: ${stopValueFieldError}`)
      if (rampUpFieldError) add(`Ramp-up: ${rampUpFieldError}`)
      if (sampledFieldError) add(`Full capture VUsers: ${sampledFieldError}`)
    }
    for (const issue of preflight?.issues || []) add(issue)
    return items
  }, [draft.stopMode, preflight?.issues, preflightError, rampCrossError, rampUpFieldError, sampledFieldError, stopValueFieldError, submitAttempted, vusersFieldError])

  const hasBlockingIssues = hasLocalInputErrors || Boolean(preflightError) || summaryIssues.length > 0 || !preflight?.valid

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setSubmitAttempted(true)
    if (hasBlockingIssues || preflightLoading || starting) return
    setStarting(true)
    try {
      writeStoredJSON(DEBUG_CONCURRENCY_STORAGE_KEY, draft)
      closeRef.current = true
      await onStart(options)
      onClose()
    } catch (cause: unknown) {
      closeRef.current = false
      setPreflightError(cause instanceof Error && cause.message ? cause.message : 'Unable to start multi-VUser run.')
    } finally {
      setStarting(false)
    }
  }

  const effective = preflight?.effective_settings
  const overrideFields = new Set(effective?.runtime_override_fields || [])
  const hasOverride = (prefix: string) =>
    [...overrideFields].some(f => f === prefix || f.startsWith(`${prefix}.`))

  const vusersId = `${idPrefix}-vusers`
  const stopModeId = `${idPrefix}-stop-mode`
  const stopValueId = `${idPrefix}-stop-value`
  const rampUpId = `${idPrefix}-ramp-up`
  const thinkTimeId = `${idPrefix}-think-time`
  const sampledId = `${idPrefix}-sampled`

  return (
    <DialogLayer>
      <div className="project-modal-backdrop" {...dialogBackdropProps(requestClose)}>
        <form
          ref={dialogRef}
          className="project-modal concurrency-debug-dialog"
          role="dialog"
          aria-modal="true"
          aria-label="Run with multiple VUsers"
          onSubmit={handleSubmit}
        >
          <div className="project-modal-header">
            <h3>Run with multiple VUsers</h3>
            <button
              type="button"
              className="project-modal-close"
              aria-label="Close Run with multiple VUsers"
              onClick={requestClose}
              disabled={starting}
            >
              ×
            </button>
          </div>

          <div className="concurrency-debug-body">
            <p className="concurrency-debug-traffic-notice" role="note">
              This run starts concurrent virtual users inside the controller and sends real traffic to{' '}
              <strong>{scriptName || 'this script'}</strong>&rsquo;s target.
            </p>

            <FormErrorSummary issues={summaryIssues} />

            <div className="concurrency-debug-grid">
              <div className="ux-form-field">
                <label htmlFor={vusersId}>VUsers</label>
                <IntegerField
                  id={vusersId}
                  inputRef={initialFocusRef}
                  value={draft.vusers}
                  min={2}
                  max={maxVUsers}
                  label="VUsers"
                  className="settings-input concurrency-debug-input"
                  externalError={fieldIssues.vusers}
                  onValidityChange={setVusersFieldError}
                  onCommit={vusers => setDraft(prev => ({
                    ...prev,
                    vusers,
                    sampledVUsers: Math.min(Math.min(10, vusers), Math.max(1, prev.sampledVUsers)),
                  }))}
                />
              </div>

              <div className="ux-form-field">
                <label htmlFor={sampledId}>Full capture VUsers</label>
                <IntegerField
                  id={sampledId}
                  value={draft.sampledVUsers}
                  min={1}
                  max={maxSampled}
                  label="Full capture VUsers"
                  unit={`first VUsers (max ${maxSampled})`}
                  className="settings-input concurrency-debug-input"
                  externalError={fieldIssues.sampled}
                  onValidityChange={setSampledFieldError}
                  onCommit={sampledVUsers => setDraft(prev => ({ ...prev, sampledVUsers }))}
                />
              </div>

              <div className="concurrency-debug-stop-group">
                <div className="concurrency-debug-stop-row">
                  <FormField label="Stop after" htmlFor={stopModeId}>
                    <select
                      id={stopModeId}
                      value={draft.stopMode}
                      onChange={event => {
                        const nextMode = event.target.value === 'duration' ? 'duration' : 'iterations'
                        setStopValueFieldError('')
                        setDraft(prev => ({ ...prev, stopMode: nextMode }))
                      }}
                    >
                      <option value="iterations">Iterations per VUser</option>
                      <option value="duration">Duration (seconds)</option>
                    </select>
                  </FormField>

                  <div className="ux-form-field">
                    <label htmlFor={stopValueId}>
                      {draft.stopMode === 'duration' ? 'Duration' : 'Iterations per VUser'}
                    </label>
                    {draft.stopMode === 'duration' ? (
                      <IntegerField
                        key="duration"
                        id={stopValueId}
                        value={draft.durationSeconds}
                        min={1}
                        max={maxDurationSeconds}
                        label="Duration"
                        unit="s"
                        className="settings-input concurrency-debug-input"
                        externalError={fieldIssues.stopValue}
                        onValidityChange={setStopValueFieldError}
                        onCommit={durationSeconds => setDraft(prev => ({ ...prev, durationSeconds }))}
                      />
                    ) : (
                      <IntegerField
                        key="iterations"
                        id={stopValueId}
                        value={draft.iterationsPerVUser}
                        min={1}
                        max={maxIterations}
                        label="Iterations per VUser"
                        className="settings-input concurrency-debug-input"
                        externalError={fieldIssues.stopValue}
                        onValidityChange={setStopValueFieldError}
                        onCommit={iterationsPerVUser => setDraft(prev => ({ ...prev, iterationsPerVUser }))}
                      />
                    )}
                  </div>
                </div>
              </div>

              <div className="ux-form-field">
                <label htmlFor={rampUpId}>Ramp-up</label>
                <IntegerField
                  id={rampUpId}
                  value={draft.rampUpSeconds}
                  min={0}
                  max={300}
                  label="Ramp-up"
                  unit="s"
                  className="settings-input concurrency-debug-input"
                  externalError={fieldIssues.rampUp}
                  onValidityChange={setRampUpFieldError}
                  onCommit={rampUpSeconds => setDraft(prev => ({ ...prev, rampUpSeconds }))}
                />
              </div>

              <FormField label="Think time" htmlFor={thinkTimeId}>
                <select
                  id={thinkTimeId}
                  value={draft.thinkTime}
                  onChange={event => setDraft(prev => ({
                    ...prev,
                    thinkTime: event.target.value === 'ignore' ? 'ignore' : 'script',
                  }))}
                >
                  <option value="script">As scripted</option>
                  <option value="ignore">Ignore</option>
                </select>
              </FormField>
            </div>

            {preflightLoading && (
              <p className="concurrency-debug-preflight-status" role="status">
                Checking multi-VUser readiness…
              </p>
            )}

            {effective && (
              <section className="concurrency-debug-effective" aria-label="Runtime settings used">
                <h4>Runtime settings used</h4>
                <dl className="concurrency-debug-effective-grid">
                  <dt>Pacing</dt>
                  <dd>
                    <span>{effective.pacing}</span>
                    {hasOverride('pacing') && <span className="ux-type-chip ux-type-chip--override">Session override</span>}
                  </dd>
                  <dt>Think time</dt>
                  <dd>
                    <span>{effective.think_time}</span>
                    {hasOverride('think_time') && <span className="ux-type-chip ux-type-chip--override">Session override</span>}
                  </dd>
                  <dt>Failure policy</dt>
                  <dd>
                    <span>{effective.error_handling}</span>
                    {hasOverride('error_handling') && <span className="ux-type-chip ux-type-chip--override">Session override</span>}
                  </dd>
                  <dt>Log level</dt>
                  <dd>
                    <span>{effective.log_level}</span>
                    {hasOverride('log') && <span className="ux-type-chip ux-type-chip--override">Session override</span>}
                  </dd>
                  <dt>Network simulation</dt>
                  <dd>
                    <span>{effective.network_profile}</span>
                    {(hasOverride('web_runtime.network_simulation') || hasOverride('network_simulation')) && (
                      <span className="ux-type-chip ux-type-chip--override">Session override</span>
                    )}
                  </dd>
                  <dt>Iteration cap</dt>
                  <dd>
                    <span>{effective.iteration_cap === 0 ? 'Unbounded (duration mode)' : effective.iteration_cap}</span>
                    {effective.iteration_cap_overridden && (
                      <span className="ux-type-chip ux-type-chip--override">Overridden for duration mode</span>
                    )}
                  </dd>
                </dl>
              </section>
            )}

            {preflight?.warnings && preflight.warnings.length > 0 && (
              <div className="concurrency-debug-warnings" role="status">
                <strong>Warnings</strong>
                <ul>
                  {preflight.warnings.map((warning, index) => (
                    <li key={index}>{warning}</li>
                  ))}
                </ul>
              </div>
            )}

            {preflight?.data_requirements && preflight.data_requirements.length > 0 && (
              <section className="concurrency-debug-effective" aria-label="Unique parameter data requirements">
                <h4>Unique data requirements</h4>
                <table className="concurrency-debug-data-table" data-table-pagination="off">
                  <thead>
                    <tr>
                      <th scope="col">Parameter</th>
                      <th scope="col">Source</th>
                      <th scope="col">Rows needed</th>
                      <th scope="col">Rows available</th>
                      <th scope="col">On exhaustion</th>
                    </tr>
                  </thead>
                  <tbody>
                    {preflight.data_requirements.map(req => (
                      <tr key={req.parameter}>
                        <td>{req.parameter}</td>
                        <td>{req.data_source || '—'}</td>
                        <td>{String(req.rows_needed)}</td>
                        <td>{req.rows_available}</td>
                        <td>{req.exhaustion_policy}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </section>
            )}
          </div>

          <div className="project-modal-actions">
            <button
              type="button"
              className="btn btn-secondary"
              onClick={requestClose}
              disabled={starting}
            >
              Cancel
            </button>
            <button
              type="submit"
              className="btn btn-primary"
              disabled={hasBlockingIssues || preflightLoading || starting}
            >
              {starting ? 'Starting…' : 'Start run'}
            </button>
          </div>
        </form>
      </div>
    </DialogLayer>
  )
}

export { DEFAULT_CONCURRENCY_DIALOG_DRAFT }
