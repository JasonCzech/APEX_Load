/** Browser-side timing and resource measurements captured during replay/run execution. */
export interface ClientMetrics {
  device_profile?: string
  device_platform?: string
  device_tier?: string
  browser_engine?: string
  action_duration_ms?: number
  fcp_ms?: number
  lcp_ms?: number
  cls_score?: number
  inp_ms?: number
  ttfb_ms?: number
  dom_content_loaded_ms?: number
  dom_complete_ms?: number
  load_event_ms?: number
  blocking_resource_count?: number
  total_resource_count?: number
  resource_transfer_kb?: number
  js_heap_used_mb?: number
  js_heap_total_mb?: number
  browser_process_cpu_pct?: number
  browser_process_mem_mb?: number
  layout_count?: number
  recalc_style_count?: number
  script_duration_ms?: number
  layout_duration_ms?: number
  task_duration_ms?: number
  long_task_count?: number
  /** A device observer's (Appium) samples, taken between steps. */
  device?: DeviceMetrics
}

/** The device samples a device observer step's result carries. */
export interface DeviceMetrics {
  samples?: DeviceSample[]
  /** Values the step itself measured (launch_cold_ms, launch_warm_ms), not sample rounds. */
  measures?: DeviceSample[]
  sample_count: number
  skipped_ticks?: number
  dropped_samples?: number
  trimmed_samples?: number
  device_label?: string
  app_package?: string
  step_wait_ms?: number
  /** The session is watched for app crashes; the counts are its running totals. */
  crash_watch?: boolean
  app_crashes?: number
  app_not_responding?: number
  /** A frozen app could not be detected on the device (iOS without the freeze check): app_not_responding is not measured. */
  no_hang_watch?: boolean
  /** The freeze check is on with no look answered yet, or one was answered. */
  no_hang_pending?: boolean
  no_hang_proved?: boolean
  /** An iPad's hardware model. */
  device_model?: string
}

/**
 * One sample round: values by metric name (cpu_pct, the app's share of the
 * whole device with 100 = every core busy; mem_pss_mb in MiB; ...), each
 * value's source, and the generator's time.
 */
export interface DeviceSample {
  at: string
  values?: Record<string, number>
  sources?: Record<string, string>
  round_ms: number
  /** Milliseconds since the session's previous round; absent on the session's first (its probe). */
  interval_ms?: number
}

export interface ActiveLoadLevel {
  group: string
  stage_index: number
  name: string
  target_vusers: number
  duration: string
  started_at: string
}
