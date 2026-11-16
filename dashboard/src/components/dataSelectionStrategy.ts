// Selection strategy labels for data bindings. They live apart from
// scenarioDataBindingModel so read-only views (the run manifest on the Test
// execution route) can format a strategy without loading the binding editor's
// script data-usage scanning.

/** How a read-only snapshot hands out its rows, as the Scenario Builder and the plan editor label it. */
export type SnapshotStrategy = 'sequential' | 'random' | 'unique' | 'pop'

const REUSING_ROWS_HELP = 'Sequential and random selection can reuse rows. Use unique selection when identities must not be reused.'

export const SNAPSHOT_STRATEGY_CHOICES: { value: SnapshotStrategy; label: string; help: string }[] = [
  { value: 'sequential', label: 'Sequential rows', help: REUSING_ROWS_HELP },
  { value: 'random', label: 'Random rows', help: REUSING_ROWS_HELP },
  { value: 'unique', label: 'Unique rows', help: 'Unique selection assigns a stable row per VUser, reused across its iterations. The runtime wraps when rows are insufficient; scenario validation blocks known unique-row shortages. Validate the data pool against peak VUsers before running.' },
  { value: 'pop', label: 'Each row once', help: 'Each row is used once and is not handed out again in the run. When the rows run out, an iteration that needs a row fails with a data-source-exhausted error; scenario validation flags a load model that draws more rows than the data pool holds.' },
]

export const LIVE_STRATEGY_LABELS: Record<string, string> = {
  manual: 'Use explicit script actions',
  next: 'Read next row',
  pop: 'Remove next row',
  lease: 'Lease a work item',
}

/** Formats a selection strategy for display according to snapshot vs live-table semantics. */
export function formatDataSelectionStrategy(strategy: string | undefined, source?: string): string {
  if (!strategy) return '—'
  if (source === 'live_table' || source === 'project_table' || source === 'live') {
    return LIVE_STRATEGY_LABELS[strategy] ?? strategy.replace(/_/g, ' ')
  }
  return SNAPSHOT_STRATEGY_CHOICES.find(choice => choice.value === strategy)?.label ?? strategy.replace(/_/g, ' ')
}

/** The choice for a stored strategy; an unknown or missing one reads as sequential. */
export function snapshotStrategyChoice(strategy: string | undefined) {
  return SNAPSHOT_STRATEGY_CHOICES.find(choice => choice.value === strategy) ?? SNAPSHOT_STRATEGY_CHOICES[0]
}
