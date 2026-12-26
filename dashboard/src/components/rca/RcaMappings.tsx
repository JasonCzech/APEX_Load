import '../analysisPolicies/AnalysisPoliciesPanel.css'
import './RcaMappings.css'
import { useEffect, useRef, useState } from 'react'

import { ApiError } from '../../hooks/apiClient'
import { rcaMappingsApi } from '../../hooks/api/rcaMappingsApi'
import type { RcaMappingCandidate, RcaMappingCandidateRun, RcaMappingCandidates, RcaMappingDecision, RcaMappingDefinition } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'
import EmptyState from '../ux/EmptyState'
import LoadingState from '../ux/LoadingState'
import Notice from '../ux/Notice'
import { confirmAction } from '../ux/confirmAction'
import { rcaCandidateDecided, rcaCandidateGroups, rcaDecisionFor, rcaDecisionOverridden, rcaMappingDefinition, rcaMappingName, rcaMappingPair } from './rcaMappingsModel'
import { rcaMappingImpactText, rcaMappingTargetText } from './rcaModel'

type Verdict = RcaMappingDefinition['decision']

const VERB: Record<Verdict, string> = { approved: 'Approve', rejected: 'Reject' }

// entryNamed is the entry of a list, or its heading, that takes the focus for an ID.
const entryNamed = (root: HTMLElement | null, id: string) => Array.from(root?.querySelectorAll<HTMLElement>('[data-mapping-focus]') || []).find(el => el.dataset.mappingFocus === id)

// The runs whose newest analysis the controller looks at (Go rcaMappingCandidateRuns).
const CANDIDATE_RUNS = 50

const runName = (run: RcaMappingCandidateRun) => run.test_name || run.test_id

// Rerun is a run whose analysis read mappings that have changed since.
interface Rerun {
  run: RcaMappingCandidateRun
  state: 'offered' | 'requesting' | 'queued' | 'failed'
  analysisId?: string
  error?: string
  // linked is the mapping whose decision outdated it, for a run too old for the
  // controller to say whether it is outdated.
  linked?: RcaMappingCandidate
}

function candidateEffect(candidate: RcaMappingCandidate): string {
  const best = candidate.runs.find(run => run.impact?.length)
  const impact = best?.impact?.[0]
  const seen = `Seen in ${candidate.run_count} ${candidate.run_count === 1 ? 'run' : 'runs'}.`
  return best && impact ? `Approving would ${rcaMappingImpactText(impact)} in ${runName(best)}. ${seen}` : `Approving would change no hypothesis. ${seen}`
}

function Candidate({ candidate, linked, canEdit, busy, onDecide }: {
  candidate: RcaMappingCandidate
  linked: boolean
  canEdit: boolean
  busy: boolean
  onDecide: (decision: Verdict) => void
}) {
  const affected = candidate.runs.filter(run => run.impact?.length)
  const cut = candidate.run_count > candidate.runs.length ? `, among the ${candidate.runs.length} of ${candidate.run_count} runs it would help most` : ''
  const target = rcaMappingTargetText(candidate)
  return <li tabIndex={-1} data-mapping-focus={candidate.id} className={`rca-mapping-candidate${linked ? ' rca-mapping-focused' : ''}`} aria-label={`${candidate.dependency} is ${target}`}>
    <div className="rca-mapping-candidate-text">
      <strong>{target}</strong>
      <p>{candidateEffect(candidate)}</p>
      {affected.length > 0 && <details>
        <summary>Confidence before and after ({affected.length} {affected.length === 1 ? 'run' : 'runs'}{cut})</summary>
        <ul>{affected.map(run => <li key={run.test_id}>{runName(run)}: approving would {run.impact!.map(rcaMappingImpactText).join('; ')}</li>)}</ul>
      </details>}
    </div>
    {canEdit && <div className="settings-inline-actions">
      <button type="button" className="btn btn-sm btn-secondary" disabled={busy} aria-label={`Approve: ${candidate.dependency} is ${target}`} onClick={() => onDecide('approved')}>Approve</button>
      <button type="button" className="btn btn-sm btn-ghost" disabled={busy} aria-label={`Reject: ${candidate.dependency} is ${target}`} onClick={() => onDecide('rejected')}>Reject</button>
    </div>}
  </li>
}

// RcaMappings is where a project decides what its runs' dependencies are in
// monitoring: the undecided mappings recent analyses offered, those whose
// approval would raise confidence most first, and the decisions made. A pair
// has one decision, revised at the revision shown, so another person's
// change is reported rather than overwritten. An analysis uses the decisions
// in force when it was asked for, so the runs a decision affects are offered
// for analysis again. A mapping a report links to is shown even when the
// recent analyses no longer list it, until it is decided. Nothing can be decided
// while a list on screen is older than the last write, so a warning about what is
// already decided is never skipped.
export default function RcaMappings({ projectId, canEdit, linked }: { projectId: string; canEdit: boolean; linked?: RcaMappingCandidate }) {
  const [candidates, setCandidates] = useState<RcaMappingCandidates | null>(null)
  const [decisions, setDecisions] = useState<RcaMappingDecision[] | null>(null)
  const [loadError, setLoadError] = useState<{ off: boolean; message: string } | null>(null)
  const [reload, setReload] = useState(0)
  // readRound is the project and round the lists on screen were read for.
  const round = JSON.stringify([projectId, reload])
  const [readRound, setReadRound] = useState('')
  const stale = readRound !== round
  const [writing, setWriting] = useState(false)
  const busy = writing || stale
  // A notice without a text is of a saved decision: what is said of the runs it
  // affects is what the lists read after it say.
  const [notice, setNotice] = useState<{ tone: 'success' | 'warning' | 'error'; title: string; text?: string } | null>(null)
  const [reruns, setReruns] = useState<Rerun[]>([])
  const rootRef = useRef<HTMLDivElement>(null)
  // focusNext is what takes the focus once the lists are read again after a
  // decision: the first of these still listed, or else the section's heading.
  const focusNext = useRef<string[] | null>(null)
  const focusFirst = (ids: string[]) => {
    // Only the focus a disabled or removed button of these lists left behind, not
    // that of somebody who moved on while the decision was saved.
    const active = document.activeElement
    if (active && active !== document.body && !(rootRef.current?.contains(active) && active.closest('[data-mapping-focus]'))) return
    for (const id of ids) {
      const target = entryNamed(rootRef.current, id)
      if (target) return target.focus()
    }
  }
  useEffect(() => {
    const ids = focusNext.current
    focusNext.current = null
    if (ids) focusFirst(ids)
  }, [candidates])

  useEffect(() => {
    if (!projectId) return
    const controller = new AbortController()
    setLoadError(null)
    Promise.all([rcaMappingsApi.candidates(projectId, controller.signal), rcaMappingsApi.list(projectId, controller.signal)])
      .then(([offered, decided]) => {
        if (controller.signal.aborted) return
        setCandidates(offered)
        setDecisions(decided)
        setReadRound(round)
        // The controller says which runs are outdated: one asked for before the
        // newest decision has to be asked for again, and one whose decision was
        // undone does not.
        const outdated = new Set((offered.outdated || []).map(run => run.test_id))
        setReruns(current => current.filter(r => outdated.has(r.run.test_id)
          ? r.state !== 'queued'
          : r.state === 'requesting' || r.state === 'queued' || (r.linked && rcaCandidateDecided(decided, r.linked))))
      })
      .catch(err => {
        if (controller.signal.aborted) return
        setLoadError({ off: err instanceof ApiError && err.status === 409, message: getErrorMessage(err, 'Unable to load the mappings') })
      })
    return () => controller.abort()
  }, [projectId, round])

  // offerLinked adds the runs of the linked mapping, just decided, to those to
  // analyze again. One asked for before this decision needs asking again.
  const offerLinked = (linked: RcaMappingCandidate) => setReruns(current => {
    const ids = new Set(linked.runs.map(run => run.test_id))
    return [...current.filter(r => !ids.has(r.run.test_id)), ...linked.runs.map(run => ({ run, state: 'offered' as const, linked }))]
  })

  // changed says that another person changed the pair's decision since it was read,
  // and reads the lists again.
  const changed = (pair: RcaMappingDefinition, read: RcaMappingDecision | undefined, now: RcaMappingDecision[]): boolean => {
    const current = read ? now.find(d => d.id === read.id) : rcaDecisionFor(now, pair)
    if (current?.revision === read?.revision) return false
    setNotice({ tone: 'warning', title: 'The decision changed since it was loaded', text: `${pair.dependency}: ${current ? `it is now ${current.definition.decision}` : 'it has been deleted'}. Your change was not saved; review it below and try again.` })
    setReload(value => value + 1)
    return true
  }

  // write saves a decision about a pair, or deletes it. What stands is read again
  // before an approval, for another person may have approved a component of the
  // dependency since the lists were read. It resolves to what came of it:
  // the lists are read again unless nothing changed.
  const write = async (pair: RcaMappingDefinition, read: RcaMappingDecision | undefined, done: string, run: () => Promise<unknown>, approves: boolean): Promise<'saved' | 'changed' | 'kept'> => {
    if (approves) {
      const now = await rcaMappingsApi.list(projectId)
      if (changed(pair, read, now)) return 'changed'
      const other = now.find(d => d.id !== read?.id && d.definition.dependency === pair.dependency && d.definition.decision === 'approved')
      if (other && !await confirmAction(`${pair.dependency} is already approved as ${rcaMappingTargetText(other.definition)}. With both approved, the evidence of both is connected to every transaction that calls it. Approve ${rcaMappingTargetText(pair)} too?`, { title: 'Approve a second component', confirmLabel: 'Approve both' })) return 'kept'
    }
    try {
      await run()
    } catch (err) {
      // Another person's change of the decision is told from the controller's other
      // conflicts by what the pair's decision is now.
      const now = err instanceof ApiError && err.status === 409 ? await rcaMappingsApi.list(projectId).catch(() => null) : null
      if (now && changed(pair, read, now)) return 'changed'
      throw err
    }
    setNotice({ tone: 'success', title: done })
    setReload(value => value + 1)
    return 'saved'
  }
  const save = async (focus: string[], ...change: Parameters<typeof write>) => {
    setWriting(true)
    setNotice(null)
    focusNext.current = focus
    let came: Awaited<ReturnType<typeof write>> = 'kept'
    try {
      came = await write(...change)
    } catch (err) {
      setNotice({ tone: 'error', title: 'The decision was not saved', text: getErrorMessage(err, 'Unable to save the decision') })
    } finally {
      setWriting(false)
      // Nothing that was refused leaves its list, but its button was disabled.
      if (came === 'kept') focusNext.current = null
      if (came !== 'saved') focusFirst(focus)
    }
  }
  // after names the entries of a list from one on, and then the list's heading.
  const after = (ids: string[], id: string, heading: string) => [...ids.slice(ids.indexOf(id)), heading]

  const decide = (candidate: RcaMappingCandidate, decision: Verdict) => {
    const definition = rcaMappingDefinition(candidate, decision)
    const current = rcaDecisionFor(decisions || [], definition)
    return save(after(groups.flatMap(group => group.candidates.map(c => c.id)), candidate.id, 'undecided'), definition, current, `Mapping ${decision}`, async () => {
      await (current
        ? rcaMappingsApi.update(projectId, current, definition)
        : rcaMappingsApi.create(projectId, rcaMappingName(definition), definition))
      if (linkedOpen && candidate === linked) offerLinked(linked)
    }, decision === 'approved')
  }
  const revise = (current: RcaMappingDecision, decision: Verdict) => {
    const definition = { ...current.definition, decision }
    return save([current.id, 'decided'], definition, current, `Mapping ${decision}`, () => rcaMappingsApi.update(projectId, current, definition), decision === 'approved')
  }
  const remove = async (current: RcaMappingDecision) => {
    const accepted = await confirmAction(`Delete the decision that ${current.definition.dependency} ${current.definition.decision === 'approved' ? 'is' : 'is not'} ${rcaMappingTargetText(current.definition)}? It becomes undecided again.`, { title: 'Delete mapping decision', confirmLabel: 'Delete decision', destructive: true })
    if (accepted) await save(after((decisions || []).map(d => d.id), current.id, 'decided'), current.definition, current, 'Decision deleted', () => rcaMappingsApi.remove(projectId, current), false)
  }

  const analyzeAgain = async (targets: Rerun[]) => {
    const mark = (id: string, next: Partial<Rerun>) => setReruns(current => current.map(r => r.run.test_id === id ? { ...r, ...next } : r))
    setReruns(current => [...current, ...targets.filter(t => !current.some(r => r.run.test_id === t.run.test_id))])
    for (const { run } of targets) {
      mark(run.test_id, { state: 'requesting', error: undefined })
      try {
        const queued = await rcaMappingsApi.analyzeAgain(run)
        mark(run.test_id, { state: 'queued', analysisId: queued.analysis_id })
      } catch (err) {
        mark(run.test_id, { state: 'failed', error: getErrorMessage(err, 'Unable to start the analysis') })
      }
    }
  }

  const listed = candidates?.candidates || []
  // Its analysis may have given the same mapping another ID.
  const linkedListed = linked && listed.find(c => c.dependency === linked.dependency && c.target === linked.target)
  const linkedId = (linkedListed || linked)?.id
  const linkedOpen = linked && !linkedListed && !rcaCandidateDecided(decisions || [], linked)
  const groups = rcaCandidateGroups(linkedOpen ? [linked, ...listed] : listed)
  // The server knows the runs a decision outdated, so they are still listed when
  // this is opened again.
  const known = new Set(reruns.map(r => r.run.test_id))
  const listedRuns: Rerun[] = [...reruns, ...(candidates?.outdated || []).filter(run => !known.has(run.test_id)).map(run => ({ run, state: 'offered' as const }))]
  const waiting = listedRuns.filter(r => r.state === 'offered' || r.state === 'failed')
  const requesting = listedRuns.some(r => r.state === 'requesting')
  const loaded = candidates !== null && decisions !== null
  // Someone who has just decided it here knows.
  const gone = Boolean(linked && !notice && !linkedOpen && !linkedListed)
  // A link takes the focus to its mapping once, when the lists are first there.
  const linkFollowed = useRef<RcaMappingCandidate | undefined>(undefined)
  useEffect(() => {
    if (!loaded || stale || linkFollowed.current === linked) return
    linkFollowed.current = linked
    if (linkedId) entryNamed(rootRef.current, linkedId)?.focus()
  }, [linked, linkedId, loaded, stale])
  const savedText = `It counts once a run is analyzed again.${stale
    ? loadError ? ' The lists below could not be read again and do not show it yet.' : ''
    : waiting.length > 0 ? ' Recent runs analyzed with other decisions are listed below.' : requesting ? '' : ' No recent run has to be analyzed again for it.'}`

  return <div className="rca-mappings" ref={rootRef}>
    <p className="setting-desc">A mapping says what a run's dependency is in monitoring. Approve one only when both are the same thing: an approval connects that component's evidence to every transaction that calls the dependency.</p>
    {!canEdit && <p className="analysis-policy-note">Your role in this project can view mappings but not decide them.</p>}
    {notice && <Notice className="rca-mapping-notice" tone={notice.tone} title={notice.title}>{notice.text ?? savedText}</Notice>}
    {loadError && (loadError.off
      ? <Notice tone="info" title="Root-cause analyses are off">A project administrator turns them on in Settings › Workspaces › Project analysis.</Notice>
      : <Notice tone="error" title="Mappings could not be loaded" action={<button type="button" className="btn btn-secondary btn-sm" onClick={() => setReload(value => value + 1)}>Retry</button>}>{loadError.message}</Notice>)}
    {!loaded && !loadError && <LoadingState what="mappings" inline />}
    {loaded && stale && !loadError && <p className="analysis-policy-note" role="status">Reading the mappings again…</p>}

    {listedRuns.length > 0 && <section aria-label="Runs to analyze again" className="settings-subsection">
      <h4>Runs to analyze again</h4>
      <p className="analysis-policy-note">Their analyses were made before a decision about one of their dependencies.{(candidates?.analyses_read || 0) >= CANDIDATE_RUNS ? ` Only the latest ${CANDIDATE_RUNS} analyzed runs are looked at; analyze an older one again from its report.` : ''}</p>
      <ul className="rca-mapping-reruns">{listedRuns.map(({ run, state, analysisId, error }) => <li key={run.test_id}>
        <span>{runName(run)}{run.dependencies?.length ? <span className="run-report-muted"> · decided since: {run.dependencies.join(', ')}</span> : null}</span>
        {state === 'queued'
          ? <span role="status">Analysis queued. <a href={`#/report/${encodeURIComponent(run.test_id)}?section=diagnostics${analysisId ? `&analysis=${encodeURIComponent(analysisId)}` : ''}`}>Open analysis<span className="sr-only"> of {runName(run)}</span></a></span>
          : <button type="button" className="btn btn-sm btn-ghost" disabled={!canEdit || busy || state === 'requesting'} aria-label={`Analyze ${runName(run)} again`} onClick={() => void analyzeAgain([{ run, state }])}>{state === 'requesting' ? 'Starting…' : 'Analyze again'}</button>}
        {error && <span className="settings-error-inline" role="alert">{error}</span>}
      </li>)}</ul>
      {waiting.length > 1 && <button type="button" className="btn btn-sm btn-secondary" disabled={!canEdit || busy || requesting} onClick={() => void analyzeAgain(waiting)}>Analyze all {waiting.length} again</button>}
    </section>}

    {loaded && <>
      <section aria-label="Undecided mappings">
        <h4 tabIndex={-1} data-mapping-focus="undecided">Undecided ({candidates.candidates.length}{candidates.truncated ? '+' : ''})</h4>
        {linkedOpen && <p className="analysis-policy-note" role="note">The linked mapping is of a run the recent analyses below do not cover.</p>}
        {gone && <p className="analysis-policy-note" role="note">The linked mapping no longer awaits a decision.</p>}
        {(candidates.analyses_unjudged || 0) > 0 && <p className="analysis-policy-note" role="note">{candidates.analyses_unjudged} of {candidates.analyses_read} recent analyses have undecided mappings but do not say what approving them would do. Analyze those runs again to list them.</p>}
        {groups.length === 0
          ? <EmptyState compact title="No mapping awaits a decision." hint={candidates.analyses_read === 0 ? 'Mappings appear here once a run with monitoring is analyzed.' : `Read from the ${candidates.analyses_read === 1 ? 'latest analysis' : `latest ${candidates.analyses_read} analyzed runs`}.`} />
          : <ol className="rca-mapping-groups">{groups.map(group => <li key={group.dependency}>
            <h5>{group.dependency}</h5>
            {group.ambiguous && <p className="analysis-policy-note">Its name matches more than one component. Approve the one it is.</p>}
            <ul>{group.candidates.map(candidate => <Candidate key={candidate.id} candidate={candidate} linked={candidate.id === linkedId} canEdit={canEdit} busy={busy} onDecide={decision => void decide(candidate, decision)} />)}</ul>
          </li>)}</ol>}
        {candidates.truncated && <p className="analysis-policy-note" role="note">Only the {candidates.candidates.length} that would help most are listed; decide some to see the rest.</p>}
      </section>

      <section aria-label="Mapping decisions">
        <h4 tabIndex={-1} data-mapping-focus="decided">Decided ({decisions.length})</h4>
        {decisions.length === 0 ? <EmptyState compact title="No mapping has been decided." /> : (
          <div className="analysis-policy-table-wrap" tabIndex={0} role="region" aria-label="Mapping decisions table">
            <table className="analysis-policy-table" aria-label="Mapping decisions">
              <thead><tr><th scope="col">Dependency</th><th scope="col">Component</th><th scope="col">Decision</th><th scope="col">Revision</th>{canEdit && <th scope="col">Actions</th>}</tr></thead>
              <tbody>{decisions.map(row => {
                const overridden = rcaDecisionOverridden(decisions, row)
                const other: Verdict = row.definition.decision === 'approved' ? 'rejected' : 'approved'
                const pair = rcaMappingPair(row.definition)
                return <tr key={row.id} tabIndex={-1} data-mapping-focus={row.id}>
                  <td>{row.definition.dependency}</td>
                  <td>{rcaMappingTargetText(row.definition)}</td>
                  <td>{row.definition.decision === 'approved' ? 'Approved' : 'Rejected'}{overridden && <p className="analysis-policy-note">Has no effect: another decision approves this pair.</p>}</td>
                  <td>{row.revision}</td>
                  {canEdit && <td>
                    {!overridden && <button type="button" className="btn btn-ghost btn-sm" disabled={busy} aria-label={`${VERB[other]}: ${pair}`} onClick={() => void revise(row, other)}>{VERB[other]}</button>}
                    <button type="button" className="btn btn-ghost btn-sm" disabled={busy} aria-label={`Delete the decision: ${pair}`} onClick={() => void remove(row)}>Delete</button>
                  </td>}
                </tr>
              })}</tbody>
            </table>
          </div>
        )}
      </section>
    </>}
  </div>
}
