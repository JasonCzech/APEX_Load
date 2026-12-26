import { describe, expect, it } from 'vitest'
import { comparisonMagnitude, comparisonRequestSignature, defaultPolicy, deviceMeasurementText, difference, measurementValue, metricSlaComparisonLimit, metricSlaComparisonRows, number, resourceMeanLabel, resourceProviderLabel, verdictAdvice, verdictBlockers, type ComparisonRequest, type ComparisonSnapshot, type ComparisonRow, type Measurement, type MetricSlaComparison, type MetricSlaComparisonSide, type RunIdentity } from './model'

describe('baseline comparison presentation', () => {
  it('says how many of a step\'s times may include the idle wait', () => {
    const measurement = (idle?: number) => ({ device: { device: 'iPad', step: 'Open list', runs: 120, ui_samples: 120, ui_p90_ms: 900, idle_wait_samples: idle } }) as Measurement
    expect(deviceMeasurementText(measurement())).toBe('UI P90 900 ms · 120 samples · 0 of 120 runs failed · 0 not timed')
    expect(deviceMeasurementText(measurement(7))).toBe('UI P90 900 ms · 120 samples · 0 of 120 runs failed · 0 not timed · 7 may include the driver\'s idle wait')
  })

  it('names the failed and untimed runs and the median beside a step\'s P90', () => {
    const measurement = (device: object, p50?: number) => ({ successes: 105, p50, available_statistics: p50 === undefined ? [] : ['p50'], device: { device: 'iPad', step: 'Open order', ...device } }) as unknown as Measurement
    expect(deviceMeasurementText(measurement({ runs: 150, failed: 45, ui_samples: 100, ui_p90_ms: 800 }, 500))).toBe('UI P90 800 ms · median 500 ms · 100 samples · 45 of 150 runs failed · 5 not timed')
    expect(deviceMeasurementText(measurement({ runs: 150, failed: 150, unavailable: 'no run of the step succeeded' }))).toBe('no run of the step succeeded · 150 of 150 runs failed')
  })

  it('advises on a device step held back by failed runs', () => {
    const snapshot = {
      request: { baseline_ids: ['a'], regression_metrics: ['device_ui_p90'] },
      verdict: { evidence: [{ row_id: 'device/1', baseline_id: 'a', metric: 'device_ui_p90', status: 'not_evaluated' }] },
      devices: [{ id: 'device/1', baselines: { a: { qualification: ['More runs failed than in the baseline: 45 of 150 (30.0%) against 0 of 150 (0.0%). The times cover only the runs that succeeded'] } } }],
    } as unknown as ComparisonSnapshot
    expect(verdictAdvice(snapshot)).toContain('gets no pass, because its times leave the failed runs out')
    expect(verdictAdvice({ ...snapshot, devices: [] })).not.toContain('gets no pass')
  })

  it('explains a default verdict held back by untimed device runs', () => {
    const reason = 'More runs failed or were not timed than in the baseline: 45 of 150 (30.0%) against 0 of 150 (0.0%), for step Open order on all devices of group devices. The response times leave these runs out'
    const snapshot = {
      current: { id: 'c', name: 'Current', status: 'COMPLETE' }, baselines: [{ id: 'a', name: 'Baseline', status: 'COMPLETE' }], setup: [], transactions: [],
      request: { baseline_ids: ['a'] },
      verdict: { status: 'not_evaluated', metrics: ['successful_p95', 'successful_throughput', 'error_rate_pct'], evidence: [{ row_id: '', baseline_id: 'a', metric: 'successful_p95', status: 'not_evaluated', reason }] },
      devices: [{ id: 'device/1', baselines: {} }],
    } as unknown as ComparisonSnapshot
    expect(verdictBlockers(snapshot)).toEqual([`successful p95 against Baseline: ${reason}.`])
    expect(verdictAdvice(snapshot)).toContain('The response times get no pass when a device step has clearly more failed or untimed runs')
  })

  it('explains a default verdict held back by a new or renamed device step that lost runs', () => {
    const reason = 'Runs failed or were not timed in a step that the baseline does not have by that name: 45 of 150 (30.0%), for step Open order on all devices of group devices. The step is new or was renamed, so the baseline’s share is not known. The response times leave these runs out'
    const snapshot = {
      current: { id: 'c', name: 'Current', status: 'COMPLETE' }, baselines: [{ id: 'a', name: 'Baseline', status: 'COMPLETE' }], setup: [], transactions: [],
      request: { baseline_ids: ['a'] },
      verdict: { status: 'not_evaluated', metrics: ['successful_p95'], evidence: [{ row_id: '', baseline_id: 'a', metric: 'successful_p95', status: 'not_evaluated', reason }] },
      devices: [{ id: 'device/1', baselines: {} }],
    } as unknown as ComparisonSnapshot
    expect(verdictAdvice(snapshot)).toContain('a device step that is new or was renamed has clearly lost runs')
    expect(verdictAdvice(snapshot)).not.toContain('clearly more failed or untimed runs')
  })

  it('explains a default verdict held back by failed device sessions', () => {
    const advice = (reason: string) => verdictAdvice({
      setup: [], transactions: [], devices: [], request: { baseline_ids: ['a'] },
      verdict: { status: 'not_evaluated', metrics: ['successful_p95'], evidence: [{ row_id: '', baseline_id: 'a', metric: 'successful_p95', status: 'not_evaluated', reason }] },
    } as unknown as ComparisonSnapshot)
    const missing = advice('Fewer runs were measured than in the baseline: 400 against 600 (33.3% fewer), on all devices of group search. In the current run a lost device session could not be opened again (20 times). The response times leave these runs out')
    expect(missing).toContain('measured clearly fewer runs than in the baseline because a device session or an init step failed, or its data ran out')
    const unopened = advice('More devices never opened a session than in the baseline: 1 of 3 (33.3%) against 0 of 3 (0.0%), in group search. The response times leave their runs out')
    expect(unopened).toContain('more devices than in the baseline never opened a session')
    const nothing = advice('Nothing was measured on the devices of a group in the current run: group search, where a device session did not open (3 times)')
    expect(nothing).toContain('a selected device group measured nothing in the current run')
    expect(nothing).not.toContain('never opened a session')
    const initOnly = advice('Nothing was measured on the devices of a group in the current run: group search, where only init or teardown steps ran, and an init step failed (2 times)')
    expect(initOnly).toContain('Init and teardown steps do not count as measured')
    for (const text of [missing, unopened, nothing]) expect(text).not.toMatch(/new or was renamed|clearly more failed or untimed runs/)
  })

  it('does not invent a percentage for zero or missing baselines', () => {
    expect(difference(10, 0)).toBe('+10 · baseline zero')
    expect(difference(10, undefined)).toBe('Unavailable')
    expect(difference(50, 100)).toBe('-50 (-50.0%)')
    // The findings' precision and units: grouped whole milliseconds from 100,
    // percentages to one decimal, error-rate changes in points.
    expect(difference(2169.76, 334.41, 'ms')).toBe('+1,835 ms (+548.8%)')
    expect(difference(10.43, 8.7, '%')).toBe('+1.73 pts (+19.9%)')
    expect(number(1406.2)).toBe('1,406')
    expect(number(0.12345)).toBe('0.123')
    expect(number(Number.NaN)).toBe('Unavailable')
  })
  it('does not present missing successful latency as zero', () => {
    const failed = { successes: 0, samples: 100, p95: 0, mean: 0 } as Measurement
    expect(measurementValue(failed, 'p95')).toBeUndefined()
    expect(measurementValue(failed, 'samples')).toBe(100)
    expect(measurementValue(failed, 'mean', true)).toBe(0)
  })
  it('uses the published advisory thresholds' , () => {
    expect(defaultPolicy).toEqual({ revision: 0, load_tolerance_pct: 5, latency_pct: 10, latency_ms: 10, throughput_pct: 10, error_points: 1, resource_pct: 20 })
  })
})

it('recognizes equivalent settings after a server reorders JSON object keys', () => {
 const a: ComparisonRequest = { baseline_ids:['a','b'], policy: {...defaultPolicy, group_mappings:{z:'Z',a:'A'}}, windows:{b:{start_seconds:0,end_seconds:90},a:{start_seconds:30,end_seconds:120}}, population:'transaction',allow_other_scenarios:false }
 const b: ComparisonRequest = { ...a, minimum_load:0, maximum_load:0, policy: {...defaultPolicy, group_mappings:{a:'A',z:'Z'}}, windows:{a:{end_seconds:120,start_seconds:30},b:{end_seconds:90,start_seconds:0}} }
 expect(comparisonRequestSignature(a)).toBe(comparisonRequestSignature(b))
 expect(comparisonRequestSignature({...b,maximum_load:100})).not.toBe(comparisonRequestSignature(a))
})

it('ignores omitted empty policy mappings and default mapping options', () => {
 const request: ComparisonRequest={baseline_ids:['b'],policy:defaultPolicy,population:'transaction',allow_other_scenarios:false}
 expect(comparisonRequestSignature(request)).toBe(comparisonRequestSignature({...request,policy:{...defaultPolicy,group_mappings:{},resource_mappings:[]}}))
 const mapping={run_id:'*',identity:'heap',keys:['heap'],unit:'bytes',kind:'gauge' as const,aggregation:'mean' as const,confirmed:true}
 const withMapping={...request,policy:{...defaultPolicy,resource_mappings:[mapping]}}
 expect(comparisonRequestSignature(withMapping)).toBe(comparisonRequestSignature({...request,policy:{...defaultPolicy,resource_mappings:[{...mapping,group:'',absolute_threshold:0}]}}))
})

it('does not rank unavailable latency or incompatible units as changes', () => {
 const row = { current: { successes: 0, p95: 0, mean: 200 }, baselines: { b: { measurement: { successes: 100, p95: 100, mean: 100 } } } } as unknown as ComparisonRow
 expect(comparisonMagnitude(row, 'p95')).toBe(0)
 expect(comparisonMagnitude(row, 'mean', true)).toBe(0)
 row.current!.successes = 100
 expect(comparisonMagnitude(row, 'p95')).toBe(1)
 row.baselines.b.delta = 100
 expect(comparisonMagnitude(row, 'mean', true)).toBe(1)
})

it('keeps acceptance scope and measurements in the saved comparison identity', () => {
 const request: ComparisonRequest = {baseline_ids:['b'],population:'action',allow_other_scenarios:false}
 for (const selection of [{regression_metrics:['consumer_lag_ms']},{regression_protocols:['kafka']},{regression_groups:['consumer']}, {regression_identities:['Receive']}]) {
  expect(comparisonRequestSignature({...request,...selection})).not.toBe(comparisonRequestSignature(request))
 }
})

it('preserves explicit zero grid means while excluding unavailable request statistics', () => {
 const measurement = {mean:0,p95:0,successes:0,mean_statistic:'evaluation_grid_mean',available_statistics:['mean','min','max','samples','coverage_pct']} as Measurement
 expect(measurementValue(measurement,'mean',true)).toBe(0)
 expect(measurementValue(measurement,'p95',true)).toBeUndefined()
 expect(measurementValue(measurement,'throughput',true)).toBeUndefined()
})

it('identifies the saved query and preserves Azure display labels for comparison text', () => {
 const row:ComparisonRow={id:'resource/cpu',name:'cpu',group:'',source:'prometheus',unit:'percent',baselines:{},provider:{name:'prometheus',backend_profile:'azure_managed',query_id:'cpu',definition_hash:'a'.repeat(64),statistic:'gauge',evaluation_step_seconds:15,dimensions:{job:'checkoutapi'},entity_ids:{series:'b'.repeat(64)},display_labels:{Job:'CheckoutAPI'}}}
 expect(resourceProviderLabel(row)).toBe('Prometheus · cpu · 15s grid · Job: CheckoutAPI')
 expect(resourceMeanLabel(row)).toBe('Mean of evaluation grid')
 row.provider!.statistic='quantile'
 expect(resourceMeanLabel(row)).toBe('Mean of grid quantile estimates')
 expect(resourceMeanLabel({} as ComparisonRow)).toBe('Time-weighted mean')
})

it('carries the metric SLA rows the compared runs judged, each side with its own limit', () => {
  const side = (overrides: Partial<MetricSlaComparisonSide> = {}): MetricSlaComparisonSide => ({ status: 'pass', observed: 60, unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', ...overrides })
  const baselines = [{ id: 'base-1', name: 'Baseline run' }] as RunIdentity[]
  const rows: MetricSlaComparison[] = [
    // The key is the server's opaque pairing id.
    { key: 'sla:latency:0f1e2d3c4b5a6978', description: 'Average route latency', current: side({ status: 'fail', observed: 180 }), baselines: { 'base-1': side({ threshold: 200 }) } },
    { key: 'sla:new:8877665544332211', description: 'Average route jitter', current: side({ threshold: 5 }), baselines: {} },
    { key: 'provider-pinned:aabbccddeeff0011#1', description: 'Maximum cpu', legacy: true, baselines: { 'base-1': side({ statistic: 'max', comparator: 'lt', threshold: 90, unit: 'percent' }) } },
    // Judged only by a baseline that is not part of this comparison any more.
    { key: 'sla:gone:1122334455667788', description: 'Average route latency', baselines: { 'base-9': side() } },
  ]
  expect(metricSlaComparisonRows({ metric_slas: rows, baselines }).map(row => row.key)).toEqual(rows.slice(0, 3).map(row => row.key))
  expect(metricSlaComparisonRows({ baselines })).toEqual([])
  expect(metricSlaComparisonRows(undefined)).toEqual([])
  expect(metricSlaComparisonLimit(rows[0].current!)).toBe('average at most 100 ms')
  expect(metricSlaComparisonLimit(rows[0].baselines['base-1'])).toBe('average at most 200 ms')
  expect(metricSlaComparisonLimit(rows[2].baselines['base-1'])).toBe('maximum less than 90%')
  // An unknown statistic is never echoed as text.
  expect(metricSlaComparisonLimit(side({ statistic: 'p99' }))).toBe('value of at most 100 ms')
})
