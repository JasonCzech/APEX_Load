import { useEffect, useState } from 'react'

import { useApi } from '../../hooks/useApi'
import type { ApiCallOptions } from '../../hooks/api/requestOptions'
import type { RcaCauseStatus, RcaHistory as History, RcaHistoryFinding, RcaHistoryRun, RcaRevisionDiff } from '../../types/rca'
import RcaBadge from './RcaBadge'
import { formatRcaTime, rcaServerText, type RcaTone } from './rcaModel'

const STATUS: Record<RcaCauseStatus, { label: string; tone: RcaTone }> = {
  new: { label: 'New', tone: 'warning' },
  recurring: { label: 'Recurring', tone: 'danger' },
  resolved: { label: 'Resolved', tone: 'success' },
  unknown: { label: 'Not known', tone: 'info' },
}

// The runs a history tells of at first, and at most (Go rcaHistoryRuns and
// maxRCAHistoryRuns).
const MORE_RUNS = 50

const causeName = (cause: { title: string; place?: string }) => cause.place ? `${cause.title}: ${cause.place}` : cause.title

// useLoaded reads what a key names, once it is not null, and again when it
// changes; read is taken as it was then.
function useLoaded<T>(key: string | null, read: (options: ApiCallOptions) => Promise<T>) {
  const [state, setState] = useState<{ key?: string; value?: T; error?: string }>({})
  useEffect(() => {
    if (key === null) return
    const controller = new AbortController()
    read({ signal: controller.signal }).then(
      value => { if (!controller.signal.aborted) setState({ key, value }) },
      cause => { if (!controller.signal.aborted) setState({ key, error: cause instanceof Error && cause.message ? cause.message : 'It could not be read' }) },
    )
    return () => controller.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  return state.key === key ? { ...state, loading: false } : { loading: key !== null, value: undefined, error: undefined }
}

function Findings({ label, findings }: { label: string; findings: RcaHistoryFinding[] }) {
  if (findings.length === 0) return null
  return <ul aria-label={label}>{findings.map((f, i) => {
    const status = STATUS[f.status] || STATUS.unknown
    return <li key={`${f.cause_key}-${i}`}><RcaBadge tone={status.tone}>{status.label}</RcaBadge> <strong>{causeName(f)}</strong>. {f.status_text}{f.accepted ? ` ${rcaServerText(f.accepted.text, formatRcaTime)}` : ''}</li>
  })}</ul>
}

function Run({ run, testId }: { run: RcaHistoryRun; testId: string }) {
  const name = run.test_name || run.test_id
  return <li>
    <strong>{run.test_id === testId ? `This run (${name})` : name}</strong> · {formatRcaTime(run.started_at)}
    <p className="run-report-muted">{run.summary} {run.comparison}</p>
    <Findings label={`Causes in ${name}`} findings={run.found} />
    <Findings label={`No longer found in ${name}`} findings={run.gone} />
  </li>
}

function RevisionDiff({ diff }: { diff: RcaRevisionDiff }) {
  return <>
    <p>{diff.against ? `Revision ${diff.analysis.revision} against revision ${diff.against.revision}: ` : ''}{diff.summary}</p>
    {diff.hypotheses.length > 0 && <ul aria-label="Changed hypotheses">{diff.hypotheses.map((h, i) => <li key={`${h.cause_key}-${i}`}><strong>{causeName(h)}</strong>. {h.text}</li>)}</ul>}
    {diff.inputs.length > 0 && <><p>What the analyses read:</p><ul aria-label="Changed inputs">{diff.inputs.map((input, i) => <li key={i}>{input.text}</li>)}</ul></>}
    {diff.notes.map(note => <p key={note} className="run-report-muted" role="note">{note}</p>)}
  </>
}

// RcaHistory says whether a run's causes are new, came back or are gone since
// the last comparable run of its scenario, and what differs between
// two of the run's analyses, told from the older to the newer. It is read when opened, and all of it is the server's words.
export default function RcaHistory({ testId, analysisId, projectId, scenarioId }: { testId: string; analysisId: string; projectId?: string; scenarioId?: string }) {
  const api = useApi()
  const [open, setOpen] = useState(false)
  const [limit, setLimit] = useState<number | undefined>()
  const [against, setAgainst] = useState<{ of: string; id: string } | null>(null)
  const other = against?.of === analysisId ? against.id : ''
  const scenario = projectId && scenarioId ? { projectId, scenarioId } : null
  const history = useLoaded<History>(open && scenario ? JSON.stringify([scenario, testId, analysisId, limit]) : null, options => api.getRootCauseHistory(scenario!.projectId, scenario!.scenarioId, { run: testId, ...(limit ? { limit } : {}) }, options))
  // The other revisions of the run, and the shown one's own number, as read with
  // it. They stay to choose from while the next comparison is read.
  const [choices, setChoices] = useState<{ of: string; revision: number; revisions: NonNullable<RcaRevisionDiff['revisions']> } | null>(null)
  const known = choices?.of === analysisId ? choices : null
  // The server tells what the first analysis has that the second had not, so the
  // newer of the two is always the first, whichever is shown.
  const newer = known?.revisions.some(r => r.analysis_id === other && r.revision > known.revision)
  const [after, before] = newer ? [other, analysisId] : [analysisId, other]
  const diff = useLoaded<RcaRevisionDiff>(open ? JSON.stringify([testId, after, before]) : null, options => before ? api.getRootCauseRevisionDiff(testId, after, options, before) : api.getRootCauseRevisionDiff(testId, after, options))
  const read = diff.value
  useEffect(() => {
    if (read?.revisions && read.analysis.analysis_id === analysisId) setChoices({ of: analysisId, revision: read.analysis.revision, revisions: read.revisions })
  }, [analysisId, read])
  const others = known?.revisions || []
  const told = history.value
  const [current, ...earlier] = told?.runs || []
  return <details data-report-focus="rca-history" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Compared with other runs and revisions</summary>
    <h4>Runs of this scenario</h4>
    {!scenario && <p className="run-report-muted">This run belongs to no scenario, so there are no runs to compare its causes with.</p>}
    {history.loading && <p role="status">Loading the scenario's earlier causes…</p>}
    {history.error && <p className="run-report-error" role="alert">The scenario's history could not be read: {history.error}</p>}
    {told && <>
      {current?.test_id === testId && current.analysis_id !== analysisId && <p className="run-report-muted" role="note">The history tells this run by its latest analysis, revision {current.revision}, not the one shown.</p>}
      {current ? <ul className="rca-history"><Run run={current} testId={testId} /></ul> : <p>No run of this scenario has a completed analysis.</p>}
      <p>{told.last_good_text}{told.last_good && <> <strong>{told.last_good.test_name || told.last_good.test_id}</strong> · {formatRcaTime(told.last_good.started_at)}</>}</p>
      {told.causes.length > 0 && <div className="table-viewport-wrap"><table className="rca-table" data-table-pagination="off" aria-label="Causes across runs">
        <thead><tr><th scope="col">Cause</th><th scope="col">Found</th><th scope="col">{told.truncated ? 'First in these runs' : 'First'}</th><th scope="col">Last</th></tr></thead>
        <tbody>{told.causes.map(c => <tr key={c.cause_key}><th scope="row">{causeName(c)}{c.accepted ? ' (accepted)' : ''}</th><td>{c.text}</td><td>{formatRcaTime(c.first_found)}</td><td>{formatRcaTime(c.last_found)}</td></tr>)}</tbody>
      </table></div>}
      {earlier.length > 0 && <details><summary>Earlier runs ({earlier.length})</summary><ul className="rca-history">{earlier.map(run => <Run key={run.test_id} run={run} testId={testId} />)}</ul></details>}
      {told.truncated && <p className="run-report-muted" role="note">The scenario has analyzed runs older than these {told.runs.length}, in which a cause may have been found before.{!limit && <> <button type="button" className="btn btn-sm btn-ghost" onClick={() => setLimit(MORE_RUNS)}>Look at up to {MORE_RUNS} runs</button></>}</p>}
      {told.notes.map(note => <p key={note} className="run-report-muted" role="note">{note}</p>)}
    </>}
    <h4>Analyses of this run</h4>
    {(others.length > 1 || others.length === 1 && (other || !diff.value?.against)) && <label>Compare with <select value={other || diff.value?.against?.analysis_id || ''} onChange={event => setAgainst({ of: analysisId, id: event.target.value })}>
      {!other && !diff.value?.against && <option value="">Choose a revision</option>}
      {others.map(r => <option key={r.analysis_id} value={r.analysis_id}>Revision {r.revision}{r.completed_at ? ` · ${formatRcaTime(r.completed_at)}` : ''}</option>)}
    </select></label>}
    {diff.loading && <p role="status">Loading what changed between revisions…</p>}
    {diff.error && <p className="run-report-error" role="alert">The revisions could not be compared: {diff.error}</p>}
    {diff.value && <RevisionDiff diff={diff.value} />}
  </details>
}
