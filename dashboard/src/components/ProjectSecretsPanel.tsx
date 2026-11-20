import { secretConsumerKey, type ProjectSecretConsumer } from '../types/secrets'
import { scriptEditorHref } from './assetLinks'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'

import { useApi } from '../hooks/useApi'
import { ApiError } from '../hooks/apiClient'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { type ProjectSecretMetadata, type ProjectSecretUsage } from '../types/secrets'
import { getErrorMessage } from '../utils/errorUtils'
import { isValidSecretBindingName } from './secretBindingUtils'
import SecretBoundValuesEditor from './SecretBoundValuesEditor'
import {
  boundValueDrafts,
  boundValueDraftsIssue,
  boundValueRepeatingSecretValueIssue,
  sameBoundValues,
  secretBoundValueReference,
  toBoundValues,
  type BoundValueDraft,
} from './secretBoundValues'
import './ProjectSecretsPanel.css'
import { formatDateTime } from '../utils/dateTime'
import { copyTextToClipboard } from '../utils/clipboardUtils'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'

interface Props {
  projectId: string
  projectName: string
  applicationId?: string
  applicationName?: string
  canCreate: boolean
  canRotate: boolean
  onCountChange?: (count: number) => void
}

/** A secret's plain bound values, each with a button that copies its script reference. */
function SecretBoundValueList({ secret, onCopied }: { secret: ProjectSecretMetadata; onCopied: (reference: string, copied: boolean) => void }) {
  if (!secret.bound_values?.length) return null
  return <ul className="project-secret-bound-values" aria-label={`Bound values of ${secret.name}`}>{secret.bound_values.map(item => {
    const reference = secretBoundValueReference(secret.name, item.name)
    return <li key={item.name}>
      <code>{item.name}: {item.value}</code>
      <button
        className="btn btn-ghost btn-sm"
        type="button"
        title={`Copy ${reference}`}
        aria-label={`Copy reference ${reference}`}
        onClick={() => {
          void copyTextToClipboard(reference).then(copied => onCopied(reference, copied))
        }}
      >
        Copy reference
      </button>
    </li>
  })}</ul>
}

type SecretReconciliation = {
  operation: 'create' | 'rotate'
  name: string
  previousUpdatedAt?: string
  failureMessage: string
}

// Shared formatter: dates read the same, zone included, as the rest of the app.
function formatTimestamp(value?: string): string {
  return formatDateTime(value, { seconds: true, fallback: 'Not recorded' })
}

function metadataCaughtUp(listed: ProjectSecretMetadata, committed: ProjectSecretMetadata): boolean {
  if (JSON.stringify(listed) === JSON.stringify(committed)) return true
  const listedTimestamp = Date.parse(listed.updated_at || '')
  const committedTimestamp = Date.parse(committed.updated_at || '')
  if (Number.isFinite(listedTimestamp) && Number.isFinite(committedTimestamp)) {
    return listedTimestamp > committedTimestamp
  }
  return false
}

/** What reads a secret: scripts link to their editor; other consumers (connections, monitors) name their kind. */
function SecretConsumerList({ consumers, projectId }: { consumers: ProjectSecretConsumer[]; projectId: string }) {
  return <ul>{consumers.map(consumer => {
    const script = !consumer.resource_type || consumer.resource_type === 'script'
    return <li key={secretConsumerKey(consumer)}>
      {script ? <a href={scriptEditorHref(consumer.script_id, projectId)}>{consumer.script_name}</a> : consumer.script_name}
      {script ? '' : ` (${consumer.resource_type!.replace(/_/g, ' ')})`} · {consumer.reference_count} {consumer.reference_count === 1 ? 'reference' : 'references'}
    </li>
  })}</ul>
}

export default function ProjectSecretsPanel({
  projectId,
  projectName,
  applicationId,
  applicationName,
  canCreate,
  canRotate,
  onCountChange,
}: Props) {
  const api = useApi()
  const scopeId = applicationId || projectId
  const scopeLabel = applicationId ? 'application' : 'project'
  const scopeName = applicationName || projectName
  const idPrefix = useId().replace(/:/g, '')
  const newNameId = `${idPrefix}-project-secret-name`
  const newValueId = `${idPrefix}-project-secret-value`
  const nameErrorId = `${idPrefix}-project-secret-name-error`
  const valueErrorId = `${idPrefix}-project-secret-value-error`
  const activeProjectIdRef = useRef(scopeId)
  activeProjectIdRef.current = scopeId
  const loadRequestRef = useRef(0)
  const mutationSequenceRef = useRef(0)
  const activeMutationRef = useRef<{ id: number; projectId: string } | null>(null)
  const committedSecretsRef = useRef(new Map<string, ProjectSecretMetadata>())
  const [secrets, setSecrets] = useState<ProjectSecretMetadata[]>([])
  const [sourceScopeByName, setSourceScopeByName] = useState<Record<string, 'application' | 'project'>>({})
  const [usageByName, setUsageByName] = useState<Record<string, ProjectSecretUsage>>({})
  const [provider, setProvider] = useState('')
  const [writable, setWritable] = useState(false)
  const [createSupported, setCreateSupported] = useState(false)
  const [replaceSupported, setReplaceSupported] = useState(false)
  const [boundValuesSupported, setBoundValuesSupported] = useState(false)
  const [loading, setLoading] = useState(true)
  const [busyName, setBusyName] = useState('')
  const [usageLoadingName, setUsageLoadingName] = useState('')
  const [newName, setNewName] = useState('')
  const [nameBlurred, setNameBlurred] = useState(false)
  const [createAttempted, setCreateAttempted] = useState(false)
  const [newValue, setNewValue] = useState('')
  const [newBoundValues, setNewBoundValues] = useState<BoundValueDraft[]>([])
  const [rotateBoundValues, setRotateBoundValues] = useState<BoundValueDraft[] | null>(null)
  const [editBoundName, setEditBoundName] = useState('')
  const [editBoundValues, setEditBoundValues] = useState<BoundValueDraft[]>([])
  const [editBoundAcknowledged, setEditBoundAcknowledged] = useState(false)
  const [rotateName, setRotateName] = useState('')
  const [rotateValue, setRotateValue] = useState('')
  const [rotationAcknowledged, setRotationAcknowledged] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [loadError, setLoadError] = useState(false)
  const [reconciliation, setReconciliation] = useState<SecretReconciliation | null>(null)

  const load = useCallback(async (): Promise<ProjectSecretMetadata[] | null> => {
    const targetProjectId = scopeId
    const requestId = ++loadRequestRef.current
    const requestIsCurrent = () => (
      activeProjectIdRef.current === targetProjectId
      && loadRequestRef.current === requestId
    )
    setLoading(true)
    setError('')
    setLoadError(false)
    try {
      const response = applicationId
        ? await api.listApplicationSecrets(targetProjectId)
        : await api.listProjectSecrets(targetProjectId)
      if (!requestIsCurrent()) return null
      let listed = Array.isArray(response.secrets) ? response.secrets : []
      if (applicationId) {
        const projectResponse = await api.listProjectSecrets(projectId)
        const projectSecrets = Array.isArray(projectResponse.secrets) ? projectResponse.secrets : []
        const known = new Set(listed.map(secret => secret.name))
        const candidates = [...listed.map(secret => secret.name), ...projectSecrets.map(secret => secret.name).filter(name => !known.has(name))]
        const statusPages = await Promise.all(Array.from({ length: Math.ceil(candidates.length / 256) }, (_, index) => (
          api.getApplicationSecretStatuses(applicationId, candidates.slice(index * 256, (index + 1) * 256))
        )))
        if (!requestIsCurrent()) return null
        const byName = new Map(statusPages.flatMap(page => page.secrets).map(status => [status.name, status]))
        listed = [
          ...listed,
          ...projectSecrets.filter(secret => !known.has(secret.name) && byName.get(secret.name)?.source_scope === 'project')
            .map(secret => ({ ...secret, writable: false })),
        ]
        setSourceScopeByName(Object.fromEntries(listed.map(secret => [secret.name, byName.get(secret.name)?.source_scope || 'application'])))
      } else {
        setSourceScopeByName(Object.fromEntries(listed.map(secret => [secret.name, 'project'])))
      }
      const usages = await Promise.all(listed.map(secret => applicationId
        ? api.getApplicationSecretUsage(targetProjectId, secret.name, { limit: 50 })
        : api.getProjectSecretUsage(targetProjectId, secret.name, { limit: 50 })))
      if (!requestIsCurrent()) return null
      // An older controller sent an unused secret's consumers as null.
      setUsageByName(Object.fromEntries(usages.map(usage => [usage.name, { ...usage, consumers: usage.consumers || [] }])))
      const next = [...listed]
      committedSecretsRef.current.forEach((secret, name) => {
        const listedSecret = listed.find(candidate => candidate.name === name)
        if (listedSecret && metadataCaughtUp(listedSecret, secret)) {
          committedSecretsRef.current.delete(name)
          return
        }
        const index = next.findIndex(candidate => candidate.name === name)
        if (index >= 0) next[index] = secret
        else next.push(secret)
      })
      next.sort((left, right) => left.name.localeCompare(right.name))
      setSecrets(next)
      setProvider(response.capabilities?.provider || '')
      setWritable(response.capabilities?.writable ?? false)
      setCreateSupported(response.capabilities?.create_supported ?? response.capabilities?.writable ?? false)
      setReplaceSupported(response.capabilities?.replace_supported ?? response.capabilities?.writable ?? false)
      setBoundValuesSupported(response.capabilities?.bound_values_supported ?? false)
      onCountChange?.(next.length)
      return next
    } catch (err: unknown) {
      if (!requestIsCurrent()) return null
      // A transient metadata failure does not invalidate a catalog and provider
      // capability snapshot that already loaded successfully for this project.
      setError(getErrorMessage(err, `Unable to load ${scopeLabel} secrets`))
      setLoadError(true)
      return null
    } finally {
      if (requestIsCurrent()) setLoading(false)
    }
  }, [api, onCountChange, scopeId, applicationId, projectId, scopeLabel])

  useEffect(() => {
    loadRequestRef.current += 1
    setSecrets([])
    setSourceScopeByName({})
    setUsageByName({})
    setProvider('')
    setWritable(false)
    setCreateSupported(false)
    setReplaceSupported(false)
    setBoundValuesSupported(false)
    setLoading(true)
    activeMutationRef.current = null
    committedSecretsRef.current.clear()
    setBusyName('')
    setUsageLoadingName('')
    setNewName('')
    setNameBlurred(false)
    setCreateAttempted(false)
    setNewValue('')
    setNewBoundValues([])
    setRotateBoundValues(null)
    setEditBoundName('')
    setEditBoundValues([])
    setEditBoundAcknowledged(false)
    setRotateName('')
    setRotateValue('')
    setRotationAcknowledged(false)
    setMessage('')
    setError('')
    setLoadError(false)
    setReconciliation(null)
  }, [scopeId])

  useEffect(() => {
    void load()
  }, [load])

  const loadMoreConsumers = async (name: string): Promise<void> => {
    const current = usageByName[name]
    if (!current?.has_more || usageLoadingName) return
    const targetProjectId = scopeId
    setUsageLoadingName(name)
    setError('')
    try {
      const next = await (applicationId ? api.getApplicationSecretUsage : api.getProjectSecretUsage)(targetProjectId, name, {
        limit: current.limit || 50,
        offset: current.consumers.length,
      })
      if (activeProjectIdRef.current !== targetProjectId) return
      if (next.usage_revision !== current.usage_revision) {
        setMessage(`${name} usage changed while its consumers were loading. The vault inventory was refreshed.`)
        await load()
        return
      }
      setUsageByName(previous => {
        const latest = previous[name]
        if (!latest || latest.usage_revision !== current.usage_revision) return previous
        const consumers = [...latest.consumers]
        const existing = new Set(consumers.map(secretConsumerKey))
        for (const consumer of next.consumers || []) {
          const key = secretConsumerKey(consumer)
          if (!existing.has(key)) { consumers.push(consumer); existing.add(key) }
        }
        return {
          ...previous,
          [name]: {
            ...next,
            consumers,
            offset: 0,
          },
        }
      })
    } catch (err: unknown) {
      if (activeProjectIdRef.current === targetProjectId) {
        setError(getErrorMessage(err, `Unable to load more consumers for ${name}`))
      }
    } finally {
      if (activeProjectIdRef.current === targetProjectId) setUsageLoadingName('')
    }
  }

  const normalizedNewName = newName.trim().toUpperCase().replace(/\s+/g, '_')
  const nameError = useMemo(() => {
    if (!newName.trim()) return createAttempted ? 'Secret name is required.' : ''
    if (!isValidSecretBindingName(normalizedNewName)) return 'Use 1–249 uppercase letters, numbers, or underscores.'
    if (secrets.some(secret => secret.name === normalizedNewName && (!applicationId || sourceScopeByName[secret.name] === 'application'))) return 'This secret already exists. Use Rotate to replace its value.'
    return ''
  }, [newName, normalizedNewName, secrets, applicationId, sourceScopeByName, createAttempted])
  const showNameError = Boolean(nameError) && (nameBlurred || createAttempted)
  const valueError = createAttempted && !newValue ? 'Secret value is required.' : ''
  const showValueError = Boolean(valueError)
  const newBoundValuesIssue = boundValueDraftsIssue(newBoundValues, normalizedNewName, newValue)
  const overridesProjectSecret = Boolean(applicationId && normalizedNewName && sourceScopeByName[normalizedNewName] === 'project')

  const reconcileSecretOutcome = async (pending: SecretReconciliation): Promise<boolean> => {
    const refreshed = await load()
    if (activeProjectIdRef.current !== scopeId || !refreshed) {
      setReconciliation(pending)
      setError(`${pending.failureMessage} The write outcome is uncertain and secret metadata could not be refreshed. Reconcile status before retrying.`)
      return false
    }
    const observed = refreshed.find(secret => secret.name === pending.name)
    let applicationCreated = true
    if (applicationId && pending.operation === 'create') {
      try {
        const status = await api.getApplicationSecretStatuses(applicationId, [pending.name])
        applicationCreated = status.secrets.find(secret => secret.name === pending.name)?.source_scope === 'application'
      } catch {
        applicationCreated = false
      }
    }
    const confirmed = pending.operation === 'create'
      ? Boolean(observed) && applicationCreated
      : Boolean(observed && observed.updated_at && observed.updated_at !== pending.previousUpdatedAt)
    if (!confirmed) {
      setReconciliation(pending)
      setError(`${pending.failureMessage} Metadata was refreshed, but the ${pending.operation} outcome is still uncertain. Verify status before retrying.`)
      return false
    }
    setReconciliation(null)
    setError('')
    if (pending.operation === 'create') {
      setNewName('')
      setNameBlurred(false)
      setCreateAttempted(false)
      setNewValue('')
      setNewBoundValues([])
    } else {
      setRotateName('')
      setRotateValue('')
    }
    setMessage(`${pending.name} is present with updated metadata after an uncertain response. The operation may have committed; do not retry it blindly.`)
    return true
  }

  const createSecret = async (): Promise<boolean> => {
    setCreateAttempted(true)
    if (!canCreate) {
      setError('Current session can view secret metadata but cannot create values.')
      return false
    }
    if (!writable) {
      setError('Secret provider is read-only.')
      return false
    }
    if (!createSupported) {
      setError('The configured provider does not support creating secrets.')
      return false
    }
    if (!normalizedNewName || nameError) {
      document.getElementById(newNameId)?.focus()
      return false
    }
    if (!newValue) {
      document.getElementById(newValueId)?.focus()
      return false
    }
    if (activeMutationRef.current || newBoundValuesIssue) return false
    const boundValues = boundValuesSupported ? toBoundValues(newBoundValues) : []
    const write = { name: normalizedNewName, value: newValue, ...(boundValues.length ? { bound_values: boundValues } : {}) }
    const targetProjectId = scopeId
    const operation = { id: ++mutationSequenceRef.current, projectId: targetProjectId }
    activeMutationRef.current = operation
    setBusyName(normalizedNewName)
    setMessage('')
    setError('')
    setLoadError(false)
    try {
      const response = applicationId
        ? await api.createApplicationSecrets(targetProjectId, [write])
        : await api.createProjectSecrets(targetProjectId, [write])
      if (activeProjectIdRef.current !== targetProjectId || activeMutationRef.current !== operation) return false
      const committed = response.secrets || (response.secret ? [response.secret] : [])
      if (committed.length > 0) {
        committed.forEach(secret => committedSecretsRef.current.set(secret.name, secret))
        setSecrets(current => {
          const ids = new Set(committed.map(secret => secret.name))
          const next = [...current.filter(secret => !ids.has(secret.name)), ...committed]
            .sort((left, right) => left.name.localeCompare(right.name))
          onCountChange?.(next.length)
          return next
        })
      }
      setNewName('')
      setNameBlurred(false)
      setCreateAttempted(false)
      setNewValue('')
      setNewBoundValues([])
      setMessage(`${normalizedNewName} was created. Its value cannot be viewed from the dashboard.`)
      await load()
      return true
    } catch (err: unknown) {
      if (activeProjectIdRef.current !== targetProjectId || activeMutationRef.current !== operation) return false
      const failureMessage = getErrorMessage(err, `Unable to create ${scopeLabel} secret`)
      const payload = err instanceof ApiError ? err.payload as { created?: ProjectSecretMetadata[] } | undefined : undefined
      const committed = payload?.created?.find(secret => secret.name === normalizedNewName)
      if (committed) {
        committedSecretsRef.current.set(committed.name, committed)
        setSecrets(current => [...current.filter(secret => secret.name !== committed.name), committed].sort((left, right) => left.name.localeCompare(right.name)))
        setNewName('')
        setNameBlurred(false)
        setCreateAttempted(false)
        setNewValue('')
        setNewBoundValues([])
        setReconciliation(null)
        setError('')
        setMessage(`${normalizedNewName} was created, but the server reported an audit persistence warning. Its metadata is shown; do not retry creation.`)
        await load()
        return true
      }
      if (!(err instanceof ApiError) || err.status === 408 || err.status >= 500) {
        return await reconcileSecretOutcome({ operation: 'create', name: normalizedNewName, failureMessage })
      }
      setError(failureMessage)
      return false
    } finally {
      if (activeMutationRef.current === operation) {
        activeMutationRef.current = null
        if (activeProjectIdRef.current === targetProjectId) setBusyName('')
      }
    }
  }

  // The problem with a rotation's bound values, or '': the ones being edited,
  // or else the stored ones it keeps, which its new value may not repeat.
  const rotationBoundValuesIssue = (secret: ProjectSecretMetadata): string => rotateBoundValues
    ? boundValueDraftsIssue(rotateBoundValues, secret.name, rotateValue)
    : boundValueRepeatingSecretValueIssue(secret.bound_values || [], rotateValue)

  const rotateSecret = async (name: string): Promise<boolean> => {
    const secret = secrets.find(candidate => candidate.name === name)
    const usage = usageByName[name]
    if (activeMutationRef.current || !secret?.writable || !canRotate || !writable || !replaceSupported) return false
    if (!rotateValue) {
      setError(`Enter a replacement value for ${name} before rotating.`)
      document.getElementById(`rotate-secret-${name}`)?.focus()
      return false
    }
    if ((usage?.consumer_count || 0) > 1 && !rotationAcknowledged) {
      setError(`Confirm that updating ${name} in shared consumers is intended before rotating.`)
      return false
    }
    if (rotationBoundValuesIssue(secret)) return false
    // Bound values ride along only when they changed; otherwise rotation keeps them.
    const nextBoundValues = rotateBoundValues ? toBoundValues(rotateBoundValues) : null
    const boundChange = nextBoundValues && !sameBoundValues(nextBoundValues, secret.bound_values)
      ? { bound_values: nextBoundValues, expected_bound_values_revision: secret.bound_values_revision || '' }
      : {}
    const targetProjectId = scopeId
    const operation = { id: ++mutationSequenceRef.current, projectId: targetProjectId }
    activeMutationRef.current = operation
    setBusyName(name)
    setMessage('')
    setError('')
    setLoadError(false)
    try {
      const response = usage
        ? await (applicationId ? api.rotateApplicationSecret : api.rotateProjectSecret)(targetProjectId, name, rotateValue, {
            expected_usage_revision: usage.usage_revision,
            acknowledge_shared_usage: usage.consumer_count > 1 ? rotationAcknowledged : undefined,
            ...boundChange,
          })
        : await (applicationId ? api.rotateApplicationSecret : api.rotateProjectSecret)(targetProjectId, name, rotateValue, boundChange)
      if (activeProjectIdRef.current !== targetProjectId || activeMutationRef.current !== operation) return false
      const committed = response.secret || response.secrets?.find(secret => secret.name === name)
      if (committed) {
        committedSecretsRef.current.set(committed.name, committed)
        setSecrets(current => current.map(secret => secret.name === name ? committed : secret))
      }
      setRotateName('')
      setRotateValue('')
      setRotateBoundValues(null)
      setRotationAcknowledged(false)
      setMessage(`${name} was rotated. Its previous value is no longer available to APEX Load.`)
      await load()
      return true
    } catch (err: unknown) {
      if (activeProjectIdRef.current !== targetProjectId || activeMutationRef.current !== operation) return false
      const failureMessage = getErrorMessage(err, `Unable to rotate ${scopeLabel} secret`)
      if (!(err instanceof ApiError) || err.status === 408 || err.status >= 500) {
        return await reconcileSecretOutcome({ operation: 'rotate', name, previousUpdatedAt: secret.updated_at, failureMessage })
      }
      // A stale bound values revision or changed usage: reload, then show why.
      if (err.status === 409) await load()
      setError(failureMessage)
      return false
    } finally {
      if (activeMutationRef.current === operation) {
        activeMutationRef.current = null
        if (activeProjectIdRef.current === targetProjectId) setBusyName('')
      }
    }
  }

  const startEditBoundValues = (secret: ProjectSecretMetadata) => {
    if (activeMutationRef.current) return
    setEditBoundName(secret.name)
    setEditBoundValues(boundValueDrafts(secret.bound_values))
    setEditBoundAcknowledged(false)
    setRotateName('')
    setRotateValue('')
    setRotateBoundValues(null)
  }

  const cancelEditBoundValues = () => {
    if (activeMutationRef.current) return
    setEditBoundName('')
    setEditBoundValues([])
    setEditBoundAcknowledged(false)
  }

  const saveBoundValues = async (name: string): Promise<boolean> => {
    const secret = secrets.find(candidate => candidate.name === name)
    const usage = usageByName[name]
    if (activeMutationRef.current || !secret || !canCreate || !boundValuesSupported || boundValueDraftsIssue(editBoundValues, name)) return false
    if ((usage?.consumer_count || 0) > 1 && !editBoundAcknowledged) {
      setError(`Confirm that updating ${name} bound values in shared consumers is intended before saving.`)
      return false
    }
    const targetProjectId = scopeId
    const operation = { id: ++mutationSequenceRef.current, projectId: targetProjectId }
    activeMutationRef.current = operation
    setBusyName(name)
    setMessage('')
    setError('')
    setLoadError(false)
    try {
      const response = await (applicationId ? api.updateApplicationSecretBoundValues : api.updateProjectSecretBoundValues)(targetProjectId, name, {
        bound_values: toBoundValues(editBoundValues),
        expected_bound_values_revision: secret.bound_values_revision || '',
        expected_usage_revision: usage?.usage_revision,
        acknowledge_shared_usage: (usage?.consumer_count || 0) > 1 ? editBoundAcknowledged : undefined,
      })
      if (activeProjectIdRef.current !== targetProjectId || activeMutationRef.current !== operation) return false
      const committed = response.secret
      if (committed) {
        committedSecretsRef.current.set(committed.name, committed)
        setSecrets(current => current.map(candidate => candidate.name === name ? committed : candidate))
      }
      setEditBoundName('')
      setEditBoundValues([])
      setEditBoundAcknowledged(false)
      setMessage(`${name} bound values were saved.`)
      await load()
      return true
    } catch (err: unknown) {
      if (activeProjectIdRef.current !== targetProjectId || activeMutationRef.current !== operation) return false
      // A stale revision or changed usage: reload so the next save uses
      // current state, then show why (a reload clears the error).
      if (err instanceof ApiError && err.status === 409) await load()
      if (activeProjectIdRef.current === targetProjectId) setError(getErrorMessage(err, `Unable to save ${name} bound values`))
      return false
    } finally {
      if (activeMutationRef.current === operation) {
        activeMutationRef.current = null
        if (activeProjectIdRef.current === targetProjectId) setBusyName('')
      }
    }
  }

  const editedSecret = secrets.find(candidate => candidate.name === editBoundName)
  const editBoundDirty = Boolean(editBoundName && editedSecret && !sameBoundValues(toBoundValues(editBoundValues), editedSecret.bound_values))
  const rotatedSecret = secrets.find(candidate => candidate.name === rotateName)
  const rotateBoundDirty = Boolean(rotateBoundValues && rotatedSecret && !sameBoundValues(toBoundValues(rotateBoundValues), rotatedSecret.bound_values))
  const rotateIssue = rotatedSecret ? rotationBoundValuesIssue(rotatedSecret) : ''
  const draftDirty = Boolean(newName.trim() || newValue || rotateValue || toBoundValues(newBoundValues).length || editBoundDirty || rotateBoundDirty)
  const draftDirtyRef = useRef(draftDirty)
  draftDirtyRef.current = draftDirty
  const saveDraftRef = useRef<() => Promise<boolean>>(async () => false)
  saveDraftRef.current = async () => {
    // Bound values alone cannot be saved: a new secret needs its name and
    // value, and a rotation its new value. Say so and stay, rather than
    // reporting a save that dropped them.
    if (toBoundValues(newBoundValues).length > 0 && !(normalizedNewName && newValue)) {
      await createSecret()
      if (canCreate && writable && createSupported) {
        setError('Enter the secret name and value to create it with these bound values, or discard the draft.')
      }
      return false
    }
    if (rotateBoundDirty && !rotateValue) {
      setError(`Enter a new value to rotate ${rotateName} with these bound values, or change them with Edit bound values instead.`)
      document.getElementById(`rotate-secret-${rotateName}`)?.focus()
      return false
    }
    if ((newName.trim() || newValue) && !(await createSecret())) return false
    if (rotateName && rotateValue && !(await rotateSecret(rotateName))) return false
    if (editBoundDirty && !(await saveBoundValues(editBoundName))) return false
    return true
  }
  const discardDraftRef = useRef<() => void>(() => undefined)
  discardDraftRef.current = () => {
    setNewName('')
    setNameBlurred(false)
    setCreateAttempted(false)
    setNewValue('')
    setNewBoundValues([])
    setRotateName('')
    setRotateValue('')
    setRotateBoundValues(null)
    setRotationAcknowledged(false)
    setEditBoundName('')
    setEditBoundValues([])
    setEditBoundAcknowledged(false)
    setReconciliation(null)
    setError('')
  }
  const navigationGuard = useMemo<NavigationGuard>(() => ({
    id: `${scopeLabel}-secrets-${scopeId}`,
    label: `${scopeLabel} secret draft`,
    isDirty: () => draftDirtyRef.current,
    save: () => saveDraftRef.current(),
    discard: () => discardDraftRef.current(),
  }), [scopeId, scopeLabel])
  useNavigationGuard(navigationGuard, draftDirty)

  return (
    <div className="settings-group project-secrets-panel">
      <div className="settings-subsection">
        <div className="settings-manager-summary">
          <div>
            <span className="setting-label">{applicationId ? 'Application secret vault' : 'Project secret vault'}</span>
            <span className="setting-desc">
              Inventory, provider health, consumers, orphaned entries, and administrative rotation for {scopeName}. Values are never returned to the browser. {applicationId ? 'Scripts in this application share its secret names and fall back to project values.' : 'Scripts in this project can use these values.'}
            </span>
          </div>
          <span className={`script-health-token ${writable ? 'healthy' : 'warning'}`}>
            {loading
              ? 'Checking provider…'
              : provider
                ? `${provider}${writable ? '' : ' · read-only'}`
                : 'provider unavailable'}
          </span>
        </div>

        {message && <p className="settings-notice" role="status">{message}</p>}
        {error && (
          <div>
            <p className="settings-error-inline" role="alert">{error}</p>
            {error.toLowerCase().includes('timed out') && (
              <p className="new-test-inline-note" role="status">
                Secret operation timed out. The request was canceled so it does not stay on “Creating…”.
                Confirm the controller is healthy, then retry.
              </p>
            )}
            {loadError && (
              <button
                className="btn btn-secondary btn-sm"
                type="button"
                disabled={loading || Boolean(busyName)}
                onClick={() => { void load() }}
              >
                Retry secret metadata
              </button>
            )}
            {reconciliation && (
              <button
                className="btn btn-secondary btn-sm"
                type="button"
                disabled={loading || Boolean(busyName)}
                onClick={() => { void reconcileSecretOutcome(reconciliation) }}
              >
                Reconcile secret status
              </button>
            )}
          </div>
        )}
        {loading && <LoadingState what="secret metadata" className="new-test-inline-note" inline />}

        {!loading && secrets.length > 0 ? (
          <div className="project-secret-list">
            {secrets.map(secret => (
              <div className="project-secret-row" key={secret.name}>
                <div>
                  <strong>{secret.name}</strong>
                  <span>
                    {applicationId ? `${sourceScopeByName[secret.name] || 'application'} scope · ` : ''}{secret.provider || provider || `${scopeLabel} provider`}{secret.writable ? '' : ' · read-only'} · Updated {formatTimestamp(secret.updated_at)}
                  </span>
                  <span>
                    {usageByName[secret.name]?.consumer_count
                      ? `${usageByName[secret.name].consumer_count} consumer${usageByName[secret.name].consumer_count === 1 ? '' : 's'} · ${usageByName[secret.name].reference_count} reference${usageByName[secret.name].reference_count === 1 ? '' : 's'}`
                      : applicationId ? 'No assigned script references' : 'Unused vault entry'}
                  </span>
                  {secret.created_by && <span>Created by {secret.created_by}</span>}
                  <SecretBoundValueList
                    secret={secret}
                    onCopied={(reference, copied) => setMessage(copied ? `Copied ${reference}.` : `Could not copy to the clipboard. The reference is ${reference}.`)}
                  />
                  {(usageByName[secret.name]?.consumers.length || 0) > 0 && (
                    <details>
                      <summary>Consumers</summary>
                      <SecretConsumerList consumers={usageByName[secret.name].consumers} projectId={projectId} />
                      {usageByName[secret.name].has_more && (
                        <button
                          className="btn btn-ghost btn-sm"
                          type="button"
                          disabled={Boolean(usageLoadingName)}
                          onClick={() => { void loadMoreConsumers(secret.name) }}
                        >
                          {usageLoadingName === secret.name ? 'Loading consumers…' : 'Load more consumers'}
                        </button>
                      )}
                    </details>
                  )}
                </div>
                {rotateName === secret.name ? (
                  <div className="project-secret-rotate">
                    <label htmlFor={`rotate-secret-${secret.name}`}>New value</label>
                    <input
                      id={`rotate-secret-${secret.name}`}
                      className="settings-input"
                      type="password"
                      value={rotateValue}
                      onChange={event => setRotateValue(event.target.value)}
                      disabled={Boolean(busyName)}
                      autoComplete="new-password"
                      placeholder="Enter replacement value"
                    />
                    {boundValuesSupported && (
                      <details
                        open={rotateBoundValues !== null}
                        onToggle={event => {
                          const open = (event.currentTarget as HTMLDetailsElement).open
                          setRotateBoundValues(open ? (rotateBoundValues ?? boundValueDrafts(secret.bound_values)) : null)
                        }}
                      >
                        <summary>Change bound values too</summary>
                        {rotateBoundValues && (
                          <SecretBoundValuesEditor value={rotateBoundValues} onChange={setRotateBoundValues} secretName={secret.name} secretValue={rotateValue} disabled={Boolean(busyName)} />
                        )}
                      </details>
                    )}
                    {(usageByName[secret.name]?.consumers.length || 0) > 0 && (
                      <div className="project-secret-rotation-consumers">
                        <span>{`Rotating changes the value for ${usageByName[secret.name].consumer_count} consumer${usageByName[secret.name].consumer_count === 1 ? '' : 's'}${usageByName[secret.name].has_more ? `, including` : ''}:`}</span>
                        <SecretConsumerList consumers={usageByName[secret.name].consumers} projectId={projectId} />
                      </div>
                    )}
                    {(usageByName[secret.name]?.consumer_count || 0) > 1 && (
                      <label className="project-secret-shared-rotation-ack">
                        <input
                          type="checkbox"
                          checked={rotationAcknowledged}
                          onChange={event => setRotationAcknowledged(event.target.checked)}
                        />
                        Rotate for all {usageByName[secret.name].consumer_count} consumers
                      </label>
                    )}
                    <button
                      className="btn btn-primary btn-sm"
                      type="button"
                      onClick={() => { void rotateSecret(secret.name) }}
                      disabled={!secret.writable || !canRotate || !writable || !replaceSupported || !rotateValue || Boolean(busyName) || ((usageByName[secret.name]?.consumer_count || 0) > 1 && !rotationAcknowledged)
                        || Boolean(rotateIssue)}
                    >
                      {busyName === secret.name ? 'Rotating…' : 'Rotate'}
                    </button>
                    <button
                      className="btn btn-ghost btn-sm"
                      type="button"
                      disabled={Boolean(busyName)}
                      onClick={() => {
                        if (activeMutationRef.current) return
                        setRotateName('')
                        setRotateValue('')
                        setRotateBoundValues(null)
                        setRotationAcknowledged(false)
                      }}
                    >
                      Cancel
                    </button>
                    {rotateBoundValues === null && rotateIssue && <p className="settings-error-inline project-secret-rotate-issue" role="alert">{rotateIssue}</p>}
                  </div>
                ) : editBoundName === secret.name ? (
                  <div className="project-secret-rotate">
                    <SecretBoundValuesEditor value={editBoundValues} onChange={setEditBoundValues} secretName={secret.name} disabled={Boolean(busyName)} />
                    {(usageByName[secret.name]?.consumers.length || 0) > 0 && (
                      <div className="project-secret-rotation-consumers">
                        <span>{`Changing bound values affects ${usageByName[secret.name].consumer_count} consumer${usageByName[secret.name].consumer_count === 1 ? '' : 's'}${usageByName[secret.name].has_more ? `, including` : ''}:`}</span>
                        <SecretConsumerList consumers={usageByName[secret.name].consumers} projectId={projectId} />
                      </div>
                    )}
                    {(usageByName[secret.name]?.consumer_count || 0) > 1 && (
                      <label className="project-secret-shared-rotation-ack">
                        <input
                          type="checkbox"
                          checked={editBoundAcknowledged}
                          onChange={event => setEditBoundAcknowledged(event.target.checked)}
                        />
                        Change for all {usageByName[secret.name].consumer_count} consumers
                      </label>
                    )}
                    <button
                      className="btn btn-primary btn-sm"
                      type="button"
                      onClick={() => { void saveBoundValues(secret.name) }}
                      disabled={!editBoundDirty || Boolean(busyName) || Boolean(boundValueDraftsIssue(editBoundValues, secret.name))
                        || ((usageByName[secret.name]?.consumer_count || 0) > 1 && !editBoundAcknowledged)}
                    >
                      {busyName === secret.name ? 'Saving…' : 'Save bound values'}
                    </button>
                    <button className="btn btn-ghost btn-sm" type="button" disabled={Boolean(busyName)} onClick={cancelEditBoundValues}>
                      Cancel
                    </button>
                  </div>
                ) : applicationId && sourceScopeByName[secret.name] === 'project' ? (
                  <button
                    className="btn btn-secondary btn-sm"
                    type="button"
                    onClick={() => {
                      setNewName(secret.name)
                      setNameBlurred(false)
                      setCreateAttempted(false)
                      setNewValue('')
                      setNewBoundValues(boundValueDrafts(secret.bound_values))
                    }}
                    disabled={!canCreate || !writable || !createSupported || Boolean(busyName)}
                  >
                    Override in application
                  </button>
                ) : (
                  <div className="project-secret-actions">
                    {boundValuesSupported && canCreate && secret.writable && (
                      <button
                        className="btn btn-secondary btn-sm"
                        type="button"
                        onClick={() => startEditBoundValues(secret)}
                        disabled={Boolean(busyName)}
                      >
                        Edit bound values
                      </button>
                    )}
                    <button
                      className="btn btn-secondary btn-sm"
                      type="button"
                      onClick={() => {
                        if (activeMutationRef.current) return
                        setEditBoundName('')
                        setRotateName(secret.name)
                        setRotateValue('')
                        setRotateBoundValues(null)
                        setRotationAcknowledged(false)
                      }}
                      disabled={!secret.writable || !canRotate || !writable || !replaceSupported || Boolean(busyName)}
                      title={!secret.writable ? 'This secret is managed by a read-only provider and cannot be rotated here.' : undefined}
                    >
                      Rotate
                    </button>
                  </div>
                )}
              </div>
            ))}
          </div>
        ) : !loading ? (
          <EmptyState compact title="No managed secrets yet." hint="Scripts can reference secrets supplied by the configured provider." />
        ) : null}
      </div>

      <div className="settings-subsection">
        <div className="settings-manager-summary">
          <div>
            <span className="setting-label">Create secret</span>
            <span className="setting-desc">Creating is safe for editors because existing names cannot be overwritten. Rotation remains an administrator action.</span>
          </div>
        </div>
        {!writable && <p className="new-test-inline-note">This provider is read-only. Ask your deployment administrator to supply the secret through the configured environment/provider, or configure a writable {scopeLabel} secret provider. Values cannot be created or rotated here. <a href="#/docs?guide=admin-guide&article=administration&section=project-secret-providers" target="_blank" rel="noreferrer">Secret provider setup guide</a></p>}
        <form
          className="project-secret-create"
          hidden={!writable}
          noValidate
          onSubmit={event => {
            event.preventDefault()
            void createSecret()
          }}
        >
          <label htmlFor={newNameId}>
            <span>Secret name</span>
            <input
              id={newNameId}
              className="settings-input"
              value={newName}
              onChange={event => setNewName(event.target.value)}
              onBlur={event => {
                if (event.currentTarget.value.trim()) setNameBlurred(true)
              }}
              disabled={Boolean(busyName) || !canCreate || !writable || !createSupported}
              aria-invalid={showNameError ? 'true' : 'false'}
              aria-describedby={showNameError ? nameErrorId : undefined}
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              placeholder="ORDER_API_TOKEN"
            />
          </label>
          <label htmlFor={newValueId}>
            <span>Secret value</span>
            <input
              id={newValueId}
              className="settings-input"
              type="password"
              value={newValue}
              onChange={event => setNewValue(event.target.value)}
              disabled={Boolean(busyName) || !canCreate || !writable || !createSupported}
              aria-invalid={showValueError ? 'true' : 'false'}
              aria-describedby={showValueError ? valueErrorId : undefined}
              autoComplete="new-password"
              placeholder="Enter once; it cannot be revealed later"
            />
          </label>
          <button
            className="btn btn-primary"
            type="submit"
            disabled={!canCreate || !writable || !createSupported || Boolean(newBoundValuesIssue) || Boolean(busyName)}
          >
            {busyName && busyName === normalizedNewName ? 'Creating…' : 'Create secret'}
          </button>
          {boundValuesSupported && (
            <div className="project-secret-create-bound">
              <SecretBoundValuesEditor value={newBoundValues} onChange={setNewBoundValues} secretName={normalizedNewName} secretValue={newValue} disabled={Boolean(busyName) || !canCreate || !writable || !createSupported} />
            </div>
          )}
        </form>
        {overridesProjectSecret && <p className="new-test-inline-note">The application secret replaces the project secret and its bound values.</p>}
        {showNameError && <p id={nameErrorId} className="settings-error-inline" role="alert">{nameError}</p>}
        {showValueError && <p id={valueErrorId} className="settings-error-inline" role="alert">{valueError}</p>}
        {!canCreate && <p className="new-test-inline-note">Current session can view secret metadata but cannot create values.</p>}
        {canCreate && writable && !createSupported && <p className="new-test-inline-note">The configured provider does not support creating secrets.</p>}
        {canRotate && writable && !replaceSupported && <p className="new-test-inline-note">The configured provider does not support rotating secrets.</p>}
        {canCreate && !canRotate && <p className="new-test-inline-note">Editors may create missing secrets. Rotation requires a project or system administrator.</p>}
      </div>
    </div>
  )
}
