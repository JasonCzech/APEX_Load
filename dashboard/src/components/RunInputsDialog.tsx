import DialogLayer from './ux/DialogLayer'
import { dialogBackdropProps } from './dialogBackdropProps'
import { useCallback, useEffect, useId, useRef, useState } from 'react'

import { ApiError } from '../hooks/apiClient'
import { useTestApi } from '../hooks/api/useTestApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import { useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { useModalDialog } from '../hooks/useModalDialog'
import type { GroupParameterOverrides } from '../types/inputs'
import { getErrorMessage } from '../utils/errorUtils'
import InputsPanel from './InputsPanel'
import { fullParameterList, groupOverridesFor, normalizeGroupName, overrideCount } from './inputsModel'
import { useRunInputs } from './useRunInputs'
import { confirmAction } from './ux/confirmAction'
import './ScriptEditor.css'
import './GroupRunSettingsDialog.css'

interface Props {
  testId: string
  /** Group to open on (Command Center passes the group whose menu was used). */
  focusGroup?: string
  canManage: boolean
  onClose: () => void
  onSaved: (summary: { groups: string[]; changed: string[] }) => void
  returnFocusSelector?: string
}

function withoutGroup(overrides: GroupParameterOverrides, groupName: string): GroupParameterOverrides {
  const target = normalizeGroupName(groupName)
  const next: GroupParameterOverrides = {}
  for (const [key, value] of Object.entries(overrides)) {
    if (normalizeGroupName(key) === target) continue
    next[key] = value
  }
  return next
}

function formatShortRunRef(id: string): string {
  return id.length > 18 ? `${id.slice(0, 8)}…${id.slice(-6)}` : id
}

/** Modal showing a created run's effective inputs and saving sparse pre-start parameter edits via PUT. */
export default function RunInputsDialog({
  testId,
  focusGroup,
  canManage,
  onClose,
  onSaved,
  returnFocusSelector,
}: Props) {
  const maybeApi = useMaybeApi()
  const testApi = useTestApi()
  const updateTestGroupParameters = maybeApi?.updateTestGroupParameters ?? testApi.updateTestGroupParameters
  const inputs = useRunInputs(testId)
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const closeButtonRef = useRef<HTMLButtonElement | null>(null)
  const mountedRef = useRef(true)
  const titleId = useId()

  const [pending, setPending] = useState<GroupParameterOverrides>({})
  const pendingRef = useRef(pending)
  pendingRef.current = pending
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const loadedGroups = inputs.data?.groups || []
  const missingRevision = loadedGroups.length > 0 && loadedGroups.some(group => !group.revision?.trim())
  const editable = Boolean(inputs.data?.editable) && canManage && !inputs.data?.snapshot && !missingRevision
  const dirty = overrideCount(pending) > 0

  const handlePendingChange = useCallback((next: GroupParameterOverrides) => {
    pendingRef.current = next
    setPending(next)
  }, [])

  useUnsavedWorkGuard(
    'run-inputs',
    'Run inputs',
    dirty,
    () => {
      pendingRef.current = {}
      setPending({})
    },
    () => overrideCount(pendingRef.current) > 0,
  )

  const requestClose = useCallback(async () => {
    if (saving) return
    if (overrideCount(pendingRef.current) > 0) {
      const confirmed = await confirmAction(
        "Discard unsaved changes to this run's inputs?",
        {
          title: 'Discard changes',
          confirmLabel: 'Discard',
          destructive: true,
        },
      )
      if (!confirmed || !mountedRef.current) return
    }
    onClose()
  }, [onClose, saving])

  useModalDialog({
    dialogRef,
    initialFocusRef: closeButtonRef,
    onClose: saving ? undefined : () => { void requestClose() },
    returnFocusSelector,
  })

  const reloadInputs = async () => {
    setConflict(false)
    setError('')
    await inputs.reload()
  }

  const save = async () => {
    if (!inputs.data || saving) return
    setSaving(true)
    setError('')
    const saved: string[] = []
    const changed: string[] = []
    try {
      for (const group of inputs.data.groups) {
        const patches = groupOverridesFor(pendingRef.current, group.name) ?? pendingRef.current[group.name]
        if (!patches || Object.keys(patches).length === 0) continue
        if (!group.revision?.trim()) {
          throw new Error(`Missing revision for group "${group.name}". Reload inputs before saving.`)
        }
        const result = await updateTestGroupParameters(testId, group.name, {
          parameters: fullParameterList(group, patches),
          expected_revision: group.revision,
        })
        saved.push(group.name)
        changed.push(...(result.changed || []))
        const remaining = withoutGroup(pendingRef.current, group.name)
        pendingRef.current = remaining
        if (mountedRef.current) {
          setPending(remaining)
        }
      }
      if (mountedRef.current) {
        onSaved({ groups: saved, changed })
      }
    } catch (cause) {
      const refreshed = await inputs.reload()
      if (mountedRef.current) {
        if (cause instanceof ApiError && cause.status === 409) {
          if (!refreshed || !refreshed.editable || refreshed.snapshot) {
            setConflict(false)
            setError(getErrorMessage(cause, 'Unable to save parameters'))
          } else {
            setConflict(true)
            setError('Inputs changed in another session. Reload inputs and re-apply your edits.')
          }
        } else {
          setError(getErrorMessage(cause, 'Unable to save parameters'))
        }
      }
    } finally {
      if (mountedRef.current) {
        setSaving(false)
      }
    }
  }

  const normalizedStatus = inputs.data?.status?.trim().toLowerCase()
  const readOnlyReason = !canManage
    ? 'you do not have permission to change this run.'
    : missingRevision
      ? 'inputs cannot be edited for this run.'
      : normalizedStatus === 'running'
        ? 'the run has already started.'
        : normalizedStatus && !['created', 'queued', 'initializing', 'pending'].includes(normalizedStatus)
          ? `the run is ${normalizedStatus}; inputs locked when the run left the pre-start queue.`
          : inputs.data?.snapshot
            ? 'these are the inputs the run started with.'
            : 'the run has already started.'

  const shortRef = inputs.data?.test_id ? formatShortRunRef(inputs.data.test_id) : ''

  return (
    <DialogLayer>
      <div className="editor-dialog-backdrop group-run-settings-overlay" {...dialogBackdropProps(() => { if (!saving) void requestClose() })}>
        <div
          ref={dialogRef}
          className="editor-dialog group-run-settings-dialog run-inputs-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
        >
          <header className="editor-dialog-header group-run-settings-header">
            <div>
              <h2 id={titleId} className="panel-title">
                {shortRef ? `Inputs — run ${shortRef}` : 'Inputs — run'}
              </h2>
              {inputs.data?.status && (
                <p className="editor-dialog-subtitle">{inputs.data.status}</p>
              )}
            </div>
            <button
              ref={closeButtonRef}
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => { void requestClose() }}
              disabled={saving}
            >
              Close
            </button>
          </header>

          {((Boolean(inputs.data) && !editable) || inputs.unavailable || Boolean(error)) && (
            <div className="editor-dialog-body group-run-settings-messages">
              {inputs.data && !editable && (
                <div className="settings-inline-warning group-run-settings-banner" role="note">
                  Read-only: {readOnlyReason}
                </div>
              )}
              {inputs.unavailable && (
                <div className="settings-inline-warning group-run-settings-banner" role="note">
                  Inputs are no longer retained for this run.
                </div>
              )}
              {error && (
                <div className="settings-inline-error group-run-settings-error" role="alert">
                  {error}
                </div>
              )}
            </div>
          )}

          <div className="editor-dialog-body group-run-settings-body">
            <InputsPanel
              projectId={undefined}
              layer="run"
              inherited={inputs.data}
              inheritedLoading={inputs.loading}
              inheritedError={inputs.unavailable ? undefined : inputs.error}
              onRetryInherited={() => { void inputs.reload() }}
              bindings={[]}
              parameterOverrides={pending}
              onParameterOverridesChange={handlePendingChange}
              scripts={[]}
              capabilities={{ editBindings: false, tableChoices: [], editParameters: editable }}
              canImportRows={false}
              canManageDataPools={false}
              disabled={saving}
              sectionHeadingLevel="h3"
              focusGroup={focusGroup}
              issues={inputs.data?.issues}
            />
          </div>

          <footer className="settings-status-header group-run-settings-footer">
            <span className="setting-desc group-run-settings-footnote">
              {editable
                ? "Saved changes apply to this run only and are recorded in the run's change history."
                : 'Inputs shown as configured for this run.'}
            </span>
            <div className="action-parameter-editor-actions group-run-settings-actions">
              {conflict && (
                <button type="button" className="btn btn-secondary" onClick={() => { void reloadInputs() }} disabled={saving}>
                  Reload inputs
                </button>
              )}
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => { void requestClose() }}
                disabled={saving}
              >
                Cancel
              </button>
              {editable && (
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => { void save() }}
                  disabled={!dirty || saving || conflict}
                >
                  {saving ? 'Saving…' : 'Save to run'}
                </button>
              )}
            </div>
          </footer>
        </div>
      </div>
    </DialogLayer>
  )
}
