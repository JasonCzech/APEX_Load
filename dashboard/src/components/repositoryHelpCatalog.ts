import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export const REPOSITORY_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'default',
  eyebrow: 'Repository catalog',
  title: 'Browse and manage domain assets',
  summary:
    'Filter projects, releases, scripts, scenarios, runs, and data pools on compact single-line rows and inspect full relationships in Details.',
  points: [
    'Click any row or asset name to open its identifier, releases, scripts/scenarios/runs cross-links, and single-item actions in Details.',
    'Double-click an asset row or use the row action button to open Scripts, Scenarios, Run archives, or Structure.',
    'Selection checkboxes appear when you hold archive or delete permission for visible asset types.',
  ],
  relatedLinks: [
    { label: 'Scenario library', href: '#/tests' },
    { label: 'Script library', href: '#/scripts' },
    { label: 'Shared assets', href: '#/shared-assets?section=test-data' },
  ],
  docsHref: '#/docs?guide=user-guide&article=orientation',
  docsLabel: 'Open navigation guide',
}

export const REPOSITORY_STRUCTURE_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'structure-default',
  eyebrow: 'Repository structure',
  title: 'Organize categories, projects, and releases',
  summary:
    'Inspect the full domain hierarchy across categories and projects regardless of catalog search filters.',
  points: [
    'Select any category or project heading button to inspect its governance limits, releases, and asset counts in Details.',
    'Use Set as active to switch the top workspace bar to a different project without leaving the Structure view.',
  ],
  relatedLinks: [
    { label: 'Manage workspaces in Settings', href: '#/settings?setting=projects' },
    { label: 'Scenario library', href: '#/tests' },
  ],
  docsHref: '#/docs?guide=user-guide&article=orientation',
  docsLabel: 'Open navigation guide',
}

const REPOSITORY_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'repo-domain': {
    id: 'repo-domain',
    eyebrow: 'Scope',
    title: 'Selected domain',
    summary:
      'Switches the top-level domain hierarchy loaded in both the catalog table and Structure view.',
  },
  'repo-scope': {
    id: 'repo-scope',
    eyebrow: 'Scope',
    title: 'Workspace vs all projects',
    summary:
      'Toggle between the active project workspace and every project you can access in the selected domain.',
    points: [
      'When an application is active in the workspace bar, releases, scripts, scenarios, and runs scope to that application, while projects, data pools, and unassigned items remain project-wide.',
    ],
  },
  'repo-search': {
    id: 'repo-search',
    eyebrow: 'Filter',
    title: 'Search repository',
    summary:
      'Matches asset names, UUIDs, project names, release names, protocols, statuses, script/data pool dependencies, and statuses.',
  },
  'repo-project': {
    id: 'repo-project',
    eyebrow: 'Filter',
    title: 'Project filter',
    summary:
      'Narrows catalog rows to one project in the active domain and updates the release filter list to that project.',
  },
  'repo-release': {
    id: 'repo-release',
    eyebrow: 'Filter',
    title: 'Release filter',
    summary:
      'Shows assets assigned to or historically executed under the chosen release.',
  },
  'repo-status': {
    id: 'repo-status',
    eyebrow: 'Filter',
    title: 'Status filter',
    summary:
      'Filters across unified sentence-case statuses: Active, Archived, Saved, Ready, Complete, Stopped, or Failed.',
  },
  'repo-protocol': {
    id: 'repo-protocol',
    eyebrow: 'Filter',
    title: 'Protocol filter',
    summary:
      'Filters scripts, scenarios, and runs using the selected protocol.',
  },
  'repo-activity': {
    id: 'repo-activity',
    eyebrow: 'Filter',
    title: 'Activity timeframe',
    summary:
      'Limits rows by last activity date using preset rolling windows or an inclusive custom calendar range.',
  },
  'repo-tabs': {
    id: 'repo-tabs',
    eyebrow: 'Navigation',
    title: 'Asset type tabs and context columns',
    summary:
      'Switch between All, single-kind views (Projects, Releases, Scripts, Scenarios, Runs, Data pools), and Structure. Single-kind tabs omit irrelevant columns such as Type or Protocol.',
  },
  'col-name': {
    id: 'col-name',
    eyebrow: 'Column · Sortable',
    title: 'Asset name',
    summary:
      'Displays the asset title. Click any row to load its full description, reference key, summary, and relational links in Details.',
  },
  'col-kind': {
    id: 'col-kind',
    eyebrow: 'Column · Sortable',
    title: 'Asset kind',
    summary:
      'Identifies whether a row is a Project, Release, Script, Scenario, Run, or Data pool on the All tab.',
  },
  'col-project': {
    id: 'col-project',
    eyebrow: 'Column · Sortable',
    title: 'Project',
    summary:
      'Owning project name; category grouping and project ID appear in Details.',
  },
  'col-release': {
    id: 'col-release',
    eyebrow: 'Column · Sortable',
    title: 'Release association',
    summary:
      'Shows the primary release name and additional release count. Details separates explicit assigned releases from historical run releases.',
  },
  'col-status': {
    id: 'col-status',
    eyebrow: 'Column · Sortable',
    title: 'Lifecycle status',
    summary:
      'Shows execution state for runs, authoring health for scripts, or Active/Archived state for releases and data pools.',
  },
  'col-protocol': {
    id: 'col-protocol',
    eyebrow: 'Column · Sortable',
    title: 'Protocol',
    summary:
      'Primary load protocol for scripts, scenarios, and runs; additional protocols appear as a count chip and full list in Details.',
  },
  'col-created-by': {
    id: 'col-created-by',
    eyebrow: 'Column · Sortable',
    title: 'Created by',
    summary:
      'User ID or service principal that created the asset. Full display name, User ID, last editor, and run-by attribution appear in Details.',
  },
  'col-activity': {
    id: 'col-activity',
    eyebrow: 'Column · Sortable',
    title: 'Last activity timestamp',
    summary:
      'Most recent run, archive, update, or creation timestamp recorded on the asset.',
  },
  'structure-categories': {
    id: 'structure-categories',
    eyebrow: 'Structure',
    title: 'Domain categories and projects',
    summary:
      'Categories group related projects inside a domain. Select any category or project card heading to view governance caps, releases, and asset totals in Details.',
  },
}

export function getRepositoryHelpTopic(topicId?: string | null, isStructure = false): WorkspaceHelpTopic {
  if (topicId && REPOSITORY_HELP_TOPICS[topicId]) {
    return REPOSITORY_HELP_TOPICS[topicId]
  }
  return isStructure ? REPOSITORY_STRUCTURE_DEFAULT_HELP_TOPIC : REPOSITORY_DEFAULT_HELP_TOPIC
}
