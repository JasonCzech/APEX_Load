import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export interface ResultsHelpOptions {
  canOpenAdminSettingsPage?: boolean
}

const RETENTION_SETTINGS_HREF = '#/settings?setting=retention'

export const RESULTS_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'default',
  eyebrow: 'Results archive',
  title: 'Compare, inspect, and open run archives',
  summary:
    'Scan completed runs on compact single-line rows, inspect SLA verdicts and archive details in Details, compare runs side by side, or open full reports.',
  points: [
    'Click any row to load its on-demand SLA assessment, groups, generator shards, actors, and activity in Details.',
    'Select 2 to 10 archived local results with checkboxes to run a cross-run baseline comparison.',
    'Double-click a local run row or click View results to open the full run report.',
  ],
  relatedLinks: [
    { label: 'Release trends', href: '#/dashboard' },
    { label: 'Command Center', href: '#/command-center' },
    { label: 'Test schedules', href: '#/schedules' },
    { label: 'Scenario library', href: '#/tests' },
    { label: 'Script library', href: '#/scripts' },
    { label: 'Repository', href: '#/repository' },
    { label: 'Archive retention', href: RETENTION_SETTINGS_HREF, allowed: false },
  ],
  docsHref: '#/docs?guide=user-guide&article=results',
  docsLabel: 'Open results guide',
}

const RESULTS_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'results-search': {
    id: 'results-search',
    eyebrow: 'Filter',
    title: 'Search results',
    summary:
      'Filter visible runs by run name, reference key (ref key), run UUID, script or group name, release label, or remote content hash.',
    relatedLinks: [
      { label: 'Scenario library', href: '#/tests' },
    ],
  },
  'from-date': {
    id: 'from-date',
    eyebrow: 'Filter',
    title: 'Started from date',
    summary:
      'Show runs that started on or after midnight of the selected local calendar date.',
    relatedLinks: [
      { label: 'Test schedules', href: '#/schedules' },
    ],
  },
  'to-date': {
    id: 'to-date',
    eyebrow: 'Filter',
    title: 'Started through date',
    summary:
      'Include runs starting through the end of the selected local calendar date.',
    relatedLinks: [
      { label: 'Test schedules', href: '#/schedules' },
    ],
  },
  'release-filter': {
    id: 'release-filter',
    eyebrow: 'Filter',
    title: 'Associated release',
    summary:
      'Filter runs across releases in the active application, including unassigned runs or mapped remote releases.',
    relatedLinks: [
      { label: 'Release trends', href: '#/dashboard' },
    ],
  },
  'status-filter': {
    id: 'status-filter',
    eyebrow: 'Filter',
    title: 'Lifecycle status filter',
    summary:
      'Filter by execution outcome: Complete, Stopped by operator, Failed, or Aborted.',
    relatedLinks: [
      { label: 'Command Center', href: '#/command-center' },
    ],
  },
  'archive-filter': {
    id: 'archive-filter',
    eyebrow: 'Filter',
    title: 'Archive state filter',
    summary:
      'Separate runs whose compressed result archive is finalized from runs without an archive ready.',
    relatedLinks: [
      { label: 'Archive retention', href: RETENTION_SETTINGS_HREF, allowed: false },
    ],
  },
  'baseline-filter': {
    id: 'baseline-filter',
    eyebrow: 'Filter',
    title: 'Pinned baseline filter',
    summary:
      'Narrow the catalog to runs pinned as reference baselines for regression and release-readiness comparisons.',
    relatedLinks: [
      { label: 'Release trends', href: '#/dashboard' },
    ],
  },
  'source-filter': {
    id: 'source-filter',
    eyebrow: 'Federation',
    title: 'Workspace source',
    summary:
      'Inspect results recorded on this controller, results from a connected remote workspace, or both combined.',
  },
  'compare-baseline': {
    id: 'compare-baseline',
    eyebrow: 'Comparison',
    title: 'Baseline run reference',
    summary:
      'Choose which selected run anchors all side-by-side deltas. A pinned baseline is selected automatically when present; otherwise the oldest run starts as the reference.',
    points: [
      'Open in baseline comparison hands off the newest non-baseline run as the candidate against up to five selected baselines.',
    ],
  },
  'compare-population': {
    id: 'compare-population',
    eyebrow: 'Comparison',
    title: 'Measurement population',
    summary:
      'Switch between named transactions and individual protocol requests or actions so runs are compared on identical measurement boundaries.',
  },
  'compare-action': {
    id: 'compare-action',
    eyebrow: 'Comparison',
    title: 'Transaction or action scope',
    summary:
      'Filter comparison cards, summary curves, and CSV exports to a single shared transaction or request across every selected run.',
  },
  'compare-summary-curves': {
    id: 'compare-summary-curves',
    eyebrow: 'Comparison',
    title: 'Archived summary curves',
    summary:
      'Overlays interval summary series across compared runs using elapsed run clock (or representative sample order when timestamps are absent).',
    points: [
      'Each run uses up to 5,000 representative samples so multi-run overlays stay responsive.',
      'Select TPS, ART, percentiles, Errors, or SLA misses to update both the curve and the side-by-side delta matrix below.',
    ],
  },
  'col-source': {
    id: 'col-source',
    eyebrow: 'Column · Sortable',
    title: 'Archive and federation source',
    summary:
      'Shows whether a row lives on this local controller or a connected remote workspace. Sync status, hashes, and remote links appear in Details.',
  },
  'col-name': {
    id: 'col-name',
    eyebrow: 'Column · Sortable',
    title: 'Run name and baseline pin',
    summary:
      'Displays the run title alongside an inline Baseline badge when pinned. Copyable run IDs, reference keys, execution-plan links, and SLA headlines appear in Details.',
  },
  'col-status': {
    id: 'col-status',
    eyebrow: 'Column · Sortable',
    title: 'Lifecycle status vs SLA verdict',
    summary:
      'Status reflects how the test stopped or completed. Per-run SLA verdicts, validity checks, and root-cause summaries load on demand in Details or the Run Report.',
    points: [
      'A run marked Complete can still violate SLA latency or error budgets — inspect the verdict in Details before treating it as passing.',
      'Stopped by operator indicates a deliberate manual stop rather than an engine crash.',
    ],
    relatedLinks: [
      { label: 'Command Center', href: '#/command-center' },
    ],
    docsHref: '#/docs?guide=user-guide&article=results',
  },
  'col-vusers': {
    id: 'col-vusers',
    eyebrow: 'Column · Sortable',
    title: 'Peak VUsers',
    summary:
      'Configured peak virtual user count across the run’s active load groups.',
  },
  'col-groups': {
    id: 'col-groups',
    eyebrow: 'Column · Sortable',
    title: 'Script groups',
    summary:
      'Number of script groups participating in the run. Select the row to view each group’s protocol, script, and virtual user allocation in Details.',
  },
  'col-created-by': {
    id: 'col-created-by',
    eyebrow: 'Column · Sortable',
    title: 'Created by',
    summary:
      'User ID or service principal that created or imported the result. Full display name, User ID, run-by, stopped-by, and last-edited attribution appear in Details.',
  },
  'col-started': {
    id: 'col-started',
    eyebrow: 'Column · Sortable',
    title: 'Run start timestamp',
    summary:
      'When the run started (or was created if start time was not recorded).',
  },
  'col-elapsed': {
    id: 'col-elapsed',
    eyebrow: 'Column · Sortable',
    title: 'Elapsed lifecycle time',
    summary:
      'Measured elapsed duration between recorded start and end timestamps; configured scenario duration is never substituted.',
    points: [
      'Archive percentiles use mergeable DurationSketch sketches, while summary curves show Named transaction or request populations.',
      'Browser tests also record Core Web Vitals (LCP, CLS, INP) for comparison across platforms and engines.',
    ],
  },
  'col-archive': {
    id: 'col-archive',
    eyebrow: 'Column · Sortable',
    title: 'Archive and retention evidence',
    summary:
      'Total archived request plus named-transaction rows ready for reporting and baseline comparison.',
    points: [
      'Raw archive row counts include both request samples and wrapping transactions, so row counts exceed transaction counts.',
      'Only archived local runs with ready evidence can be pinned as a Baseline or included in cross-run comparisons.',
    ],
    relatedLinks: [
      { label: 'Archive retention', href: RETENTION_SETTINGS_HREF, allowed: false },
    ],
  },
}

function applyResultsHelpAccess(topic: WorkspaceHelpTopic, options?: ResultsHelpOptions): WorkspaceHelpTopic {
  if (!topic.relatedLinks?.some(link => link.href === RETENTION_SETTINGS_HREF)) return topic
  const allowRetention = Boolean(options?.canOpenAdminSettingsPage)
  return {
    ...topic,
    relatedLinks: topic.relatedLinks.map(link => (
      link.href === RETENTION_SETTINGS_HREF ? { ...link, allowed: allowRetention } : link
    )),
  }
}

export function getResultsHelpTopic(topicId?: string | null, options?: ResultsHelpOptions): WorkspaceHelpTopic {
  const base = topicId ? (RESULTS_HELP_TOPICS[topicId] ?? RESULTS_DEFAULT_HELP_TOPIC) : RESULTS_DEFAULT_HELP_TOPIC
  return applyResultsHelpAccess(base, options)
}
