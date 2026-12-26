import '../analysisPolicies/AnalysisPoliciesPanel.css'
import './RcaMappings.css'
import { useEffect, useId, useRef, useState, type FormEvent } from 'react'

import { ApiError } from '../../hooks/apiClient'
import { rcaMetricKindsApi } from '../../hooks/api/rcaMappingsApi'
import { RCA_METRIC_KINDS } from '../../types/generated/rcaCatalog'
import type { MonitorSource } from '../../types/runMonitoring'
import type { RcaMetricKindDecision, RcaMetricKindDefinition } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'
import EmptyState from '../ux/EmptyState'
import LoadingState from '../ux/LoadingState'
import Notice from '../ux/Notice'
import { confirmAction } from '../ux/confirmAction'
import { clipRcaName } from './rcaMappingsModel'

// The controller's kind for a metric that is evidence of nothing.
const NONE = 'none'

const DELETED = 'An analysis no longer uses it once its run is analyzed again.'

const EMPTY = { source: '', metric: '', kind: '', polarity: '', bound: '', unit: '' }
type Draft = typeof EMPTY

const kindNamed = (name: string) => RCA_METRIC_KINDS.find(kind => kind.name === name)
const polarityText = (polarity: string | undefined) => polarity === 'lower_is_worse' ? 'Lower is worse' : 'Higher is worse'
const metricName = (definition: RcaMetricKindDefinition) => `${definition.metric} of ${definition.source_id}`

// decisionFor is the decision in force about a metric: of two that name it, the
// controller applies the one with the lowest ID.
function decisionFor(decisions: RcaMetricKindDecision[], metric: RcaMetricKindDefinition): RcaMetricKindDecision | undefined {
  return decisions.filter(d => d.definition.source_id === metric.source_id && d.definition.metric === metric.metric).sort((a, b) => a.id < b.id ? -1 : 1)[0]
}

function draftOf({ source_id, metric, kind, polarity, bound, unit }: RcaMetricKindDefinition): Draft {
  return { source: source_id, metric, kind, polarity: polarity || '', bound: bound === undefined ? '' : String(bound), unit: unit || '' }
}

function definitionOf(draft: Draft): RcaMetricKindDefinition {
  const judged = draft.kind !== NONE
  return {
    source_id: draft.source.trim(), metric: draft.metric.trim(), kind: draft.kind,
    ...(judged && draft.polarity ? { polarity: draft.polarity } : {}),
    ...(judged && draft.bound.trim() ? { bound: Number(draft.bound) } : {}),
    ...(draft.unit.trim() ? { unit: draft.unit.trim() } : {}),
  }
}

// RcaMetricKinds is where a project says what its sources' metrics measure,
// where neither a metric's declaration nor its name does. A metric has one
// decision: saving another revises it, at the revision shown, so another
// person's change is reported rather than overwritten.
export default function RcaMetricKinds({ projectId, canEdit }: { projectId: string; canEdit: boolean }) {
  const [decisions, setDecisions] = useState<RcaMetricKindDecision[] | null>(null)
  const [loadError, setLoadError] = useState<{ off: boolean; message: string } | null>(null)
  const [reload, setReload] = useState(0)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<{ tone: 'success' | 'warning' | 'error'; title: string; text: string } | null>(null)
  const [draft, setDraft] = useState<Draft>(EMPTY)
  const [editing, setEditing] = useState<RcaMetricKindDecision | null>(null)
  const kindRef = useRef<HTMLSelectElement>(null)
  const listId = useId()
  // The project's monitor sources; null when they could not be read, and then
  // nothing is said of what is typed.
  const [sources, setSources] = useState<MonitorSource[] | null>(null)
  useEffect(() => {
    setSources(null)
    if (!projectId || !canEdit) return
    const controller = new AbortController()
    Promise.resolve(rcaMetricKindsApi.sources(projectId, controller.signal))
      .then(read => { if (!controller.signal.aborted) setSources(Array.isArray(read) ? read : null) })
      .catch(() => { /* the fields still take what is typed */ })
    return () => controller.abort()
  }, [canEdit, projectId])

  useEffect(() => {
    if (!projectId) return
    const controller = new AbortController()
    setLoadError(null)
    rcaMetricKindsApi.list(projectId, controller.signal)
      .then(read => { if (!controller.signal.aborted) setDecisions(read) })
      .catch(err => { if (!controller.signal.aborted) setLoadError({ off: err instanceof ApiError && err.status === 409, message: getErrorMessage(err, 'Unable to load the decisions') }) })
    return () => controller.abort()
  }, [projectId, reload])

  const finish = () => {
    setEditing(null)
    setDraft(EMPTY)
  }

  // write saves a change of the decision read, and tells another person's change
  // of it from the controller's other refusals by what the metric's decision is
  // now.
  const write = async (about: RcaMetricKindDefinition, read: RcaMetricKindDecision | undefined, done: string, run: () => Promise<unknown>, text = 'An analysis uses it once its run is analyzed again.') => {
    setBusy(true)
    setNotice(null)
    try {
      await run()
      setNotice({ tone: 'success', title: done, text })
      // Deleting one decision leaves what is typed for another metric.
      if (text !== DELETED || editing?.id === read?.id) finish()
      setReload(value => value + 1)
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        try {
          const now = await rcaMetricKindsApi.list(projectId)
          const current = read ? now.find(d => d.id === read.id) : decisionFor(now, about)
          if (current?.revision !== read?.revision) {
            setDecisions(now)
            setEditing(null)
            setNotice({ tone: 'warning', title: 'The decision changed since it was loaded', text: `${metricName(about)}: ${current ? `it is now ${kindNamed(current.definition.kind)?.label || current.definition.kind}` : 'it has been deleted'}. Your change was not saved; review it below and try again.` })
            return
          }
        } catch { /* the refusal below still says what happened */ }
      }
      setNotice({ tone: 'error', title: 'The decision was not saved', text: getErrorMessage(err, 'Unable to save the decision') })
    } finally {
      setBusy(false)
    }
  }

  const save = (event: FormEvent) => {
    event.preventDefault()
    const definition = definitionOf(draft)
    const current = editing || decisionFor(decisions || [], definition)
    void write(definition, current, current ? 'Decision changed' : 'Decision saved', () => current
      ? rcaMetricKindsApi.update(projectId, current, definition)
      : rcaMetricKindsApi.create(projectId, clipRcaName(metricName(definition)), definition),
    // The controller learns a metric's unit from its values, not when this is saved.
    definition.bound !== undefined && definition.unit ? `An analysis uses it once its run is analyzed again, and the limit only if the metric is reported in ${definition.unit} or without a unit, when it is taken as given. One whose metric has another unit says so in its limitations.` : undefined)
  }
  const edit = (row: RcaMetricKindDecision) => {
    setNotice(null)
    setEditing(row)
    setDraft(draftOf(row.definition))
    kindRef.current?.focus()
  }
  const remove = async (row: RcaMetricKindDecision) => {
    const accepted = await confirmAction(`Delete the decision about what ${metricName(row.definition)} measures? It is read from its declaration or its name again.`, { title: 'Delete metric decision', confirmLabel: 'Delete decision', destructive: true })
    if (accepted) await write(row.definition, row, 'Decision deleted', () => rcaMetricKindsApi.remove(projectId, row), DELETED)
  }

  const field = (key: keyof Draft) => ({ value: draft[key], disabled: busy, onChange: (event: { target: { value: string } }) => setDraft(current => ({ ...current, [key]: event.target.value })) })
  const kind = kindNamed(draft.kind)
  const source = sources?.find(s => s.id === draft.source.trim())
  const named = sources?.filter(s => s.name.trim().toLowerCase() === draft.source.trim().toLowerCase()) || []
  const queries = source?.prometheus?.queries || []
  const replaces = !editing && draft.kind !== '' && decisionFor(decisions || [], definitionOf(draft))

  return <div className="rca-mappings">
    <p className="setting-desc">Say what a metric measures when an analysis reads it wrongly, or only by the keywords in its name. An analysis that read metrics by name alone lists them in its limitations.</p>
    {!canEdit && <p className="analysis-policy-note">Your role in this project can view these decisions but not make them.</p>}
    {notice && <Notice tone={notice.tone} title={notice.title}>{notice.text}</Notice>}
    {loadError && (loadError.off
      ? <Notice tone="info" title="Root-cause analyses are off">A project administrator turns them on in Settings › Workspaces › Project analysis.</Notice>
      : <Notice tone="error" title="The metric decisions could not be loaded" action={<button type="button" className="btn btn-secondary btn-sm" onClick={() => setReload(value => value + 1)}>Retry</button>}>{loadError.message}</Notice>)}
    {!decisions && !loadError && <LoadingState what="metric decisions" inline />}

    {decisions && <section aria-label="Metric decisions">
      {decisions.length === 0 ? <EmptyState compact title="No metric has been decided." /> : (
        <div className="analysis-policy-table-wrap" tabIndex={0} role="region" aria-label="Metric decisions table">
          <table className="analysis-policy-table" aria-label="Metric decisions">
            <thead><tr><th scope="col">Source</th><th scope="col">Metric</th><th scope="col">Measures</th><th scope="col">Worsens</th><th scope="col">Limit</th><th scope="col">Revision</th>{canEdit && <th scope="col">Actions</th>}</tr></thead>
            <tbody>{decisions.map(row => {
              const { definition } = row
              const own = kindNamed(definition.kind)
              return <tr key={row.id}>
                <td>{definition.source_id}</td>
                <td>{definition.metric}</td>
                <td>{own?.label || definition.kind}{decisionFor(decisions, definition)?.id !== row.id && <p className="analysis-policy-note">Has no effect: another decision names this metric.</p>}</td>
                <td>{definition.kind === NONE ? '—' : polarityText(definition.polarity || own?.polarity)}</td>
                <td>{definition.bound === undefined ? '—' : `${definition.bound} ${definition.unit || ''}`.trim()}</td>
                <td>{row.revision}</td>
                {canEdit && <td>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy} aria-label={`Change what ${metricName(definition)} measures`} onClick={() => edit(row)}>Change</button>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy} aria-label={`Delete the decision about ${metricName(definition)}`} onClick={() => void remove(row)}>Delete</button>
                </td>}
              </tr>
            })}</tbody>
          </table>
        </div>
      )}
    </section>}

    {decisions && canEdit && <form className="analysis-policy-editor" aria-label={editing ? 'Change a metric decision' : 'Decide what a metric measures'} onSubmit={save}>
      <h4>{editing ? `Change what ${metricName(editing.definition)} measures` : 'Decide what a metric measures'}</h4>
      <label className="settings-field">Source ID <input className="settings-input" required maxLength={256} readOnly={Boolean(editing)} list={`${listId}-sources`} {...field('source')} /></label>
      <datalist id={`${listId}-sources`}>{(sources || []).map(s => <option key={s.id} value={s.id}>{s.name}</option>)}</datalist>
      {sources && draft.source.trim() && !source && <p className="analysis-policy-note" role="note">{named.length > 0
        ? `This is a source's name. Give its ID: ${named.map(s => s.id).join(', ')}.`
        : 'No monitor source of this project has this ID, so the decision is used only if an imported dataset names this source.'}</p>}
      <label className="settings-field">Metric (for Prometheus, the query ID) <input className="settings-input" required maxLength={512} readOnly={Boolean(editing)} list={`${listId}-metrics`} {...field('metric')} /></label>
      <datalist id={`${listId}-metrics`}>{queries.map(q => <option key={q.id} value={q.id}>{q.name}</option>)}</datalist>
      {queries.length > 0 && draft.metric.trim() && !queries.some(q => q.id === draft.metric.trim()) && <p className="analysis-policy-note" role="note">{source!.name} has no query with this ID, so the decision will match nothing it collects now. Its query IDs: {queries.map(q => q.id).join(', ')}.</p>}
      <label className="settings-field">Measures <select ref={kindRef} className="settings-select" required {...field('kind')}>
        <option value="">Choose…</option>
        {RCA_METRIC_KINDS.map(k => <option key={k.name} value={k.name}>{k.label}</option>)}
      </select></label>
      {draft.kind !== NONE && <>
        <label className="settings-field">Worsens <select className="settings-select" {...field('polarity')}>
          <option value="">{kind ? `As usual for it (${polarityText(kind.polarity).toLowerCase()})` : 'As usual for it'}</option>
          <option value="higher_is_worse">Higher is worse</option>
          <option value="lower_is_worse">Lower is worse</option>
        </select></label>
        <label className="settings-field">Limit it cannot pass (optional) <input className="settings-input" type="number" min={0} step="any" {...field('bound')} /></label>
      </>}
      <label className="settings-field">Unit (optional) <input className="settings-input" maxLength={64} {...field('unit')} /></label>
      {draft.kind !== NONE && draft.bound.trim() !== '' && <p className="analysis-policy-note" role="note">The limit is not used if the metric is reported in another unit than this. A metric reported without a unit takes the limit as given, so give it on the metric&apos;s own scale. Leave the unit empty to give the limit in the metric&apos;s own unit.</p>}
      {replaces && <p className="analysis-policy-note" role="note">This metric has a decision, which saving replaces.</p>}
      <div className="settings-inline-actions">
        <button type="submit" className="btn btn-sm btn-primary" disabled={busy}>Save decision</button>
        {editing && <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={finish}>Cancel</button>}
      </div>
    </form>}
  </div>
}
