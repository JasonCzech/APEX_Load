import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export const ACTIVITY_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'default',
  eyebrow: 'Object activity',
  title: 'Audit changes across project assets',
  summary:
    'Scan script, scenario, run, and imported result events on single-line rows, sort the loaded page by any column, and inspect full attribution or field diffs in Details.',
  points: [
    'Click any row to load complete actor identity, resource IDs, recorded timestamps, and every modified field in Details.',
    'Deleted objects remain searchable and inspectable here even after their underlying script, scenario, or run is gone.',
    'Sorting reorders the currently loaded page of 50 events; use Apply filters to query the full project trail.',
  ],
  relatedLinks: [
    { label: 'Scenario library', href: '#/tests' },
    { label: 'Script library', href: '#/scripts' },
    { label: 'Results', href: '#/results' },
    { label: 'Repository', href: '#/repository' },
  ],
  docsHref: '#/docs?guide=user-guide&article=orientation',
  docsLabel: 'Open navigation guide',
}

const ACTIVITY_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'filter-object': {
    id: 'filter-object',
    eyebrow: 'Filter',
    title: 'Object name search',
    summary:
      'Match events by recorded object name or partial substring across active and deleted scripts, scenarios, runs, and imported results.',
    points: [
      'Matches the object name captured at the time of the event even if the object was later renamed or deleted.',
      'Press Enter or click Apply filters to submit the updated query to the controller.',
    ],
  },
  'filter-actor': {
    id: 'filter-actor',
    eyebrow: 'Filter',
    title: 'Actor identity',
    summary:
      'Filter events by the recorded actor subject identifier (such as a username, local subject, or service account principal).',
    points: [
      'Select any row and click Filter by actor in Details to fill the exact subject and reload matching events.',
    ],
  },
  'filter-type': {
    id: 'filter-type',
    eyebrow: 'Filter',
    title: 'Object type',
    summary:
      'Limit the activity feed to Scripts, Scenarios, Runs and results, or Imported results.',
  },
  'filter-action': {
    id: 'filter-action',
    eyebrow: 'Filter',
    title: 'Action filter',
    summary:
      'Filter by lifecycle operation such as Created, Modified, Deleted, Moved, Archived, Restored, Started, Stopped, or Result artifacts deleted.',
  },
  'filter-after': {
    id: 'filter-after',
    eyebrow: 'Filter',
    title: 'From (local time)',
    summary:
      'Include events recorded at or after the chosen local date and time (converted to UTC when sent to the controller).',
  },
  'filter-before': {
    id: 'filter-before',
    eyebrow: 'Filter',
    title: 'Through (local time)',
    summary:
      'Include events recorded up to the chosen local date and time. Must follow the start timestamp when both bounds are set.',
  },
  'filter-apply': {
    id: 'filter-apply',
    eyebrow: 'Query',
    title: 'Apply filters',
    summary:
      'Submits all current search and secondary filter criteria, resets pagination to page 1, and updates the shareable URL query string.',
  },
  'col-time': {
    id: 'col-time',
    eyebrow: 'Column · Sortable',
    title: 'Recorded timestamp',
    summary:
      'Local date and time (to the second) when the controller recorded the audit event. Sorts numerically by timestamp across the loaded page.',
  },
  'col-object': {
    id: 'col-object',
    eyebrow: 'Column · Sortable',
    title: 'Object name',
    summary:
      'Name of the script, scenario, run, or imported result, annotated with (deleted) when removed. Select the row for its ID and full details.',
  },
  'col-type': {
    id: 'col-type',
    eyebrow: 'Column · Sortable',
    title: 'Object type',
    summary:
      'Identifies whether the audited asset is a Script, Scenario, Run, or Imported result.',
  },
  'col-action': {
    id: 'col-action',
    eyebrow: 'Column · Sortable',
    title: 'Action',
    summary:
      'Operator-facing name of the lifecycle action recorded by the controller (for example Created, Modified, Archived, Restored, or Deleted).',
  },
  'col-actor': {
    id: 'col-actor',
    eyebrow: 'Column · Sortable',
    title: 'Actor user ID',
    summary:
      'User ID or service principal that triggered the event. Full display name, User ID, actor type, and initiating principal appear in Details.',
  },
  'col-status': {
    id: 'col-status',
    eyebrow: 'Column · Sortable',
    title: 'Outcome',
    summary:
      'Recorded audit status returned by the controller operation (for example success or failed).',
  },
  'col-changes': {
    id: 'col-changes',
    eyebrow: 'Column · Sortable',
    title: 'Changed fields',
    summary:
      'Compact preview of modified fields when a partial update recorded a field list (for example primary +N). Select a row to inspect every field in Details.',
  },
  'col-actions': {
    id: 'col-actions',
    eyebrow: 'Column',
    title: 'Row actions',
    summary:
      'Direct Open link to non-deleted objects, or Deleted status when the asset has been removed. Quick filter and copy actions live in Details.',
  },
}

export function getActivityHelpTopic(topicId?: string | null): WorkspaceHelpTopic {
  if (!topicId) return ACTIVITY_DEFAULT_HELP_TOPIC
  return ACTIVITY_HELP_TOPICS[topicId] ?? ACTIVITY_DEFAULT_HELP_TOPIC
}
