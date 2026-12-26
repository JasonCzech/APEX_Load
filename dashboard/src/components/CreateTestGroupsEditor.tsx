import { useEffect, useId, useRef, useState } from 'react'

import { LoadStageDraft, StoredScript, ScenarioDraftGroup, ScenarioMode, SystemInventoryGenerator } from '../types'
import type { RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from '../types/runtimeSettings'
import type { ScriptActionDefinition, ScriptConfig } from '../types/scripts'
import { useScriptApi } from '../hooks/api/useScriptApi'
import { useSystemApi } from '../hooks/api/useSystemApi'
import { useModalDialog } from '../hooks/useModalDialog'
import DialogLayer from './ux/DialogLayer'
import { dialogBackdropProps } from './dialogBackdropProps'
import RuntimeSettingsGroupEditor from './RuntimeSettingsGroupEditor'
import { collectScriptTransactionNames } from './scriptEditorRuntimeSettingsModel'
import { MAX_TRANSACTION_SLA_ENTRIES } from './scriptTransactionSlaModel'
import { DEFAULT_DRAFT_GROUP_VUSERS, sameRuntimeOverrideRow } from './scenarioDraftUtils'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { discardGuardedClose } from './runtime-settings/discardGuardedClose'
import {
  isFieldOverridden,
  isPartialRuntimeDraft,
  isRuntimeDraftEmpty,
  overrideFieldValue,
  runtimeDraftOwnsIterations,
  runtimeOverrideRowFromDraft,
  setOverrideField,
} from './runtimeSettingsModel'
import DurationField from './DurationField'
import GroupPlacementEditor from './GroupPlacementEditor'
import {
  clampGroupIntoObserverRoleSnapshot,
  clampVUsersForRole,
  enterDeviceObserverRoleSnapshot,
  leaveDeviceObserverRoleSnapshot,
  isObserverProtocol,
  maxVUsersForRole,
  observerMaxVUsers,
  restoreObserverRoleSnapshot,
  sameStageTargetValues,
  scaleGroupStagesToPeak,
  stagePeakVUsers,
  type ObserverRoleClampSnapshot,
} from './observerGroupModel'
import { deviceCountText, groupInitUnavailableNote, singleDeviceHeldStagesNote } from './deviceGroupModel'

interface Props {
  scenarioMode: ScenarioMode
  /** The groups as they run (draftAsRun): a device list sizes its group. */
  groups: ScenarioDraftGroup[]
  /** The same groups as authored, whose counts a role or script change records and restores. */
  authoredGroups?: ScenarioDraftGroup[]
  scripts: StoredScript[]
  onAddGroup: () => void
  onUpdateGroup: (index: number, patch: Partial<ScenarioDraftGroup>) => void
  onRemoveGroup: (index: number) => void
  availableTargets?: string[]
  generatorInventory?: SystemInventoryGenerator[]
  availableLabels?: Record<string, string[]>
  /** The test-wide runtime row: the scenario-default layer every group inherits. */
  testRuntimeSettings?: ScenarioRuntimeSettingsDraft
  /** Legacy GoalConfig.transaction_response_time_sla_ms from CreateTestModal. */
  legacyScenarioBlanketMs?: number
  /** Draft scope for the runtime editors' unsent-input recovery. */
  draftScope?: string
}

function scriptProtocol(scripts: StoredScript[], scriptId: string): string | undefined {
  return scripts.find((script) => script.id === scriptId)?.protocol
}

function isObserverScript(scripts: StoredScript[], scriptId: string): boolean {
  return isObserverProtocol(scriptProtocol(scripts, scriptId))
}

type ObserverClampSnapshot = ObserverRoleClampSnapshot<LoadStageDraft>

/**
 * The group patch a runtime editor change makes. A runtime iteration override and the compact
 * Iterations field are alternate representations of one setting, so when the edited row owns the
 * iteration the compact field shows the row's value (and is not sent on its own); a partial row that lists run_logic without its
 * iteration first adopts the compact value, so the row does not silently drop it.
 */
function groupRuntimePatch(group: ScenarioDraftGroup, next: ScenarioRuntimeSettingsDraft | undefined): Partial<ScenarioDraftGroup> {
  let runtimeSettings = next && !isRuntimeDraftEmpty(next) ? next : undefined
  // Only a compact value of its own (top level or typed) is adopted: one displayed from the row
  // (source 'runtime') that the row no longer lists was just reset and must not come back.
  if (runtimeSettings && isPartialRuntimeDraft(runtimeSettings) && group.iterations !== undefined
    && group.iterationPayloadSource !== 'runtime' && runtimeSettings.run_logic !== undefined && !isFieldOverridden(runtimeSettings, 'run_logic.iterations')) { // runtime-row-v1-write: presence of the listed section, paired with isFieldOverridden
    runtimeSettings = setOverrideField(runtimeSettings, 'run_logic.iterations', group.iterations)
  }
  if (runtimeSettings && runtimeDraftOwnsIterations(runtimeSettings)) {
    return { runtimeSettings, iterations: rowIterations(runtimeSettings), iterationPayloadSource: 'runtime' }
  }
  // The row no longer carries the iteration: a compact value displayed from it goes too, so a
  // reset to inherited is not re-pinned as a top-level iteration.
  if (group.iterationPayloadSource === 'runtime') {
    return { runtimeSettings, iterations: undefined, iterationPayloadSource: undefined }
  }
  return { runtimeSettings }
}

/** The iteration count a row that owns the iteration runs (undefined: the engine default). */
function rowIterations(runtimeSettings: ScenarioRuntimeSettingsDraft): number | undefined {
  const value = isPartialRuntimeDraft(runtimeSettings)
    ? overrideFieldValue(runtimeSettings, 'run_logic.iterations')
    : runtimeSettings.run_logic !== undefined ? runtimeSettings.run_logic.iterations : runtimeSettings.iterations // runtime-row-v1-write: a v1 row applies its run_logic whole
  return typeof value === 'number' ? value : undefined
}

/** A stored script carries its config only when the library returned the full definition. */
function scriptConfigOf(script?: StoredScript): ScriptConfig | undefined {
  return script?.script?.config
}

/** The script's init, actions and teardown, or undefined when only a summary is loaded. */
function scriptActionsOf(script?: StoredScript): ScriptActionDefinition[] | undefined {
  const definition = script?.script
  if (!definition) return undefined
  return [...(definition.init || []), ...(definition.actions || []), ...(definition.teardown || [])]
}

/**
 * The per-group runtime settings drawer: the shared group editor mounted on one group, with the
 * test-wide row as its scenario-default layer and the group's own script config (fetched when
 * the library list carries only summaries) so every inherited value is the real one. Edits are
 * partial rows written through the runtime settings model; Apply hands them to the group.
 */
function GroupRuntimeSettingsDrawer({ groups, scripts, index, testRuntimeSettings, legacyScenarioBlanketMs, draftScope, onApply, onClose }: {
  groups: ScenarioDraftGroup[]
  scripts: StoredScript[]
  index: number
  testRuntimeSettings?: ScenarioRuntimeSettingsDraft
  legacyScenarioBlanketMs?: number
  draftScope?: string
  onApply: (next: ScenarioRuntimeSettingsDraft | undefined) => void
  onClose: () => void
}) {
  const dialogRef = useRef<HTMLDivElement>(null)
  const { getScript } = useScriptApi()
  const { getConfigDefaults } = useSystemApi()
  const group = groups[index]
  const listed = scripts.find(script => script.id === group?.scriptId)
  const [fetchedConfig, setFetchedConfig] = useState<{ scriptId: string; config?: ScriptConfig; actions?: ScriptActionDefinition[]; emittingNames?: string[]; failed?: boolean }>()
  const [engineDefaults, setEngineDefaults] = useState<ScriptConfig | undefined>()
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(group?.runtimeSettings)
  const [touched, setTouched] = useState(false)
  const [runtimeValidationError, setRuntimeValidationError] = useState<string | null>(null)
  // Escape, the backdrop, Close and Cancel ask before dropping an edit the group does not have yet.
  const requestClose = discardGuardedClose(
    () => touched && !sameRuntimeOverrideRow(draft ? buildRuntimeSettingsPayload(draft) : undefined, group?.runtimeSettings ? buildRuntimeSettingsPayload(group.runtimeSettings) : undefined),
    onClose,
  )
  useModalDialog({ dialogRef, onClose: requestClose })
  const needsScriptFetch = Boolean(group?.scriptId && !scriptConfigOf(listed))
  useEffect(() => {
    if (!needsScriptFetch || !group?.scriptId) return undefined
    let cancelled = false
    const scriptId = group.scriptId
    getScript(scriptId)
      .then(full => {
        if (cancelled) return
        setFetchedConfig({
          scriptId,
          config: scriptConfigOf(full),
          actions: scriptActionsOf(full),
          emittingNames: full.script ? collectScriptTransactionNames(full.script).slice(0, MAX_TRANSACTION_SLA_ENTRIES) : undefined,
        })
      })
      .catch(() => { if (!cancelled) setFetchedConfig({ scriptId, failed: true }) })
    return () => { cancelled = true }
  }, [getScript, group?.scriptId, needsScriptFetch])
  useEffect(() => {
    let cancelled = false
    getConfigDefaults().then(res => { if (!cancelled) setEngineDefaults(res.config) }).catch(() => {})
    return () => { cancelled = true }
  }, [getConfigDefaults])
  if (!group) return null
  const scriptConfig = scriptConfigOf(listed) ?? (fetchedConfig?.scriptId === group.scriptId ? fetchedConfig.config : undefined)
  const scriptActions = scriptConfigOf(listed) ? scriptActionsOf(listed) : (fetchedConfig?.scriptId === group.scriptId ? fetchedConfig.actions : undefined)
  const scriptLoading = needsScriptFetch && fetchedConfig?.scriptId !== group.scriptId
  const scriptFailed = needsScriptFetch && fetchedConfig?.scriptId === group.scriptId && fetchedConfig.failed
  const label = group.name || `Group ${index + 1}`
  const editorGroups = groups.map((candidate, candidateIndex) => {
    const script = scripts.find(entry => entry.id === candidate.scriptId)
    const listedEmitting = script?.script ? collectScriptTransactionNames(script.script).slice(0, MAX_TRANSACTION_SLA_ENTRIES) : undefined
    return {
      name: candidate.name || `Group ${candidateIndex + 1}`,
      scriptId: candidate.scriptId,
      protocol: script?.protocol,
      scriptConfig: candidateIndex === index ? scriptConfig : scriptConfigOf(script),
      scriptActions: candidateIndex === index ? scriptActions : scriptActionsOf(script),
      emittingTransactionNames: candidateIndex === index ? (listedEmitting ?? fetchedConfig?.emittingNames) : listedEmitting,
    }
  })
  const overrides = groups.map((candidate, candidateIndex) => (candidateIndex === index ? draft : candidate.runtimeSettings))
  return (
    <DialogLayer><div className="modal-overlay create-test-group-runtime-overlay" {...dialogBackdropProps(requestClose)}>
      <div ref={dialogRef} className="modal modal-wide create-test-group-runtime-dialog" role="dialog" aria-modal="true" aria-labelledby="create-test-group-runtime-title" data-testid="create-test-group-runtime-dialog">
        <div className="modal-header">
          <h3 id="create-test-group-runtime-title">Runtime settings · {label}</h3>
          <button type="button" className="btn btn-secondary btn-sm" onClick={requestClose}>Close</button>
        </div>
        <div className="modal-form">
          {scriptLoading && <p className="groups-note" role="status">Loading the script's runtime settings…</p>}
          {scriptFailed && <p className="groups-note" role="alert">The script's own runtime settings could not be loaded, so inherited values show the scenario and engine defaults.</p>}
          <RuntimeSettingsGroupEditor
            draftScope={draftScope ? `${draftScope}:group:${index}` : undefined}
            title={`Runtime overrides · ${label}`}
            description="Overrides for this group only. Unset fields inherit the test overrides, then the script and engine defaults."
            hideApplyPanel
            hideGroupSelector
            groups={editorGroups}
            focusedIndex={index}
            onFocusChange={() => {}}
            scenarioDefault={runtimeOverrideRowFromDraft(testRuntimeSettings) as RuntimeSettingsOverride | undefined}
            scenarioDefaultLabel="Test override"
            legacyScenarioBlanketMs={legacyScenarioBlanketMs}
            legacyGroupBlanketMs={group.transactionResponseTimeSlaMs}
            engineDefaults={engineDefaults}
            overrides={overrides}
            onChange={(_, next) => { setTouched(true); setDraft(next) }}
            onApplyToGroups={() => {}}
            onValidationChange={setRuntimeValidationError}
          />
        </div>
        {runtimeValidationError && <p className="form-error" role="alert">{runtimeValidationError}</p>}
        <p className="groups-note" data-testid="runtime-dialog-staging-note">Apply keeps these overrides on the group. Nothing is saved until you submit the test.</p>
        <div className="modal-actions">
          <button type="button" className="btn btn-secondary" onClick={requestClose}>Cancel</button>
          <button type="button" className="btn btn-primary" disabled={Boolean(runtimeValidationError)} onClick={() => (touched ? onApply(draft) : onClose())}>Apply to group</button>
        </div>
      </div>
    </div></DialogLayer>
  )
}

export default function CreateTestGroupsEditor({
  scenarioMode,
  groups,
  authoredGroups = groups,
  scripts,
  onAddGroup,
  onUpdateGroup,
  onRemoveGroup,
  availableTargets,
  generatorInventory,
  availableLabels,
  testRuntimeSettings,
  legacyScenarioBlanketMs,
  draftScope,
}: Props) {
  const stagesNoteId = useId()
  const [runtimeGroupIndex, setRuntimeGroupIndex] = useState<number | null>(null)
  const [vuserDrafts, setVuserDrafts] = useState<Record<number, string>>({})
  // Preserves each staged group's pre-edit stage proportions while typing across
  // intermediate digits (e.g., 100 -> "" -> 200) so scaling never flattens stages to 1.
  const stageScalingBaselines = useRef(new Map<number, LoadStageDraft[]>())
  // Keyed by group index -- the same handle onUpdateGroup uses. Removing a
  // group shifts the indexes, so the map is dropped wholesale on removal.
  const observerClampSnapshots = useRef(new Map<number, ObserverClampSnapshot>())

  // The observer envelope is validated against a group's *peak* demand
  // (effectiveGroupVUsers), so switching into the role has to clamp the stage
  // targets as well as the group VUsers, or a staged group is left unsaveable
  // with no stage editor on this surface to repair it. Clamping is destructive
  // and rewrites the interior of the schedule, not just its peak, so record
  // what it overwrote.
  function clampGroupIntoObserverRole(idx: number, group: ScenarioDraftGroup): Partial<ScenarioDraftGroup> {
    const { patch, snapshot } = clampGroupIntoObserverRoleSnapshot(group, scriptProtocol(scripts, group.scriptId))
    if (snapshot) observerClampSnapshots.current.set(idx, snapshot)
    else observerClampSnapshots.current.delete(idx)
    return patch
  }

  // An Appium script drives one device per VUser, so its group starts as a one-device observer.
  function enterDeviceObserverRole(idx: number, group: ScenarioDraftGroup): Partial<ScenarioDraftGroup> {
    const { patch, snapshot } = enterDeviceObserverRoleSnapshot(group)
    if (snapshot) observerClampSnapshots.current.set(idx, snapshot)
    return patch
  }

  // previousProtocol is the script the group leaves, when its script changes: a group made a
  // one-device observer when it was created has no snapshot and returns to the default size.
  function restoreObserverClamp(idx: number, group: ScenarioDraftGroup, previousProtocol?: string): Partial<ScenarioDraftGroup> {
    const snapshot = observerClampSnapshots.current.get(idx)
    observerClampSnapshots.current.delete(idx)
    return previousProtocol === undefined
      ? restoreObserverRoleSnapshot(group, snapshot)
      : leaveDeviceObserverRoleSnapshot(group, snapshot, previousProtocol, DEFAULT_DRAFT_GROUP_VUSERS)
  }

  return (
    <div className="groups-section">
      <div className="groups-header">
        <div>
          <h4>{scenarioMode === 'goal_oriented' ? 'Script seed groups' : 'VUser groups'}</h4>
          {scenarioMode === 'goal_oriented' && (
            <p className="groups-note">Seed VUsers define the initial script distribution until goal-based autoscaling is implemented.</p>
          )}
        </div>
        <button type="button" className="btn btn-secondary btn-sm" onClick={onAddGroup}>
          + Add group
        </button>
      </div>

      {groups.map((group, idx) => {
      // A staged group's peak VUsers matches the highest target among its stages: editing
      // VUsers here scales positive stage targets proportionally via scaleGroupStagesToPeak
      // rather than locking the field.
      const stagePeak = stagePeakVUsers(group.stages)
      const vusersOwnedByStages = stagePeak > 0 && group.vusers === stagePeak
      const rawVUsersDraft = vuserDrafts[idx]
      const protocol = scriptProtocol(scripts, group.scriptId)
      const authored = authoredGroups[idx] ?? group
      // One device hides its group's stages; the draft still holds them, for when it runs more.
      const heldStages = Boolean(group.singleDevice && !group.stages?.length && authored.stages?.length)
      const heldStagesNoteId = heldStages ? `${stagesNoteId}-${idx}` : undefined
      const parsedDraftVUsers = rawVUsersDraft !== undefined ? Number(rawVUsersDraft) : undefined
      const draftVUsersInvalid = rawVUsersDraft !== undefined && (
        rawVUsersDraft.trim() === ''
        || !Number.isFinite(parsedDraftVUsers)
        || (parsedDraftVUsers ?? 0) < 1
      )
      return (
        <div key={idx} className="group-row">
          <div className="group-number">{idx + 1}</div>
          <div className="group-fields">
            <label>
              <span>Group name</span>
              <input
                type="text"
                value={group.name}
                onChange={(event) => onUpdateGroup(idx, { name: event.target.value })}
                placeholder={`Group ${idx + 1}`}
              />
            </label>
            <label>
              <span>Script</span>
              <select
                value={group.scriptId}
                onChange={(event) => {
                  const scriptId = event.target.value
                  const nextProtocol = scriptProtocol(scripts, scriptId)
                  const previousProtocol = scriptProtocol(scripts, group.scriptId)
                  const leavesObserver = group.role === 'observer' && !isObserverProtocol(nextProtocol)
                  stageScalingBaselines.current.delete(idx)
                  setVuserDrafts(current => {
                    if (!(idx in current)) return current
                    const rest = { ...current }
                    delete rest[idx]
                    return rest
                  })
                  onUpdateGroup(idx, {
                    scriptId,
                    ...(leavesObserver
                      ? { role: 'load' as const, ...restoreObserverClamp(idx, authored, previousProtocol ?? '') }
                      // Between Appium scripts a group keeps the role its author gave it.
                      : nextProtocol === 'appium' && previousProtocol !== 'appium' ? enterDeviceObserverRole(idx, authored) : {}),
                  })
                }}
                required
              >
                {scripts.length === 0 && <option value="">No scripts</option>}
                {scripts.map((script) => (
                  <option key={script.id} value={script.id}>
                    {script.name} ({script.protocol})
                  </option>
                ))}
              </select>
            </label>
            {group.deviceCount ? <label className="narrow">
              <span>VUsers</span>
              <input type="text" value={deviceCountText(group.deviceCount)} readOnly />
              <small>The device list sets this group’s VUsers: one per device.</small>
            </label> : <label className="narrow">
              <span>
                {scenarioMode === 'goal_oriented'
                  ? 'Seed VUsers'
                  : (stagePeak > 0 ? 'Peak VUsers (stage-derived)' : 'VUsers')}
              </span>
              <input
                type="number"
                value={rawVUsersDraft ?? String(group.vusers)}
                aria-invalid={draftVUsersInvalid ? true : undefined}
                aria-describedby={heldStagesNoteId}
                onChange={(event) => {
                  const raw = event.target.value
                  setVuserDrafts(current => ({ ...current, [idx]: raw }))
                  if (raw.trim() === '') return
                  const parsed = Number(raw)
                  if (!Number.isFinite(parsed) || parsed < 1) return
                  const nextVUsers = clampVUsersForRole(parsed, group.role, protocol, 1)
                  if (stagePeakVUsers(authored.stages) > 0 && authored.stages?.length) {
                    const baseline = stageScalingBaselines.current.get(idx) ?? authored.stages
                    if (!stageScalingBaselines.current.has(idx)) {
                      stageScalingBaselines.current.set(idx, authored.stages)
                    }
                    const scaledStages = scaleGroupStagesToPeak(baseline, nextVUsers)
                    const stagesChanged = !sameStageTargetValues(scaledStages, authored.stages)
                    onUpdateGroup(idx, {
                      vusers: nextVUsers,
                      ...(stagesChanged ? { stages: scaledStages } : {}),
                    })
                    return
                  }
                  onUpdateGroup(idx, { vusers: nextVUsers })
                }}
                onBlur={() => {
                  stageScalingBaselines.current.delete(idx)
                  setVuserDrafts(current => {
                    if (!(idx in current)) return current
                    const rest = { ...current }
                    delete rest[idx]
                    return rest
                  })
                }}
                min={1}
                max={maxVUsersForRole(group.role, protocol)}
                required
              />
              {group.deviceCountUnknown && <small>The run’s own script may list its devices, which this page cannot see. If it does, VUsers must equal their number.</small>}
              {stagePeak > 0 && (
                <small>
                  {vusersOwnedByStages
                    ? `Stage targets scale proportionally from this peak of ${stagePeak} VUsers.`
                    : `Staged group VUsers must match its peak stage target of ${stagePeak} VUsers; changing VUsers scales the stages proportionally.`}
                </small>
              )}
            </label>}
            <DurationField
              className="narrow"
              label="Ramp-up"
              value={group.rampUp}
              disabled={heldStages}
              describedBy={heldStagesNoteId}
              allowEmpty
              compact
              onChange={(value) => onUpdateGroup(idx, { rampUp: value })}
            />
            <DurationField
              className="narrow"
              label="Ramp-down"
              value={group.rampDown}
              disabled={heldStages}
              describedBy={heldStagesNoteId}
              allowEmpty
              compact
              onChange={(value) => onUpdateGroup(idx, { rampDown: value })}
            />
            <label className="narrow">
              <span>Iterations</span>
              <input
                type="number"
                value={group.iterations ?? ''}
                onChange={(event) => onUpdateGroup(idx, { iterations: event.target.value ? Number(event.target.value) : undefined })}
                min={1}
                placeholder="script"
              />
            </label>
            <label className="medium">
              <span>Initialization</span>
              <select
                value={group.initialization}
                onChange={(event) => onUpdateGroup(idx, { initialization: event.target.value as ScenarioDraftGroup['initialization'] })}
              >
                <option value="at_runtime">At runtime</option>
                <option value="at_once" disabled={Boolean(group.deviceCount || group.singleDevice)}>At once{groupInitUnavailableNote(group)}</option>
              </select>
            </label>
            <label className="medium">
              <span>Role</span>
              <select
                value={group.role || 'load'}
                onChange={(event) => {
                  const role = event.target.value as ScenarioDraftGroup['role']
                  stageScalingBaselines.current.delete(idx)
                  setVuserDrafts(current => {
                    if (!(idx in current)) return current
                    const rest = { ...current }
                    delete rest[idx]
                    return rest
                  })
                  onUpdateGroup(idx, {
                    role,
                    ...(role === 'observer'
                      ? clampGroupIntoObserverRole(idx, authored)
                      : restoreObserverClamp(idx, authored)),
                  })
                }}
                title="Observer canaries are small groups that measure what a person sees (a real browser reporting Web Vitals, or a real device driven through Appium) and stay pinned during goal-based scaling."
              >
                <option value="load">Load</option>
                <option value="observer" disabled={!isObserverScript(scripts, group.scriptId)}>
                  Observer canary{!isObserverScript(scripts, group.scriptId) ? ' (browser and Appium scripts only)' : ''}
                </option>
              </select>
              {group.role === 'observer' && !group.deviceCount && <small>Observer canaries are capped at {observerMaxVUsers(protocol)} VUsers.</small>}
            </label>
            {heldStages && <p id={heldStagesNoteId} className="groups-note group-stages-note" role="note">{singleDeviceHeldStagesNote('To remove them, edit the scenario and start a new run from it.')}</p>}
            <div className="group-placement-row">
              <GroupPlacementEditor
                assignment={group.assignment}
                onChange={assignment => onUpdateGroup(idx, { assignment })}
                availableTargets={availableTargets}
                generatorInventory={generatorInventory}
                availableLabels={availableLabels}
                protocol={scripts.find(script => script.id === group.scriptId)?.protocol}
                compact
                scope="group"
              />
            </div>
            <div className="group-runtime-settings-row">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                aria-label={`Runtime settings for ${group.name || `group ${idx + 1}`}`}
                data-testid={`create-test-group-${idx}-runtime-settings`}
                disabled={!group.scriptId}
                onClick={() => setRuntimeGroupIndex(idx)}
              >
                Runtime settings
              </button>
              {group.runtimeSettings && !isRuntimeDraftEmpty(group.runtimeSettings) && (
                <span className="group-runtime-overrides-pill" data-testid={`create-test-group-${idx}-runtime-overrides`}>Group overrides set</span>
              )}
            </div>
            {groups.length > 1 && (
              <button
                type="button"
                className="btn-remove"
                aria-label={`Remove ${group.name || `group ${idx + 1}`}`}
                onClick={() => {
                  // Removal renumbers every later group, so index-keyed
                  // snapshots and edit drafts would refer to the wrong group.
                  observerClampSnapshots.current.clear()
                  stageScalingBaselines.current.clear()
                  setVuserDrafts({})
                  onRemoveGroup(idx)
                }}
                title="Remove group"
              >
                x
              </button>
            )}
          </div>
        </div>
      )
      })}
      {runtimeGroupIndex !== null && groups[runtimeGroupIndex] && (
        <GroupRuntimeSettingsDrawer
          key={runtimeGroupIndex}
          groups={groups}
          scripts={scripts}
          index={runtimeGroupIndex}
          testRuntimeSettings={testRuntimeSettings}
          legacyScenarioBlanketMs={legacyScenarioBlanketMs}
          draftScope={draftScope}
          onClose={() => setRuntimeGroupIndex(null)}
          onApply={next => {
            const target = runtimeGroupIndex
            onUpdateGroup(target, groupRuntimePatch(groups[target], next))
            setRuntimeGroupIndex(null)
          }}
        />
      )}
    </div>
  )
}
