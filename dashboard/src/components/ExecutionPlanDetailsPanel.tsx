import type { ExecutionPlanEntry } from '../types'
import type { ExecutionPlanListItem } from '../types/executionPlans'
import { formatDateTime } from '../utils/dateTime'
import {
  effectiveOverlapPolicy,
  OVERLAP_POLICY_OPTIONS,
  planCardState,
  planLastRunSentence,
  planReleaseSentence,
} from './executionPlanActivityModel'
import {
  entryInputsBadge,
  FAILURE_POLICY_OPTIONS,
  hasPlanEntryRuntimeOverrides,
  runModeLabel,
} from './executionPlanModels'
import { PlanEntryOverridesBadge } from './PlanEntryOverridesBadge'
import { planEntryLegacyIgnoredMessage, planEntryLegacyIgnoredPaths } from './executionPlanRuntimeSecrets'
import { overrideCount } from './inputsModel'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'

export interface ExecutionPlanInspectionContext {
  plan: ExecutionPlanListItem
  releaseNames: { applications: Record<string, string>; releases: Record<string, string> }
  clock: number
  busy: boolean
  canManage: boolean
  entryScenarioName: (entry: ExecutionPlanEntry) => string
  onRun: (plan: ExecutionPlanListItem) => void
  onEdit: (plan: ExecutionPlanListItem) => void
  onSchedules: (plan: ExecutionPlanListItem) => void
  onApprovals: (plan: ExecutionPlanListItem) => void
  onDelete: (plan: ExecutionPlanListItem) => void
  onViewLastRun?: (plan: ExecutionPlanListItem) => void
}

export default function ExecutionPlanDetailsPanel({ inspection }: { inspection: ExecutionPlanInspectionContext | null }) {
  if (!inspection) return null
  const {
    plan,
    releaseNames,
    clock,
    busy,
    canManage,
    entryScenarioName,
    onRun,
    onEdit,
    onSchedules,
    onApprovals,
    onDelete,
    onViewLastRun,
  } = inspection

  const overlapValue = effectiveOverlapPolicy(plan.overlap_policy)
  const overlapLabel = OVERLAP_POLICY_OPTIONS.find(option => option.value === overlapValue)?.label || overlapValue
  const state = planCardState(plan.activity, clock)
  const sortedEntries = [...plan.entries].sort((a, b) => a.order - b.order)
  const enabledCount = sortedEntries.filter(entry => entry.enabled !== false).length
  const activeRunBlocked = Boolean(plan.activity?.active_run) && overlapValue !== 'allow'
  const lastRun = plan.activity?.last_run
  const lastRunText = planLastRunSentence(plan.activity)

  return (
    <>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Execution plan</h3>
            <strong>{plan.name}</strong>
          </div>
          <div className="settings-companion-badges">
            <span className="pp-pill pp-pill-label pp-pill-info">{runModeLabel(plan.run_mode)}</span>
            {state.kind === 'running' && <span className="pp-pill pp-pill-label pp-pill-info">Running</span>}
          </div>
        </div>

        <dl className="settings-help-kv">
          <div><dt>Run mode</dt><dd>{runModeLabel(plan.run_mode)}</dd></div>
          <div><dt>Overlap policy</dt><dd>{overlapLabel}</dd></div>
          <div><dt>Target placement</dt><dd>{planReleaseSentence(plan, releaseNames)}</dd></div>
          <div><dt>Entries</dt><dd>{enabledCount} enabled · {sortedEntries.length} total</dd></div>
          {plan.created_at && <div><dt>Created</dt><dd>{formatDateTime(plan.created_at)}</dd></div>}
          {plan.updated_at && <div><dt>Updated</dt><dd>{formatDateTime(plan.updated_at)}</dd></div>}
          {lastRunText && <div><dt>Latest activity</dt><dd>{lastRunText}</dd></div>}
        </dl>

        {(canManage || (lastRun && onViewLastRun)) && (
          <div className="settings-inline-actions">
            {canManage && (
              <>
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  disabled={busy || activeRunBlocked}
                  title={activeRunBlocked ? 'A run of this plan is in progress. Its overlap policy does not start another alongside it.' : undefined}
                  onClick={() => onRun(plan)}
                >
                  Run
                </button>
                <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onEdit(plan)}>
                  Edit
                </button>
                <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onSchedules(plan)}>
                  Schedules
                </button>
                <button type="button" className="btn btn-sm btn-secondary" disabled={busy} onClick={() => onApprovals(plan)}>
                  Approvals
                </button>
                <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => onDelete(plan)}>
                  Delete
                </button>
              </>
            )}
            {lastRun && !plan.activity?.active_run && onViewLastRun && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => onViewLastRun(plan)}>
                View last run
              </button>
            )}
          </div>
        )}
      </div>

      <div className="settings-companion-card" data-help-topic="plan-entry-overrides">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">Ordered entries ({sortedEntries.length})</h3>
        </div>
        {sortedEntries.length === 0 ? (
          <p className="settings-help-copy">No entries configured in this plan yet.</p>
        ) : (
          <ol className="workspace-details-list" aria-label={`All entries of ${plan.name}`}>
            {sortedEntries.map((entry, idx) => {
              const legacyIgnored = planEntryLegacyIgnoredPaths(entry.runtime_overrides, entry.runtime_overrides_schema)
              const hasInputs = (entry.data_pools?.length || 0) > 0 || overrideCount(entry.parameter_overrides) > 0
              const failureLabel = entry.enabled === false
                ? 'Turned off'
                : FAILURE_POLICY_OPTIONS.find(option => option.value === (entry.failure_policy || 'halt'))?.summary || 'stops the plan if it fails'
              return (
                <li key={entry.order} className="workspace-details-list-item">
                  <div className="workspace-details-list-main">
                    {entry.scenario_id ? (
                      <a href={preserveWorkspaceScopeHref(`#/tests?view=inspect&scenarioId=${encodeURIComponent(entry.scenario_id)}`, typeof window !== 'undefined' ? window.location.hash : '')}>
                        <strong>{idx + 1}. {entryScenarioName(entry)}</strong>
                      </a>
                    ) : (
                      <strong>{idx + 1}. {entryScenarioName(entry)}</strong>
                    )}
                    <span>{failureLabel}</span>
                    {hasPlanEntryRuntimeOverrides(entry.runtime_overrides) && (
                      <PlanEntryOverridesBadge overrides={entry.runtime_overrides} testId={`detail-plan-entry-${entry.order}-runtime-overrides`} />
                    )}
                    {legacyIgnored.length > 0 && (
                      <span className="pp-pill pp-pill-warning" title={planEntryLegacyIgnoredMessage(legacyIgnored)}>
                        Settings not applied
                      </span>
                    )}
                    {hasInputs && (
                      <span className="pp-pill pp-pill-label">
                        {entryInputsBadge({ data_pools: entry.data_pools || [], parameter_overrides: entry.parameter_overrides })}
                      </span>
                    )}
                  </div>
                </li>
              )
            })}
          </ol>
        )}
      </div>
    </>
  )
}
