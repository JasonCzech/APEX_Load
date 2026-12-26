import { useEffect, useState, type FormEvent } from 'react'

import { rcaVerdictsApi } from '../../hooks/api/rcaVerdictsApi'
import type { RcaAcceptedCause, RcaAnalystVerdict, RcaVerdictKind, RcaVerdictRequest, ReportRootCauseHypothesis } from '../../types/rca'
import { RCA_SIGNATURE_TITLES } from '../../types/generated/rcaCatalog'
import { getErrorMessage } from '../../utils/errorUtils'
import { reportTimeZone } from '../runReport/metricVocabulary'
import { confirmAction } from '../ux/confirmAction'
import { fromDatetimeLocal, toDatetimeLocal } from '../settingsPageFormatters'
import RcaBadge from './RcaBadge'
import { formatRcaTime, rcaServerText } from './rcaModel'
import type { RcaVerdictsModel } from './useRcaVerdicts'

const SIGNATURES = Object.entries(RCA_SIGNATURE_TITLES).sort(([, a], [, b]) => a.localeCompare(b))
const NONE = ''

// How long a cause is accepted for unless the administrator says otherwise.
const ACCEPT_DAYS = 30

const defaultExpiry = () => toDatetimeLocal(new Date(Date.now() + ACCEPT_DAYS * 86_400_000).toISOString())

// ZoneOf names the zone a time input is read in, at the time typed.
function ZoneOf({ value }: { value: string }) {
  return <small> ({reportTimeZone(value || undefined)})</small>
}

// confirmRemoval asks before an acceptance ends: it does so for every run of the
// project, and its reason and author are not kept.
const confirmRemoval = (name: string) => confirmAction(`Stop accepting ${name}? Notifications and attention lists raise it again in every run of the project, and the reason given for accepting it is not kept.`, { title: 'Stop accepting this cause', confirmLabel: 'Stop accepting', destructive: true })

// RcaCurrentVerdicts are what analysts say of one hypothesis now, beside the
// analysis's own confidence and never in place of it.
export function RcaCurrentVerdicts({ verdicts }: { verdicts: RcaAnalystVerdict[] }) {
  const current = verdicts.filter(v => !v.superseded_at)
  if (current.length === 0) return null
  return <div><strong>Analysts say:</strong><ul aria-label="Analyst verdicts">{current.map(v => <li key={v.id}>{v.text}, says {v.author}</li>)}</ul></div>
}

// RcaVerdicts is where an analyst says whether the analysis was right, with what
// was said before. The words of each verdict are the server's.
export default function RcaVerdicts({ testId, analysisId, hypotheses, model, canGive }: {
  testId: string
  analysisId: string
  hypotheses: Array<{ id: string; label: string }>
  model: RcaVerdictsModel
  canGive: boolean
}) {
  const [about, setAbout] = useState(hypotheses[0]?.id ?? NONE)
  const [verdict, setVerdict] = useState<RcaVerdictKind | ''>('')
  const [signature, setSignature] = useState('')
  const [cause, setCause] = useState('')
  const [start, setStart] = useState('')
  const [end, setEnd] = useState('')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<{ text: string; error: boolean } | null>(null)
  const choices: Array<[RcaVerdictKind, string]> = about
    ? [['confirmed', 'It was the cause'], ['rejected', 'It was not the cause'], ['actual_cause', 'It was something else']]
    : [...(hypotheses.length > 0 ? [['rejected', 'None of them was the cause'] as [RcaVerdictKind, string]] : []), ['actual_cause', 'It was something else']]
  const chosen = choices.some(([value]) => value === verdict) ? verdict : ''
  const other = chosen === 'actual_cause'
  const ready = chosen !== '' && (!other || Boolean(signature || cause.trim())) && (!end || Boolean(start))
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!ready || busy) return
    setBusy(true)
    setMessage(null)
    const body: RcaVerdictRequest = { verdict: chosen as RcaVerdictKind }
    if (about) body.hypothesis_id = about
    if (other && signature) body.actual_signature = signature
    if (other && cause.trim()) body.actual_cause = cause.trim()
    if (start) body.fault_start = fromDatetimeLocal(start)
    if (end) body.fault_end = fromDatetimeLocal(end)
    if (note.trim()) body.note = note.trim()
    try {
      const given = await rcaVerdictsApi.give(testId, analysisId, body)
      setMessage({ text: `Recorded. ${given.text}.`, error: false })
      setVerdict('')
      setSignature('')
      setCause('')
      setStart('')
      setEnd('')
      setNote('')
      model.reload()
    } catch (err) {
      setMessage({ text: getErrorMessage(err, 'The verdict was not recorded'), error: true })
    } finally {
      setBusy(false)
    }
  }
  const count = model.verdicts.filter(v => !v.superseded_at).length
  if (!canGive && !model.error && model.verdicts.length === 0) return null
  return <details className="rca-verdicts" data-report-focus="rca-verdicts">
    <summary>Analyst verdicts{count > 0 ? ` (${count})` : ''}</summary>
    <p className="run-report-muted">What people say the cause was, kept with this revision of the analysis. A verdict changes nothing the analysis concluded.</p>
    {model.loading && <p role="status">Loading the verdicts…</p>}
    {model.error && <p className="run-report-error" role="alert">{model.error} <button type="button" className="btn btn-sm btn-ghost" onClick={model.reload}>Retry</button></p>}
    {model.verdicts.length > 0 && <ul aria-label="Verdicts">{model.verdicts.slice().reverse().map(v => <li key={v.id}>
      <strong>{v.text}</strong> · {v.author} · {formatRcaTime(v.created_at)}{v.superseded_at ? ' · replaced by a later verdict' : ''}
      {v.fault_start && <p>The fault was there from {formatRcaTime(v.fault_start)}{v.fault_end ? ` to ${formatRcaTime(v.fault_end)}` : ''}.</p>}
      {v.note && <p className="rca-verdict-note">{v.note}</p>}
    </li>)}</ul>}
    {canGive && <form className="rca-verdict-form" aria-label="Give a verdict" onSubmit={event => void submit(event)}>
      <label>About<select value={about} onChange={e => setAbout(e.target.value)}>
        {hypotheses.map(h => <option key={h.id} value={h.id}>{h.label}</option>)}
        <option value={NONE}>The analysis as a whole</option>
      </select></label>
      <label>Verdict<select value={chosen} onChange={e => setVerdict(e.target.value as RcaVerdictKind | '')}>
        <option value="">Choose a verdict</option>
        {choices.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </select></label>
      {other && <>
        <label>Actual cause<select value={signature} onChange={e => setSignature(e.target.value)}>
          <option value="">Not in this list</option>
          {SIGNATURES.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select></label>
        <label>Actual cause in words<input type="text" maxLength={170} value={cause} onChange={e => setCause(e.target.value)} /></label>
      </>}
      <label>Fault began, if known<ZoneOf value={start} /><input type="datetime-local" step="1" value={start} onChange={e => setStart(e.target.value)} /></label>
      <label>Fault ended, if known<ZoneOf value={end} /><input type="datetime-local" step="1" value={end} onChange={e => setEnd(e.target.value)} /></label>
      <label className="rca-verdict-wide">Note<textarea rows={2} maxLength={1000} value={note} onChange={e => setNote(e.target.value)} /></label>
      <button type="submit" className="btn btn-sm btn-secondary" disabled={!ready || busy}>{busy ? 'Recording…' : 'Record verdict'}</button>
    </form>}
    {message && <p className={message.error ? 'run-report-error' : 'run-report-muted'} role={message.error ? 'alert' : 'status'}>{message.text}</p>}
  </details>
}

// RcaAcceptance labels a hypothesis whose cause the project accepts, and lets a
// project administrator accept it for a time or raise it again.
export function RcaAcceptance({ hypothesis, projectId, testId, analysisId, canAccept, onChange }: {
  hypothesis: ReportRootCauseHypothesis
  projectId?: string
  testId: string
  analysisId: string
  canAccept: boolean
  onChange: () => void
}) {
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')
  const [until, setUntil] = useState(defaultExpiry)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const accepted = hypothesis.accepted
  const act = async (run: () => Promise<unknown>) => {
    setBusy(true)
    setError('')
    try {
      await run()
      setOpen(false)
      setReason('')
      setUntil(defaultExpiry())
      onChange()
    } catch (err) {
      setError(getErrorMessage(err, 'The change was not saved'))
    } finally {
      setBusy(false)
    }
  }
  const key = hypothesis.cause_key
  const offered = canAccept && projectId && key
  if (!accepted && !offered) return null
  return <div className="rca-acceptance">
    {accepted && <p><strong>Accepted cause:</strong> {rcaServerText(accepted.text, formatRcaTime)}</p>}
    {offered && <>
      {accepted && <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => void confirmRemoval(hypothesis.title).then(yes => { if (yes) void act(() => rcaVerdictsApi.removeAccepted(projectId, key)) })}>Stop accepting this cause</button>}
      <details open={open} onToggle={event => {
        const shown = event.currentTarget.open
        if (shown && !open && accepted) {
          setReason(accepted.reason)
          setUntil(toDatetimeLocal(accepted.expires_at))
        }
        setOpen(shown)
      }}>
        <summary>{accepted ? 'Change reason or expiry' : 'Accept this cause'}</summary>
        <p className="run-report-muted">In every run of the project it is labelled accepted, and no notification or attention list raises it, until the time you give. A breached SLA is still reported, and the analysis stays as it is.</p>
        <form className="rca-verdict-form" aria-label={`${accepted ? 'Change the acceptance of' : 'Accept'} ${hypothesis.title}`} onSubmit={event => {
          event.preventDefault()
          const at = fromDatetimeLocal(until)
          if (reason.trim() && at) void act(() => rcaVerdictsApi.accept(projectId, { cause_key: key, reason: reason.trim(), expires_at: at, test_id: testId, analysis_id: analysisId }))
        }}>
          <label>Reason<input type="text" required maxLength={170} value={reason} onChange={e => setReason(e.target.value)} /></label>
          <label>Accept until<ZoneOf value={until} /><input type="datetime-local" required value={until} onChange={e => setUntil(e.target.value)} /></label>
          <button type="submit" className="btn btn-sm btn-secondary" disabled={busy || !reason.trim() || !until}>{busy ? 'Saving…' : accepted ? 'Save change' : 'Accept'}</button>
        </form>
      </details>
    </>}
    {error && <p className="run-report-error" role="alert">{error}</p>}
  </div>
}

// RcaAcceptedCauses lists what the project accepts, found in this run or not, so
// that one can be raised again. It is read when opened, and again when accepted,
// what this run's hypotheses say of it, changes.
export function RcaAcceptedCauses({ projectId, canAccept, accepted, onChange }: { projectId: string; canAccept: boolean; accepted: string; onChange: () => void }) {
  const [open, setOpen] = useState(false)
  const [round, setRound] = useState(0)
  const [causes, setCauses] = useState<RcaAcceptedCause[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    rcaVerdictsApi.accepted(projectId, controller.signal).then(
      next => { if (!controller.signal.aborted) { setCauses(next || []); setError('') } },
      err => { if (!controller.signal.aborted) setError(getErrorMessage(err, 'Unable to load the accepted causes')) },
    )
    return () => controller.abort()
  }, [projectId, open, round, accepted])
  const remove = async (cause: RcaAcceptedCause) => {
    if (!await confirmRemoval(cause.place ? `${cause.title}: ${cause.place}` : cause.title)) return
    setBusy(true)
    try {
      await rcaVerdictsApi.removeAccepted(projectId, cause.cause_key)
      setRound(n => n + 1)
      onChange()
    } catch (err) {
      setError(getErrorMessage(err, 'The cause is still accepted'))
    } finally {
      setBusy(false)
    }
  }
  return <details className="rca-verdicts" data-report-focus="rca-accepted-causes" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Accepted causes of this project</summary>
    {!causes && !error && <p role="status">Loading the accepted causes…</p>}
    {error && <p className="run-report-error" role="alert">{error}</p>}
    {causes && (causes.length === 0
      ? <p className="run-report-muted">The project accepts no cause.</p>
      : <ul aria-label="Accepted causes">{causes.map(c => {
        const name = c.place ? `${c.title}: ${c.place}` : c.title
        return <li key={c.cause_key}>{!c.active && <RcaBadge tone="info">Expired</RcaBadge>} <strong>{name}</strong>. {rcaServerText(c.text, formatRcaTime)}{canAccept && <> <button type="button" className="btn btn-sm btn-ghost" disabled={busy} aria-label={`Remove ${name}`} onClick={() => void remove(c)}>Remove</button></>}</li>
      })}</ul>)}
  </details>
}
