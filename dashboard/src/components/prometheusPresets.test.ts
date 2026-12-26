import { expect, it } from 'vitest'
import { buildPrometheusPreset, prometheusPresetAvailable, prometheusPresets } from './prometheusPresets'

it('requires discovered dependencies and an explicit safe application scope', () => {
  const memory = prometheusPresets.find(preset => preset.id === 'host_memory_percent')!
  expect(prometheusPresetAvailable(memory, ['node_memory_MemAvailable_bytes'])).toBe(false)
  expect(prometheusPresetAvailable(memory, [...memory.metrics, memory.metrics[0]])).toBe(true)
  expect(buildPrometheusPreset(memory, { job: '' })).toBeUndefined()
  expect(buildPrometheusPreset(memory, { job: 'checkout\nproduction' })).toBeUndefined()
  const value = buildPrometheusPreset(memory, { job: 'checkout"},job=~".*' })!
  expect(value.expression).toContain('job="checkout\\"},job=~\\".*"')
  expect(value.allowed_labels).toEqual(['job', 'instance'])
  expect(value.unit).toBe('%')
})

it('scopes all presets and retains approved labels, units and conservative freshness expressions', () => {
  for (const preset of prometheusPresets) {
    const query = buildPrometheusPreset(preset, { job: 'checkout', namespace: 'production' })!
    expect(query.expression).toContain(preset.clusterWide ? 'job="checkout"' : 'job="checkout",namespace="production"')
    if (preset.clusterWide) expect(query.expression).not.toContain('namespace')
    expect(query.unit).toBeTruthy()
    expect(query.allowed_labels.length).toBeGreaterThan(0)
    expect(query.freshness_expression).toContain('min by (')
    expect(query.freshness_expression).toContain('timestamp(')
    if (query.terminal_expression) expect(query.terminal_expression).toContain('{{window.duration}}')
  }
  const pod = prometheusPresets.find(preset => preset.id === 'pod_cpu_cores')!
  expect(buildPrometheusPreset(pod, { job: 'kubelet' })).toBeUndefined()
  expect(buildPrometheusPreset(pod, { job: 'kubelet', namespace: 'checkout' })!.allowed_labels).toEqual(['namespace', 'pod'])
})

it('checks freshness of both memory ratio operands without merging their timestamp identities', () => {
  const memory = prometheusPresets.find(preset => preset.id === 'host_memory_percent')!
  const query = buildPrometheusPreset(memory, { job: 'checkout' })!
  expect(query.freshness_expression).toBe('min by (job, instance) (label_replace(timestamp(node_memory_MemAvailable_bytes{job="checkout"}), "apex_memory_operand", "0", "", "") or label_replace(timestamp(node_memory_MemTotal_bytes{job="checkout"}), "apex_memory_operand", "1", "", ""))')
  expect(query.allowed_labels).toEqual(['job', 'instance'])
  expect(query.max_sample_age_seconds).toBe(90)
})

it('covers Kubernetes restarts, OOM kills and scaling, scoped to a namespace', () => {
  const byID = (id: string) => prometheusPresets.find(preset => preset.id === id)!
  for (const id of ['pod_restart_count', 'pod_oom_kills', 'deployment_replicas_available', 'hpa_desired_replicas', 'hpa_current_replicas']) {
    expect(byID(id).kubernetes).toBe(true)
    expect(buildPrometheusPreset(byID(id), { job: 'kube-state-metrics' })).toBeUndefined()
  }
  const oom = buildPrometheusPreset(byID('pod_oom_kills'), { job: 'kubelet', namespace: 'checkout' })!
  expect(oom.expression).toBe('sum by (namespace, pod) (increase(container_oom_events_total{job="kubelet",namespace="checkout",container!="",container!="POD"}[2m]))')
  expect(oom.semantics).toBe('count')
  expect(oom.terminal_expression).toContain('[{{window.duration}}]')
  const scaling = buildPrometheusPreset(byID('hpa_desired_replicas'), { job: 'kube-state-metrics', namespace: 'checkout' })!
  expect(scaling.allowed_labels).toEqual(['namespace', 'horizontalpodautoscaler'])
  expect(scaling.semantics).toBe('gauge')
  expect(buildPrometheusPreset(byID('deployment_replicas_available'), { job: 'kube-state-metrics', namespace: 'checkout' })!.unit).toBe('replicas')
})

it('measures what containers and hosts run out of, checking both operands of a ratio', () => {
  const built = (id: string) => buildPrometheusPreset(prometheusPresets.find(preset => preset.id === id)!, { job: 'kubelet', namespace: 'checkout' })!
  const throttled = built('pod_cpu_throttled_percent')
  expect(throttled.freshness_expression).toBe('min by (namespace, pod) (label_replace(timestamp(container_cpu_cfs_throttled_periods_total{job="kubelet",namespace="checkout",container!="",container!="POD"}), "apex_operand", "0", "", "") or label_replace(timestamp(container_cpu_cfs_periods_total{job="kubelet",namespace="checkout",container!="",container!="POD"}), "apex_operand", "1", "", ""))')
  expect(throttled.unit).toBe('%')
  expect(built('host_disk_busy_percent').expression).toBe('100 * max by (job, instance) (rate(node_disk_io_time_seconds_total{job="kubelet",namespace="checkout"}[2m]))')
  expect(built('host_tcp_retransmits').semantics).toBe('rate')
  expect(built('executor_queued_tasks').allowed_labels).toEqual(['job', 'instance', 'name'])
})

it('measures databases, caches and circuit breakers by what changes when they go wrong', () => {
  const built = (id: string) => buildPrometheusPreset(prometheusPresets.find(preset => preset.id === id)!, { job: 'orders' })!
  expect(built('redis_cache_hit_percent').expression).toBe('100 * sum by (job, instance) (rate(redis_keyspace_hits_total{job="orders"}[2m])) / (sum by (job, instance) (rate(redis_keyspace_hits_total{job="orders"}[2m])) + sum by (job, instance) (rate(redis_keyspace_misses_total{job="orders"}[2m])))')
  const statements = built('postgres_statement_time_ms')
  expect(statements.expression).toBe('1000 * sum by (job, instance, datname) (rate(pg_stat_statements_seconds_total{job="orders"}[2m])) / sum by (job, instance, datname) (rate(pg_stat_statements_calls_total{job="orders"}[2m]))')
  expect(statements.unit).toBe('ms')
  expect(statements.freshness_expression).toContain('timestamp(pg_stat_statements_calls_total{job="orders"})')
  expect(built('mysql_row_lock_time').expression).toBe('sum by (job, instance) (rate(mysql_global_status_innodb_row_lock_time{job="orders"}[2m])) / 1000')
  expect(built('circuit_breaker_open_percent').expression).toBe('100 * max by (job, instance, name) (resilience4j_circuitbreaker_state{job="orders",state="open"})')
})

it('leaves the namespace out of what is measured per cluster node, and shows rollouts', () => {
  const built = (id: string, namespace?: string) => buildPrometheusPreset(prometheusPresets.find(preset => preset.id === id)!, { job: 'kube-state-metrics', namespace })
  expect(built('node_condition_pressure', 'checkout')).toEqual(built('node_condition_pressure'))
  expect(built('node_condition_pressure')!.expression).toBe('100 * max by (node) (kube_node_status_condition{job="kube-state-metrics",condition=~"MemoryPressure|DiskPressure|PIDPressure",status="true"})')
  expect(built('deployment_rollout_percent')).toBeUndefined()
  expect(built('deployment_rollout_percent', 'checkout')!.expression).toBe('100 * clamp_min(1 - sum by (namespace, deployment) (kube_deployment_status_replicas_updated{job="kube-state-metrics",namespace="checkout"}) / sum by (namespace, deployment) (kube_deployment_status_replicas{job="kube-state-metrics",namespace="checkout"}), 0)')
  // A count: a share of the pods would rise as healthy ones are scaled away.
  expect(built('pods_evicted', 'checkout')!.expression).toBe('sum by (namespace) (kube_pod_status_reason{job="kube-state-metrics",namespace="checkout",reason="Evicted"})')
})
