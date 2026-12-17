/** Shared parameter-data pools and their scenario bindings. */
export interface SharedDataPool {
  id: string
  name: string
  description?: string
  schema?: Record<string, string>
  /** Display and export order of the pool's columns (source header order). */
  columns?: string[]
  project_id?: string
  created_at: string
  updated_at: string
  archived_at?: string
}

/** A pool as the pool list reports it (GET /data-pools). */
export interface SharedDataPoolListEntry extends SharedDataPool {
  /**
   * Every stored row, also rows a run skips: the rows read's total. Only the
   * list reports it, so a page keeps the listed value across single-pool reads.
   */
  row_count?: number | null
}

/** What a run reads of a data pool's columns (GET /data-pools/{id}?run_columns=true). */
export interface DataPoolRunColumns {
  /** Declared columns, then the other keys active rows carry. */
  columns: string[]
  /** The keys active rows carry. */
  row_columns: string[]
  /** Columns, declared or carried, no active row fills. */
  empty_columns: string[]
  active_rows: number
  scanned_rows: number
  /** False when the scan stopped before the last stored row. */
  complete: boolean
}

export interface SharedDataPoolRow {
  id: string
  pool_id: string
  data: Record<string, string>
  status?: string
  version: number
  created_at: string
  updated_at: string
}

export interface ScenarioDataPoolBinding {
  scope?: 'run' | 'project'
  project_table_id?: string
  id?: string
  scenario_id?: string
  pool_id: string
  pool_name?: string
  alias: string
  access_mode: 'read_only' | 'read_write' | 'consume' | 'live'
  selection_strategy: 'sequential' | 'random' | 'unique' | 'manual' | 'next' | 'pop' | 'lease'
  live_options?: LiveTableOptions
  created_at?: string
  updated_at?: string
}

export interface LiveTableOptions {
  columns?: string[]
  profile?: 'native_queue' | 'vts_columns'
  seed_policy?: 'current_at_start' | 'empty' | 'original_seed'
  seed_run_id?: string
  durability?: 'memory' | 'durable'
  end_mode?: 'discard' | 'save_as_new' | 'write_back'
  empty_policy?: 'error' | 'skip' | 'wait'
  wait_ms?: number
  operation_timeout_ms?: number
  lease_ttl_ms?: number
  max_lease_lifetime_ms?: number
  max_delivery_attempts?: number
  max_rows?: number
  max_bytes?: number
  max_result_bytes?: number
  retry_window_ms?: number
  max_receipts?: number
  output_pool_name?: string
}

export interface LiveTableOperationStats {
  observations?: {
    version: number
    captured_at?: string
    wait_count: number
    wait_total_ns: number
    empty_outcomes: number
    throttled: number
    unknown_outcomes: number
    unknown_pop_attempts: number
    recovery_gaps: number
    incomplete: boolean
    dropped_events: number
    events?: { kind: string; first: string; last: string; count: number }[]
  }
  op_count?: number
  op_errors?: number
  op_unknown?: number
  op_latency_total_ns?: number
  op_latency_max_ns?: number
  op_latency_buckets?: number[]
}
export interface RunArchiveLiveTableSummary extends LiveTableOperationStats {
  table_id: string
  alias: string
  profile: string
  durability: string
  end_mode: string
  state: string
  revision: number
  data_bytes: number
  counts: Partial<Record<'seeded' | 'pushed' | 'available' | 'leased' | 'acknowledged' | 'popped' | 'quarantined' | 'discarded' | 'delivery_attempts' | 'redeliveries', number>>
  finalization?: { state?: string; mode?: string; output_pool_id?: string; reason?: string }
}

export interface DataPoolColumnFacetValue {
  value: string
  count: number
}

export interface DataPoolColumnFacet {
  values: DataPoolColumnFacetValue[]
  truncated?: boolean
}

export interface DataPoolFilterQueryInput {
  search?: string
  search_column?: string
  column_filters?: Record<string, string[]>
  sort?: string
  order?: 'asc' | 'desc'
}

export interface DataPoolCommitRequest {
  mode: 'replace' | 'copy' | 'filtered_copy'
  dry_run?: boolean
  idempotency_key?: string
  if_updated_at?: string
  if_rows_revision?: string
  if_columns?: string[]
  columns?: string[]
  has_columns?: boolean
  removed_columns?: string[]
  updated_rows?: Record<string, Record<string, string>>
  deleted_row_ids?: string[]
  added_rows?: Record<string, string>[]
  filter_query?: DataPoolFilterQueryInput
  target_name?: string
  target_description?: string
  allow_breaking_script_impact?: boolean
}

export interface DataPoolScriptImpactItem {
  script_id: string
  script_name: string
  dataset: string
  archived?: boolean
  read_columns?: string[]
  missing_columns?: string[]
  empty_columns?: string[]
  problems?: string[]
  breaking: boolean
}

export interface DataPoolScriptImpact {
  linked_script_count: number
  breaking: boolean
  has_no_active_rows: boolean
  affected_scripts: DataPoolScriptImpactItem[]
}

export interface DataPoolCommitResponse {
  data_pool: SharedDataPool
  row_count: number
  active_row_count: number
  revision: string
  replayed: boolean
  dry_run?: boolean
  script_impact: DataPoolScriptImpact
}
