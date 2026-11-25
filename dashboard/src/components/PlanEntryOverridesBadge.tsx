import type { PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import { effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { planEntryOverridePaths } from './executionPlanModels'

export function PlanEntryOverridesBadge({ overrides, testId }: { overrides?: PartialRuntimeSettingsOverride; testId: string }) {
  const paths = planEntryOverridePaths(overrides)
  if (paths.length === 0) return <span className="pp-pill pp-pill-label" data-testid={testId}>Runtime overrides</span>
  return (
    <details className="pp-entry-overrides">
      <summary className="pp-pill pp-pill-label" title={paths.join(', ')} data-testid={testId}>Runtime overrides</summary>
      <ul aria-label="Overridden settings">
        {paths.map(path => <li key={path}>{effectiveRuntimeFieldLabel(path)} <code>{path}</code></li>)}
      </ul>
    </details>
  )
}
