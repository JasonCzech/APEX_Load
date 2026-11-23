import { lazy, Suspense, useEffect, useRef, useState } from 'react'

import LazyLoadBoundary from './LazyLoadBoundary'
import { useRunInputs } from './useRunInputs'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import Notice from './ux/Notice'

const InputsPanel = lazy(() => import('./InputsPanel'))
const RunInputsDialog = lazy(() => import('./RunInputsDialog'))

interface Props {
  testId: string
  status: string
  canManage: boolean
}

/** Configuration-tab card showing a run's effective inputs and opening RunInputsDialog before start. */
export default function TestExecutionInputsCard({ testId, status, canManage }: Props) {
  const inputs = useRunInputs(testId)
  const reloadInputs = inputs.reload
  const [editing, setEditing] = useState(false)
  const prevStatusRef = useRef(status)
  const prevTestIdRef = useRef(testId)

  useEffect(() => {
    if (prevTestIdRef.current !== testId) {
      prevTestIdRef.current = testId
      prevStatusRef.current = status
      setEditing(false)
      return
    }
    if (prevStatusRef.current !== status) {
      prevStatusRef.current = status
      void reloadInputs()
    }
  }, [reloadInputs, status, testId])

  if (inputs.loading && !inputs.data) {
    return <LoadingState what="run inputs" inline />
  }

  if (inputs.unavailable) {
    return (
      <EmptyState
        compact
        title="No inputs retained for this run."
        hint="Runs created before inputs were recorded do not have them."
      />
    )
  }

  if (inputs.error) {
    return (
      <Notice
        tone="error"
        action={(
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => { void inputs.reload() }}>
            Retry
          </button>
        )}
      >
        {inputs.error}
      </Notice>
    )
  }

  if (!inputs.data) {
    return <LoadingState what="run inputs" inline />
  }

  const statusNote = inputs.data.snapshot
    ? 'As the run started.'
    : inputs.data.editable
      ? 'The run has not started; parameters can still be changed.'
      : 'The run has started; inputs are locked.'

  return (
    <div className="test-execution-inputs-card">
      <div className="settings-status-header">
        <p className="inputs-readonly-note">{statusNote}</p>
        {inputs.data.editable && canManage && (
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            data-run-inputs-edit
            onClick={() => setEditing(true)}
          >
            Edit inputs
          </button>
        )}
      </div>
      <LazyLoadBoundary title="Run inputs could not be loaded.">
        <Suspense fallback={<LoadingState what="run inputs" inline />}>
          <InputsPanel
            projectId={undefined}
            layer="run"
            inherited={inputs.data}
            bindings={[]}
            parameterOverrides={{}}
            scripts={[]}
            capabilities={{ editBindings: false, tableChoices: [], editParameters: false }}
            canImportRows={false}
            canManageDataPools={false}
            issues={inputs.data.issues}
            sectionHeadingLevel="h3"
          />
        </Suspense>
      </LazyLoadBoundary>
      {editing && (
        <LazyLoadBoundary dialog title="Run inputs editor could not be loaded." onDismiss={() => setEditing(false)}>
          <Suspense fallback={null}>
            <RunInputsDialog
              testId={testId}
              canManage={canManage}
              returnFocusSelector="[data-run-inputs-edit]"
              onClose={() => setEditing(false)}
              onSaved={() => {
                setEditing(false)
                void inputs.reload()
              }}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </div>
  )
}
