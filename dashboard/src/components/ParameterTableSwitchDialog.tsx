import { useLayoutEffect, useRef, useState } from 'react'

import { formatColumnMappingSummary, type ParameterTableSwitchPlan } from './parameterTableSwitchModel'
import ModalDialog from './ux/ModalDialog'
import './LinkDataPoolDialog.css'

export interface ParameterTableSwitchDialogProps {
  open: boolean
  plan: ParameterTableSwitchPlan | null
  fromSourceBlocker?: string
  onCancel: () => void
  onConfirm: (options: { scope: 'all' | 'single'; removeUnusedSource: boolean }) => void
}

/**
 * Prompts when switching a parameter from a local table to a shared data
 * source: move sibling parameters on that table together (default, preserving
 * `same_line_as`) or move only the selected parameter, with optional cleanup of
 * the unused local dataset.
 */
export default function ParameterTableSwitchDialog({
  open,
  plan,
  fromSourceBlocker = '',
  onCancel,
  onConfirm,
}: ParameterTableSwitchDialogProps) {
  const hasSiblings = Boolean(plan && plan.siblingParameters.length > 0)
  const [scope, setScope] = useState<'all' | 'single'>(() => (hasSiblings ? 'all' : 'single'))
  const [removeUnused, setRemoveUnused] = useState(() => !fromSourceBlocker)
  const wasOpenRef = useRef(false)
  const prevSwitchKeyRef = useRef('')

  const switchKey = plan
    ? JSON.stringify([
        plan.parameterIndex,
        plan.selectedParameter?.name ?? '',
        plan.fromSourceIndex ?? '',
        plan.fromSource?.name ?? '',
        plan.targetSourceIndex ?? '',
        plan.targetSourceName,
      ])
    : ''

  useLayoutEffect(() => {
    if (!open || !plan || !plan.selectedParameter) {
      wasOpenRef.current = false
      prevSwitchKeyRef.current = ''
      return
    }
    const isNewSession = !wasOpenRef.current || prevSwitchKeyRef.current !== switchKey
    wasOpenRef.current = true
    prevSwitchKeyRef.current = switchKey
    if (isNewSession) {
      setScope(plan.siblingParameters.length > 0 ? 'all' : 'single')
      setRemoveUnused(!fromSourceBlocker)
      return
    }
    if (plan.siblingParameters.length === 0) setScope('single')
    if (fromSourceBlocker) setRemoveUnused(false)
  }, [fromSourceBlocker, open, plan, switchKey])

  if (!open || !plan || !plan.selectedParameter) return null

  const fromName = plan.fromSource?.name || plan.selectedParameter.data_source || 'local dataset'
  const targetLabel = plan.targetSource?.pool_name?.trim()
    ? `${plan.targetSourceName} (${plan.targetSource.pool_name.trim()})`
    : plan.targetSourceName
  const selectedName = plan.selectedParameter.name || 'selected parameter'
  const siblingNames = plan.siblingParameters.map(item => item.name)
  const allMoving = scope === 'all' || !hasSiblings
  const showRemoveCheckbox = allMoving && plan.canRemoveFromSource
  const effectiveRemove = showRemoveCheckbox && removeUnused && !fromSourceBlocker
  const shownMappings = allMoving
    ? plan.columnMappings
    : plan.columnMappings.filter(mapping => mapping.parameterIndex === plan.parameterIndex)
  const detachedItems = allMoving
    ? plan.detachedSameLineOnAllSwitch
    : plan.detachedSameLineOnSingleSwitch
  const detachedOnAll = new Set(plan.detachedSameLineOnAllSwitch.map(item => item.parameterIndex))
  const hasKeptIntraTableSameLine = [
    { index: plan.parameterIndex, parameter: plan.selectedParameter },
    ...plan.siblingParameters,
  ].some(item => Boolean(item.parameter.same_line_as?.trim()) && !detachedOnAll.has(item.index))

  return (
    <ModalDialog
      open={open}
      title={hasSiblings ? `Switch parameters from ${fromName}` : `Switch ${selectedName} to ${plan.targetSourceName}`}
      headerTag="h3"
      size="md"
      className="link-data-pool-dialog"
      bodyClassName="link-data-pool-form"
      onClose={onCancel}
      footer={(
        <>
          <button type="button" className="btn btn-ghost" onClick={onCancel}>Cancel</button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => onConfirm({ scope: hasSiblings ? scope : 'single', removeUnusedSource: effectiveRemove })}
          >
            {hasSiblings && scope === 'all' ? 'Switch all parameters' : 'Switch parameter'}
          </button>
        </>
      )}
    >
      <p>
        <strong>{selectedName}</strong> currently shares local dataset <strong>{fromName}</strong>
        {hasSiblings ? ` with ${siblingNames.join(', ')}.` : '.'} Target: <strong>{targetLabel}</strong>.
      </p>

      {hasSiblings && (
        <fieldset
          style={{
            display: 'grid',
            gap: '0.25rem',
            margin: 0,
            padding: '0.25rem 0.375rem',
            border: '1px solid var(--border)',
            borderRadius: 6,
          }}
        >
          <legend className="setting-label" style={{ padding: '0 4px' }}>
            How should parameters on {fromName} be updated?
          </legend>
          <label className={`link-data-pool-option${scope === 'all' ? ' is-selected' : ''}`}>
            <input
              type="radio"
              name="parameter-table-switch-scope"
              checked={scope === 'all'}
              onChange={() => setScope('all')}
            />
            <span>
              <strong>Switch all {1 + plan.siblingParameters.length} parameters together</strong>
              <small style={{ display: 'block' }}>
                {!hasKeptIntraTableSameLine
                  ? `Moves ${selectedName} and ${siblingNames.join(', ')} to ${plan.targetSourceName}, matching columns.`
                  : plan.detachedSameLineOnAllSwitch.length > 0
                    ? `Moves ${selectedName} and ${siblingNames.join(', ')} to ${plan.targetSourceName}, matching columns and keeping intra-table Same row as settings intact.`
                    : `Moves ${selectedName} and ${siblingNames.join(', ')} to ${plan.targetSourceName}, matching columns and keeping Same row as settings intact.`}
              </small>
            </span>
          </label>
          <label className={`link-data-pool-option${scope === 'single' ? ' is-selected' : ''}`}>
            <input
              type="radio"
              name="parameter-table-switch-scope"
              checked={scope === 'single'}
              onChange={() => setScope('single')}
            />
            <span>
              <strong>Switch only {selectedName}</strong>
              <small style={{ display: 'block' }}>
                Leaves {siblingNames.join(', ')} on local dataset {fromName}.
              </small>
            </span>
          </label>
        </fieldset>
      )}

      {detachedItems.length > 0 && (
        <p className="new-test-inline-note" role="alert">
          {allMoving
            ? `Moving these parameters to ${plan.targetSourceName} resets `
            : `Switching only ${selectedName} resets `}
          <strong>Same row as</strong> to Sequential on{' '}
          {detachedItems.map(item => item.parameterName).join(', ')} because they will no longer share the same compatible dataset.
        </p>
      )}

      {shownMappings.length > 0 && (
        <div>
          <strong className="setting-label" style={{ display: 'block', marginBottom: 4 }}>Column mapping</strong>
          <ul style={{ margin: 0, paddingLeft: '1.25rem' }}>
            {shownMappings.map(mapping => (
              <li key={mapping.parameterIndex}>
                <strong>{mapping.parameterName}</strong>:{' '}
                {formatColumnMappingSummary(mapping)}
              </li>
            ))}
          </ul>
        </div>
      )}

      {showRemoveCheckbox && (
        <label className="link-data-pool-option" style={{ alignItems: 'center' }}>
          <input
            type="checkbox"
            checked={effectiveRemove}
            disabled={Boolean(fromSourceBlocker)}
            onChange={event => setRemoveUnused(event.target.checked)}
          />
          <span>
            Remove unused local dataset {fromName} from this script
            {fromSourceBlocker && <small style={{ display: 'block' }}>{fromSourceBlocker}</small>}
          </span>
        </label>
      )}

      {allMoving && plan.isLocalFromSource && (plan.tableStepProblem || plan.stepReferences.length > 0) && (
        <p className="new-test-inline-note" role="status">
          {plan.tableStepProblem || `Local dataset ${fromName} will stay in this script because ${plan.stepReferences.length} script reference${plan.stepReferences.length === 1 ? ' reads' : 's read'} it directly.`}
        </p>
      )}
    </ModalDialog>
  )
}
