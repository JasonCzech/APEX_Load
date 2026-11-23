import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { confirmAction } from './ux/confirmAction'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { useClustersApi } from '../hooks/api/useClustersApi'
import { useDeploymentTargetsApi } from '../hooks/api/useDeploymentTargetsApi'
import { useFleetApi } from '../hooks/api/useFleetApi'
import { useComputeApi } from '../hooks/api/useComputeApi'
import type { ClusterConnection } from '../types/cluster'
import type {
  ConflictingFleetPool,
  DeploymentProvider,
  DomainDeploymentTarget,
} from '../types/deploymentTarget'
import type { FleetPool } from '../types/fleet'
import type { ExecutionTarget } from '../types/compute'
import {
  DeploymentTargetDraft,
  SELECTABLE_DEPLOYMENT_PROVIDERS,
  clustersForProvider,
  conflictingPools,
  conflictingPoolsFromError,
  deploymentTargetDraftError,
  deploymentTargetDraftFrom,
  deploymentTargetPayload,
  providerLabel,
  providerForExecutionTargetKind,
} from './deploymentTargetModel'

interface Props {
  domainId: string
  domainName?: string
  canManage?: boolean
}

/**
 * Superuser control for which cloud a domain's fleet pools deploy into.
 *
 * The target is both a default that new pools inherit and a hard constraint.
 * The server refuses a retarget that would strand existing pools; this card
 * surfaces the same conflicts up front so the operator is not surprised by a
 * 409 after filling the form in.
 */
export default function DomainDeploymentTargetCard({ domainId, domainName, canManage = false }: Props) {
  const api = useDeploymentTargetsApi()
  const clustersApi = useClustersApi()
  const fleetApi = useFleetApi()
  const computeApi = useComputeApi()

  const [target, setTarget] = useState<DomainDeploymentTarget | null>(null)
  const [clusters, setClusters] = useState<ClusterConnection[]>([])
  const [pools, setPools] = useState<FleetPool[]>([])
  const [executionTargets, setExecutionTargets] = useState<ExecutionTarget[]>([])
  const [draft, setDraft] = useState<DeploymentTargetDraft | null>(null)
  const [status, setStatus] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [serverConflicts, setServerConflicts] = useState<ConflictingFleetPool[]>([])
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    if (!domainId) return
    setError(null)
    try {
      const [loadedTarget, clusterList, executionTargetList, poolList] = await Promise.all([
        api.getDeploymentTarget(domainId),
        clustersApi.listClusters(),
        computeApi.listExecutionTargets(),
        fleetApi.listFleetPools(),
      ])
      setTarget(loadedTarget)
      setDraft(deploymentTargetDraftFrom(loadedTarget))
      setClusters(clusterList.clusters ?? [])
      setExecutionTargets(executionTargetList.execution_targets ?? [])
      setPools((poolList.fleet_pools ?? []).filter((pool) => (pool.domain_id ?? '') === domainId))
      setServerConflicts([])
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : 'Could not load the deployment target.')
    }
  }, [api, clustersApi, computeApi, fleetApi, domainId])

  useEffect(() => {
    void load()
  }, [load])

  const provider = draft?.provider === '' ? null : (draft?.provider as DeploymentProvider | undefined)

  // Conflicts computed locally so Save can be disabled before the round trip.
  // The server check remains authoritative.
  const localConflicts = useMemo(
    () => (provider ? conflictingPools(pools, clusters, provider, executionTargets, draft?.allowedTargetIds || []) : []),
    [pools, clusters, provider, executionTargets, draft?.allowedTargetIds],
  )
  const conflicts = serverConflicts.length > 0 ? serverConflicts : localConflicts

  const eligibleClusters = useMemo(
    () => clustersForProvider(clusters, provider),
    [clusters, provider],
  )

  const eligibleExecutionTargets = useMemo(
    () => executionTargets.filter(candidate => providerForExecutionTargetKind(candidate.kind) === provider),
    [executionTargets, provider],
  )

  const baseline = useMemo(() => (target ? deploymentTargetDraftFrom(target) : null), [target])
  const dirty = useMemo(() => {
    if (!canManage || !draft || !baseline) return false
    if (draft.provider !== baseline.provider) return true
    if (draft.defaultClusterId !== baseline.defaultClusterId) return true
    if ((draft.defaultExecutionTargetId || '') !== (baseline.defaultExecutionTargetId || '')) return true
    const nextAllowed = [...(draft.allowedTargetIds || [])].sort()
    const prevAllowed = [...(baseline.allowedTargetIds || [])].sort()
    return JSON.stringify(nextAllowed) !== JSON.stringify(prevAllowed)
  }, [baseline, canManage, draft])

  const validationError = draft ? deploymentTargetDraftError(draft, clusters, executionTargets) : null
  const canSave = canManage && !busy && draft !== null && dirty && !validationError && conflicts.length === 0

  const discard = useCallback(() => {
    if (!baseline) return
    setDraft(baseline)
    setError(null)
    setStatus(null)
    setServerConflicts([])
  }, [baseline])

  const save = useCallback(async (): Promise<boolean> => {
    if (!draft || !canSave) return false
    setBusy(true)
    setError(null)
    setStatus(null)
    setServerConflicts([])
    try {
      const saved = await api.updateDeploymentTarget(domainId, deploymentTargetPayload(draft))
      setTarget(saved)
      setDraft(deploymentTargetDraftFrom(saved))
      setStatus(`This domain now deploys into ${providerLabel(saved.provider)}.`)
      return true
    } catch (saveError) {
      // The server's 409 body is {error, detail}, and apiClient puts the WHOLE
      // body on ApiError.payload — so the conflicts live at payload.detail,
      // not at a top-level `detail` the error object never carries.
      setServerConflicts(conflictingPoolsFromError(saveError))
      setError(saveError instanceof Error ? saveError.message : 'Could not save the deployment target.')
      return false
    } finally {
      setBusy(false)
    }
  }, [api, domainId, draft, canSave])

  const dirtyRef = useRef(dirty)
  dirtyRef.current = dirty
  const saveRef = useRef(save)
  saveRef.current = save
  const discardRef = useRef(discard)
  discardRef.current = discard
  const targetGuard = useMemo<NavigationGuard>(() => ({
    id: `domain-deployment-target:${domainId}`,
    label: `Deployment target${domainName ? ` (${domainName})` : ''}`,
    isDirty: () => dirtyRef.current,
    save: () => saveRef.current(),
    discard: () => discardRef.current(),
    canSave: Boolean(canSave),
  }), [canSave, domainId, domainName])
  useNavigationGuard(targetGuard, dirty)

  const clear = useCallback(async () => {
    const confirmed = await confirmAction(
      'Clear the deployment target constraint for this domain? New runs will no longer be restricted to a specific target.',
      {
        title: 'Clear deployment target constraint',
        confirmLabel: 'Clear constraint',
        destructive: true,
      },
    )
    if (!confirmed) return
    setBusy(true)
    setError(null)
    setStatus(null)
    try {
      const cleared = await api.clearDeploymentTarget(domainId)
      setTarget(cleared)
      setDraft(deploymentTargetDraftFrom(cleared))
      setServerConflicts([])
      setStatus('This domain is no longer constrained to one cloud.')
    } catch (clearError) {
      setError(clearError instanceof Error ? clearError.message : 'Could not clear the deployment target.')
    } finally {
      setBusy(false)
    }
  }, [api, domainId])

  if (!draft) {
    return (
      <div className="settings-subsection" data-testid="domain-deployment-target">
        <div className="settings-manager-summary">
          <div>
            <span className="setting-label">Deployment target</span>
            <span className="setting-desc">Loading…</span>
          </div>
        </div>
        {error && <div className="settings-error-inline" role="alert">{error}</div>}
      </div>
    )
  }

  return (
    <div className="settings-subsection" data-testid="domain-deployment-target">
      <div className="settings-manager-summary">
        <div>
          <span className="setting-label">Deployment target</span>
          <span className="setting-desc">
            Which cloud {domainName || 'this domain'}&rsquo;s fleet pools deploy into. New pools inherit
            the default cluster; a pool bound to another cloud is refused.
          </span>
        </div>
        <strong>{target?.configured ? providerLabel(target.provider) : 'Unconstrained'}</strong>
      </div>

      <label className="pp-field">
        <span>Provider</span>
        <select
          value={draft.provider}
          disabled={!canManage || busy}
          onChange={(e) =>
            setDraft({
              ...draft,
              provider: e.target.value as DeploymentProvider | '',
              // A default cluster from the previous provider would be
              // immediately invalid, so drop it on a provider change.
              defaultClusterId: '',
              defaultExecutionTargetId: '',
              allowedTargetIds: [],
            })
          }
        >
          <option value="">Select a provider…</option>
          {SELECTABLE_DEPLOYMENT_PROVIDERS.map((candidate) => (
            <option key={candidate} value={candidate}>
              {providerLabel(candidate)}
            </option>
          ))}
        </select>
      </label>

      <label className="pp-field">
        <span>Default cluster for new pools</span>
        <select
          value={draft.defaultClusterId}
          disabled={!canManage || busy || draft.provider === ''}
          onChange={(e) => setDraft({ ...draft, defaultClusterId: e.target.value })}
        >
          <option value="">No default — choose per pool</option>
          {eligibleClusters.map((cluster) => (
            <option key={cluster.id} value={cluster.id}>
              {cluster.name}
            </option>
          ))}
        </select>
      </label>

      <label className="pp-field">
        <span>Default execution target for new pools</span>
        <select value={draft.defaultExecutionTargetId} disabled={!canManage || busy || draft.provider === ''} onChange={(e) => {
          const id = e.target.value
          const allowed = draft.allowedTargetIds || []
          setDraft({ ...draft, defaultExecutionTargetId: id, allowedTargetIds: id && !allowed.includes(id) ? [...allowed, id] : allowed })
        }}>
          <option value="">No normalized target — choose per pool</option>
          {eligibleExecutionTargets.map(candidate => <option key={candidate.id} value={candidate.id}>{candidate.name}</option>)}
        </select>
      </label>

      {eligibleExecutionTargets.length > 0 ? <fieldset className="pp-field pp-checkbox-group">
        <legend>Allowed execution targets</legend>
        {eligibleExecutionTargets.map(candidate => { const allowed = draft.allowedTargetIds || []; return <label key={candidate.id} className="pp-checkbox-option"><input type="checkbox" checked={allowed.includes(candidate.id)} disabled={!canManage || busy || draft.defaultExecutionTargetId === candidate.id} onChange={(e) => setDraft({ ...draft, allowedTargetIds: e.target.checked ? [...allowed, candidate.id] : allowed.filter(id => id !== candidate.id) })} /> <span>{candidate.name}</span></label> })}
      </fieldset> : null}

      <div className="pp-muted">
        {pools.length === 0
          ? 'No fleet pools are scoped to this domain yet.'
          : `${pools.length} fleet pool${pools.length === 1 ? '' : 's'} scoped to this domain.`}
      </div>

      {conflicts.length > 0 && (
        <div className="settings-inline-actions" role="alert">
          <span className="settings-error-inline">
            {conflicts.length} fleet pool{conflicts.length === 1 ? '' : 's'} would conflict with this
            provider. Rebind or remove them first:
          </span>
          <ul data-testid="deployment-target-conflicts">
            {conflicts.map((conflict) => (
              <li key={conflict.pool_id}>
                {conflict.pool_name} — {conflict.reason}
              </li>
            ))}
          </ul>
        </div>
      )}

      {validationError && <div className="settings-error-inline">{validationError}</div>}
      {error && <div className="settings-error-inline" role="alert">{error}</div>}
      {status && <div className="pp-muted" role="status">{status}</div>}

      <div className="settings-inline-actions">
        <button className="btn btn-primary btn-sm" type="button" disabled={!canSave} onClick={() => void save()}>
          Save deployment target
        </button>
        {canManage && dirty && (
          <button className="btn btn-secondary btn-sm" type="button" disabled={busy} onClick={discard}>
            Discard
          </button>
        )}
        <button
          className="btn btn-secondary btn-sm"
          type="button"
          disabled={!canManage || busy || dirty || !target?.configured}
          onClick={() => void clear()}
        >
          Clear constraint
        </button>
      </div>
    </div>
  )
}
