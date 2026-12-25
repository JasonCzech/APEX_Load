import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { request } from '../hooks/apiClient'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { ProjectAnalysisGates, ProjectAnalysisSettingsResponse } from '../types/rca'
import { formatDateTime } from '../utils/dateTime'
import { getErrorMessage } from '../utils/errorUtils'

interface Props {
  projectId: string
  projectName?: string
  // Project administrators change the settings; others read them.
  canEdit: boolean
  // onSaved receives the settings a save stored, so the page's copy of the
  // project stays current.
  onSaved?: (settings: ProjectAnalysisSettingsResponse['settings']) => void
}

type Flag = { group: 'root_cause'; key: keyof ProjectAnalysisGates['root_cause'] } | { group: 'business_keys'; key: keyof ProjectAnalysisGates['business_keys'] }

interface FlagRow {
  flag: Flag
  label: string
  description: string
  // env is the controller's environment list that turns the flag on for
  // the projects it names; without one only the project does.
  env?: string
}

const ROWS: FlagRow[] = [
  { flag: { group: 'root_cause', key: 'enabled' }, label: 'Compute root-cause analyses', description: 'Editors can analyze an archived run; analyses already saved stay readable when this is off.', env: 'APEXLOAD_RCA_V2_PROJECTS' },
  { flag: { group: 'root_cause', key: 'present' }, label: 'Show root cause in summaries and reports', description: 'Run summaries, Results, the dashboard, Command Center, Diagnostics and exported reports show the generated root cause. Run validity is shown either way.', env: 'APEXLOAD_RCA_V2_PRESENT_PROJECTS' },
  { flag: { group: 'root_cause', key: 'auto_analyze' }, label: 'Analyze every archived run automatically', description: 'An analysis is queued as soon as a run’s archive is finalized. Requested analyses still run first.', env: 'APEXLOAD_RCA_AUTO_ANALYZE_PROJECTS' },
  { flag: { group: 'root_cause', key: 'auto_enrich' }, label: 'Capture provider evidence when a run is archived', description: 'Freezes the monitor sources and datasets as they stand at archive time. After an analysis, the run\'s direct monitor sources are asked once more about the times it found, and the run is analyzed again.', env: 'APEXLOAD_RCA_AUTO_ENRICH_PROJECTS' },
  { flag: { group: 'root_cause', key: 'narrate' }, label: 'Let AI write up an analysis', description: 'When an editor asks, the analysis’s statements and the names in them go to the AI provider a system administrator configured, if policy allows it. Only a text in which every sentence passes a check against the analysis is shown.' },
  { flag: { group: 'business_keys', key: 'enabled' }, label: 'Allow business-key lookups', description: 'Approved business-key mappings digest values such as order IDs, and editors can find a run’s requests and logs by them.', env: 'APEXLOAD_BUSINESS_KEY_PROJECTS' },
]

const read = (gates: ProjectAnalysisGates, flag: Flag) => (flag.group === 'root_cause' ? gates.root_cause[flag.key] : gates.business_keys[flag.key])

function settingsPath(projectId: string) {
  return `/projects/${encodeURIComponent(projectId)}/analysis-settings`
}

// ProjectAnalysisSettingsPanel is Settings › Workspaces › Project analysis: the
// project's root-cause and business-key opt-ins. A flag the deployment turns
// on for the project is shown on and cannot be turned off here. Saves send
// the revision that was read, so a newer save is never overwritten.
export default function ProjectAnalysisSettingsPanel({ projectId, projectName, canEdit, onSaved }: Props) {
  const [current, setCurrent] = useState<ProjectAnalysisSettingsResponse | null>(null)
  const [draft, setDraft] = useState<ProjectAnalysisGates | null>(null)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')
  const [reloadKey, setReloadKey] = useState(0)
  const { runGuarded } = useNavigationGuardRunner()

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError('')
    request<ProjectAnalysisSettingsResponse>(settingsPath(projectId), { signal: controller.signal })
      .then(response => {
        if (controller.signal.aborted) return
        setCurrent(response)
        setDraft({ root_cause: { ...response.settings.root_cause }, business_keys: { ...response.settings.business_keys } })
      })
      .catch(err => { if (!controller.signal.aborted) setError(getErrorMessage(err, 'Unable to load the project’s analysis settings')) })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [projectId, reloadKey])

  const changed = Boolean(canEdit && current && draft && ROWS.some(row => read(draft, row.flag) !== read(current.settings, row.flag)))

  const toggle = (flag: Flag, value: boolean) => {
    setStatus('')
    setDraft(prev => {
      if (!prev) return prev
      if (flag.group === 'root_cause') return { ...prev, root_cause: { ...prev.root_cause, [flag.key]: value } }
      return { ...prev, business_keys: { ...prev.business_keys, [flag.key]: value } }
    })
  }

  const discard = useCallback(() => {
    if (!current) return
    setError('')
    setStatus('')
    setDraft({
      root_cause: { ...current.settings.root_cause },
      business_keys: { ...current.settings.business_keys },
    })
  }, [current])

  const save = useCallback(async (): Promise<boolean> => {
    if (!current || !draft || !canEdit) return false
    setSaving(true)
    setError('')
    setStatus('')
    try {
      const saved = await request<ProjectAnalysisSettingsResponse>(settingsPath(projectId), {
        method: 'PUT',
        body: JSON.stringify({ expected_revision: current.settings.revision, root_cause: draft.root_cause, business_keys: draft.business_keys }),
      })
      setCurrent(saved)
      setDraft({ root_cause: { ...saved.settings.root_cause }, business_keys: { ...saved.settings.business_keys } })
      setStatus(`Saved as revision ${saved.settings.revision}.`)
      onSaved?.(saved.settings)
      return true
    } catch (err) {
      const conflict = (err as { status?: number })?.status === 409
      setError(conflict ? 'These settings changed since you opened them. Reload to see the newest revision, then make your change again.' : getErrorMessage(err, 'Unable to save the project’s analysis settings'))
      return false
    } finally {
      setSaving(false)
    }
  }, [canEdit, current, draft, onSaved, projectId])

  const dirtyRef = useRef(changed)
  dirtyRef.current = changed
  const saveRef = useRef(save)
  saveRef.current = save
  const discardRef = useRef(discard)
  discardRef.current = discard
  const analysisGuard = useMemo<NavigationGuard>(() => ({
    id: `project-analysis-settings:${projectId}`,
    label: `Project analysis settings${projectName ? ` (${projectName})` : ''}`,
    isDirty: () => dirtyRef.current,
    save: () => saveRef.current(),
    discard: () => discardRef.current(),
  }), [projectId, projectName])
  useNavigationGuard(analysisGuard, changed)

  if (loading && !current) return <p role="status">Loading analysis settings…</p>
  if (!current || !draft) return <p className="settings-error-inline" role="alert">{error || 'Analysis settings are unavailable.'}</p>

  const rootCauseOn = draft.root_cause.enabled || current.forced_by_env.root_cause.enabled
  return (
    <div className="settings-subsection project-analysis-settings">
      <h3>Project analysis{projectName ? ` · ${projectName}` : ''}</h3>
      <p className="setting-desc">
        Root-cause analysis judges an archived run’s validity, finds where its series changed and ranks the likely causes. It runs on the controller from the run’s archive and monitor evidence.
        The CI validity gate is set in the project’s GitHub Actions policy, not here.
      </p>
      <div className="settings-group">
        {ROWS.map(row => {
          const forced = read(current.forced_by_env, row.flag)
          const value = forced || read(draft, row.flag)
          // Automatic analysis needs analyses to be computed.
          const needsRootCause = row.flag.group === 'root_cause' && row.flag.key === 'auto_analyze' && !rootCauseOn
          const id = `analysis-${row.flag.group}-${row.flag.key}`
          return (
            <div className="setting-row" key={id}>
              <label className="checkbox-label" htmlFor={id}>
                <input id={id} type="checkbox" checked={value} disabled={!canEdit || saving || forced || needsRootCause} onChange={event => toggle(row.flag, event.target.checked)} />
                <span className="setting-label">{row.label}</span>
              </label>
              {forced && <span className="setting-desc project-analysis-forced"><strong>On for this deployment.</strong> The controller’s <code>{row.env}</code> setting names this project, so it stays on here; a controller administrator changes that list.</span>}
              <span className="setting-desc">{needsRootCause ? `${row.description} Turn on computing analyses first.` : row.description}</span>
            </div>
          )
        })}
      </div>
      <p className="setting-desc">
        {current.settings.revision > 0
          ? `Revision ${current.settings.revision}${current.settings.updated_by ? ` by ${current.settings.updated_by}` : ''}${current.settings.updated_at ? ` · ${formatDateTime(current.settings.updated_at)}` : ''}.`
          : 'Not changed yet for this project. Only what the deployment turns on applies.'}
      </p>
      {!canEdit && <p className="settings-notice">A project administrator changes these settings.</p>}
      {error && <p className="settings-error-inline" role="alert">{error}</p>}
      {status && <p className="setting-desc" role="status">{status}</p>}
      <div className="settings-inline-actions">
        {canEdit && <button className="btn btn-primary" type="button" disabled={!changed || saving} onClick={() => void save()}>{saving ? 'Saving…' : 'Save analysis settings'}</button>}
        {canEdit && changed && <button className="btn btn-secondary" type="button" disabled={saving} onClick={discard}>Discard</button>}
        <button className="btn btn-ghost" type="button" disabled={saving} onClick={() => runGuarded(() => setReloadKey(key => key + 1))}>Reload</button>
      </div>
    </div>
  )
}
