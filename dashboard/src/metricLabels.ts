/**
 * One name and unit per metric family, shared by Command Center, Dashboard,
 * Results and the report. Headers carry the unit in parentheses ("P95 (ms)");
 * values carry it after the number ("1,006 ms", via formatMs).
 */
export const METRIC_LABELS = {
  elapsedTime: { label: 'Elapsed time', unit: 'ms' },
  duration: { label: 'Duration', unit: 'ms' },
  lcp: { label: 'LCP', unit: 'ms' },
  fcp: { label: 'FCP', unit: 'ms' },
  inp: { label: 'INP', unit: 'ms' },
  javaAuthoredBase64: { label: 'Runtime input representation', unit: 'bytes' },
  javaDecodedRequest: { label: 'Decoded request', unit: 'bytes' },
  javaPreparedRequest: { label: 'Prepared request body', unit: 'bytes' },
  javaRetainedResponse: { label: 'Retained response', unit: 'bytes' },
  javaBase64Response: { label: 'Base64 response', unit: 'bytes' },
  javaBase64Work: { label: 'Base64 work / enclosing time', unit: '%' },
  javaEnclosing: { label: 'Enclosing wrapper', unit: 'ms' },
  tableOpMean: { label: 'Average table operation', unit: 'ms' },
  tableOpMax: { label: 'Maximum table operation', unit: 'ms' },
  avg: { label: 'Avg', unit: 'ms' },
  art: { label: 'ART', unit: 'ms' },
  p50: { label: 'P50', unit: 'ms' },
  p90: { label: 'P90', unit: 'ms' },
  p95: { label: 'P95', unit: 'ms' },
  p99: { label: 'P99', unit: 'ms' },
  tps: { label: 'TPS', unit: '' },
  errorRate: { label: 'Error rate', unit: '%' },
  slaMisses: { label: 'SLA misses', unit: '%' },
  vusers: { label: 'VUsers', unit: '' },
  ttft: { label: 'TTFT', unit: 'ms' },
  tpot: { label: 'TPOT', unit: 'ms/tok' },
  itl: { label: 'ITL', unit: 'ms' },
  outputTokensPerSec: { label: 'Output tok/s', unit: 'tok/s' },
  inputTokensPerSec: { label: 'Input tok/s', unit: 'tok/s' },
  goodput: { label: 'Goodput', unit: '%' },
  routeLatency: { label: 'Route latency', unit: 'ms' },
  routeJitter: { label: 'Route jitter', unit: 'ms' },
  probeSuccessRate: { label: 'Route probe success rate', unit: '%' },
  controllerLoadScore: { label: 'Load score', unit: '%' },
  controllerCpu: { label: 'CPU', unit: '%' },
  controllerMemory: { label: 'Memory', unit: '%' },
  controllerDbPool: { label: 'DB pool', unit: '%' },
  controllerFanoutLag: { label: 'Fan-out lag', unit: '%' },
  controllerWebsocketClients: { label: 'WebSocket clients', unit: '%' },
  controllerMetricStreams: { label: 'Metric streams', unit: '%' },
  controllerSessions: { label: 'Hosted sessions', unit: '%' },
} as const

export type MetricLabelId = keyof typeof METRIC_LABELS

/** A column or legend header: the metric name with its unit, e.g. "P95 (ms)". */
export function metricHeader(id: MetricLabelId): string {
  const { label, unit } = METRIC_LABELS[id]
  return unit ? `${label} (${unit})` : label
}
