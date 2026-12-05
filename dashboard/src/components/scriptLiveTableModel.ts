import type { LiveTableOptions, ScenarioDataPoolBinding } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { dataBindingIssues, type DataBindingIssueField } from './scenarioDataBindingModel'
import { isProjectLiveTableDataset, LIVE_TABLE_DATASET_TYPE } from './liveTableDatasetLabels'

type LiveTableLink = NonNullable<ScriptDataSource['live_table']>

/** The binding the existing live table editors edit, for a script's live table dataset. */
export function bindingFromLiveTableDataset(source: ScriptDataSource): ScenarioDataPoolBinding {
  const link: LiveTableLink = source.live_table || {}
  const selection = (link.selection || 'manual') as ScenarioDataPoolBinding['selection_strategy']
  if (isProjectLiveTableDataset(source)) {
    return {
      alias: source.name, access_mode: 'live', scope: 'project', pool_id: '', project_table_id: link.project_table_id || '',
      selection_strategy: selection,
      live_options: compact({ empty_policy: link.empty_policy, wait_ms: link.wait_ms, operation_timeout_ms: link.operation_timeout_ms }) as LiveTableOptions,
    }
  }
  return {
    alias: source.name, access_mode: 'live', scope: 'run', pool_id: source.pool_id || '', pool_name: source.pool_name,
    selection_strategy: selection,
    // Unset keys are left out, so the editors' defaults show through them.
    live_options: compact({
      columns: source.columns?.length ? [...source.columns] : undefined,
      profile: link.profile, seed_policy: link.seed_policy, durability: link.durability, end_mode: link.end_mode,
      output_pool_name: link.output_pool_name, empty_policy: link.empty_policy, wait_ms: link.wait_ms,
      operation_timeout_ms: link.operation_timeout_ms, lease_ttl_ms: link.lease_ttl_ms, max_lease_lifetime_ms: link.max_lease_lifetime_ms,
      max_delivery_attempts: link.max_delivery_attempts, max_rows: link.max_rows, max_bytes: link.max_bytes,
      max_result_bytes: link.max_result_bytes, retry_window_ms: link.retry_window_ms, max_receipts: link.max_receipts,
    }) as LiveTableOptions,
  }
}

/** Drops unset and zero-valued fields, so a declaration never stores defaults. */
function compact<T extends object>(value: T): T {
  const out: Record<string, unknown> = {}
  for (const [key, field] of Object.entries(value)) {
    if (field === undefined || field === null || field === '' || field === 0) continue
    out[key] = field
  }
  return out as T
}

/**
 * The script dataset a live table binding becomes. Project scope writes only
 * the options a project link accepts; unset options are omitted, so the
 * controller's defaults apply.
 */
export function liveTableDatasetFromBinding(binding: ScenarioDataPoolBinding, hints: { poolName?: string; projectTableName?: string } = {}): ScriptDataSource {
  const options = binding.live_options || {}
  const selection = binding.selection_strategy && binding.selection_strategy !== 'manual' ? binding.selection_strategy : undefined
  // The controller's default timeout (120 s for a project or durable table, else 10 s) is not written.
  const defaultTimeout = binding.scope === 'project' || options.durability === 'durable' ? 120000 : 10000
  const timeout = options.operation_timeout_ms === defaultTimeout ? undefined : options.operation_timeout_ms
  if (binding.scope === 'project') {
    return {
      name: binding.alias.trim(), type: LIVE_TABLE_DATASET_TYPE, strategy: '', first_row_header: false,
      live_table: compact<LiveTableLink>({
        scope: 'project', project_table_id: binding.project_table_id || '', project_table_name: hints.projectTableName || '',
        selection, empty_policy: options.empty_policy === 'error' ? undefined : options.empty_policy,
        wait_ms: options.wait_ms, operation_timeout_ms: timeout,
      }),
    }
  }
  const empty = options.seed_policy === 'empty'
  const columns = (options.columns || []).filter(Boolean)
  const poolId = empty ? '' : binding.pool_id || ''
  const poolName = empty ? '' : hints.poolName || binding.pool_name || ''
  return {
    name: binding.alias.trim(), type: LIVE_TABLE_DATASET_TYPE, strategy: '', first_row_header: false,
    ...(poolId ? { pool_id: poolId } : {}),
    ...(poolName ? { pool_name: poolName } : {}),
    ...(columns.length ? { columns } : {}),
    live_table: compact<LiveTableLink>({
      selection, profile: options.profile === 'native_queue' ? undefined : options.profile,
      seed_policy: empty ? 'empty' : undefined, durability: options.durability === 'memory' ? undefined : options.durability,
      end_mode: options.end_mode === 'discard' ? undefined : options.end_mode, output_pool_name: options.output_pool_name,
      empty_policy: options.empty_policy === 'error' ? undefined : options.empty_policy, wait_ms: options.wait_ms,
      operation_timeout_ms: timeout, lease_ttl_ms: options.lease_ttl_ms, max_lease_lifetime_ms: options.max_lease_lifetime_ms,
      max_delivery_attempts: options.max_delivery_attempts, max_rows: options.max_rows, max_bytes: options.max_bytes,
      max_result_bytes: options.max_result_bytes, retry_window_ms: options.retry_window_ms, max_receipts: options.max_receipts,
    }),
  }
}

export interface LiveTableDatasetProblem {
  field: DataBindingIssueField | 'name' | 'limits'
  message: string
}

/** The controller's ranges for the options the binding rules check only from below. */
const OPTION_RANGES: [keyof LiveTableOptions, number, number, string][] = [
  ['operation_timeout_ms', 1, 120000, 'Operation timeout'],
  ['lease_ttl_ms', 1000, 300000, 'Lease time'],
  ['max_lease_lifetime_ms', 1, 1800000, 'Maximum lease lifetime'],
  ['max_delivery_attempts', 1, 100, 'Delivery attempts'],
  ['max_rows', 1, 100000, 'Maximum rows'],
  ['max_bytes', 1, 8388608, 'Maximum bytes'],
  ['max_result_bytes', 1, 262144, 'Maximum result bytes'],
  ['retry_window_ms', 60000, 600000, 'Retry window'],
  ['max_receipts', 1, 100000, 'Maximum receipts'],
]

const sentence = (message: string) => message.charAt(0).toUpperCase() + message.slice(1)

/**
 * Why the live table cannot be saved as it is: the binding rules the scenario
 * editor used, without their "Binding N:" prefix, plus the dataset name and a
 * seed that names a run (a script cannot declare one).
 */
export function liveTableDatasetProblems(script: ScriptDefinition, binding: ScenarioDataPoolBinding, { editingIndex }: { editingIndex?: number } = {}): LiveTableDatasetProblem[] {
  const problems: LiveTableDatasetProblem[] = []
  const name = binding.alias.trim()
  if (!name) problems.push({ field: 'name', message: 'Enter a data name.' })
  else if (!/^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(name)) problems.push({ field: 'name', message: 'Start with a letter or underscore, then letters, digits, _ or -, at most 64 characters.' })
  else if ((script.data_sources || []).some((source, index) => index !== editingIndex && source.name.trim().toLowerCase() === name.toLowerCase())) problems.push({ field: 'name', message: `The script already has a dataset named ${name}.` })
  if (binding.live_options?.seed_policy === 'original_seed') problems.push({ field: 'seed_run_id', message: 'A script cannot start from a prior run\'s seed; choose another starting data.' })
  for (const issue of dataBindingIssues([{ ...binding, alias: name || 'data' }])) {
    // The name check above covers the alias rules.
    if (issue.field === 'alias') continue
    problems.push({ field: issue.field, message: sentence(issue.message.replace(/^Binding \d+: /, '')) })
  }
  const options = binding.live_options || {}
  const durable = binding.scope === 'project' || options.durability === 'durable'
  for (const [key, min, max, label] of OPTION_RANGES) {
    const value = options[key]
    if (typeof value !== 'number' || (value >= min && value <= max)) continue
    // The binding rules already ask a durable or project table for at least 65000 ms.
    if (key === 'operation_timeout_ms' && value < min && durable) continue
    problems.push({ field: key === 'operation_timeout_ms' ? 'operation_timeout_ms' : 'limits', message: `${label} must be between ${min} and ${max}.` })
  }
  if (binding.scope !== 'project') {
    // Cross-field rules the controller applies after filling its defaults.
    const ttl = options.lease_ttl_ms ?? 30000
    if ((options.max_lease_lifetime_ms ?? 300000) < ttl) problems.push({ field: 'limits', message: `Maximum lease lifetime must be at least the lease time (${ttl} ms).` })
    const retryFloor = (options.operation_timeout_ms ?? (durable ? 120000 : 10000)) + (durable ? 15000 : 0)
    if ((options.retry_window_ms ?? 600000) < retryFloor) problems.push({ field: 'limits', message: `Retry window must be at least ${retryFloor} ms to cover the operation timeout.` })
    if (options.end_mode === 'save_as_new' && new TextEncoder().encode(options.output_pool_name?.trim() || '').length > 256) problems.push({ field: 'output_pool_name', message: 'Use a new data pool name of at most 256 bytes.' })
  }
  const others = (script.data_sources || []).filter((source, index) => index !== editingIndex && (source.type || '').trim().toLowerCase() === LIVE_TABLE_DATASET_TYPE)
  if (others.length >= 16) problems.push({ field: 'name', message: 'A script can declare at most 16 live tables.' })
  return problems
}
