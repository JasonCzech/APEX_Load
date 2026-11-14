import { useEffect, useMemo, useState } from 'react'

import { TestRunManifest, TestSummary } from '../types'
import type { StoredScript } from '../types/storedContent'
import { buildQueuedScenarioPreview, buildQueuedScenarioRows, QueuedScenarioPreview, QueuedScenarioRow, ScenarioScriptDetail } from './testExecutionScenarioModel'

export type ScenarioSnapshotSource = 'immutable_manifest' | 'stored_manifest' | 'retained_manifest' | 'summary'

interface ExecutionScenarioPreviewModel {
  scenarioSnapshot: TestSummary | null
  snapshotSource: ScenarioSnapshotSource
  queuedScenarioPreview: QueuedScenarioPreview
  queuedScenarioRows: QueuedScenarioRow[]
  snapshotLoading: boolean
  snapshotError: string
}

export function buildScenarioSnapshot(test: TestSummary | null, manifest: TestRunManifest | null): TestSummary | null {
  if (!test || !manifest) return test

  const initial = manifest.initial_configuration
  return {
    ...test,
    name: manifest.test_name || test.name,
    application_id: manifest.identity.application_id ?? test.application_id,
    release_id: manifest.identity.release_id ?? test.release_id,
    scenario_id: manifest.identity.scenario_id ?? test.scenario_id,
    project_id: manifest.identity.project_id ?? test.project_id,
    folder_id: manifest.identity.folder_id ?? test.folder_id,
    created_at: manifest.identity.created_at || test.created_at,
    duration: initial.duration ?? test.duration,
    total_vusers: initial.total_vusers ?? test.total_vusers,
    start_delay: initial.start_delay ?? test.start_delay,
    scenario_mode: initial.scenario_mode ?? test.scenario_mode,
    script_shakeout: initial.script_shakeout ?? test.script_shakeout,
    resource_baseline: initial.resource_baseline ?? test.resource_baseline,
    assignment: initial.assignment ?? test.assignment,
    goal_config: initial.goal_config ?? test.goal_config,
    runtime_settings: initial.runtime_settings ?? test.runtime_settings,
    groups: initial.groups ?? test.groups,
    // Operational state remains live so start blockers and queue status are
    // accurate. Configuration comes from the manifest when available, while
    // initial_configuration_provenance determines whether it is immutable.
    status: test.status,
  }
}

/** The run states the pre-start scenario preview renders for (TestExecutionScenarioPreview). */
const PREVIEW_STATUSES: ReadonlySet<string> = new Set(['QUEUED', 'PENDING', 'RESERVED', 'SHAKEOUT', 'SHAKEOUT_REVIEW'])

type ScriptLoader = (id: string) => Promise<StoredScript>

/**
 * The stored scripts behind a previewed run's groups, read once per script id. The preview
 * lays partial and v1 override rows over each script's own settings the way the controller
 * does, so without them a partial row would print defaults as values. A failed read leaves
 * that script's detail unknown (the preview then says which values it cannot show).
 */
function useQueuedScenarioScriptDetails(snapshot: TestSummary | null, getScript?: ScriptLoader): Record<string, ScenarioScriptDetail> {
  const [details, setDetails] = useState<Record<string, ScenarioScriptDetail>>({})
  const previewed = Boolean(snapshot && PREVIEW_STATUSES.has(snapshot.status))
  // One string key, so a new snapshot object with the same scripts does not read them again.
  const scriptKey = previewed
    ? Array.from(new Set((snapshot?.groups ?? []).map(group => group.script_id).filter((id): id is string => Boolean(id)))).sort().join('\n')
    : ''
  useEffect(() => {
    if (!getScript || !scriptKey) return undefined
    let cancelled = false
    for (const id of scriptKey.split('\n')) {
      void Promise.resolve()
        .then(() => getScript(id))
        .then(stored => {
          if (cancelled || !stored) return
          const detail: ScenarioScriptDetail = { id: stored.id || id, name: stored.name, protocol: stored.protocol, version: stored.version, script: stored.script as ScenarioScriptDetail['script'] }
          setDetails(current => ({ ...current, [id]: detail }))
        })
        .catch(() => { /* The preview reports the script's values as not exposed. */ })
    }
    return () => { cancelled = true }
  }, [getScript, scriptKey])
  return details
}

export function useExecutionScenarioPreviewModel(
  test: TestSummary | null,
  manifest: TestRunManifest | null,
  manifestLoading: boolean,
  manifestError: string,
  getScript?: ScriptLoader,
): ExecutionScenarioPreviewModel {
  const scenarioSnapshot = useMemo(() => buildScenarioSnapshot(test, manifest), [manifest, test])
  const scriptDetails = useQueuedScenarioScriptDetails(scenarioSnapshot, getScript)
  const queuedScenarioRows = useMemo(() => buildQueuedScenarioRows(scenarioSnapshot, scriptDetails), [scenarioSnapshot, scriptDetails])
  const queuedScenarioPreview = useMemo(() => buildQueuedScenarioPreview(scenarioSnapshot), [scenarioSnapshot])

  const snapshotSource: ScenarioSnapshotSource = !manifest
    ? 'summary'
    : manifest.initial_configuration_provenance?.immutable === true
      ? 'immutable_manifest'
      : manifest.initial_configuration_provenance?.source === 'stored_test_record'
        ? 'stored_manifest'
        : 'retained_manifest'

  return {
    scenarioSnapshot,
    snapshotSource,
    queuedScenarioPreview,
    queuedScenarioRows,
    snapshotLoading: manifestLoading,
    snapshotError: manifestError,
  }
}
