import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export const SCENARIO_LIBRARY_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'default',
  eyebrow: 'Scenario library',
  title: 'Configure and launch saved scenarios',
  summary:
    'Scan saved load scenarios on single-line rows, inspect workload composition and past runs in Details, and launch or edit directly.',
  points: [
    'Click any scenario row to inspect its load model, script groups, data pools, host placement, and linked runs in Details.',
    'Double-click a row or use Edit / New run to open the builder or launch a test.',
    'Use selection checkboxes to change application/release assignments or bulk-delete without disrupting inspection.',
  ],
  relatedLinks: [
    { label: 'Script library', href: '#/scripts' },
    { label: 'Results', href: '#/results' },
    { label: 'Repository', href: '#/repository' },
  ],
  docsHref: '#/docs?guide=user-guide&article=scenarios',
  docsLabel: 'Open scenario guide',
}

export const EXECUTION_PLANS_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'plans-default',
  eyebrow: 'Execution plans',
  title: 'Orchestrate multi-scenario runs',
  summary:
    'Chain scenarios sequentially or in parallel with per-entry failure policies, runtime overrides, schedules, and approvals.',
  points: [
    'Select any plan card to inspect the full ordered entry list, overrides, data bindings, and run activity in Details.',
    'Execution plan runtime and data overrides layer cleanly over each underlying scenario without mutating it.',
  ],
  relatedLinks: [
    { label: 'Monitoring schedules', href: '#/monitoring?category=schedules' },
    { label: 'Results', href: '#/results' },
  ],
  docsHref: '#/docs?guide=user-guide&article=scenarios',
  docsLabel: 'Open execution plans guide',
}

const SCENARIO_LIBRARY_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'scenario-search': {
    id: 'scenario-search',
    eyebrow: 'Filter',
    title: 'Search scenarios',
    summary:
      'Filter by scenario name, reference key (ref key), script names, data pools, host targets, browser summary, duration, or associated releases.',
  },
  'archive-state': {
    id: 'archive-state',
    eyebrow: 'Filter',
    title: 'Scenario archive state',
    summary:
      'Switch between active scenarios, archived scenarios kept for audit history, or all saved scenarios.',
    callout: 'Your archive filter selection stays persisted across views within this project.',
  },
  'assignment-filter': {
    id: 'assignment-filter',
    eyebrow: 'Filter',
    title: 'Application and release assignment',
    summary:
      'Filter scenarios explicitly assigned to an application or release. Unassigned scenarios remain in the project library.',
  },
  'run-release-filter': {
    id: 'run-release-filter',
    eyebrow: 'Filter',
    title: 'Run release history',
    summary:
      'Filter scenarios by releases they have historically run against.',
  },
  'source-filter': {
    id: 'source-filter',
    eyebrow: 'Federation',
    title: 'Workspace source',
    summary:
      'View local controller scenarios, remote federated scenarios, or both combined.',
  },
  'col-source': {
    id: 'col-source',
    eyebrow: 'Column',
    title: 'Source',
    summary:
      'Indicates whether a scenario row comes from the local workspace or a federated remote workspace.',
  },
  'col-name': {
    id: 'col-name',
    eyebrow: 'Column · Sortable',
    title: 'Scenario',
    summary:
      'Shows scenario name alongside compact archive or runtime repair badges. Open Details to inspect reference key, host placement, browser settings, and duplicate-name alerts.',
  },
  'col-workload': {
    id: 'col-workload',
    eyebrow: 'Column · Sortable',
    title: 'Workload',
    summary:
      'Summarizes load model, peak VUsers across all groups, and configured duration. Sorting orders scenarios by peak VUsers.',
  },
  'col-groups': {
    id: 'col-groups',
    eyebrow: 'Column · Sortable',
    title: 'Script groups',
    summary:
      'Number of script groups in the scenario. Inspect the row in Details to see every script, role, readiness status, and per-group VUsers.',
  },
  'col-assignment': {
    id: 'col-assignment',
    eyebrow: 'Column · Sortable',
    title: 'Assignment',
    summary:
      'Application and releases the scenario is explicitly filed under. Historical run releases remain tracked separately inside Details.',
  },
  'col-runs': {
    id: 'col-runs',
    eyebrow: 'Column · Sortable',
    title: 'Runs',
    summary:
      'Total recorded results linked to this scenario. Click the row to browse and refresh past runs in Details.',
  },
  'col-created-by': {
    id: 'col-created-by',
    eyebrow: 'Column · Sortable',
    title: 'Created by',
    summary:
      'User ID or service principal that created the scenario. Full display name, User ID, last editor, and timestamps appear in Details.',
  },
  'col-created': {
    id: 'col-created',
    eyebrow: 'Column · Sortable',
    title: 'Created',
    summary:
      'Date when the scenario was first created in this project. Full timestamp, editor attribution, and activity history appear in Details.',
  },
  'col-updated': {
    id: 'col-updated',
    eyebrow: 'Column · Sortable',
    title: 'Updated',
    summary:
      'Timestamp when the scenario definition was last modified or created.',
  },
  'col-actions': {
    id: 'col-actions',
    eyebrow: 'Column',
    title: 'Row actions',
    summary:
      'Primary New run (or Inspect for viewers; Pull for remote items). Secondary actions—Edit, Edit run settings, Review data, Duplicate, Add to plan, Archive/Restore, transfer, and Delete—live in the Details panel.',
  },
  'plan-run-mode': {
    id: 'plan-run-mode',
    eyebrow: 'Execution plans',
    title: 'Run mode & overlap policy',
    summary:
      'Parallel plans start all enabled scenarios together; sequential plans execute entries in order and honor per-entry stop/continue failure policies.',
    callout: 'Overlap policy controls whether a new plan run starts alongside an active run, queues, or is skipped.',
  },
  'plan-entry-overrides': {
    id: 'plan-entry-overrides',
    eyebrow: 'Execution plans',
    title: 'Per-entry runtime & data overrides',
    summary:
      'Each plan entry can layer partial runtime settings, data pool bindings, and parameter overrides over the scenario defaults for that run.',
  },
  'plan-schedules-approvals': {
    id: 'plan-schedules-approvals',
    eyebrow: 'Execution plans',
    title: 'Schedules & approvals',
    summary:
      'Attach recurring or capacity-timeslot schedules and inspect queued approval holds before execution.',
  },
}

export function getScenarioLibraryHelpTopic(key?: string | null): WorkspaceHelpTopic | null {
  if (!key) return null
  return SCENARIO_LIBRARY_HELP_TOPICS[key] || null
}
