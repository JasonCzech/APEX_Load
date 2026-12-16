import { useEffect, useMemo, useState } from 'react'

import { TestGroupRuntimeSettingsView, TestRunManifest, TestSummary } from '../types'
import type { StoredScript } from '../types/storedContent'
import { scriptConfigFromSettings } from './runtime-settings/scriptConfigFromSettings'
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

  const initial = manifest.initial_configuration ?? {}
  const current = manifest.current_configuration ?? {}
  const immutable = manifest.initial_configuration_provenance?.immutable === true
  const hasManifestConfig = immutable || Object.keys(initial).length > 0 || Object.keys(current).length > 0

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
    goal_config: immutable
      ? initial.goal_config
      : hasManifestConfig
        ? (initial.goal_config ?? current.goal_config)
        : test.goal_config,
    runtime_settings: immutable
      ? initial.runtime_settings
      : hasManifestConfig
        ? (initial.runtime_settings ?? current.runtime_settings)
        : test.runtime_settings,
    groups: immutable
      ? (initial.groups ?? [])
      : hasManifestConfig
        ? (initial.groups ?? current.groups ?? test.groups)
        : test.groups,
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
 * The current library scripts behind a previewed run's groups, read once per script id. They
 * give the step counts and, when a group's queue-time copy cannot be read, the script settings
 * the preview lays partial and v1 override rows over (without them a partial row would print
 * defaults as values). A failed read leaves that script's detail unknown (the preview then says
 * which values it cannot show).
 */
function useQueuedScenarioScriptDetails(
  snapshot: TestSummary | null,
  getScript?: ScriptLoader,
  includeAllStatuses = false,
): Record<string, ScenarioScriptDetail> {
  const [details, setDetails] = useState<Record<string, ScenarioScriptDetail>>({})
  const previewed = Boolean(snapshot && (includeAllStatuses || PREVIEW_STATUSES.has(snapshot.status)))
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
          const detail: ScenarioScriptDetail = { id: stored.id || id, name: stored.name, protocol: stored.protocol, version: stored.version, source: 'library', script: stored.script as ScenarioScriptDetail['script'] }
          setDetails(current => ({ ...current, [id]: detail }))
        })
        .catch(() => { /* The preview reports the script's values as not exposed. */ })
    }
    return () => { cancelled = true }
  }, [getScript, scriptKey])
  return details
}

type GroupRuntimeSettingsLoader = (testId: string, group: string) => Promise<TestGroupRuntimeSettingsView>

/**
 * The script settings each previewed group runs with. The controller compiles a run's scripts
 * when it is queued and starts from that copy (groupSpecs), not from the library script as it
 * is now, so the preview lays its rows over that copy: the group runtime-settings view's
 * script_settings, the queue-time script before any override. Keyed by group name; a failed
 * read leaves that group to the current library script (the preview says so).
 */
function useQueuedScenarioRunScriptDetails(
  snapshot: TestSummary | null,
  getGroupRuntimeSettings?: GroupRuntimeSettingsLoader,
  includeAllStatuses = false,
): Record<string, ScenarioScriptDetail> {
  // Held with the run they belong to, so another run's groups of the same name never show.
  const [state, setState] = useState<{ testId: string; details: Record<string, ScenarioScriptDetail> }>({ testId: '', details: {} })
  const previewed = Boolean(snapshot?.id && (includeAllStatuses || PREVIEW_STATUSES.has(snapshot.status)))
  const testId = previewed ? snapshot?.id ?? '' : ''
  const groupKey = previewed
    ? Array.from(new Set((snapshot?.groups ?? []).map(group => group.name).filter(Boolean))).sort().join('\n')
    : ''
  useEffect(() => {
    if (!getGroupRuntimeSettings || !testId || !groupKey) return undefined
    let cancelled = false
    for (const name of groupKey.split('\n')) {
      void Promise.resolve()
        .then(() => getGroupRuntimeSettings(testId, name))
        .then(view => {
          const config = scriptConfigFromSettings(view?.script_settings)
          if (cancelled || !view || !config) return
          const detail: ScenarioScriptDetail = {
            id: view.script_id || '',
            name: view.script_name || '',
            protocol: view.protocol || '',
            source: 'run_snapshot',
            script: { config: config as NonNullable<ScenarioScriptDetail['script']>['config'] },
          }
          setState(current => ({ testId, details: { ...(current.testId === testId ? current.details : {}), [name]: detail } }))
        })
        .catch(() => { /* The preview falls back to the current library script. */ })
    }
    return () => { cancelled = true }
  }, [getGroupRuntimeSettings, testId, groupKey])
  return state.testId === testId ? state.details : NO_RUN_SCRIPT_DETAILS
}

const NO_RUN_SCRIPT_DETAILS: Record<string, ScenarioScriptDetail> = {}

export function useExecutionScenarioPreviewModel(
  test: TestSummary | null,
  manifest: TestRunManifest | null,
  manifestLoading: boolean,
  manifestError: string,
  getScript?: ScriptLoader,
  getGroupRuntimeSettings?: GroupRuntimeSettingsLoader,
  options?: { includeAllStatuses?: boolean },
): ExecutionScenarioPreviewModel {
  const includeAllStatuses = options?.includeAllStatuses === true
  const scenarioSnapshot = useMemo(() => buildScenarioSnapshot(test, manifest), [manifest, test])
  const scriptDetails = useQueuedScenarioScriptDetails(scenarioSnapshot, getScript, includeAllStatuses)
  const fetchedRunScriptDetails = useQueuedScenarioRunScriptDetails(scenarioSnapshot, getGroupRuntimeSettings, includeAllStatuses)
  const runScriptDetails = useMemo(() => {
    if (!manifest?.scripts?.length) return fetchedRunScriptDetails
    const merged: Record<string, ScenarioScriptDetail> = { ...fetchedRunScriptDetails }
    for (const item of manifest.scripts) {
      if (!merged[item.group_name] && item.script_config) {
        merged[item.group_name] = {
          id: item.script_id || '',
          name: item.script_name || '',
          protocol: item.protocol || '',
          version: item.script_version,
          source: 'run_snapshot',
          script: { config: item.script_config as NonNullable<ScenarioScriptDetail['script']>['config'] },
        }
      }
    }
    return merged
  }, [fetchedRunScriptDetails, manifest?.scripts])
  const queuedScenarioRows = useMemo(() => buildQueuedScenarioRows(scenarioSnapshot, scriptDetails, runScriptDetails), [scenarioSnapshot, scriptDetails, runScriptDetails])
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
