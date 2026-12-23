import DialogLayer from './ux/DialogLayer'
import { dialogBackdropProps } from './dialogBackdropProps'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'

import { ApiError } from '../hooks/apiClient'
import { useTestApi } from '../hooks/api/useTestApi'
import { useSystemApi } from '../hooks/api/useSystemApi'
import { useModalDialog } from '../hooks/useModalDialog'
import { getErrorMessage } from '../utils/errorUtils'
import type { TestGroupRuntimeSettingsUpdateResult, TestGroupRuntimeSettingsView } from '../types'
import type { PartialRuntimeSettingsOverride, RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from '../types/runtimeSettings'
import type { ScriptConfig } from '../types/scripts'
import RuntimeSettingsGroupEditor from './RuntimeSettingsGroupEditor'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import {
  isFieldOverridden,
  isPartialRuntimeDraft,
  isRuntimeProtocolSectionApplicable,
  legacyRuntimeOverrideFields,
  RUNTIME_FIELD_SOURCE_LABEL,
  RUNTIME_PROTOCOL_OVERRIDE_SECTIONS,
  runtimeOverrideFieldPaths,
  runtimeRowCoversPath,
  sameRuntimeValue,
  type RuntimeFieldSource,
} from './runtimeSettingsModel'
import {
  changedRuntimeFieldKeys,
  COMMAND_CENTER_PATCH_FIELD_KEYS,
  EDITABLE_RUNTIME_FIELD_KEYS,
  effectiveRuntimeFieldValue,
  reapplyRuntimeEdits,
} from './groupRuntimeSettingsModel'
import { buildRuntimeSettingsDraft, sameRuntimeOverrideRow } from './scenarioDraftUtils'
import { discardGuardedClose } from './runtime-settings/discardGuardedClose'
import { normalizeRuntimeProtocol } from './runtime-settings/canonicalRuntimeTaxonomy'
import { formatScriptProtocolLabel } from './scriptEditorRuntimeSettingsModel'
import { PROTOCOL_OVERRIDE_TAB_LABELS } from './runtime-settings/protocolOverrideFieldSpecs'
import { describeEffectiveRuntimeSection, editorRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { scriptConfigFromSettings } from './runtime-settings/scriptConfigFromSettings'
import { MAX_TRANSACTION_SLA_ENTRIES } from './scriptTransactionSlaModel'
import { protocolCredentialFieldPaths } from './runtime-settings/protocolCredentialLeaves'
import { REDACTED_SECRET } from './runtime-settings/scenarioOverrideValues'
import {
  formatRuntimeDispositionLabel,
  formatRuntimeDispositionReason,
  runtimeDispositionSummaryText,
  summarizeImportedRuntimeDispositions,
  type ImportedRuntimeDispositions,
  type ImportedRuntimeFileSections,
} from './scriptEditorRuntimeSettingsModel'
import './TestHub.css'
import './ScriptEditor.css'
import './GroupRunSettingsDialog.css'

interface Props {
  testId: string
  groupName: string
  onClose: () => void
  onSaved: (result: TestGroupRuntimeSettingsUpdateResult) => void
  /** Where focus returns when the opener (the group menu item) has unmounted. */
  returnFocusSelector?: string
}

// As in the group editor's summary, a row that stands for one setting carries
// that setting's catalog label; a row for a section names the section.
const FIELD_SUMMARY_LABELS: Record<(typeof COMMAND_CENTER_PATCH_FIELD_KEYS)[number], string> = {
  results: 'Diagnostics',
  iterations: editorRuntimeFieldLabel('run_logic.iterations'),
  pacing: 'Pacing',
  think_time: 'Think time',
  error_handling: 'Error handling',
  browser: 'Browser device',
  log_level: editorRuntimeFieldLabel('log.level'),
  auto_transactions: editorRuntimeFieldLabel('run_logic.auto_transactions'),
  base_url: editorRuntimeFieldLabel('base_url'),
  log: 'Logging',
  run_logic: 'Run logic',
  http: 'HTTP transport',
  websocket:'WebSocket',
  web_runtime: 'Web runtime',
  browser_config: 'Browser config',
  browser_emulation: 'Browser emulation',
  java_vuser: 'Java VUser',
  transaction_sla: 'Transaction SLAs',
  soap: 'SOAP',
  kafka: PROTOCOL_OVERRIDE_TAB_LABELS.kafka,
  jms: PROTOCOL_OVERRIDE_TAB_LABELS.jms,
  eventhubs: PROTOCOL_OVERRIDE_TAB_LABELS.eventhubs,
  grpc: PROTOCOL_OVERRIDE_TAB_LABELS.grpc,
  database: PROTOCOL_OVERRIDE_TAB_LABELS.database,
  network: PROTOCOL_OVERRIDE_TAB_LABELS.network,
  appium: PROTOCOL_OVERRIDE_TAB_LABELS.appium,
  java_http: PROTOCOL_OVERRIDE_TAB_LABELS.java_http,
}

/** The protocol-scoped summary rows (SOAP and the native sections) a read-only
 *  view lists: the group's own protocol section, plus any section a layer sets. */
function summaryRowApplies(view: TestGroupRuntimeSettingsView, key: string): boolean {
  if (key === 'soap') {
    if (normalizeRuntimeProtocol(view.protocol) === 'soap') return true
  } else if ((RUNTIME_PROTOCOL_OVERRIDE_SECTIONS as readonly string[]).includes(key)) {
    if (isRuntimeProtocolSectionApplicable(key as (typeof RUNTIME_PROTOCOL_OVERRIDE_SECTIONS)[number], view.protocol)) return true
  } else {
    return true
  }
  return [view.effective_settings, view.runtime_settings, view.test_runtime_settings, view.script_settings]
    .some(layer => (layer as Record<string, unknown> | undefined)?.[key] !== undefined)
}

/** The override path a read-only summary row describes (compact aliases name a leaf; both browser keys read the browser section). */
function summaryRowPath(key: string): string {
  return SUMMARY_KEY_PATHS[key] ?? key
}

const SOAP_SUMMARY_CREDENTIAL_PATHS = ['ws_security.username_token.username', 'ws_security.username_token.password'] as const

function withoutSummaryPath(value: unknown, segments: string[]): unknown {
  if (value === null || typeof value !== 'object' || Array.isArray(value) || segments.length === 0) return value
  const [head, ...rest] = segments
  const record = value as Record<string, unknown>
  if (!(head in record)) return value
  const next = { ...record }
  if (rest.length === 0) {
    delete next[head]
  } else {
    const child = withoutSummaryPath(record[head], rest)
    if (child !== null && typeof child === 'object' && !Array.isArray(child) && Object.keys(child).length === 0) delete next[head]
    else next[head] = child
  }
  return next
}

function withoutMaskedSummaryLeaves(value: unknown): unknown {
  if (value === REDACTED_SECRET) return undefined
  if (Array.isArray(value)) return value.map(withoutMaskedSummaryLeaves)
  if (value === null || typeof value !== 'object') return value
  const out: Record<string, unknown> = {}
  for (const [key, entry] of Object.entries(value as Record<string, unknown>)) {
    const next = withoutMaskedSummaryLeaves(entry)
    if (next !== undefined) out[key] = next
  }
  return out
}

/** The read-only summary never shows a protocol section's credentials: the
 *  SOAP UsernameToken and each native section's credential leaves (and any
 *  masked leaf) are left out of the displayed value. */
function summaryValueWithoutCredentials(key: string, value: unknown): unknown {
  if (value === null || typeof value !== 'object') return value
  let paths: string[] = []
  if (key === 'soap') {
    paths = [...SOAP_SUMMARY_CREDENTIAL_PATHS]
  } else if ((RUNTIME_PROTOCOL_OVERRIDE_SECTIONS as readonly string[]).includes(key)) {
    const section = key as (typeof RUNTIME_PROTOCOL_OVERRIDE_SECTIONS)[number]
    paths = protocolCredentialFieldPaths({ [section]: value } as PartialRuntimeSettingsOverride, section)
      .map(path => path.slice(section.length + 1))
  } else {
    return value
  }
  let out = withoutMaskedSummaryLeaves(value)
  for (const path of paths) out = withoutSummaryPath(out, path.split('.'))
  return out
}

/** One summary row's effective value, in the shared read-only summary's words (labels, units, hidden credentials). */
function describeRuntimeValue(key: string, value: unknown): string {
  return describeEffectiveRuntimeSection(summaryRowPath(key), value) ?? '—'
}

/** Read-only view of the raw VuGen runtime settings the importer preserved on
 *  this group's script, with the per-key disposition the import recorded.
 *  Display is bounded (sections and rows-per-section); the Script Editor's
 *  imported-source panel remains the unabridged view. */
function ImportedRuntimeSourcePanel({ source }: { source: ImportedRuntimeSource }) {
  const summary = summarizeImportedRuntimeDispositions(source.dispositions)
  const fileNames = Object.keys(source.files).sort()
  const sections = fileNames.flatMap(fileName =>
    Object.keys(source.files[fileName]).sort().map(sectionName => ({
      fileName,
      sectionName,
      keys: Object.entries(source.files[fileName][sectionName]),
    })))
  const visibleSections = sections.slice(0, IMPORTED_SOURCE_SECTION_CAP)
  return (
    <details className="settings-section imported-runtime-file group-run-settings-imported">
      <summary className="section-toggle">
        <span>Imported source runtime settings</span>
        <span className="repository-status-pill imported-runtime-file-tag">
          {summary.total > 0
            ? runtimeDispositionSummaryText(summary)
            : `${fileNames.length} file${fileNames.length === 1 ? '' : 's'}`}
        </span>
      </summary>
      {visibleSections.map(({ fileName, sectionName, keys }) => {
        const visibleKeys = keys.slice(0, IMPORTED_SOURCE_ROW_CAP)
        return (
          <div key={`${fileName}-${sectionName}`} className="section-body imported-runtime-section">
            <h3 className="panel-title cell-mono imported-runtime-section-title">{fileName} · [{sectionName}]</h3>
            <div className="script-parameter-table-wrap imported-runtime-table-wrap">
              <table className="script-parameter-table imported-runtime-table group-run-settings-imported-table">
                <colgroup>
                  <col className="imported-runtime-col-key" />
                  <col className="imported-runtime-col-value" />
                  <col className="imported-runtime-col-disposition" />
                </colgroup>
                <tbody>
                  {visibleKeys.map(([key, value]) => {
                    const disposition = source.dispositions[fileName]?.[sectionName]?.[key]
                    return (
                      <tr key={key}>
                        <td className="cell-mono imported-runtime-key">{key}</td>
                        <td className="cell-mono imported-runtime-value">{value || '—'}</td>
                        <td>
                          <span
                            className={`repository-status-pill imported-runtime-disposition ${
                              disposition?.status === 'mapped'
                                ? 'healthy'
                                : disposition?.status === 'compatibility_only'
                                  ? 'warning'
                                  : disposition?.status === 'unclassified' || !disposition
                                    ? 'danger'
                                    : ''
                            }`}
                          >
                            {formatRuntimeDispositionLabel(disposition)}
                          </span>
                          {disposition?.reason && <small> {formatRuntimeDispositionReason(disposition.reason)}</small>}
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
            {keys.length > visibleKeys.length && (
              <p className="new-test-inline-note group-run-settings-imported-more">… {keys.length - visibleKeys.length} more keys in this section.</p>
            )}
          </div>
        )
      })}
      {sections.length > visibleSections.length && (
        <p className="new-test-inline-note group-run-settings-imported-more">
          … {sections.length - visibleSections.length} more sections not shown; open the script in the Script Editor for the full imported source.
        </p>
      )}
      {source.truncated && (
        <p className="new-test-inline-note group-run-settings-imported-more">
          This preview of the imported source is truncated to a safe size; open the original import review for the full source evidence.
        </p>
      )}
    </details>
  )
}

/** The canonical override path a summary key reads (compact aliases name a leaf). */
const SUMMARY_KEY_PATHS: Record<string, string> = {
  iterations: 'run_logic.iterations',
  auto_transactions: 'run_logic.auto_transactions',
  log_level: 'log.level',
  browser: 'browser',
  browser_config: 'browser',
}

/**
 * Whether a layer supplies a summary key: 'whole' when it supplies the key's value, 'part'
 * when the row lists only some paths inside it, or false. Both wire shapes go through the shared
 * row resolver: a partial row (override_fields) claims what it lists, and a v1 row lists every
 * section it carries whole (a compact alias names its leaf; a compact browser block, merged
 * field-wise by the backend, names the browser fields it sets).
 */
function runtimeLayerClaimsField(settings: RuntimeSettingsOverride | undefined, key: string): 'whole' | 'part' | false {
  if (!settings) return false
  const path = summaryRowPath(key)
  if (runtimeRowCoversPath(settings, path)) return 'whole'
  return isFieldOverridden(settings, path) ? 'part' : false
}

/** The script layer is a settings projection, not an override row: a key it carries is set. */
const SCRIPT_SETTINGS_KEYS: Record<string, readonly string[]> = {
  iterations: ['run_logic', 'iterations'],
  auto_transactions: ['run_logic', 'auto_transactions'],
  log_level: ['log', 'log_level'],
  browser: ['browser_config', 'browser'],
}

function scriptSettingsClaimField(settings: RuntimeSettingsOverride | undefined, key: string): boolean {
  if (!settings) return false
  const record = settings as unknown as Record<string, unknown>
  return (SCRIPT_SETTINGS_KEYS[key] ?? [key]).some(name => record[name] !== undefined)
}

/** The run's own runtime settings (the test row every group of this run inherits). */
const RUN_DEFAULT_LABEL = 'Run default'

/**
 * The editor's provenance labels with the run row named as this dialog's
 * editor names it, so the read-only table and the editable Summary tab name
 * the same layer the same way.
 */
const RUN_SOURCE_LABEL: Record<RuntimeFieldSource, string> = { ...RUNTIME_FIELD_SOURCE_LABEL, scenario: RUN_DEFAULT_LABEL }

/** Which layer supplies a summary key, in RUN_SOURCE_LABEL's words. */
function runtimeValueSource(view: TestGroupRuntimeSettingsView, key: string): { source: RuntimeFieldSource; label: string } {
  const layers: Array<[RuntimeSettingsOverride | undefined, RuntimeFieldSource]> = [
    [view.runtime_settings, 'group'],
    [view.test_runtime_settings, 'scenario'],
  ]
  for (const [settings, source] of layers) {
    const claim = runtimeLayerClaimsField(settings, key)
    if (claim === 'whole') return { source, label: RUN_SOURCE_LABEL[source] }
    // Some fields come from this layer, the rest from the layers below it.
    if (claim === 'part') return { source: 'mixed', label: `${RUN_SOURCE_LABEL[source]} (some fields)` }
  }
  return scriptSettingsClaimField(view.script_settings, key)
    ? { source: 'script', label: RUN_SOURCE_LABEL.script }
    : { source: 'engine', label: RUN_SOURCE_LABEL.engine }
}

/** The field keys the PATCH may name: the server's editable_fields when the view
 * carries them, else the dashboard's copy of the backend set. */
function patchFieldKeys(view: TestGroupRuntimeSettingsView): readonly string[] {
  return view.editable_fields && view.editable_fields.length > 0 ? view.editable_fields : COMMAND_CENTER_PATCH_FIELD_KEYS
}

const SHARED_EDITABLE_KEYS = new Set<string>(EDITABLE_RUNTIME_FIELD_KEYS)

const COMPACT_BROWSER_PATHS = new Set(['browser.headless', 'browser.device_profile', 'browser.touch_mode', 'browser.orientation'])

/** Mirrors overridePathBelongsToRuntimeField (pkg/api/runtime_overrides.go): the
 * override paths a PATCH field key takes from the request. */
function overridePathBelongsToField(path: string, field: string): boolean {
  const top = path.split('.')[0]
  if (top === 'browser') return field === 'browser_config' || (field === 'browser' && COMPACT_BROWSER_PATHS.has(path))
  if (field === top) return true
  if (field === 'iterations') return path === 'run_logic.iterations'
  if (field === 'log_level') return path === 'log.level'
  if (field === 'auto_transactions') return path === 'run_logic.auto_transactions'
  return false
}

function rowOverridePaths(row?: PartialRuntimeSettingsOverride): string[] {
  if (!row) return []
  return isPartialRuntimeDraft(row) ? runtimeOverrideFieldPaths(row) : legacyRuntimeOverrideFields(row)
}

/**
 * The PATCH field keys a save changes. A value change is not enough: the backend
 * takes a field's override paths from the request too (reconcileReplacedOverrideFields),
 * so resetting a field whose listed value equals what it inherits changes only
 * override_fields, and that reset must still name its field or the backend keeps
 * the stored path. The SOAP and native protocol sections are compared the same way.
 */
function changedGroupRuntimePatchFields(
  baseline: PartialRuntimeSettingsOverride | undefined,
  payload: PartialRuntimeSettingsOverride | undefined,
  candidateKeys: readonly string[],
): string[] {
  const changed = new Set(changedRuntimeFieldKeys(baseline, payload))
  // Every other key (SOAP, the native protocol sections, a key only the server
  // lists) is one section compared by value.
  for (const field of candidateKeys) {
    if (SHARED_EDITABLE_KEYS.has(field)) continue
    const before = (baseline as Record<string, unknown> | undefined)?.[field] ?? undefined
    const after = (payload as Record<string, unknown> | undefined)?.[field] ?? undefined
    if (!sameRuntimeValue(before, after)) changed.add(field)
  }
  if (isPartialRuntimeDraft(baseline) || isPartialRuntimeDraft(payload)) {
    const before = rowOverridePaths(baseline)
    const after = rowOverridePaths(payload)
    for (const field of candidateKeys) {
      const owned = (paths: string[]) => paths.filter(path => overridePathBelongsToField(path, field)).sort().join('\u0000')
      if (owned(before) !== owned(after)) changed.add(field)
    }
  }
  return candidateKeys.filter(field => changed.has(field))
}

interface ImportedRuntimeSource {
  files: Record<string, ImportedRuntimeFileSections>
  dispositions: ImportedRuntimeDispositions
  truncated?: boolean
}

const CONFLICT_MESSAGE = 'Runtime settings changed in another session. Reload settings to load the latest version; your edits are kept.'

const IMPORTED_SOURCE_ROW_CAP = 30
const IMPORTED_SOURCE_SECTION_CAP = 12

export default function GroupRuntimeSettingsDialog({ testId, groupName, onClose, onSaved, returnFocusSelector }: Props) {
  const api = useTestApi()
  const systemApi = useSystemApi()
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const closeButtonRef = useRef<HTMLButtonElement | null>(null)
  const draftRevisionRef = useRef('')
  const titleId = useId()
  const [view, setView] = useState<TestGroupRuntimeSettingsView | null>(null)
  const [engineDefaults, setEngineDefaults] = useState<ScriptConfig | undefined>()
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>()
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')
  const [conflict, setConflict] = useState(false)
  const [runtimeValidationError, setRuntimeValidationError] = useState<string | null>(null)

  // An edit not saved to the run yet, against the row the dialog loaded.
  const isDirty = () => Boolean(view?.editable && draft && !sameRuntimeOverrideRow(
    buildRuntimeSettingsPayload(draft),
    buildRuntimeSettingsPayload(buildRuntimeSettingsDraft(view.runtime_settings)),
  ))
  const guardedClose = discardGuardedClose(isDirty, onClose, 'Discard the runtime settings changes you have not saved to this run?')
  const requestClose = () => {
    if (saving) return
    guardedClose()
  }

  useModalDialog({
    dialogRef,
    initialFocusRef: closeButtonRef,
    onClose: saving ? undefined : requestClose,
    returnFocusSelector,
  })

  // preserveDraft refreshes the lifecycle view (editable flag, reason banner)
  // without discarding the user's in-progress edits or the visible error — used
  // after a failed save, where most errors (validation, review-blocked) are
  // retryable and resetting the form would throw the edits away.
  const loadView = useCallback((options?: { preserveDraft?: boolean }) => {
    const preserveDraft = options?.preserveDraft === true
    if (!preserveDraft) {
      setLoading(true)
      setError('')
      setConflict(false)
    }
    return api.getTestGroupRuntimeSettings(testId, groupName)
      .then(loaded => {
        if (preserveDraft) {
          if (draftRevisionRef.current && loaded.revision !== draftRevisionRef.current) {
            setConflict(true)
            setError(CONFLICT_MESSAGE)
          }
          // Refresh only lifecycle fields. In particular, never adopt a newer
          // revision while retaining the old draft: doing so would let a retry
          // overwrite the edit that produced that revision.
          setView(current => current
            ? {
                ...current,
                status: loaded.status,
                editable: loaded.editable,
                editable_reason: loaded.editable_reason,
              }
            : loaded)
          if (!draftRevisionRef.current) draftRevisionRef.current = loaded.revision
        } else {
          draftRevisionRef.current = loaded.revision
          setView(loaded)
          setDraft(buildRuntimeSettingsDraft(loaded.runtime_settings))
        }
        return loaded
      })
      .catch((loadError: unknown) => {
        if (!preserveDraft) {
          setError(getErrorMessage(loadError, 'Unable to load group runtime settings'))
        }
        return null
      })
      .finally(() => {
        if (!preserveDraft) setLoading(false)
      })
  }, [api, groupName, testId])

  useEffect(() => {
    let cancelled = false
    void loadView()
    systemApi.getConfigDefaults()
      .then(response => {
        if (!cancelled) setEngineDefaults(response.config)
      })
      .catch(() => {
        // Engine defaults only enrich the inheritance display; the dialog stays usable.
      })
    return () => {
      cancelled = true
    }
  }, [loadView, systemApi])

  const importedSource: ImportedRuntimeSource | null = useMemo(() => {
    const source = view?.imported_runtime_source
    if (!source?.files || Object.keys(source.files).length === 0) return null
    return {
      files: source.files,
      dispositions: source.dispositions || {},
      truncated: source.truncated,
    }
  }, [view])

  const editorGroups = useMemo(() => view
    ? [{
        name: view.group,
        scriptId: view.script_id || '',
        protocol: view.protocol,
        scriptConfig: scriptConfigFromSettings(view.script_settings),
        emittingTransactionNames: view.emitting_transaction_names?.slice(0, MAX_TRANSACTION_SLA_ENTRIES),
      }]
    : [], [view])

  const handleSave = useCallback(() => {
    if (!view || !draft) return
    const payload = { ...(buildRuntimeSettingsPayload(draft) || {}) }
    // runtime-row-v1-write-begin: the run view never sends env or redaction rules (edited in the scenario editor)
    delete payload.env
    delete payload.redaction_rules
    // runtime-row-v1-write-end
    // Their override_fields paths go too: a listed env.KEY sent without its
    // value is refused, and the PATCH keeps the stored env, redaction rules
    // and their paths for every field it does not replace.
    const partialPayload = payload as PartialRuntimeSettingsOverride
    if (partialPayload.override_fields) {
      partialPayload.override_fields = partialPayload.override_fields.filter(path => path !== 'env' && !path.startsWith('env.') && path !== 'redaction_rules')
    }
    // Round-trip the untouched baseline through the same draft -> payload
    // transform as the edited state so materialization artifacts (e.g. the
    // error-handling section splaying absent flags to explicit false) cancel
    // out instead of flagging phantom changes.
    const baseline = buildRuntimeSettingsPayload(buildRuntimeSettingsDraft(view.runtime_settings)) || {}
    const allowed = patchFieldKeys(view)
    const candidates = Array.from(new Set([...allowed, ...COMMAND_CENTER_PATCH_FIELD_KEYS]))
    const changedFields = changedGroupRuntimePatchFields(baseline as PartialRuntimeSettingsOverride, payload as PartialRuntimeSettingsOverride, candidates)
    // A change the server does not accept from the run view is reported, never
    // dropped from the PATCH while the save reports success.
    const refused = changedFields.filter(field => !allowed.includes(field))
    if (refused.length > 0) {
      setStatus('')
      setError(`These settings cannot be changed from the run view: ${refused.map(field => FIELD_SUMMARY_LABELS[field as keyof typeof FIELD_SUMMARY_LABELS] ?? field).join(', ')}. Undo those edits to save the rest.`)
      return
    }
    const fields = changedFields
    if (fields.length === 0) {
      setStatus('No changes to save.')
      return
    }
    setSaving(true)
    setError('')
    setStatus('')
    api.updateTestGroupRuntimeSettings(testId, view.group, {
      runtime_settings: payload as RuntimeSettingsOverride,
      fields,
      expected_revision: view.revision,
    })
      .then(result => {
        onSaved(result)
      })
      .catch((saveError: unknown) => {
        // A run that started while the dialog was open answers 409
        // not_editable: show that and refresh the lifecycle state rather
        // than calling it a revision conflict.
        if (saveError instanceof ApiError && saveError.code === 'not_editable') {
          setError('This run has started, so its runtime settings can no longer be edited.')
          void loadView({ preserveDraft: true })
          return
        }
        if (saveError instanceof ApiError && saveError.status === 409) {
          setConflict(true)
          setError(CONFLICT_MESSAGE)
          return
        }
        setError(getErrorMessage(saveError, 'Unable to save runtime settings'))
        // Refresh only the lifecycle state (the run may have started, flipping
        // the dialog read-only) while keeping the user's edits and the error.
        void loadView({ preserveDraft: true })
      })
      .finally(() => setSaving(false))
  }, [api, draft, loadView, onSaved, testId, view])

  // After a conflict: load the latest row and carry the user's edits onto it,
  // path by path, so Save writes them against the new revision.
  const reloadKeepingEdits = () => {
    const baseline = view ? buildRuntimeSettingsDraft(view.runtime_settings) : undefined
    const edited = draft
    void loadView().then(loaded => {
      if (!loaded?.editable || !edited) return
      const { draft: next, paths } = reapplyRuntimeEdits(baseline, edited, buildRuntimeSettingsDraft(loaded.runtime_settings))
      if (paths.length === 0) return
      setDraft(next ?? buildRuntimeSettingsDraft(undefined))
      setStatus(`Loaded the latest settings and kept your edits to ${paths.map(path => editorRuntimeFieldLabel(path)).join(', ')}. Review them and save again.`)
    })
  }

  const editable = Boolean(view?.editable)
  // The view carries the compiled settings whenever the run still has its compiled
  // script (the server reads a finished run's from its durable record).
  const compiledSettingsKnown = view?.effective_settings !== undefined && view?.effective_settings !== null

  return (
    <DialogLayer><div className="editor-dialog-backdrop group-run-settings-overlay" {...dialogBackdropProps(() => { if (!saving) requestClose() })}>
      <div
        ref={dialogRef}
        className="editor-dialog group-run-settings-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
      >
        <header className="editor-dialog-header group-run-settings-header">
          <div>
            <h2 id={titleId} className="panel-title">Runtime settings · {groupName}</h2>
            <p className="editor-dialog-subtitle">
              {view?.script_name ? `${view.script_name} · ` : ''}
              {view?.protocol ? `${formatScriptProtocolLabel(view.protocol)} · ` : ''}
              {view ? `run ${view.ref_key || view.test_id}` : 'Loading run details…'}
            </p>
          </div>
          <button ref={closeButtonRef} type="button" className="btn btn-ghost btn-sm" onClick={requestClose} disabled={saving}>
            Close
          </button>
        </header>

        {(Boolean(view && !editable) || error || status) && (
          <div className="editor-dialog-body group-run-settings-messages">
            {view && !editable && (
              <div className="settings-inline-warning group-run-settings-banner" role="note">
                Read-only: {view.editable_reason || 'the run has already started.'}
              </div>
            )}
            {error && <div className="settings-inline-error group-run-settings-error" role="alert">{error}</div>}
            {status && <div className="settings-inline-notice group-run-settings-status" role="status">{status}</div>}
          </div>
        )}

        <div className="editor-dialog-body group-run-settings-body">
          {loading && <p className="new-test-inline-note group-run-settings-loading">Loading group runtime settings…</p>}
          {!loading && view && editable && draft && (
            <RuntimeSettingsGroupEditor
              headingLevel="h3"
              draftScope={`command-center:${view.test_id}`}
              groups={editorGroups}
              focusedIndex={0}
              onFocusChange={() => {}}
              scenarioDefault={view.test_runtime_settings}
              engineDefaults={engineDefaults}
              overrides={[draft]}
              onChange={(_, next) => setDraft(next ?? buildRuntimeSettingsDraft(undefined))}
              onApplyToGroups={() => {}}
              onValidationChange={setRuntimeValidationError}
              title="Run overrides"
              description="Overrides for this run's group; unset fields inherit the run defaults, then the script default. Saved changes apply to this run only."
              overrideLabel={RUNTIME_FIELD_SOURCE_LABEL.group}
              scenarioDefaultLabel={RUN_DEFAULT_LABEL}
              hideApplyPanel
              // The run's PATCH refuses env and redaction_rules (both are dropped from it).
              editsEnvAndRedaction={false}
            />
          )}
          {!loading && view && !editable && !compiledSettingsKnown && (
            <p className="settings-inline-notice group-run-settings-unavailable" role="note" data-testid="group-run-settings-unavailable">
              The compiled runtime settings for this run are no longer available, so its effective values cannot be shown.
            </p>
          )}
          {!loading && view && !editable && compiledSettingsKnown && (
            <div className="script-parameter-table-wrap group-run-settings-summary">
              <table className="script-parameter-table" aria-label={`Effective runtime settings for ${view.group}`}>
                <thead>
                  <tr className="group-run-settings-summary-row header">
                    <th>Setting</th>
                    <th>Effective value</th>
                    <th>Source</th>
                  </tr>
                </thead>
                <tbody>
                  {COMMAND_CENTER_PATCH_FIELD_KEYS.filter(key => summaryRowApplies(view, key)).map(key => {
                    const effective = effectiveRuntimeFieldValue(view.effective_settings, key)
                    const source = runtimeValueSource(view, key)
                    return (
                      <tr key={key} className="group-run-settings-summary-row">
                        <td>{FIELD_SUMMARY_LABELS[key]}</td>
                        <td className="group-run-settings-value">{describeRuntimeValue(key, summaryValueWithoutCredentials(key, effective))}</td>
                        <td><span className={`runtime-source-badge source-${source.source} group-run-settings-source`}>{source.label}</span></td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}
          {!loading && view && importedSource && (
            <ImportedRuntimeSourcePanel source={importedSource} />
          )}
        </div>

        <footer className="settings-status-header group-run-settings-footer">
          <span className="setting-desc group-run-settings-footnote">
            {runtimeValidationError ? <span className="form-error" role="alert">{runtimeValidationError}</span> : editable
              ? 'Saved changes apply to this run only and are recorded in the post-run change history.'
              : compiledSettingsKnown ? 'Settings shown as configured for this run.' : ''}
          </span>
          <div className="action-parameter-editor-actions group-run-settings-actions">
            {conflict && (
              <button type="button" className="btn btn-secondary" onClick={reloadKeepingEdits} disabled={saving}>
                Reload settings
              </button>
            )}
            <button type="button" className="btn btn-secondary" onClick={requestClose} disabled={saving}>
              {editable ? 'Cancel' : 'Close'}
            </button>
            {editable && (
              <button type="button" className="btn btn-primary" onClick={handleSave} disabled={saving || loading || conflict || Boolean(runtimeValidationError)}>
                {saving ? 'Saving…' : 'Save to run'}
              </button>
            )}
          </div>
        </footer>
      </div>
    </div></DialogLayer>
  )
}
