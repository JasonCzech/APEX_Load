import { lazy, Suspense, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'

const SharedAssetsDialog = lazy(() => import('./SharedAssetsDialog'))

import { useApi } from '../hooks/useApi'
import { useImportReviewRailHost } from './importRightRailState'
import LazyLoadBoundary from './LazyLoadBoundary'
import type { SharedDataPool } from '../types/dataPools'
import {
  type ImportPreviousInput,
  type SharedValueCandidate,
  type SharedValueDiff,
  type SharedValues,
} from '../types/scriptImports'
import { type ScriptDefinition } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { brunoInputBindingComplete, suggestedInputSecretName, unusedSecretName, type BrunoInputBinding } from './brunoReviewState'
import ImportInputSupply, { type SupplyMode } from './ImportInputSupply'
import { reachLabel, sharedValueNameError } from './sharedImportValueUtils'
import { type ReplacedImportSessions } from './protectedImportSession'
import './SharedImportValues.css'
import './ScriptImportReview.css'

interface Props {
  guided?: boolean
  groupRequirements?: boolean
  sharedValues: SharedValues
  // The whole import, not just the script currently on screen. A collection-wide
  // value spans every generated script, so the panel must hand all of them to
  // the apply endpoint and hand all of them back.
  //
  // Empty in collect mode, where the scripts never leave the server.
  scripts?: ScriptDefinition[]
  // Number of generated scripts the values will reach. Defaults to scripts.length;
  // collect-mode callers pass it explicitly because they hold no script bodies.
  scriptCount?: number
  // Collect mode is for importers whose artifacts never leave the server (Bruno).
  // There is nothing to send to the apply endpoint: the values ride along with
  // that importer's own commit request, which applies them server-side.
  collectOnly?: boolean
  onValuesChange?: (values: Record<string, string>) => void
  reviewGeneration?: string | number
  disabled?: boolean
  onApplyingChange?: (applying: boolean) => void
  /**
   * The project's data pools, offered when an input the source left unset is
   * read per virtual user. Without it the alias and column are typed.
   */
  loadDataPools?: () => Promise<SharedDataPool[]>
  /**
   * How the scripts a re-import updates supplied each input, by input name.
   * Each unset input starts from that choice.
   */
  previousInputs?: Record<string, ImportPreviousInput>
  projectId?: string
  secretReloadGeneration?: number
  /**
   * The protected import session of a single credential-free draft. The apply
   * replaces it with a session holding the same values and reports the new one
   * through onApplied; without a replacement the caller must drop it.
   */
  importSessionId?: string
  /**
   * The protected import sessions of a multi-script draft, by script position
   * ('' for a script without one). The apply replaces each with a session
   * holding the same values and reports them through onApplied.
   */
  importSessionIds?: readonly string[]
  onApplied?: (
    scripts: ScriptDefinition[],
    diffs: SharedValueDiff[],
    refreshed?: SharedValues,
    importDraftExpiresAt?: (string | null)[],
    replacedSession?: ReplacedImportSessions,
  ) => void
}

const kindLabels: Record<string, string> = {
  existing_parameter: 'From source',
  source_variable: 'Needs a value',
  repeated_literal: 'Repeated',
}

function initialValues(candidates: SharedValueCandidate[]): Record<string, string> {
  const values: Record<string, string> = {}
  for (const candidate of candidates) {
    values[candidate.id] = candidate.current_value ?? ''
  }
  return values
}

// Rows start unchecked. Applying rewrites every generated script, so it is an
// explicit operator decision rather than something that happens by default.
function initialSelection(): Record<string, boolean> {
  return {}
}

// {{secret.API_TOKEN}} → API_TOKEN.
function secretNameFromReference(reference: string | undefined): string {
  return /^\{\{secret\.([A-Z0-9_]{1,249})\}\}$/.exec(reference?.trim() ?? '')?.[1] ?? ''
}

// A re-import starts each unset input from how the scripts it updates supplied
// it: the same value for every user (checked, as the operator chose it before),
// or the same project secret, data pool column, or generated value.
function seedFromPrevious(
  candidates: SharedValueCandidate[],
  previous: Record<string, ImportPreviousInput> | undefined,
  projectSecrets: readonly string[] = [],
) {
  const values: Record<string, string> = {}
  const selected: Record<string, boolean> = {}
  const bindings: Record<string, BrunoInputBinding> = {}
  const chosen: string[] = []
  for (const candidate of candidates) {
    const input = previous?.[candidate.name]
    if (!input || candidate.kind !== 'source_variable') continue
    if (input.mode === 'value' && input.value) {
      values[candidate.id] = input.value
      selected[candidate.id] = true
    } else if (input.mode === 'data') {
      bindings[candidate.id] = { mode: 'data', alias: input.alias ?? '', column: input.column ?? '' }
    } else if (input.mode === 'generated') {
      const generator = input.generator === 'timestamp' || input.generator === 'digits' ? input.generator : 'uuid'
      bindings[candidate.id] = { mode: 'generated', generator, digits: input.digits }
    } else if (input.mode === 'secret') {
      const secret = secretNameFromReference(input.reference)
        || unusedSecretName(suggestedInputSecretName(candidate.name) || 'SECRET_VALUE', [...projectSecrets, ...chosen])
      chosen.push(secret)
      bindings[candidate.id] = { mode: 'secret', secret }
    }
  }
  return { values, selected, bindings }
}

function reconcileFallbackSecretBindings(
  current: Record<string, BrunoInputBinding>,
  candidates: SharedValueCandidate[],
  previous: Record<string, ImportPreviousInput> | undefined,
  touchedIds: ReadonlySet<string>,
  projectSecrets: readonly string[],
): Record<string, BrunoInputBinding> | null {
  const fallbackCandidates = candidates.filter(candidate => {
    if (candidate.kind !== 'source_variable' || touchedIds.has(candidate.id)) return false
    const earlier = previous?.[candidate.name]
    return earlier?.mode === 'secret' && !secretNameFromReference(earlier.reference)
  })
  if (fallbackCandidates.length === 0) return null
  const fallbackIds = new Set(fallbackCandidates.map(candidate => candidate.id))
  const chosen = Object.entries(current)
    .flatMap(([id, binding]) => !fallbackIds.has(id) && binding.mode === 'secret' && binding.secret ? [binding.secret] : [])
  let next: Record<string, BrunoInputBinding> | null = null
  for (const candidate of fallbackCandidates) {
    const existing = current[candidate.id]
    if (existing?.mode !== 'secret') continue
    const desired = unusedSecretName(
      suggestedInputSecretName(candidate.name) || 'SECRET_VALUE',
      [...projectSecrets, ...chosen],
    )
    chosen.push(desired)
    if (existing.secret !== desired) {
      next ??= { ...current }
      next[candidate.id] = { mode: 'secret', secret: desired }
    }
  }
  return next
}

export default function SharedImportValues({
  sharedValues,
  guided = false,
  groupRequirements = false,
  scripts = [],
  scriptCount,
  collectOnly = false,
  onValuesChange,
  reviewGeneration = 0,
  disabled = false,
  onApplyingChange,
  loadDataPools,
  previousInputs,
  projectId: projectIdProp,
  secretReloadGeneration = 0,
  importSessionId,
  importSessionIds,
  onApplied,
}: Props) {
  const headingId = useId()
  const api = useApi()
  const railHost = useImportReviewRailHost()
  const candidates = useMemo(() => (sharedValues.candidates ?? []).filter(candidate => !guided || candidate.kind !== 'source_variable'), [sharedValues.candidates, guided])
  const [values, setValues] = useState<Record<string, string>>(() => initialValues(candidates))
  const [selected, setSelected] = useState<Record<string, boolean>>(initialSelection)
  // Inputs the source left unset that each virtual user reads from a data pool
  // or generates, by candidate ID. Applied with the values, server-side.
  const [bindings, setBindings] = useState<Record<string, BrunoInputBinding>>({})
  const [pools, setPools] = useState<SharedDataPool[]>([])
  const [projectSecrets, setProjectSecrets] = useState<string[]>([])
  const [applying, setApplying] = useState(false)
  const [sharedAssetsSection, setSharedAssetsSection] = useState<'secrets' | 'test-data' | null>(null)
  const [appliedCount, setAppliedCount] = useState(0)
  // Scripts whose protected session the last apply could not replace.
  const [sourcesNotKept, setSourcesNotKept] = useState<string[]>([])
  const [search, setSearch] = useState('')
  const [reviewing, setReviewing] = useState(false)
  const [error, setError] = useState('')

  // Per-user supply is offered for unset inputs on the apply path; the pool
  // list is read only when such an input is on screen.
  const bindable = !guided && !collectOnly
  const onApplyingChangeRef = useRef(onApplyingChange)
  onApplyingChangeRef.current = onApplyingChange
  const onValuesChangeRef = useRef(onValuesChange)
  onValuesChangeRef.current = onValuesChange
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  // A new import or review generation resets the panel; a stale value carried
  // across would be applied to a tree it was never derived from.
  const touchedRef = useRef(new Set<string>())
  useEffect(() => {
    touchedRef.current = new Set()
    setValues(initialValues(candidates))
    setSelected(initialSelection())
    setBindings({})
    setApplying(false)
    onApplyingChangeRef.current?.(false)
    setAppliedCount(0); setReviewing(false)
    setError('')
  }, [bindable, candidates, reviewGeneration])

  // Inputs start from how the scripts a re-import updates supplied them. A
  // change in which scripts it updates re-seeds only the inputs the operator
  // has not touched since the reset.
  const previousInputsRef = useRef(previousInputs)
  previousInputsRef.current = previousInputs
  const projectSecretsRef = useRef(projectSecrets)
  projectSecretsRef.current = projectSecrets
  const bindingsRef = useRef(bindings)
  bindingsRef.current = bindings
  const previousKey = JSON.stringify(previousInputs ?? {})
  useEffect(() => {
    if (!bindable) return
    const seeded = seedFromPrevious(candidates, previousInputsRef.current, projectSecretsRef.current)
    const reseed = candidates.filter(candidate =>
      candidate.kind === 'source_variable' && !touchedRef.current.has(candidate.id))
    if (reseed.length === 0) return
    setValues(previous => {
      const next = { ...previous }
      for (const candidate of reseed) next[candidate.id] = seeded.values[candidate.id] ?? candidate.current_value ?? ''
      return next
    })
    setSelected(previous => {
      const next = { ...previous }
      for (const candidate of reseed) next[candidate.id] = seeded.selected[candidate.id] ?? false
      return next
    })
    setBindings(previous => {
      const next = { ...previous }
      for (const candidate of reseed) {
        if (seeded.bindings[candidate.id]) next[candidate.id] = seeded.bindings[candidate.id]
        else delete next[candidate.id]
      }
      return next
    })
    // What the panel shows changed, so an earlier apply no longer describes it.
    setAppliedCount(0); setReviewing(false)
  }, [bindable, candidates, reviewGeneration, previousKey])
  useEffect(() => {
    if (!bindable) return
    const changed = reconcileFallbackSecretBindings(
      bindingsRef.current,
      candidates,
      previousInputsRef.current,
      touchedRef.current,
      projectSecrets,
    ) !== null
    setBindings(previous => reconcileFallbackSecretBindings(
      previous,
      candidates,
      previousInputsRef.current,
      touchedRef.current,
      projectSecrets,
    ) ?? previous)
    if (changed) {
      setAppliedCount(0)
      setReviewing(false)
    }
  }, [bindable, candidates, projectSecrets])
  const needsInputs = bindable && candidates.some(candidate => candidate.kind === 'source_variable')
  // Without a loader the panel reads the pools of its scripts' project.
  const projectId = scripts.find(script => script.project_id)?.project_id || projectIdProp
  const listDataPools = typeof api.listDataPools === 'function' ? api.listDataPools : undefined
  const loadPools = useCallback(async () => {
    if (loadDataPools) return loadDataPools()
    if (!projectId || !listDataPools) return []
    return ((await Promise.resolve(listDataPools(projectId)))?.data_pools) || []
  }, [loadDataPools, listDataPools, projectId])
  useEffect(() => {
    if (!needsInputs) return
    let current = true
    loadPools().then(loaded => {
      if (current) setPools(loaded.filter(pool => !pool.archived_at))
    }).catch(() => undefined)
    return () => { current = false }
  }, [loadPools, needsInputs])
  // A credential input's suggested project secret avoids the names the
  // project already holds; the list is read only when such an input is shown.
  const needsSecretNames = needsInputs && (
    candidates.some(candidate => candidate.kind === 'source_variable' && candidate.credential_shaped)
    || Object.values(previousInputs ?? {}).some(input => input?.mode === 'secret')
  )
  const listProjectSecrets = typeof api.listProjectSecrets === 'function' ? api.listProjectSecrets : undefined
  const loadedSecretsProjectIdRef = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (!needsSecretNames || !projectId || !listProjectSecrets) {
      loadedSecretsProjectIdRef.current = undefined
      setProjectSecrets(previous => previous.length === 0 ? previous : [])
      return
    }
    if (loadedSecretsProjectIdRef.current !== projectId) {
      loadedSecretsProjectIdRef.current = undefined
      setProjectSecrets(previous => previous.length === 0 ? previous : [])
    }
    let current = true
    Promise.resolve(listProjectSecrets(projectId)).then(response => {
      if (!current) return
      loadedSecretsProjectIdRef.current = projectId
      setProjectSecrets((response?.secrets || []).map(secret => secret.name))
    }).catch(() => {
      if (!current) return
      loadedSecretsProjectIdRef.current = undefined
      setProjectSecrets(previous => previous.length === 0 ? previous : [])
    })
    return () => { current = false }
  }, [listProjectSecrets, needsSecretNames, projectId, secretReloadGeneration])

  // Collect mode has no apply step, so the caller needs the current selection
  // continuously — it is carried on that importer's own commit request.
  useEffect(() => {
    if (!collectOnly) return
    const collected: Record<string, string> = {}
    for (const candidate of candidates) {
      if (!selected[candidate.id]) continue
      const value = (values[candidate.id] ?? '').trim()
      if (value !== '') collected[candidate.id] = value
    }
    onValuesChangeRef.current?.(collected)
  }, [candidates, collectOnly, selected, values])

  if (candidates.length === 0) return null

  const editable = candidates
  const hasRequiredInputs = candidates.some(candidate => candidate.kind === 'source_variable')
  const selectedIds = editable
    .filter(candidate => !bindings[candidate.id] && selected[candidate.id] && (values[candidate.id] ?? '').trim() !== '')
    .map(candidate => candidate.id)
  const boundIds = candidates
    .filter(candidate => bindable && candidate.kind === 'source_variable' && brunoInputBindingComplete(bindings[candidate.id]))
    .map(candidate => candidate.id)
  const nameErrors = new Map(
    editable
      .filter(candidate => selected[candidate.id])
      .map(candidate => [candidate.id, sharedValueNameError(candidate.name)] as const)
      .filter(([, message]) => message !== ''),
  )
  const canApply = selectedIds.length + boundIds.length > 0 && nameErrors.size === 0 && !applying && !disabled
  const affectedScriptCount = scriptCount ?? scripts.length

  const toggle = (candidate: SharedValueCandidate) => {
    if (applying || disabled) return
    touchedRef.current.add(candidate.id)
    setSelected(previous => ({ ...previous, [candidate.id]: !previous[candidate.id] }))
    setAppliedCount(0); setReviewing(false)
  }

  const setValue = (candidate: SharedValueCandidate, value: string) => {
    touchedRef.current.add(candidate.id)
    setValues(previous => ({ ...previous, [candidate.id]: value }))
    // Typing a value is intent to use it; requiring a separate checkbox click
    // after filling the field would be a pointless second step.
    setSelected(previous => ({ ...previous, [candidate.id]: value.trim() !== '' }))
    setAppliedCount(0); setReviewing(false)
  }

  const setMode = (candidate: SharedValueCandidate, mode: SupplyMode) => {
    touchedRef.current.add(candidate.id)
    setBindings(previous => {
      const next = { ...previous }
      if (mode === 'value') delete next[candidate.id]
      else if (mode === 'secret') {
        // The secret the scripts it updates read, else one named after the
        // input that no other credential, in the project or this panel, uses.
        const earlier = previousInputsRef.current?.[candidate.name]
        const chosen = Object.entries(previous)
          .flatMap(([id, binding]) => id !== candidate.id && binding.mode === 'secret' && binding.secret ? [binding.secret] : [])
        next[candidate.id] = {
          mode: 'secret',
          secret: (earlier?.mode === 'secret' && secretNameFromReference(earlier.reference))
            || unusedSecretName(suggestedInputSecretName(candidate.name) || 'SECRET_VALUE', [...projectSecrets, ...chosen]),
        }
      }
      else next[candidate.id] = mode === 'data' ? { mode: 'data', alias: '', column: '' } : { mode: 'generated', generator: 'uuid' }
      return next
    })
    // A binding replaces the value for every user.
    if (mode !== 'value') {
      setValues(previous => ({ ...previous, [candidate.id]: '' }))
      setSelected(previous => ({ ...previous, [candidate.id]: false }))
    }
    setAppliedCount(0); setReviewing(false)
  }

  const setBinding = (candidate: SharedValueCandidate, binding: BrunoInputBinding) => {
    touchedRef.current.add(candidate.id)
    setBindings(previous => ({ ...previous, [candidate.id]: binding }))
    setAppliedCount(0); setReviewing(false)
  }

  const handleApply = async () => {
    if (!canApply) return
    setApplying(true)
    onApplyingChangeRef.current?.(true)
    setError('')
    setSourcesNotKept([])
    try {
      const payload: Record<string, string> = {}
      for (const id of selectedIds) payload[id] = values[id]
      const boundPayload = Object.fromEntries(boundIds.map(id => [id, bindings[id]]))
      const response = await api.applyImportSharedValues({
        scripts,
        values: payload,
        ...(boundIds.length > 0 ? { bindings: boundPayload } : {}),
        ...(importSessionId && scripts.length === 1 ? { import_session_id: importSessionId } : {}),
        ...(scripts.length > 1 && importSessionIds?.length === scripts.length && importSessionIds.some(id => id)
          ? { import_session_ids: [...importSessionIds] }
          : {}),
      })
      if (!mountedRef.current) return
      setAppliedCount(response.applied_count ?? selectedIds.length + boundIds.length)
      setSourcesNotKept((response.import_sources_not_kept ?? [])
        .filter(index => index >= 0 && index < scripts.length)
        .map(index => scripts[index]?.name?.trim() || `Script ${index + 1}`))
      const applied: Parameters<NonNullable<Props['onApplied']>> = [
        response.scripts ?? [],
        response.diffs ?? [],
        response.shared_values,
        response.import_draft_expires_at,
      ]
      if (response.import_session_ids?.some(id => id)) applied.push({ import_session_ids: response.import_session_ids, expires_at: response.expires_at })
      else if (response.import_session_id) applied.push({ import_session_id: response.import_session_id, expires_at: response.expires_at })
      onApplied?.(...applied)
    } catch (caught) {
      if (!mountedRef.current) return
      setError(getErrorMessage(caught, 'Applying collection values failed.'))
    } finally {
      if (mountedRef.current) {
        setApplying(false)
        onApplyingChangeRef.current?.(false)
      }
    }
  }

  return (
    <section className="shared-values" aria-labelledby={headingId}>
      <div className="shared-values-header">
        <div>
          <h4 id={headingId}>{guided ? 'Optional substitutions' : groupRequirements ? 'Required inputs & optional substitutions' : 'Collection Values'}</h4>
          <p>
            Choose values to replace at their detected locations across {affectedScriptCount} generated {affectedScriptCount === 1 ? 'script' : 'scripts'}. Usage counts describe each value’s scope. Source variables need a value or a supported producer before replay. Optional substitutions change only detected occurrences; review unresolved correlations in the Review tab.
          </p>
        </div>
        {appliedCount > 0 && (
          <span className="shared-values-applied-badge" role="status">
            {appliedCount} applied
          </span>
        )}
      </div>

      {error && <p className="shared-values-error" role="alert">{error}</p>}
      {sourcesNotKept.length > 0 && (
        <p className="shared-values-warning" role="alert" data-testid="shared-values-sources-not-kept">
          The uploaded source of {sourcesNotKept.join(', ')} will not be kept: its protected import session could not be updated with these values. The script itself still saves; inspect the source again to keep it.
        </p>
      )}
      {(sharedValues.warnings ?? []).map(warning => (
        <p className="shared-values-warning" key={warning} role="status">{warning}</p>
      ))}

      {(guided || groupRequirements) && <div className="import-review-toolbar"><label>{guided ? 'Find optional value' : 'Find value'}<input type="search" autoComplete="off" value={search} onChange={e => setSearch(e.target.value)} /></label></div>}
      {(groupRequirements ? ['Required runtime inputs', 'Optional substitutions'] : guided ? ['Environment overrides', 'Advanced repeated values'] : ['Values']).map(group => {
        const groupCandidates = candidates.filter(candidate => (!groupRequirements || (group === 'Required runtime inputs') === (candidate.kind === 'source_variable')) && (!guided || (group === 'Environment overrides') === (candidate.targets_base_url || candidate.name === 'base_url' || candidate.name.toLowerCase() === 'origin')) && (!search || candidate.name.toLowerCase().includes(search.toLowerCase())))
        if (railHost.hosted && groupCandidates.length === 0) return null
        return <details key={group} open={groupRequirements ? (group === 'Required runtime inputs' ? hasRequiredInputs : !hasRequiredInputs) || !!search : !guided || group === 'Environment overrides' || !!search}><summary>{group}</summary><ul className="shared-values-list">
        {groupCandidates.map(candidate => {
          const inputId = `shared-value-${candidate.id}`
          const nameError = nameErrors.get(candidate.id)
          return (
            <li className="shared-values-item" key={candidate.id}>
              <div className="shared-values-item-head">
                <span className="shared-values-name">{candidate.name}</span>
                <span className={`shared-values-kind shared-values-kind-${candidate.kind}`}>
                  {kindLabels[candidate.kind] ?? candidate.kind}
                </span>
                <span className="shared-values-reach">{reachLabel(candidate)}</span>
              </div>
              {candidate.rationale && <p className="shared-values-rationale">{guided ? 'Only detected occurrences are eligible for this substitution.' : candidate.rationale}</p>}{guided && (candidate.script_names?.length ?? 0) > 1 && <details><summary>Affected scripts ({candidate.script_names!.length})</summary><ul>{(candidate.script_names || []).map(name => <li key={name}>{name}</li>)}</ul><p>Exact request changes are returned after applying. The import does not expose individual request paths for these suggestions.</p></details>}
              {bindable && candidate.kind === 'source_variable' ? (
                <>
                  <ImportInputSupply
                    valueInputId={inputId}
                    credential={Boolean(candidate.credential_shaped)}
                    projectSecrets={projectSecrets}
                    variable={candidate.name}
                    value={values[candidate.id] ?? ''}
                    binding={bindings[candidate.id]}
                    previous={previousInputs?.[candidate.name]}
                    pools={pools}
                    canBind
                    disabled={applying || disabled}
                    onValue={value => setValue(candidate, value)}
                    onMode={mode => setMode(candidate, mode)}
                    onBinding={binding => setBinding(candidate, binding)}
                    onOpenSecrets={projectIdProp ? () => setSharedAssetsSection('secrets') : undefined}
                    onOpenDataPools={projectIdProp ? () => setSharedAssetsSection('test-data') : undefined}
                  />
                  {nameError && <p className="shared-values-name-error">{nameError}</p>}
                </>
              ) : (
                <>
                  <div className="shared-values-input">
                    <input
                      type="checkbox"
                      checked={Boolean(selected[candidate.id])}
                      disabled={applying || disabled}
                      onChange={() => toggle(candidate)}
                      aria-label={`Apply ${candidate.name} to every script`}
                    />
                    {/* The name is already the row heading, so the input is
                        labelled via aria-label rather than repeating it on
                        screen. */}
                    <input
                      id={inputId}
                      type="text"
                      value={values[candidate.id] ?? ''}
                      disabled={applying || disabled}
                      placeholder="Enter a value"
                      aria-label={`Value for ${candidate.name}`}
                      onChange={event => setValue(candidate, event.target.value)}
                    />
                  </div>
                  {nameError && <p className="shared-values-name-error">{nameError}</p>}
                </>
              )}
            </li>
          )
        })}
      </ul></details>
      })}
      {guided && reviewing && <section aria-label="Substitution preview"><h4>Review selected substitutions</h4><p>Only the detected occurrences will change.</p><ul>{editable.filter(c => selectedIds.includes(c.id)).map(c => <li key={c.id}><strong>{c.name}</strong> · {reachLabel(c)}<p>Before: <code>{c.current_value ? '[existing value]' : '[empty]'}</code> → After: <code>[replacement supplied]</code></p></li>)}</ul></section>}
      <div className="shared-values-actions">
        {collectOnly ? (
          <small role="status">
            {selectedIds.length > 0
              ? `${selectedIds.length} value${selectedIds.length === 1 ? '' : 's'} will be written into every script when you import.`
              : 'Enter a value to apply it to every script when you import.'}
          </small>
        ) : (
          <>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={!canApply}
              onClick={() => { if (guided && !reviewing) setReviewing(true); else void handleApply() }}
            >
              {applying ? 'Applying…' : guided ? reviewing ? 'Apply reviewed substitutions' : 'Preview substitutions' : `Apply to all scripts${selectedIds.length + boundIds.length > 0 ? ` (${selectedIds.length + boundIds.length})` : ''}`}
            </button>
            <small>Nothing changes until you apply.</small>
          </>
        )}
      </div>
      {sharedAssetsSection && projectIdProp && (
        <LazyLoadBoundary dialog title="The shared assets dialog could not be loaded." onDismiss={() => setSharedAssetsSection(null)}>
          <Suspense fallback={null}>
            <SharedAssetsDialog projectId={projectIdProp} section={sharedAssetsSection} onClose={() => setSharedAssetsSection(null)} />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </section>
  )
}
