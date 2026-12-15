import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export const SCRIPT_LIBRARY_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'default',
  eyebrow: 'Script library',
  title: 'Browse and manage project scripts',
  summary:
    'Review reusable scripts in compact single-line rows, inspect identity and authoring health in Details, and open the script editor on double-click or via Edit.',
  points: [
    'Click any row to inspect metadata, folder path, secret readiness, linked scenarios, and recent runs in Details.',
    'Double-click a local script row or choose Edit / View to open the script workspace.',
    'Use selection checkboxes for bulk moves, application/release assignments, or deletion without changing the inspected script.',
  ],
  relatedLinks: [
    { label: 'Shared assets', href: '#/shared-assets' },
    { label: 'Scenario library', href: '#/tests' },
  ],
  docsHref: '#/docs?guide=user-guide&article=authoring',
  docsLabel: 'Open script authoring guide',
}

const SCRIPT_LIBRARY_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'script-search': {
    id: 'script-search',
    eyebrow: 'Filter',
    title: 'Search scripts',
    summary:
      'Filter scripts by script name, reference key (ref key), runtime protocol, version, folder path, or associated release.',
    points: [
      'Matching updates both local scripts and federated remote-only script rows.',
      'Reference keys remain searchable here even though they move out of the table row into Details.',
    ],
  },
  'archive-state': {
    id: 'archive-state',
    eyebrow: 'Filter',
    title: 'Script archive state',
    summary:
      'Switch between active scripts, archived scripts restored only for audit/history, or both states together.',
    callout: 'Your archive view choice stays scoped to this project filter selection.',
  },
  'assignment-filter': {
    id: 'assignment-filter',
    eyebrow: 'Filter',
    title: 'Application and release assignment',
    summary:
      'Narrow the library to scripts explicitly assigned to an application or release in the repository.',
    relatedLinks: [
      { label: 'Repository', href: '#/repository' },
    ],
  },
  'run-release-filter': {
    id: 'run-release-filter',
    eyebrow: 'Filter',
    title: 'Run release associations',
    summary:
      'Filter by releases inferred from completed or queued scenario runs referencing each script.',
  },
  'folder-filter': {
    id: 'folder-filter',
    eyebrow: 'Organization',
    title: 'Folder filter',
    summary:
      'Filter scripts by hierarchical project folder path or show Unfiled scripts sitting at the project root.',
    points: [
      'Nested folders appear using their full Parent / Child path.',
      'Use Move to folder… from a row menu, bulk actions, or Details to reorganize scripts.',
    ],
  },
  'source-filter': {
    id: 'source-filter',
    eyebrow: 'Federation',
    title: 'Workspace source filter',
    summary:
      'Toggle between local project scripts, federated remote workspace scripts, or a unified view across both.',
  },
  'health-filters': {
    id: 'health-filters',
    eyebrow: 'Readiness',
    title: 'Local authoring health summary',
    summary:
      'Filter local scripts by authoring health classification: Ready (static checks passed), Needs review, or Blocked.',
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Review authoring health checks',
  },
  'col-source': {
    id: 'col-source',
    eyebrow: 'Column',
    title: 'Source',
    summary:
      'Indicates whether a row lives in the local controller database or a linked federated remote workspace.',
  },
  'col-name': {
    id: 'col-name',
    eyebrow: 'Column · Sortable',
    title: 'Script',
    summary:
      'Displays the script name and archive marker on one line. Open Details to inspect reference key, version, GitHub status, and duplicate-name alerts.',
    points: [
      'Click the row to load full script details in the right rail.',
      'Double-click a local script row to open its authoring editor.',
    ],
  },
  'col-protocol': {
    id: 'col-protocol',
    eyebrow: 'Column · Sortable',
    title: 'Protocol',
    summary:
      'Primary runtime engine protocol (such as http, browser, grpc, websocket, kafka, or eventhubs) sorted alphabetically.',
  },
  'col-folder': {
    id: 'col-folder',
    eyebrow: 'Column · Sortable',
    title: 'Folder',
    summary:
      'Resolved hierarchical folder path within the current project. Unfiled scripts sit at the project root and sort after named folders.',
  },
  'col-assignment': {
    id: 'col-assignment',
    eyebrow: 'Column · Sortable',
    title: 'Assignment',
    summary:
      'Explicit application and release ownership attached to the script. Historical run releases remain listed separately inside Details.',
    relatedLinks: [
      { label: 'Repository', href: '#/repository' },
    ],
  },
  'col-health': {
    id: 'col-health',
    eyebrow: 'Column · Sortable',
    title: 'Authoring health',
    summary:
      'Summarizes static validation score, blockers, warnings, and project secret readiness. Click the health pill or inspect the row to view specific findings.',
    docsHref: '#/docs?guide=user-guide&article=data',
    docsLabel: 'Parameters, data & secrets guide',
  },
  'col-scenarios': {
    id: 'col-scenarios',
    eyebrow: 'Column · Sortable',
    title: 'Scenario usage',
    summary:
      'Count of saved scenarios that include this script in one or more groups. Open Details to jump directly to linked scenarios and recent runs.',
    relatedLinks: [
      { label: 'Scenario library', href: '#/tests' },
    ],
  },
  'col-created-by': {
    id: 'col-created-by',
    eyebrow: 'Column · Sortable',
    title: 'Created by',
    summary:
      'User ID or service principal that created the script. Full display name, User ID, last editor, and timestamps appear in Details.',
  },
  'col-created': {
    id: 'col-created',
    eyebrow: 'Column · Sortable',
    title: 'Created',
    summary:
      'Date when the script was first created in this project. Full timestamp, editor attribution, and activity history appear in Details.',
  },
  'col-last-run': {
    id: 'col-last-run',
    eyebrow: 'Column · Sortable',
    title: 'Last run',
    summary:
      'Timestamp of the most recent test run that executed this script, or Never if no linked scenario has run yet.',
  },
  'col-actions': {
    id: 'col-actions',
    eyebrow: 'Column',
    title: 'Row actions',
    summary:
      'Primary Edit (or View for archived scripts; Pull for remote items). Secondary actions—transfer, folder move, secret binding, archive, and delete—live in the Details panel.',
  },
}

export function getScriptLibraryHelpTopic(key?: string | null): WorkspaceHelpTopic | null {
  if (!key) return null
  return SCRIPT_LIBRARY_HELP_TOPICS[key] || null
}
