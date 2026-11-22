import { useContext, useEffect, useId, useRef, useState } from 'react'

import { request } from '../hooks/apiClient'
import { ProjectContext } from '../hooks/projectContext'
import type { Project } from '../types'

interface Props {
  project: Project
  // Editors may change the project's telemetry opt-ins.
  canEdit?: boolean
  onUpdated?: (project: Project) => void
}

function updateProjectTelemetryPolicy(projectID: string, clientRenderEvidence: boolean) {
  return request<Project>(`/projects/${encodeURIComponent(projectID)}/telemetry-policy`, {
    method: 'PUT',
    body: JSON.stringify({ client_render_evidence: clientRenderEvidence }),
  })
}

// Opt-in client render evidence (C5). When on, dashboard tabs viewing this
// project's live runs report how long each update took to render; the run
// shows it as an advisory browser render stage that never affects run health.
// The toggle saves at once through the telemetry-policy route, which changes
// nothing else in the project.
export default function ProjectTelemetryEvidenceCard({ project, canEdit = false, onUpdated }: Props) {
  const projectContext = useContext(ProjectContext)
  const checkboxId = useId()
  const projectIdRef = useRef(project.id)
  projectIdRef.current = project.id
  const enabled = Boolean(project.settings?.telemetry?.client_render_evidence)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')

  useEffect(() => {
    setBusy(false)
    setError('')
    setStatus('')
  }, [project.id])

  const toggle = async (next: boolean) => {
    const targetProjectId = project.id
    setBusy(true)
    setError('')
    setStatus('')
    try {
      const updated = await updateProjectTelemetryPolicy(targetProjectId, next)
      if (projectIdRef.current !== targetProjectId) return
      onUpdated?.(updated)
      setStatus('Saved.')
      // An open run view reads the opt-in from the shared project list.
      void projectContext?.refreshProjects().catch(() => undefined)
    } catch (cause) {
      if (projectIdRef.current !== targetProjectId) return
      setError(cause instanceof Error ? cause.message : 'Failed to update the project')
    } finally {
      if (projectIdRef.current === targetProjectId) {
        setBusy(false)
      }
    }
  }

  return (
    <div className="setting-row">
      <div className="setting-info">
        <label className="setting-label" htmlFor={checkboxId}>Client render evidence</label>
        <span className="setting-desc">
          Dashboard tabs viewing this project's live runs report how long each update took to render. Only visible tabs count, and the browser render stage is advisory: it never affects run health. Saves immediately.
        </span>
        {error && <span className="settings-error-inline" role="alert">{error}</span>}
        {status && <span className="setting-desc" role="status">{status}</span>}
      </div>
      <input
        id={checkboxId}
        type="checkbox"
        aria-label="Client render evidence"
        checked={enabled}
        disabled={!canEdit || busy}
        onChange={event => { void toggle(event.target.checked) }}
      />
    </div>
  )
}
