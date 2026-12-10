// @vitest-environment jsdom

// @ts-expect-error Vitest runs in Node; the dashboard app intentionally omits Node globals.
import { createHash } from 'node:crypto'
import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveAnalysisResponse, RunArchiveReport, TestRunManifest, TestSummary, TransactionEvent } from '../types'
import { formatSnapshotRequestSection, formatSnapshotResponseSection } from '../utils/snapshotFormatUtils'
import { formatSOAPFaultSummary } from './soapFaultUtils'
import TestExecutionArchive from './TestExecutionArchive'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
;(globalThis as typeof globalThis & { ResizeObserver?: typeof ResizeObserver }).ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as typeof ResizeObserver

describe('TestExecutionArchive', () => {
  let container: HTMLDivElement
  let root: Root
  const writeText = vi.fn()

  const test: TestSummary = {
    id: 'test-1',
    name: 'SOAP Fault Test',
    status: 'FAILED',
    groups: [],
    total_vusers: 1,
    duration: '1m',
    created_at: '2026-05-14T20:00:00Z',
    archive: {
      test_id: 'test-1',
      schema_version: '1',
      archive_path: '/tmp/archive.jsonl',
      manifest_path: '/tmp/manifest.json',
      transaction_count: 1,
      resource_sample_count: 0,
      interval_summary_count: 0,
      created_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:01:00Z',
    },
  }

  const archiveReport: RunArchiveReport = {
    schema_version: 'apexload.archive_report.v1',
    compatibility: {
      status: 'compatible',
      report_schema_version: 'apexload.archive_report.v1',
      manifest_schema_version: 'apexload.archive.v1',
      supported_manifest_schemas: ['apexload.archive.v1'],
      outputs: [
        { format: 'json', artifact: 'archive/report', schema_version: 'apexload.archive_report.v1', status: 'compatible' },
        { format: 'standalone_html', artifact: 'report', schema_version: 'apexload.archive_report.v1', status: 'compatible' },
        { format: 'transactions_parquet', artifact: 'transactions.parquet', schema_version: 'apexload.archive.v1', status: 'missing' },
        { format: 'pdf', artifact: 'archive/report?format=pdf', schema_version: 'apexload.archive_report.v1', status: 'compatible' },
        { format: 'csv', status: 'unsupported', reason: 'CSV archive exports are not registered for this report schema yet.' },
      ],
    },
    completeness: {
      score_pct: 92,
      status: 'needs_review',
      findings: [
        { dimension: 'telemetry_gaps', severity: 'warning', penalty: 8, message: 'Telemetry was degraded for one or more archived intervals.' },
      ],
    },
    change_attribution: {
      script_revisions: ['script-a', 'script-b'],
      scenario_revision: 'scenario-9',
      environment: 'perf-lab',
      generator_versions: ['0.2.0'],
      data_revision: 'script-a:data,script-b:data',
      runtime_overrides: true,
      runtime_override_fields: ['browser', 'log_level'],
    },
    report_profiles: [
      {
        id: 'executive',
        label: 'Executive',
        description: 'Decision-focused summary.',
        best_for: 'Release sign-off and business risk.',
        export_formats: ['html', 'csv', 'pdf', 'docx'],
        included_sections: ['verdict', 'sla_rollup'],
        section_order: ['verdict', 'sla_rollup'],
      },
      {
        id: 'engineer',
        label: 'Engineer',
        description: 'Engineering drilldown.',
        best_for: 'Bottleneck isolation.',
        export_formats: ['html', 'pdf', 'docx', 'jsonl'],
        included_sections: ['actions', 'network_phases'],
        section_order: ['actions', 'network_phases'],
      },
      {
        id: 'audit',
        label: 'Audit',
        description: 'Governance package.',
        best_for: 'Evidence integrity and approval review.',
        export_formats: ['html', 'json', 'pdf', 'docx'],
        included_sections: ['audit_identity', 'artifact_integrity'],
        section_order: ['audit_identity', 'artifact_integrity'],
      },
    ],
    manifest: {
      schema_version: '1',
      test_id: 'test-1',
      test_name: 'SOAP Fault Test',
      created_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:01:00Z',
      provenance: {
        project_id: 'project-1',
        release_id: 'release-7',
        scenario_id: 'scenario-9',
        scenario_mode: 'goal_oriented',
        resource_baseline: true,
        script_shakeout: true,
        start_delay: '3s',
        total_vusers: 1,
        duration: '1m',
        baseline_pinned: true,
        runtime_settings: {
          browser: {
            device_profile: 'iphone_se',
            orientation: 'portrait',
            touch_mode: true,
            headless: false,
          },
        },
        execution_settings: {
          general: {
            api_endpoint: ':8080',
            max_concurrent_tests: 10,
            metrics_interval_seconds: 5,
          },
          thresholds: {
            max_error_rate_pct: 2,
          },
          capacity_planning: {
            headroom_pct: 20,
            generator: {
              cpu_cores: 4,
              memory_mb: 8192,
              network_mbps: 1000,
              max_vusers: 10000,
            },
            availability: {
              source: 'configured',
              configured_available_generators: 1,
            },
          },
        },
        groups: [{ name: 'buyers', script_id: 'script-1', script_name: 'Checkout', protocol: 'soap', vusers: 1, initialization: 'at_once' }],
        controller_env: {
          APEXLOAD_SAMPLE_FLAG: 'enabled',
        },
        generator_inventory: [{ target: 'generator-1', status: 'healthy', available_capacity: 50 }],
      },
      transactions_file: 'transactions.jsonl',
      resource_samples_file: 'resources.jsonl',
      interval_summaries_file: 'intervals.jsonl',
      transaction_count: 1,
      resource_sample_count: 0,
      interval_summary_count: 0,
    },
    overview: {
      transactions: 1,
      errors: 1,
      error_pct: 100,
      avg_response_ms: 120,
      min_response_ms: 120,
      max_response_ms: 120,
      resource_samples: 0,
      interval_summaries: 0,
      peak_tps: 1,
      peak_target_tps: 2,
      max_throughput_gap_pct: 50,
      throughput_missed_intervals: 3,
      peak_active_vusers: 1,
      load_model_goals: {
        configured_global_iterations: 5,
        configured_max_transactions: 10,
        target_tps: 2,
        staged_groups: 1,
        stage_count: 2,
        once_only_groups: 1,
      },
      goal_completion: {
        achieved_transactions: 1,
        configured_max_transactions: 10,
        transaction_completion_pct: 10,
        configured_global_iterations: 5,
        throughput_target_tps: 2,
        throughput_missed_intervals: 3,
      },
      browser: {
        samples: 1,
        avg_fcp_ms: 130,
        avg_lcp_ms: 240,
        avg_cls_score: 0.031,
        avg_inp_ms: 56,
        avg_long_task_count: 1,
        avg_blocking_resources: 2,
      },
      telemetry: {
        status: 'degraded',
        samples: 3,
        healthy_intervals: 1,
        degraded_intervals: 2,
        breached_intervals: 0,
        max_sample_age_ms: 850,
        max_generator_processing_lag_ms: 40,
        max_transport_lag_ms: 60,
      },
    },
    evidence_tiers: [
      { tier: 'summary', label: 'Summary', status: 'present', count: 3, description: 'Aggregated run totals.' },
      { tier: 'external_metrics', label: 'External Metrics', status: 'missing', count: 0, reason: 'No external metrics were archived.' },
    ],
    elk_samples: [{ id: 'elk-one', timestamp: '2026-05-14T20:00:20Z', level: 'error', message: 'checkout dependency timed out', trace_id: 'trace-1' }],
    dynatrace_evidence: [{ type: 'problem', problem: { id: 'dt-problem-1', title: 'Checkout service unavailable', severity: 'ERROR', affected_entity: 'checkout-service' } }, { type: 'log', log: { timestamp: '2026-05-14T20:00:21Z', status: 'ERROR', message: 'redacted Dynatrace log', trace_id: 'trace-dt-1' } }],
    by_action: {},
    by_soap_operation: {},
    by_region: {
      'us-east': { transactions: 80, errors: 2, error_pct: 2.5, avg_response_ms: 120, min_response_ms: 40, max_response_ms: 300 },
      'eu-west': { transactions: 20, errors: 0, error_pct: 0, avg_response_ms: 210, min_response_ms: 90, max_response_ms: 420 },
    },
    by_network_profile: {
      '4g': { transactions: 70, errors: 1, error_pct: 1.4, avg_response_ms: 95, min_response_ms: 30, max_response_ms: 280 },
      '3g': { transactions: 30, errors: 3, error_pct: 10, avg_response_ms: 320, min_response_ms: 150, max_response_ms: 800 },
    },
    by_soap_fault_code: {},
    by_soap_fault_category: {},
    summary_timeline: [{
      timestamp: '2026-05-14T20:00:00Z',
      active_vusers: 1,
      tps: 1,
      error_pct: 100,
      p95_ms: 120,
      total_transactions: 1,
      total_errors: 1,
    }],
    error_patterns: [{
      signature: 'soap fault: request validation failed for order #',
      sample: 'soap fault: Request validation failed for order 1001',
      count: 2,
      first_seen: '2026-05-14T20:00:10Z',
      latest_seen: '2026-05-14T20:00:30Z',
      actions: ['CreateOrder'],
      snapshot: { request_url: 'https://soap.example.test/orders' },
    }],
    soap_fault_timeline: [],
    soap_payload_timeline: [],
    browser_by_engine: {
      webkit: {
        browser_engine: 'webkit',
        samples: 1,
        avg_fcp_ms: 130,
        avg_lcp_ms: 240,
        avg_cls_score: 0.031,
        avg_inp_ms: 56,
      },
    },
    browser_by_platform: {
      ios: {
        device_platform: 'ios',
        browser_engine: 'webkit',
        samples: 1,
        avg_fcp_ms: 130,
        avg_lcp_ms: 240,
        avg_cls_score: 0.031,
        avg_inp_ms: 56,
      },
    },
    browser_by_device: {
      iphone_se: {
        device_profile: 'iphone_se',
        device_platform: 'ios',
        device_tier: 'low',
        browser_engine: 'webkit',
        samples: 1,
        avg_fcp_ms: 130,
        avg_lcp_ms: 240,
        avg_cls_score: 0.031,
        avg_inp_ms: 56,
      },
    },
    browser_resources: [{
      timestamp: '2026-05-14T20:00:30Z',
      action_name: 'browser_navigate',
      page_url: 'https://example.test/home',
      url: 'https://example.test/assets/app.js',
      method: 'GET',
      status_code: 200,
      resource_type: 'script',
      duration_ms: 45,
      bytes_received: 2048,
      device_profile: 'iphone_se',
      device_platform: 'ios',
      browser_engine: 'webkit',
    }],
    resource_peaks: {
      cpu_process_pct: 0,
      mem_process_mb: 0,
      net_sent_kbps: 0,
      net_recv_kbps: 0,
      disk_read_kbps: 0,
      disk_write_kbps: 0,
    },
  }

  const archiveAnalysis: RunArchiveAnalysisResponse = {
    schema_version: 'apexload.archive_analysis.v1',
    test_id: 'test-1',
    baseline_id: 'baseline-1',
    graph: {
      nodes: [
        {
          id: 'action:CreateOrder',
          kind: 'action',
          label: 'CreateOrder',
          runs: [
            { run_id: 'baseline-1', run_name: 'Baseline', transactions: 2, errors: 0, error_pct: 0, avg_response_ms: 90 },
            { run_id: 'test-1', run_name: 'SOAP Fault Test', transactions: 4, errors: 1, error_pct: 25, avg_response_ms: 140 },
          ],
        },
        {
          id: 'dependency:soap:orders',
          kind: 'dependency',
          label: 'soap:orders',
          runs: [
            { run_id: 'baseline-1', run_name: 'Baseline', transactions: 2, errors: 0, error_pct: 0, avg_response_ms: 90 },
            { run_id: 'test-1', run_name: 'SOAP Fault Test', transactions: 4, errors: 1, error_pct: 25, avg_response_ms: 140 },
          ],
        },
      ],
      edges: [
        {
          id: 'action_dependency:action:CreateOrder->dependency:soap:orders',
          kind: 'action_dependency',
          from: 'action:CreateOrder',
          to: 'dependency:soap:orders',
          runs: [
            { run_id: 'baseline-1', run_name: 'Baseline', transactions: 2, errors: 0, error_pct: 0, avg_response_ms: 90 },
            { run_id: 'test-1', run_name: 'SOAP Fault Test', transactions: 4, errors: 1, error_pct: 25, avg_response_ms: 140 },
          ],
        },
      ],
    },
    transactions: [
      {
        index: 0,
        timestamp: '2026-05-14T20:00:30Z',
        run_id: 'test-1',
        group: 'buyers',
        region: 'us-east',
        action_name: 'CreateOrder',
        dependency_type: 'soap',
        dependency_target: 'orders',
        duration_ms: 140,
        status_code: 500,
        success: false,
        error_message: 'soap fault',
        bytes_received: 512,
        trace_id: 'trace-1',
        correlation_id: 'corr-1',
        source_transaction: 'Checkout Flow',
        source_action: 'Create Order',
        path: ['us-east', 'buyers', 'Checkout Flow', 'CreateOrder', 'soap:orders'],
      },
    ],
    count: 1,
    total: 1,
    limit: 10,
    offset: 0,
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    writeText.mockReset()
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
  })

  it('surfaces parsed SOAP fault details from archived snapshots', async () => {
    const onDownloadBrowserDiagnostics = vi.fn()
    const onDownloadArchiveArtifact = vi.fn()

    const transactions: TransactionEvent[] = [{
      timestamp: '2026-05-14T20:00:30Z',
      test_id: 'test-1',
      test_name: 'SOAP Fault Test',
      group: 'CreateOrder',
      action_name: 'CreateOrder',
      duration_ms: 120,
      status_code: 200,
      success: false,
      error_message: 'soap fault: env:Sender: Request validation failed',
      bytes_received: 512,
      client_metrics: {
        device_profile: 'iphone_se',
        device_platform: 'ios',
        device_tier: 'low',
        browser_engine: 'webkit',
        fcp_ms: 130,
        lcp_ms: 240,
        cls_score: 0.031,
        inp_ms: 56,
        dom_content_loaded_ms: 180,
        dom_complete_ms: 320,
        load_event_ms: 340,
        blocking_resource_count: 2,
        total_resource_count: 14,
        resource_transfer_kb: 128.5,
        long_task_count: 1,
      },
      snapshot: {
        request_method: 'POST',
        request_url: 'https://soap.example.test/orders',
        request_headers: {
          'Content-Type': 'application/soap+xml',
          ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Debug-${index}`, `value-${index}`])),
        },
        request_body: '<CreateOrder />',
        response_status: 200,
        response_headers: {
          'Content-Type': 'application/soap+xml',
          ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Trace-${index}`, `trace-${index}`])),
        },
        response_body: '<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope"><env:Body><env:Fault><env:Code><env:Value>env:Sender</env:Value></env:Code><env:Reason><env:Text xml:lang="en">Request validation failed</env:Text></env:Reason></env:Fault></env:Body></env:Envelope>',
      },
    }]

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={archiveReport}
          archiveAnalysis={archiveAnalysis}
          archiveAnalysisLoading={false}
          archiveAnalysisError=""
          onDownloadBrowserDiagnostics={onDownloadBrowserDiagnostics}
          onDownloadArchiveArtifact={onDownloadArchiveArtifact}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={1}
          archivePageStart={1}
          archivePageEnd={1}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={transactions}
          expandedArchiveEvent="2026-05-14T20:00:30Z-0"
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.querySelector('[data-testid="archive-by-region"]')).toBeTruthy()
    expect(container.textContent).toContain('Region summary')
    expect(container.textContent).toContain('us-east')
    expect(container.querySelector('[data-testid="archive-by-network-profile"]')).toBeTruthy()
    expect(container.textContent).toContain('Network profile summary')

    expect(container.textContent).toContain('SOAP fault')
    expect(container.textContent).toContain('SOAP 1.2')
    expect(container.textContent).toContain('Code: env:Sender')
    expect(container.textContent).toContain('Reason: Request validation failed')
    expect(container.textContent).toContain('Summary timeline')
    expect(container.textContent).toContain(new Date('2026-05-14T20:00:00Z').toLocaleString(undefined, {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
    }))
    expect(container.textContent).not.toContain('2026-05-14 20:00Z')
    expect(container.textContent).toContain('120.0 ms')
    expect(container.querySelector('[data-testid="archive-analysis-section"]')).toBeTruthy()
    expect(container.querySelector('[data-testid="archive-analysis-nodes"]')).toBeTruthy()
    expect(container.querySelector('[data-testid="archive-analysis-edges"]')).toBeTruthy()
    expect(container.querySelector('[data-testid="archive-analysis-drilldown"]')).toBeTruthy()
    expect(container.textContent).toContain('Archive analysis')
    expect(container.textContent).toContain('2 nodes')
    expect(container.textContent).toContain('1 link')
    expect(container.textContent).toContain('Baseline baseline-1')
    expect(container.textContent).toContain('Action to dependency')
    expect(container.textContent).toContain('CreateOrder')
    expect(container.textContent).toContain('soap:orders')
    expect(container.textContent).toContain('4 tx · 25.00% err · avg 140.0 ms')
    expect(container.textContent).toContain('2 tx · 0.00% err · avg 90.0 ms')
    expect(container.textContent).toContain('us-east / buyers / Checkout Flow / CreateOrder / soap:orders')
    expect(container.textContent).toContain('soap: orders')
    expect(container.textContent).toContain('Run provenance')
    expect(container.textContent).toContain('Target 2.0 TPS')
    expect(container.textContent).toContain('Throughput gap')
    expect(container.textContent).toContain('3 missed target intervals')
    expect(container.textContent).toContain('Named transaction volume')
    expect(container.textContent).toContain('1 / 10 transactions')
    expect(container.textContent).toContain('Staged load')
    expect(container.textContent).toContain('1 group · 1 once-only')
    expect(container.textContent).toContain('buyers · 1 VUsers · init once')
    expect(container.textContent).toContain('Completeness score')
    expect(container.textContent).toContain('92% · needs review')
    expect(container.textContent).toContain('telemetry gaps')
    const metadataBoxes = Array.from(container.querySelectorAll('.archive-metadata-box'))
    expect(metadataBoxes.map(box => box.querySelector('h3')?.textContent)).toEqual([
      'Legacy telemetry classification',
      'Schema compatibility',
      'Evidence tiers',
      'Run provenance',
      'Change attribution',
    ])
    expect(container.textContent).toContain('1 healthy · 2 degraded · 0 breached')
    expect(container.textContent).toContain('Retained legacy mixed diagnostic classifications')
    expect(container.textContent).toContain('Legacy: degraded')
    expect(container.textContent).toContain('do not establish synchronized source clocks, complete wall-time coverage, exact run loss totals, or a telemetry CI verdict')
    expect(container.textContent).toContain('Max sample age')
    expect(container.textContent).toContain('850ms')
    expect(container.textContent).toContain('Schema compatibility')
    expect(container.textContent).toContain('apexload.archive_report.v1')
    expect(container.textContent).toContain('standalone html')
    expect(container.textContent).toContain('Evidence tiers')
    expect(container.textContent).toContain('Summary')
    expect(container.textContent).toContain('present · 3')
    expect(container.textContent).toContain('External Metrics')
    expect(container.textContent).toContain('missing · 0')
    expect(container.textContent).toContain('Elastic evidence')
    expect(container.textContent).toContain('checkout dependency timed out')
    expect(container.textContent).toContain('trace-1')
    expect(container.textContent).toContain('Dynatrace evidence')
    expect(container.textContent).toContain('Checkout service unavailable')
    expect(container.textContent).toContain('redacted Dynatrace log')
    expect(container.textContent).toContain('Executive')
    expect(container.textContent).toContain('Engineer')
    expect(container.textContent).toContain('Audit')
    expect(container.textContent).toContain('Release sign-off and business risk.')
    expect(container.textContent).toContain('Evidence integrity and approval review.')
    expect(container.textContent).toContain('Run identity')
    expect(container.textContent).toContain('Artifact integrity')
    expect(container.querySelector('a[href="/api/v1/tests/test-1/report?profile=executive"]')).toBeTruthy()
    expect(container.querySelector('a[href="/api/v1/tests/test-1/archive/report?download=true"]')).toBeTruthy()
    const profileCsvLink = Array.from(container.querySelectorAll('a')).find(anchor => anchor.getAttribute('href') === '/api/v1/tests/test-1/archive/report?format=csv&profile=executive')
    expect(profileCsvLink).toBeTruthy()
    const profilePdfLinks = Array.from(container.querySelectorAll('a')).map(anchor => anchor.getAttribute('href'))
    expect(profilePdfLinks).toContain('/api/v1/tests/test-1/archive/report?format=pdf&profile=executive')
    expect(profilePdfLinks).toContain('/api/v1/tests/test-1/archive/report?format=pdf&profile=engineer')
    expect(profilePdfLinks).toContain('/api/v1/tests/test-1/archive/report?format=pdf&profile=audit')
    expect(profilePdfLinks).toContain('/api/v1/tests/test-1/archive/report?format=docx&profile=executive')
    expect(profilePdfLinks).toContain('/api/v1/tests/test-1/archive/report?format=docx&profile=engineer')
    expect(profilePdfLinks).toContain('/api/v1/tests/test-1/archive/report?format=docx&profile=audit')
    expect(container.textContent).toContain('Executive HTML')
    expect(container.textContent).toContain('Executive CSV')
    expect(container.textContent).toContain('Executive PDF')
    expect(container.textContent).toContain('Engineer PDF')
    expect(container.textContent).toContain('Audit PDF')
    expect(container.textContent).toContain('Executive DOCX')
    expect(container.textContent).toContain('Engineer DOCX')
    expect(container.textContent).toContain('Audit DOCX')
    expect(container.textContent).toContain('Engineer JSONL')
    expect(container.textContent).toContain('SLA rollup')
    expect(container.textContent).toContain('Error patterns')
    expect(container.textContent).toContain('soap fault: Request validation failed for order 1001')
    expect(container.textContent).toContain('CreateOrder')
    expect(container.textContent).toContain('retained')
    expect(container.textContent).toContain('Goal-oriented · 1 VUsers · 1m')
    expect(container.textContent).toContain('project-1 / release-7 / scenario-9')
    expect(container.textContent).toContain('Shakeout Enabled · Baseline Enabled')
    expect(container.textContent).toContain('Change attribution')
    expect(container.textContent).toContain('script-a, script-b')
    expect(container.textContent).toContain('perf-lab')
    expect(container.textContent).toContain('Browser runtime')
    expect(container.textContent).toContain('iphone_se · Portrait · Touch enabled · Headed')
    expect(container.textContent).toContain('Pinned')
    expect(container.textContent).toContain('APEXLOAD_SAMPLE_FLAG=enabled')
    expect(container.textContent).toContain('generator-1 · healthy · 50 available')
    expect(container.textContent).toContain('Browser metrics')
    expect(container.textContent).toContain('Legacy action summaries')
    expect(container.textContent).toContain('UX Intelligence')
    expect(container.textContent).toContain('Unscored')
    expect(container.textContent).toContain('5/7 required fields available')
    expect(container.querySelector('.browser-ux-card.good')).toBeNull()
    expect(container.textContent).toContain('not a standards-qualified Core Web Vitals score')
    expect(container.textContent).toContain('1 device summary unranked')
    expect(container.textContent).not.toContain('Weakest complete summary:')
    expect(container.textContent).toContain('Legacy threshold: 2500 ms to 4000 ms; weight 1/7.')
    const reportLink = container.querySelector('a[href="/api/v1/tests/test-1/report"]') as HTMLAnchorElement | null
    expect(reportLink).toBeTruthy()
    expect(reportLink?.textContent).toContain('Download report')
    const browserDiagnosticsButton = Array.from(container.querySelectorAll('button')).find((button) => button.textContent?.includes('Download browser diagnostics ZIP'))
    expect(browserDiagnosticsButton).toBeTruthy()
    await act(async () => {
      browserDiagnosticsButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onDownloadBrowserDiagnostics).toHaveBeenCalledTimes(1)
    const engineerJSONLButton = Array.from(container.querySelectorAll('button')).find((button) => button.textContent?.includes('Engineer JSONL'))
    expect(engineerJSONLButton).toBeTruthy()
    await act(async () => {
      engineerJSONLButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onDownloadArchiveArtifact).toHaveBeenCalledWith('transactions.jsonl')
    expect(container.textContent).toContain('Browser Device Breakdown (LCP / INP / CLS)')
    expect(container.textContent).toContain('Avg FCP')
    expect(container.textContent).toContain('Engine rollup')
    expect(container.textContent).toContain('Platform rollup')
    expect(container.textContent).toContain('Devices')
    expect(container.textContent).toContain('WebKit')
    expect(container.textContent).toContain('1 samples')
    expect(container.textContent).toContain('iOS')
    expect(container.textContent).toContain('iphone_se')
    expect(container.textContent).toContain('iOS · WebKit · low tier')
    const archiveDeviceTierTexts = Array.from(container.querySelectorAll('.archive-browser-section .browser-device-tier')).map(node => node.textContent)
    expect(archiveDeviceTierTexts).toEqual(['1 samples', 'WebKit · 1 samples', 'iOS · WebKit · low tier'])
    expect(container.textContent).toContain('Client metrics')
    expect(container.textContent).toContain('iphone_se · iOS · WebKit · low tier')
    expect(container.textContent).toContain('Navigation waterfall')
    expect(container.textContent).toContain('DOM content loaded: 180.0 ms')
    expect(container.textContent).toContain('DOM complete: 320.0 ms')
    expect(container.textContent).toContain('Load event: 340.0 ms')
    expect(container.textContent).toContain('Resources: 14 total / 2 blocking')
    expect(container.textContent).toContain('Transfer: 128.50 KB')
    expect(container.textContent).toContain('DOM completion gap: 140.0 ms')
    expect(container.textContent).toContain('Load-event gap: 20.0 ms')
    expect(container.textContent).toContain('Blocking-resource pressure: 14.3%')
    expect(container.textContent).toContain('Browser Resource Waterfall')
    expect(container.textContent).toContain('Slowest browser sub-resources captured from archived network entries.')
    expect(container.textContent).toContain('example.test/assets/app.js')
    expect(container.textContent).toContain('script')
    expect(container.textContent).toContain('45.0 ms')
    expect(container.textContent).toContain('2.00 KB')
    const detailValueTexts = Array.from(container.querySelectorAll('.scenario-script-detail-value')).map(node => node.textContent)
    expect(detailValueTexts).toContain('iphone_se · iOS · WebKit · low tier')
    expect(detailValueTexts).not.toContain('iphone_se · WebKit · low tier')
    expect(detailValueTexts).not.toContain('POST https://soap.example.test/orders')
    expect(detailValueTexts).not.toContain('200')
    expect(container.textContent).toContain('Request line and headers')
    expect(container.textContent).toContain('Request body')
    expect(container.textContent).toContain('Response status and headers')
    expect(container.textContent).toContain('Response body')
    const requestPreview = Array.from(container.querySelectorAll('pre.archive-event-detail-pre')).find(node =>
      node.textContent?.includes('POST https://soap.example.test/orders') &&
      node.textContent?.includes('Content-Type: application/soap+xml'),
    )
    expect(requestPreview).toBeDefined()
    const responsePreview = Array.from(container.querySelectorAll('pre.archive-event-detail-pre')).find(node =>
      node.textContent?.includes('Status: 200') &&
      node.textContent?.includes('Content-Type: application/soap+xml'),
    )
    expect(responsePreview).toBeDefined()
    expect(container.textContent).toContain('INP: 56.0 ms')
    expect(container.textContent).toContain('Response')
    const overallBreakdownButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Overall')
    const platformBreakdownButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Platform')
    const engineBreakdownButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Engine')
    expect(overallBreakdownButton).toBeTruthy()
    expect(platformBreakdownButton).toBeTruthy()
    expect(engineBreakdownButton).toBeTruthy()
    if (!overallBreakdownButton || !platformBreakdownButton || !engineBreakdownButton) {
      return
    }

    await act(async () => {
      overallBreakdownButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Overview Breakdown (LCP / INP / CLS)')

    await act(async () => {
      engineBreakdownButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Engine Breakdown (LCP / INP / CLS)')

    await act(async () => {
      platformBreakdownButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Browser Platform Breakdown (LCP / INP / CLS)')
    expect(container.textContent).toContain('Series: LCP and INP on the left axis, CLS on the right axis.')
    const copyFaultButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy fault'))
    const copyRequestButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy full request'))
    const copyResponseButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy full response'))
    expect(copyFaultButton).toBeTruthy()
    expect(copyRequestButton).toBeTruthy()
    expect(copyResponseButton).toBeTruthy()
    if (!copyFaultButton || !copyRequestButton || !copyResponseButton) {
      return
    }

    await act(async () => {
      copyFaultButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith(formatSOAPFaultSummary({
      version: '1.2',
      code: 'env:Sender',
      reason: 'Request validation failed',
    }))

    await act(async () => {
      copyRequestButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith(formatSnapshotRequestSection({
      request_method: 'POST',
      request_url: 'https://soap.example.test/orders',
      request_headers: {
        'Content-Type': 'application/soap+xml',
        ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Debug-${index}`, `value-${index}`])),
      },
      request_body: '<CreateOrder />',
    }))

    await act(async () => {
      copyResponseButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenLastCalledWith(formatSnapshotResponseSection({
      response_status: 200,
      response_headers: {
        'Content-Type': 'application/soap+xml',
        ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Trace-${index}`, `trace-${index}`])),
      },
      response_body: '<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope"><env:Body><env:Fault><env:Code><env:Value>env:Sender</env:Value></env:Code><env:Reason><env:Text xml:lang="en">Request validation failed</env:Text></env:Reason></env:Fault></env:Body></env:Envelope>',
    }, 200))
    expect(container.textContent).toContain('Expand snapshots')
    expect(container.textContent).toContain('Open full text')
    expect(container.textContent).not.toContain('X-Debug-11')
    expect(container.textContent).not.toContain('X-Trace-11')
    expect(container.querySelectorAll('.snapshot-code-token-tag').length).toBeGreaterThan(0)
    expect(container.textContent).toContain('env:Body')
    expect(container.textContent).toContain('env:Fault')

    const expandSnapshotsButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Expand snapshots'))
    expect(expandSnapshotsButton).toBeTruthy()
    if (!expandSnapshotsButton) {
      return
    }

    await act(async () => {
      expandSnapshotsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Collapse snapshots')
    expect(container.textContent).toContain('X-Debug-11')
    expect(container.textContent).toContain('X-Trace-11')
  })

  it('renders provenance panels when execution settings are absent', async () => {
    // eslint-disable-next-line @typescript-eslint/no-unused-vars -- omit execution_settings via object rest
    const { execution_settings: _executionSettings, ...sparseProvenance } = archiveReport.manifest.provenance!
    const sparseReport: RunArchiveReport = {
      ...archiveReport,
      manifest: {
        ...archiveReport.manifest,
        provenance: sparseProvenance,
      },
    }

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={sparseReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Run provenance')
    expect(container.textContent).toContain('Metrics interval')
    expect(container.textContent).toContain('—')
  })

  it('renders a pre-feature archive\'s monitor rules as provider-pinned metric SLAs', async () => {
    const legacyReport: RunArchiveReport = {
      ...archiveReport,
      manifest: {
        ...archiveReport.manifest,
        monitor_rule_results: [{
          rule: { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 },
          status: 'pass', observed: 0, coverage_pct: 100, eligible_buckets: 3, message: 'met',
        }, {
          rule: { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'avg', comparator: 'lte', threshold: 80, severity: 'warning', min_coverage_pct: 95, start_offset_seconds: 0 },
          status: 'warning', coverage_pct: 40, eligible_buckets: 1, message: 'Prometheus query coverage is incomplete for the monitoring criterion',
        }],
      },
    }
    await act(async () => {
      root.render(
        <TestExecutionArchive
          view="report-metadata"
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={legacyReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    const scoreboard = container.querySelector('section[data-report-focus="archive-metric-slas"]')
    expect(scoreboard).not.toBeNull()
    expect(scoreboard?.closest('details')?.open).toBe(true)
    const rows = Array.from(scoreboard?.querySelectorAll<HTMLTableRowElement>(':scope table.advanced-group-table > tbody > tr:not([hidden])') ?? [])
    // The coverage guard's warning is not a breach: it reads as not observed (the page's one SLA vocabulary), ahead of the pass.
    expect(rows.map(row => row.cells[0].textContent)).toEqual(['SLA status: Not observed', 'SLA status: Pass'])
    expect(rows[1].textContent).toContain('Average cpu at most 80%')
    expect(rows[1].textContent).toContain('0%')
    expect(rows[1].textContent).toContain('Provider-pinned · Fail the run')
    expect(container.textContent).not.toContain('Monitoring performance criteria')
  })

  it('does not open monitor evidence for defaults that did not apply', async () => {
    const naReport: RunArchiveReport = {
      ...archiveReport,
      elk_samples: [],
      dynatrace_evidence: [],
      monitor_diagnostics: [],
      manifest: { ...archiveReport.manifest, monitor_coverage: [] },
      metric_sla_results: [{
        sla: { id: 'route-latency', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' },
        status: 'not_applicable', unit: 'ms', series_evaluated: 0, series_breached: 0, series_not_evaluated: 0, coverage_pct: 0, message: 'The run recorded no route latency probes.',
      }],
    }
    await act(async () => {
      root.render(
        <TestExecutionArchive
          view="report-metadata"
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={naReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    const scoreboard = container.querySelector('section[data-report-focus="archive-metric-slas"]')
    const details = scoreboard?.closest('details')
    expect(details?.open).toBe(false)
    expect(details?.textContent).toContain('None captured')
  })

  it('shows the run inputs and live table outcomes with the archive metadata', async () => {
    const withTables: RunArchiveReport = {
      ...archiveReport,
      manifest: {
        ...archiveReport.manifest,
        provenance: {
          ...archiveReport.manifest.provenance!,
          live_tables: [{
            table_id: 't1',
            alias: 'work',
            profile: 'native_queue',
            durability: 'memory',
            state: 'closed',
            revision: 3,
            data_bytes: 0,
            counts: {},
            end_mode: 'discard',
          }],
        },
      },
    }
    await act(async () => {
      root.render(
        <TestExecutionArchive
          view="report-metadata"
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={withTables}
          runInputs={{
            groups: [{
              name: 'Checkout',
              group_index: 0,
              script_id: 'script-1',
              data: [{ alias: 'work', source: 'live_table', strategy: 'lease' }],
              parameters: [],
            }],
          }}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    const text = container.textContent || ''
    expect(text).toContain('Inputs')
    expect(text).toContain('Live table for this run')
    expect(text).toContain('Live data tables')
    expect(text).toContain('Record reconciliation for work')
  })

  it('renders transaction drill-down column sort and filter controls', async () => {
    const onSort = vi.fn()
    const onFilterChange = vi.fn()
    const onFiltersReset = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={archiveReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionSort={{ key: 'duration', direction: 'desc' }}
          onArchiveTransactionSortChange={onSort}
          archiveTransactionFilters={{
			region: '',
			networkProfile: '',
			sourceTransaction: '',
			hierarchy: '',
			phase: '',
			detail: '',
            timeFrom: '',
            timeTo: '',
            status: '500',
            minDurationMs: '100',
            maxDurationMs: '',
            minBytes: '',
            maxBytes: '',
            errorContains: 'timeout',
          }}
          archiveTransactionFiltersActive={true}
          onArchiveTransactionFilterChange={onFilterChange}
          onArchiveTransactionFiltersReset={onFiltersReset}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={1}
          archivePageStart={1}
          archivePageEnd={1}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[{
            timestamp: '2026-05-14T20:00:30Z',
            test_id: 'test-1',
            test_name: 'SOAP Fault Test',
            action_name: 'CreateOrder',
            duration_ms: 120,
            bytes_received: 256,
            status_code: 500,
            success: false,
            error_message: 'upstream timeout',
          }]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    const statusFilter = container.querySelector('input[aria-label="Filter transactions by status"]') as HTMLInputElement | null
    expect(statusFilter?.value).toBe('500')

    const durationSort = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Duration'))
    expect(durationSort).toBeTruthy()
    expect(statusFilter).toBeTruthy()
    if (!durationSort || !statusFilter) return

    await act(async () => {
      durationSort.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(statusFilter, '404')
      statusFilter.dispatchEvent(new Event('input', { bubbles: true }))
      const clearButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Clear')
      clearButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(onSort).toHaveBeenCalledWith('duration')
    expect(onFilterChange).toHaveBeenCalledWith('status', '404')
    expect(onFiltersReset).toHaveBeenCalled()
  })

  it('lets standalone action summary use the full archive card width', async () => {
    await act(async () => {
      root.render(
        <TestExecutionArchive
          view="action-summary"
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={archiveReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[
            ['CreateOrder', { transactions: 20, errors: 1, error_pct: 5, avg_response_ms: 140, min_response_ms: 40, max_response_ms: 340 }],
          ]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    const layout = container.querySelector('.archive-report-layout')
    expect(layout?.classList.contains('single-view')).toBe(true)
    expect(container.querySelector('.archive-action-section .tx-table')).toBeTruthy()
    expect(container.textContent).toContain('CreateOrder')
  })

  it('renders mixed engine and platform browser rollups from the archive report', async () => {
    const mixedReport: RunArchiveReport = {
      ...archiveReport,
      overview: {
        ...archiveReport.overview,
        browser: {
          samples: 3,
          avg_fcp_ms: 122,
          avg_lcp_ms: 230,
          avg_cls_score: 0.025,
          avg_inp_ms: 52,
          avg_long_task_count: 1,
          avg_blocking_resources: 2,
        },
      },
      browser_by_engine: {
        chromium: {
          browser_engine: 'chromium',
          samples: 1,
          avg_fcp_ms: 105,
          avg_lcp_ms: 180,
          avg_cls_score: 0.014,
          avg_inp_ms: 41,
        },
        webkit: {
          browser_engine: 'webkit',
          samples: 2,
          avg_fcp_ms: 130,
          avg_lcp_ms: 255,
          avg_cls_score: 0.031,
          avg_inp_ms: 56,
        },
      },
      browser_by_platform: {
        android: {
          device_platform: 'android',
          browser_engine: 'chromium',
          samples: 1,
          avg_fcp_ms: 105,
          avg_lcp_ms: 180,
          avg_cls_score: 0.014,
          avg_inp_ms: 41,
        },
        ios: {
          device_platform: 'ios',
          browser_engine: 'webkit',
          samples: 2,
          avg_fcp_ms: 130,
          avg_lcp_ms: 255,
          avg_cls_score: 0.031,
          avg_inp_ms: 56,
        },
      },
      browser_by_device: {
        iphone_se: archiveReport.browser_by_device!.iphone_se,
        pixel_8: {
          device_profile: 'pixel_8',
          device_platform: 'android',
          device_tier: 'high',
          browser_engine: 'chromium',
          samples: 1,
          avg_fcp_ms: 105,
          avg_lcp_ms: 180,
          avg_cls_score: 0.014,
          avg_inp_ms: 41,
        },
      },
    }

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={mixedReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Engine rollup')
    expect(container.textContent).toContain('Platform rollup')
    expect(container.textContent).toContain('Devices')
    expect(container.textContent).toContain('Browser Device Breakdown (LCP / INP / CLS)')
    expect(container.textContent).toContain('Series: LCP and INP on the left axis, CLS on the right axis.')

    const browserNames = Array.from(container.querySelectorAll('.archive-browser-section .browser-device-name')).map(node => node.textContent)
    expect(browserNames).toEqual(['Chromium', 'WebKit', 'Android', 'iOS', 'iphone_se', 'pixel_8'])

    const browserTiers = Array.from(container.querySelectorAll('.archive-browser-section .browser-device-tier')).map(node => node.textContent)
    expect(browserTiers).toEqual([
      '1 samples',
      '2 samples',
      'Chromium · 1 samples',
      'WebKit · 2 samples',
      'iOS · WebKit · low tier',
      'Android · Chromium · high tier',
    ])

    expect(container.textContent).toContain('180.0 ms')
    expect(container.textContent).toContain('255.0 ms')
  })

  it('surfaces degraded browser UX signals from archive metrics', async () => {
    const degradedReport: RunArchiveReport = {
      ...archiveReport,
      overview: {
        ...archiveReport.overview,
        browser: {
          samples: 4,
          avg_fcp_ms: 2800,
          avg_lcp_ms: 4300,
          avg_cls_score: 0.18,
          avg_inp_ms: 320,
          avg_long_task_count: 4,
          avg_blocking_resources: 12,
          avg_browser_process_cpu_pct: 74,
          avg_browser_process_mem_mb: 264,
        },
      },
      browser_by_device: {
        iphone_se: {
          device_profile: 'iphone_se',
          device_platform: 'ios',
          device_tier: 'low',
          browser_engine: 'webkit',
          samples: 2,
          avg_lcp_ms: 4400,
          avg_cls_score: 0.2,
          avg_inp_ms: 520,
        },
        pixel_8: {
          device_profile: 'pixel_8',
          device_platform: 'android',
          device_tier: 'high',
          browser_engine: 'chromium',
          samples: 2,
          avg_lcp_ms: 2100,
          avg_cls_score: 0.02,
          avg_inp_ms: 120,
        },
      },
    }

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={degradedReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('UX Intelligence')
    expect(container.textContent).toContain('Poor ·')
    expect(container.textContent).toContain('observed components need attention')
    expect(container.textContent).toContain('2 device summaries unranked')
    expect(container.textContent).not.toContain('Weakest complete summary:')
    expect(container.textContent).toContain('LCP')
    expect(container.textContent).toContain('4300.0 ms')
    expect(container.textContent).toContain('Blocking resources')
    expect(container.textContent).toContain('12.0')
    expect(container.textContent).toContain('Browser RSS')
    expect(container.textContent).toContain('264.0 MB')
  })

  it('shows server telemetry for archived events without requiring a snapshot', async () => {
    const transactions: TransactionEvent[] = [{
      timestamp: '2026-05-14T20:00:40Z',
      test_id: 'test-1',
      test_name: 'SOAP Fault Test',
      group: 'Checkout',
      action_name: 'POST /checkout',
      duration_ms: 180,
	  dns_ms: 4,
	  connect_ms: 12,
	  tls_ms: 18,
	  ttfb_ms: 90,
      status_code: 200,
      success: true,
      bytes_received: 4096,
	  network_entries: [{ url: 'https://example.test/app.js', method: 'GET', resource_type: 'script', duration_ms: 42, status_code: 200 }],
      server_telemetry: {
        server_processing_ms: 48,
        transfer_ms: 14,
        serialization_ms: 3,
        deserialization_ms: 2,
        request_payload_kb: 1.25,
        request_size_class: 'small',
        response_payload_kb: 4,
        response_size_class: 'small',
        envelope_overhead_kb: 0.75,
        soap_fault_code: 'soapenv:Client',
        soap_fault_category: 'client',
        soap_namespace_conflict: 'undeclared prefixes: auth',
        redirect_count: 2,
        redirect_ms: 31,
        message_latency_ms: 18,
        messages_sent: 1,
        messages_received: 1,
        messages_sent_per_sec: 6.4,
        messages_received_per_sec: 5.8,
        consumer_lag_ms: 22,
        first_event_ms: 125,
        event_count: 7,
        connection_reused: false,
      },
    }]

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={archiveReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={1}
          archivePageStart={1}
          archivePageEnd={1}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={transactions}
          expandedArchiveEvent="2026-05-14T20:00:40Z-0"
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Server telemetry')
    expect(container.textContent).toContain('Server processing: 48.0 ms')
    expect(container.textContent).toContain('Transfer: 14.0 ms')
    expect(container.textContent).toContain('Serialization: 3.0 ms')
    expect(container.textContent).toContain('Deserialization: 2.0 ms')
    expect(container.textContent).toContain('Request payload: 1.25 KB')
    expect(container.textContent).toContain('Request size class: small')
    expect(container.textContent).toContain('Response payload: 4.00 KB')
    expect(container.textContent).toContain('Response size class: small')
    expect(container.textContent).toContain('Envelope overhead: 0.75 KB')
    expect(container.textContent).toContain('Stream: first event 125.0 ms / 7 events')
	expect(container.textContent).toContain('Network waterfall')
	expect(container.textContent).toContain('DNS')
	expect(container.textContent).toContain('script')
	expect(container.querySelector('[aria-label="Network waterfall"]')).not.toBeNull()

    const serverTelemetryCard = Array.from(container.querySelectorAll('.archive-event-detail-card')).find(card => card.textContent?.includes('Server telemetry'))
    expect(serverTelemetryCard).toBeDefined()
    const openFullTextButton = Array.from(serverTelemetryCard?.querySelectorAll('button') ?? []).find(button => button.textContent?.includes('Open full text'))
    expect(openFullTextButton).toBeDefined()
    await act(async () => {
      openFullTextButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(document.body.textContent).toContain('SOAP fault: soapenv:Client / client')
    const copyTelemetryButton = Array.from(serverTelemetryCard?.querySelectorAll('button') ?? []).find(button => button.textContent?.includes('Copy'))
    const openTelemetryButton = Array.from(serverTelemetryCard?.querySelectorAll('button') ?? []).find(button => button.textContent?.includes('Open full text'))
    expect(copyTelemetryButton).toBeTruthy()
    expect(openTelemetryButton).toBeTruthy()
    if (!copyTelemetryButton || !openTelemetryButton) return

    await act(async () => {
      copyTelemetryButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('Server processing: 48.0 ms'))

    await act(async () => {
      openTelemetryButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const dialog = document.body.querySelector('.snapshot-full-dialog[role="dialog"]')
    expect(dialog?.textContent).toContain('SOAP namespace conflict: undeclared prefixes: auth')
    expect(dialog?.textContent).toContain('Redirects: 2 hops / 31.0 ms')
    expect(dialog?.textContent).toContain('Message latency: 18.0 ms')
    expect(dialog?.textContent).toContain('Messages: 1 sent / 1 received')
    expect(dialog?.textContent).toContain('Message throughput: 6.4 sent/s / 5.8 received/s')
    expect(dialog?.textContent).toContain('Consumer lag: 22.0 ms')
    expect(dialog?.textContent).toContain('Connection: new')
  })

  it('shows native protocol evidence for archived events without requiring HTTP snapshots', async () => {
    const transactions: TransactionEvent[] = [{
      timestamp: '2026-05-14T20:00:45Z',
      test_id: 'test-1',
      test_name: 'Native Evidence Test',
      group: 'Database',
      action_name: 'Lookup User',
      dependency_type: 'database',
      dependency_target: 'sqlite',
      duration_ms: 32,
      status_code: 500,
      success: false,
      error_message: 'row_count assertion failed',
      bytes_received: 64,
      protocol_evidence: {
        protocol: 'database',
        operation: 'db_query',
        target: 'sqlite',
        status: 'failed',
        rows: {
          row_count: 0,
          rows: [],
        },
        metadata: {
          error: 'row_count assertion failed',
        },
      },
    }]

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={archiveReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={[]}
          archiveSOAPOperationEntries={[]}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={1}
          archivePageStart={1}
          archivePageEnd={1}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={transactions}
          expandedArchiveEvent="2026-05-14T20:00:45Z-0"
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Protocol evidence')
    expect(container.textContent).toContain('database / db_query / failed / sqlite')
    expect(container.textContent).toContain('row_count')
    expect(container.textContent).toContain('row_count assertion failed')
  })

  it('renders SOAP operation archive summaries when present', async () => {
    const operationReport: RunArchiveReport = {
      ...archiveReport,
      by_action: {
        SOAPRequest: {
          transactions: 3,
          errors: 1,
          error_pct: 33.33,
          avg_response_ms: 120,
          min_response_ms: 80,
          max_response_ms: 180,
        },
      },
      by_soap_operation: {
        CreateOrder: {
          transactions: 2,
          errors: 0,
          error_pct: 0,
          avg_response_ms: 95,
          min_response_ms: 80,
          max_response_ms: 110,
        },
        CancelOrder: {
          transactions: 1,
          errors: 1,
          error_pct: 100,
          avg_response_ms: 170,
          min_response_ms: 170,
          max_response_ms: 170,
        },
      },
      by_soap_fault_code: {
        'env:Sender': 2,
        'env:Receiver': 1,
      },
      by_soap_fault_category: {
        client: 2,
        server: 1,
      },
      soap_fault_timeline: [
        {
          timestamp: '2026-05-14T20:00:00Z',
          total: 2,
          by_code: {
            'env:Sender': 2,
          },
          by_category: {
            client: 2,
          },
        },
        {
          timestamp: '2026-05-14T20:01:00Z',
          total: 1,
          by_code: {
            'env:Receiver': 1,
          },
          by_category: {
            server: 1,
          },
        },
      ],
      soap_payload_timeline: [
        {
          timestamp: '2026-05-14T20:00:00Z',
          samples: 2,
          avg_request_payload_kb: 1.5,
          avg_response_payload_kb: 5,
          avg_envelope_overhead_kb: 0.8,
          max_envelope_overhead_kb: 0.9,
        },
        {
          timestamp: '2026-05-14T20:01:00Z',
          samples: 1,
          avg_request_payload_kb: 2,
          avg_response_payload_kb: 8,
          avg_envelope_overhead_kb: 1.5,
          max_envelope_overhead_kb: 1.5,
        },
      ],
    }

    await act(async () => {
      root.render(
        <TestExecutionArchive
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={operationReport}
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={Object.entries(operationReport.by_action)}
          archiveSOAPOperationEntries={Object.entries(operationReport.by_soap_operation || {})}
          selectedArchiveAction="SOAPRequest"
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation="CreateOrder"
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('SOAP operation summary')
    expect(container.textContent).toContain('SOAP fault summary')
    expect(container.textContent).toContain('SOAP fault trend')
    expect(container.textContent).toContain('SOAP payload trend')
    expect(container.textContent).toContain('CreateOrder')
    expect(container.textContent).toContain('CancelOrder')
    expect(container.textContent).toContain('All SOAP operations')
    expect(container.textContent).toContain('env:Sender')
    expect(container.textContent).toContain('env:Receiver')
    expect(container.textContent).toContain('client')
    expect(container.textContent).toContain('server')
    expect(container.textContent).toContain(new Date('2026-05-14T20:00:00Z').toLocaleString(undefined, {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
    }))
    expect(container.textContent).toContain(new Date('2026-05-14T20:01:00Z').toLocaleString(undefined, {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
    }))
    expect(container.textContent).toContain('env:Sender (2)')
    expect(container.textContent).toContain('env:Receiver (1)')
    expect(container.textContent).toContain('1.50 KB')
    expect(container.textContent).toContain('5.00 KB')
    expect(container.textContent).toContain('0.80 KB')
    expect(container.textContent).toContain('1.50 KB')
    expect(container.textContent).toContain('95.0')
    expect(container.textContent).toContain('170.0')
  })

  it('renders archive report sections as standalone views', async () => {
    await renderArchiveView('report-overview')

    expect(container.textContent).toContain('Peak successful transaction TPS')
    expect(container.textContent).toContain('Named transaction volume')
    expect(container.textContent).not.toContain('Error patterns')

    await renderArchiveView('report-error-patterns')

    expect(container.textContent).toContain('Error patterns')
    expect(container.textContent).toContain('soap fault: Request validation failed for order 1001')
    expect(container.textContent).not.toContain('Peak successful transaction TPS')

    // Each pattern row is a link target, and names the root-cause hypotheses
    // it overlaps.
    const row = container.querySelector('tr[id^="error-pattern-"]')
    expect(row).not.toBeNull()
    const onOpenHypothesis = vi.fn()
    await act(async () => {
      root.render(<TestExecutionArchive view="report-error-patterns" hasArchive test={test} archiveError="" archiveLoading={false} archiveReport={archiveReport}
        errorPatternHypotheses={() => [{ id: 'h-1', rank: 1, title: 'Pool exhaustion' }]} onOpenHypothesis={onOpenHypothesis}
        onDownloadBrowserDiagnostics={vi.fn()} onDownloadArchiveArtifact={vi.fn()} archiveActionEntries={[]} archiveSOAPOperationEntries={[]} selectedArchiveAction="" onSelectedArchiveActionChange={vi.fn()}
        selectedArchiveSOAPOperation="" onSelectedArchiveSOAPOperationChange={vi.fn()} archiveGroups={[]} selectedArchiveGroup="" onSelectedArchiveGroupChange={vi.fn()} archiveErrorsOnly={false}
        onArchiveErrorsOnlyChange={vi.fn()} archiveTransactionsLoading={false} archiveTransactionsTotal={0} archivePageStart={0} archivePageEnd={0} archiveTransactionsOffset={0} archivePageSize={50}
        onPageSizeChange={vi.fn()} onPreviousPage={vi.fn()} onNextPage={vi.fn()} archiveTransactions={[]} expandedArchiveEvent={null} onExpandedArchiveEventChange={vi.fn()} />)
    })
    const tag = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Explained by #1 Pool exhaustion') as HTMLButtonElement
    await act(async () => tag.click())
    expect(onOpenHypothesis).toHaveBeenCalledWith('h-1')

    await renderArchiveView('report-assets')

    expect(container.textContent).toContain('Download report')
    expect(container.textContent).toContain('Download transactions JSONL')
    expect(container.textContent).not.toContain('Error patterns')
  })

  it('reuses archive-derived data when unrelated props rerender', async () => {
    let regionReads = 0
    const instrumentedReport = { ...archiveReport }
    Object.defineProperty(instrumentedReport, 'by_region', {
      configurable: true,
      enumerable: true,
      get: () => {
        regionReads += 1
        return archiveReport.by_region
      },
    })

    await renderArchiveView('report-overview', instrumentedReport)
    expect(regionReads).toBe(1)

    await renderArchiveView('report-completeness', instrumentedReport)
    expect(regionReads).toBe(1)
  })

  it.each([null, 0, false, 'bad', []])('keeps malformed direct browser summaries %j visible without crashing', raw => {
    const malformed = raw as unknown as NonNullable<RunArchiveReport['browser_by_device']>[string]
    return renderArchiveView('report-browser-summary', {
      ...archiveReport,
      browser_by_device: { invalid_device: malformed },
      browser_by_engine: { invalid_engine: malformed },
      browser_by_platform: { invalid_platform: malformed },
    }).then(() => {
      expect(container.querySelectorAll('.browser-device-card')).toHaveLength(3)
      expect(container.textContent).toContain('invalid_device')
      expect(container.textContent).toContain('invalid_engine')
      expect(container.textContent).toContain('invalid_platform')
      expect(container.textContent).toContain('Malformed summary: expected an object')
      expect(container.textContent).toContain('Sample count unavailable')
      expect(container.textContent).toContain('1 device summary unranked')
      expect(container.textContent).not.toContain('Weakest complete summary:')
      expect(Array.from(container.querySelectorAll('.browser-device-stats')).every(node => node.textContent?.includes('LCP —'))).toBe(true)
    })
  })

  it('shows independent latest document states without requiring a legacy action summary', async () => {
    await renderArchiveView('report-browser-summary', { ...archiveReport, overview: { ...archiveReport.overview, browser: undefined },
      browser_documents: { version: 2, metrics: [], incomplete: true, dropped_observations: 2 }, browser_document_evidence: [], browser_document_evidence_truncated: true })
    const panel = container.querySelector('[aria-label="Browser document evidence"]')!
    expect(panel.textContent).toContain('Archived summaries retain the latest state per source and measurement identity')
    expect(panel.textContent).toContain('Document evidence is incomplete. 2 observations were dropped')
    expect(panel.textContent).toContain('Additional source observations are excluded from this view')
    expect(container.querySelector('.archive-browser-section')).toBeNull()
  })

  it('keeps old archive document evidence absent instead of deriving it from legacy browser samples', async () => {
    await renderArchiveView('report-browser-summary', archiveReport)
    const panel = container.querySelector('[aria-label="Browser document evidence"]')!
    expect(panel.textContent).toContain('Document summary unavailable')
    expect(panel.textContent).toContain('Legacy action measurements do not substitute')
    expect(panel.querySelector('table')).toBeNull()
  })

  it('renders object-valued browser label metadata as unavailable scalar labels', async () => {
    const value = { samples: 1, browser_engine: {}, device_platform: {}, device_tier: {} } as unknown as NonNullable<RunArchiveReport['browser_by_device']>[string]
    await renderArchiveView('report-browser-summary', { ...archiveReport, browser_by_device: { native: value }, browser_by_engine: { native: value }, browser_by_platform: { native: value } })
    expect(container.querySelectorAll('.browser-device-card')).toHaveLength(3)
    expect(container.textContent).toContain('unknown · browser · unknown tier')
    expect(container.textContent).not.toContain('[object Object]')
    expect(Array.from(container.querySelectorAll('.browser-device-stats')).every(node => node.textContent?.includes('LCP —'))).toBe(true)
  })

  it.each([['absent', undefined, '—'], ['observed zero', { ...archiveReport.overview.telemetry, samples: 0 }, '0']] as const)('preserves %s legacy telemetry samples without inventing zero', async (_, telemetry, samples) => {
    await renderArchiveView('report-metadata', { ...archiveReport, overview: { ...archiveReport.overview, telemetry } } as RunArchiveReport)
    const panel = Array.from(container.querySelectorAll('.archive-metadata-box')).find(node => node.querySelector('h3')?.textContent === 'Legacy telemetry classification')
    const row = Array.from(panel?.querySelectorAll('.archive-compact-row') ?? []).find(node => node.querySelector('dt')?.textContent === 'Samples')
    expect(row?.querySelector('dd')?.textContent).toBe(samples)
    if (!telemetry) expect(panel?.textContent).toContain('Legacy: not captured')
  })
  it('names the run scope, scripts, scenario and data instead of showing their IDs', async () => {
    const report = {
      ...archiveReport,
      identity_names: { project: 'Payments', application: 'Checkout', release: 'R26.4', scenario: 'Peak hour' },
      manifest: { ...archiveReport.manifest, provenance: { ...archiveReport.manifest.provenance,
        project_id: 'proj-1a2b', application_id: 'app-3c4d', release_id: 'rel-5e6f', scenario_id: 'scn-7a8b',
        groups: [{ name: 'Browse', script_id: 'b0c7ce9e-6c24', script_name: 'browse', vusers: 3 }, { name: 'Buy', script_id: '4a3131e1-5222', script_name: 'buy', vusers: 2 }] } },
      change_attribution: { script_revisions: ['4a3131e1-5222', 'b0c7ce9e-6c24'], scenario_revision: 'scn-7a8b', data_revision: '4a3131e1-5222:data,b0c7ce9e-6c24:data', runtime_overrides: false },
    } as unknown as RunArchiveReport
    await renderArchiveView('report-metadata', report)
    const value = (title: string, label: string) => {
      const panel = Array.from(container.querySelectorAll('.archive-metadata-box')).find(node => node.querySelector('h3')?.textContent === title)
      return Array.from(panel?.querySelectorAll('.archive-compact-row') ?? []).find(node => node.querySelector('dt')?.textContent === label)?.querySelector('dd')?.textContent
    }
    expect(value('Run provenance', 'Scope')).toBe('Payments / Checkout / R26.4 / Peak hour')
    expect(value('Change attribution', 'Scripts')).toBe('browse, buy')
    expect(value('Change attribution', 'Scenario')).toBe('Peak hour')
    expect(value('Change attribution', 'Data')).toBe('browse data, buy data')
  })
  it('keeps short IDs on different scripts that share a name', async () => {
    const report = {
      ...archiveReport,
      manifest: { ...archiveReport.manifest, provenance: { ...archiveReport.manifest.provenance,
        groups: [{ name: 'A', script_id: 'aaaaaaaa-1111', script_name: 'login', vusers: 1 }, { name: 'B', script_id: 'bbbbbbbb-2222', script_name: 'login', vusers: 1 }] } },
      change_attribution: { script_revisions: ['aaaaaaaa-1111', 'bbbbbbbb-2222'], runtime_overrides: false },
    } as unknown as RunArchiveReport
    await renderArchiveView('report-metadata', report)
    const panel = Array.from(container.querySelectorAll('.archive-metadata-box')).find(node => node.querySelector('h3')?.textContent === 'Change attribution')
    const scripts = Array.from(panel?.querySelectorAll('.archive-compact-row') ?? []).find(node => node.querySelector('dt')?.textContent === 'Scripts')
    expect(scripts?.querySelector('dd')?.textContent).toBe('login (aaaaaaaa), login (bbbbbbbb)')
  })
  it('preserves unknown legacy classification interval counts instead of manufacturing zeros', async () => {
    const telemetry = { status: 'degraded', samples: 1 } as NonNullable<RunArchiveReport['overview']['telemetry']>
    await renderArchiveView('report-metadata', { ...archiveReport, overview: { ...archiveReport.overview, telemetry } })
    const panel = Array.from(container.querySelectorAll('.archive-metadata-box')).find(node => node.querySelector('h3')?.textContent === 'Legacy telemetry classification')
    expect(panel?.textContent).toContain('— healthy · — degraded · — breached')
  })

  it('uses the report immutable policy receipt instead of refreshed final provenance', async () => {
    const cryptoDescriptor = Object.getOwnPropertyDescriptor(globalThis, 'crypto')
    Object.defineProperty(globalThis, 'crypto', { configurable: true, value: { subtle: { digest: async (_algorithm: string, data: Uint8Array) => Uint8Array.from(createHash('sha256').update(data).digest()).buffer } } })
    try {
      const policy: NonNullable<RunArchiveReport['telemetry_policy']>['policy'] = {
        schema_version: 'apexload.telemetry_policy.v1', policy_id: 'system-telemetry-budgets', revision: 1, hash: '9946392432f9533e924fa82684a8094a9c55beaf6296d588500be28a66027629', captured_at: '2026-10-05T12:00:00Z', capture_boundary: 'execution-admission-before-staging', classification_algorithm: 'legacy-mixed-diagnostic.v1', expected_controller_publication_interval_ms: 3000, cadence_scope: 'local-controller-ticker', sustained_breach_window_ms: 15000, coverage_rule: 'retained-classifications-only;gaps-unknown',
        budgets: [{ stage: 'sample_age', enabled: true, limit_ms: 17 }, { stage: 'generator_processing', enabled: false, limit_ms: 0 }, { stage: 'transport', enabled: true, limit_ms: 750 }, { stage: 'controller_fanout', enabled: true, limit_ms: 250 }, { stage: 'browser_render', enabled: true, limit_ms: 1e-12 }],
      }
      const changed = { ...policy, hash: '9ad5e50459df03837f8214c31cfe9833b0d7be94d9725d449ec7182e2e7e4c7f', budgets: policy.budgets.map(budget => budget.stage === 'sample_age' ? { ...budget, limit_ms: 999 } : budget) }
      const report = { ...archiveReport, telemetry_policy: { availability: 'available' as const, policy }, manifest: { ...archiveReport.manifest, provenance: { ...archiveReport.manifest.provenance, telemetry_policy: changed } } }
      await renderArchiveView('report-metadata', report)
      const card = container.querySelector('[aria-label="Telemetry budget policy"]')
      expect(card?.textContent).toContain('17 ms')
      expect(card?.textContent).not.toContain('999 ms')
      await renderArchiveView('report-metadata', { ...report, telemetry_policy: undefined })
      expect(container.querySelector('[aria-label="Telemetry budget policy"]')?.textContent).toContain('No immutable policy receipt')
      expect(container.querySelector('[aria-label="Retained telemetry stage budgets"]')).toBeNull()
    } finally { if (cryptoDescriptor) Object.defineProperty(globalThis, 'crypto', cryptoDescriptor); else Reflect.deleteProperty(globalThis, 'crypto') }
  })

  it('exposes retained archive paging without requiring a report resource preview or document metrics', async () => {
    const report = { ...archiveReport, browser_resources: [], browser_documents: undefined, browser_document_evidence: undefined }
    await renderArchiveView('report-browser-resources', report, { ...test, project_id: 'project-1' })
    const disclosure = container.querySelector('[aria-label="Archive resource inspection"]')!
    const open = Array.from(disclosure.querySelectorAll('button')).find(button => button.textContent === 'Inspect retained archive resources')!
    expect(open.disabled).toBe(false)
    expect(open.getAttribute('aria-expanded')).toBe('false')
    expect(container.querySelector('[aria-label="Retained archive resource inspector"]')).toBeNull()
    expect(container.textContent).toContain('No resource preview was retained in this report')
    expect(container.textContent).not.toContain('No browser resource waterfall entries were captured')
    await renderArchiveView('report-overview', report, { ...test, project_id: 'project-1' })
    expect(container.querySelector('[aria-label="Archive resource inspection"]')).toBeNull()
  })

  it('refuses archive paging when the report belongs to a different project', async () => {
    await renderArchiveView('report-browser-resources', archiveReport, { ...test, project_id: 'other-project' })
    const disclosure = container.querySelector('[aria-label="Archive resource inspection"]')!
    expect(disclosure.querySelector('button')!.disabled).toBe(true)
    expect(disclosure.textContent).toContain('matching archived run, project and report')
    expect(container.querySelector('[aria-label="Retained archive resource inspector"]')).toBeNull()
  })

  it('narrows a long transaction picker while typing and opens the first match only on Enter', async () => {
    const stats = Object.values(archiveReport.by_action)[0]
    const manyActions = Object.fromEntries(Array.from({ length: 25 }, (_, index) => [`Txn_${String(index).padStart(2, '0')}${index === 17 ? '_Checkout' : ''}`, stats]))
    const onSelectAction = vi.fn()
    await renderArchiveView('transactions', { ...archiveReport, by_action: manyActions }, test, onSelectAction)
    const search = container.querySelector<HTMLInputElement>('input[type="search"].archive-column-filter-input')!
    expect(search).not.toBeNull()
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(search, 'check')
      search.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onSelectAction).not.toHaveBeenCalled()
    await act(async () => { search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })) })
    expect(onSelectAction).toHaveBeenCalledWith('Txn_17_Checkout')
  })

  it('shows the archived groups effective runtime settings from the run provenance, credentials masked', async () => {
    const report = {
      ...archiveReport,
      manifest: {
        ...archiveReport.manifest,
        provenance: {
          ...archiveReport.manifest.provenance,
          runtime_settings: { base_url: 'https://[REDACTED]@archived.example.test', http: { tls: { max_version: '1.2' } }, override_fields: ['base_url', 'http.tls.max_version'] },
          groups: [{
            name: 'buyers', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'soap', vusers: 1,
            runtime_settings: { soap: { version: '1.2', ws_security: { username_token: { password: '[REDACTED]' } } }, env: { API: '{{secret.ORDERS_API}}' } },
          }],
        },
      },
    } as unknown as RunArchiveReport
    await renderArchiveView('report-metadata', report)

    const view = container.querySelector('[data-testid="effective-runtime-settings"]')
    expect(view).toBeTruthy()
    if (!view) return
    const row = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)
    expect(row('soap.version')?.getAttribute('data-provenance')).toBe('group_override')
    expect(row('soap')?.textContent).toContain("Replaced whole; the script's values for this section do not apply")
    expect(row('base_url')?.textContent).toContain('https://***@archived.example.test')
    expect(row('http.tls.max_version')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(row('soap.ws_security.username_token.password')?.textContent).toContain('Stored secret (hidden)')
    expect(row('env.API')?.querySelector('code')?.textContent).toBe('{{secret.ORDERS_API}}')
    expect(view.textContent).not.toContain('[REDACTED]')
  })

  const scriptLayerReport = () => ({
    ...archiveReport,
    manifest: {
      ...archiveReport.manifest,
      provenance: {
        ...archiveReport.manifest.provenance,
        runtime_settings: { http: { connect_timeout_ms: 5000 }, override_fields: ['http.connect_timeout_ms'] },
        groups: [{ name: 'buyers', script_id: 'script-1', script_name: 'Checkout Flow', protocol: 'http', vusers: 1 }],
      },
    },
  }) as unknown as RunArchiveReport

  it('lists every archived setting with its source from the script layer the run manifest recorded', async () => {
    const report = scriptLayerReport()
    const manifest = {
      test_id: report.manifest.test_id,
      scripts: [{ group_name: 'buyers', protocol: 'http', script_config: { base_url: 'https://shop.example.test', http: { request_timeout_ms: 45000 } } }],
    } as unknown as TestRunManifest
    await renderArchiveView('report-metadata', report, test, vi.fn(), manifest)

    const view = container.querySelector('[data-testid="effective-runtime-settings"]')!
    expect(view.querySelector('h3')?.textContent).toBe('Effective runtime settings')
    const toggle = view.querySelector<HTMLInputElement>('[data-testid="effective-runtime-show-all"]')!
    expect(toggle.closest('label')?.textContent).toBe('Show all effective settings')
    await act(async () => toggle.click())
    const row = (path: string) => view.querySelector(`[data-runtime-path="${path}"]`)
    expect(row('http.connect_timeout_ms')?.getAttribute('data-provenance')).toBe('scenario_default')
    expect(row('http.request_timeout_ms')?.getAttribute('data-provenance')).toBe('script')
    expect(row('http.request_timeout_ms')?.textContent).toContain('45000 ms (45 s)')
  })

  it('does not lay a manifest from another run under the archived groups', async () => {
    const manifest = { test_id: 'another-run', scripts: [{ group_name: 'buyers', protocol: 'http', script_config: { base_url: 'https://other.example.test' } }] } as unknown as TestRunManifest
    await renderArchiveView('report-metadata', scriptLayerReport(), test, vi.fn(), manifest)
    const view = container.querySelector('[data-testid="effective-runtime-settings"]')!
    expect(view.querySelector('h3')?.textContent).toBe('Runtime overrides')
    expect(view.textContent).not.toContain('other.example.test')
  })

  it('wraps bare archive tables in table-viewport-wrap with pagination off, renders full un-sliced collections, and triggers infinite scroll on transactions', async () => {
    const manyNodes = Array.from({ length: 12 }, (_, index) => ({
      id: `action:Node_${index}`,
      kind: 'action' as const,
      label: `Node_${index}`,
      runs: [{ run_id: test.id, transactions: 100 - index, errors: 0, error_pct: 0, avg_response_ms: 50 }],
    }))
    const manyEdges = Array.from({ length: 12 }, (_, index) => ({
      id: `edge-${index}`,
      kind: 'action_dependency' as const,
      from: `action:Node_${index}`,
      to: `action:Node_${(index + 1) % 12}`,
      runs: [{ run_id: test.id, transactions: 80 - index, errors: 0, error_pct: 0, avg_response_ms: 40 }],
    }))
    const manyTimeline = Array.from({ length: 15 }, (_, index) => ({
      timestamp: `2026-05-14T20:${String(index).padStart(2, '0')}:00Z`,
      active_vusers: 10,
      tps: 5,
      p95_ms: 120,
      error_pct: 0,
      total_transactions: 10,
      total_errors: 0,
    }))
    const manySoapOps = Object.fromEntries(
      Array.from({ length: 10 }, (_, index) => [
        `SoapOp_${index}`,
        { transactions: 50 - index, errors: 0, error_pct: 0, avg_response_ms: 100, min_response_ms: 60, max_response_ms: 150 },
      ]),
    )
    const manyFaultCodes = Object.fromEntries(Array.from({ length: 10 }, (_, index) => [`Code_${index}`, 10 - index]))
    const manyFaultCategories = Object.fromEntries(Array.from({ length: 10 }, (_, index) => [`Cat_${index}`, 10 - index]))

    const fullReport: RunArchiveReport = {
      ...archiveReport,
      summary_timeline: manyTimeline,
      by_soap_operation: manySoapOps,
      by_soap_fault_code: manyFaultCodes,
      by_soap_fault_category: manyFaultCategories,
    }
    const fullAnalysis = {
      ...archiveAnalysis,
      graph: { nodes: manyNodes, edges: manyEdges },
    }
    const onLoadMoreTransactions = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionArchive
          view="all"
          hasArchive={true}
          test={test}
          archiveError=""
          archiveLoading={false}
          archiveReport={fullReport}
          archiveAnalysis={fullAnalysis}
          archiveAnalysisLoading={false}
          archiveAnalysisError=""
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={Object.entries(fullReport.by_action)}
          archiveSOAPOperationEntries={Object.entries(manySoapOps)}
          selectedArchiveAction="CreateOrder"
          onSelectedArchiveActionChange={vi.fn()}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={120}
          hasMoreArchiveTransactions={true}
          onLoadMoreTransactions={onLoadMoreTransactions}
          archiveTransactionsOffset={0}
          archiveTransactions={[{
            event_id: 'evt-1',
            timestamp: '2026-05-14T20:00:30Z',
            test_id: test.id,
            test_name: test.name,
            group: 'buyers',
            action_name: 'CreateOrder',
            duration_ms: 120,
            success: true,
          }]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
        />,
      )
    })

    // All un-sliced rows are rendered
    expect(container.querySelectorAll('[data-testid="archive-analysis-nodes"] tbody tr')).toHaveLength(12)
    expect(container.querySelectorAll('[data-testid="archive-analysis-edges"] tbody tr')).toHaveLength(12)
    expect(container.textContent).toContain('SoapOp_9')
    expect(container.textContent).toContain('Code_9')
    expect(container.textContent).toContain('Cat_9')

    // No summary timeline collapse/paging or event rows-per-page / Prev / Next buttons
    expect(container.querySelector('select[aria-label="Archived event rows per page"]')).toBeNull()
    expect(container.querySelector('.archive-timeline-toggle')).toBeNull()
    expect(Array.from(container.querySelectorAll('button')).some(btn => btn.textContent === 'Prev' || btn.textContent === 'Next' || btn.textContent === 'Previous')).toBe(false)
    expect(container.textContent).toContain('1 of 120 archived events')

    // Every table with tx-table is inside .table-viewport-wrap, .scenario-table-scroll, or .archive-events-table-wrap and has data-table-pagination="off"
    const txTables = Array.from(container.querySelectorAll('table.tx-table'))
    expect(txTables.length).toBeGreaterThanOrEqual(13)
    for (const table of txTables) {
      const hasViewportWrap = Boolean(table.closest('.table-viewport-wrap, .archive-events-table-wrap, .scenario-table-scroll'))
      expect(hasViewportWrap).toBe(true)
      if (!table.closest('.scenario-table-scroll')) {
        expect(table.getAttribute('data-table-pagination')).toBe('off')
      }
    }

    // Scroll near bottom on .archive-events-table-wrap triggers onLoadMoreTransactions
    const eventsWrap = container.querySelector<HTMLDivElement>('.archive-events-table-wrap:has(.archive-events-table)')!
    expect(eventsWrap).toBeTruthy()
    Object.defineProperty(eventsWrap, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(eventsWrap, 'scrollHeight', { configurable: true, value: 1200 })
    Object.defineProperty(eventsWrap, 'scrollTop', { configurable: true, value: 750 })
    await act(async () => {
      eventsWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onLoadMoreTransactions).toHaveBeenCalledTimes(1)
  })

  it('supports embedded chrome, omitting duplicate primary action summary, and grouping bundle downloads', async () => {
    const onDownloadBundle = vi.fn()
    const reportWithRegion: RunArchiveReport = {
      ...archiveReport,
      by_region: {
        'us-east': { transactions: 5, errors: 0, error_pct: 0, min_response_ms: 15, avg_response_ms: 42, max_response_ms: 70 },
      },
    }
    await renderArchiveView('action-summary', reportWithRegion, test, vi.fn(), undefined, {
      embedded: true,
      omitPrimaryActionTable: true,
    })
    expect(container.querySelector('.archive-report-embedded')).not.toBeNull()
    expect(container.querySelector('.archive-report-card')).toBeNull()
    expect(container.textContent).not.toContain('Action summary')
    expect(container.textContent).toContain('Region summary')

    await renderArchiveView('report-assets', reportWithRegion, test, vi.fn(), undefined, {
      embedded: true,
      hideReportExports: true,
      onDownloadBundle,
    })
    const groups = Array.from(container.querySelectorAll('.archive-artifact-group'))
    const bundleGroup = groups.find(group => group.textContent?.includes('Bundle & report JSON'))
    const jsonlGroup = groups.find(group => group.textContent?.includes('JSONL'))
    expect(bundleGroup?.textContent).toContain('Download evidence bundle')
    expect(bundleGroup?.textContent).toContain('Download report data JSON')
    expect(jsonlGroup?.textContent).not.toContain('Download report data JSON')
    const bundleBtn = Array.from(bundleGroup?.querySelectorAll('button') || []).find(btn => btn.textContent === 'Download evidence bundle')
    expect(bundleBtn).toBeTruthy()
    await act(async () => {
      bundleBtn?.click()
    })
    expect(onDownloadBundle).toHaveBeenCalledTimes(1)
  })

  it('filters execution path nodes/links, splits long # identifiers cleanly, and supports row selection', async () => {
    const onSelectNode = vi.fn()
    const onSelectEdge = vi.fn()
    const richAnalysis: NonNullable<Parameters<typeof TestExecutionArchive>[0]['archiveAnalysis']> = {
      schema_version: '1',
      test_id: 'run-1',
      baseline_id: '',
      graph: {
        nodes: [
          {
            id: 'dep-1',
            kind: 'dependency',
            label: 'soap:host.test:38443#CreateOrder_POST',
            runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140 }],
          },
          {
            id: 'grp-1',
            kind: 'group',
            label: 'checkout_group',
            runs: [{ run_id: 'run-1', transactions: 12, errors: 0, error_pct: 0, avg_response_ms: 90 }],
          },
        ],
        edges: [
          {
            id: 'edge-1',
            kind: 'group_action',
            from: 'grp-1',
            to: 'dep-1',
            runs: [{ run_id: 'run-1', transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140 }],
          },
        ],
      },
      transactions: [],
      count: 0,
      total: 0,
      limit: 50,
      offset: 0,
    }
    await renderArchiveView('report-analysis', archiveReport, test, vi.fn(), undefined, {
      embedded: true,
      archiveAnalysis: richAnalysis,
      onSelectAnalysisNode: onSelectNode,
      onSelectAnalysisEdge: onSelectEdge,
    })

    const nodesTable = container.querySelector('[data-testid="archive-analysis-nodes"]')!
    expect(nodesTable.querySelector('thead th')?.getAttribute('scope')).toBe('col')
    expect(nodesTable.textContent).toContain('soap:host.test:38443#CreateOrder_POST')
    expect(nodesTable.querySelector('.archive-analysis-id-primary')?.textContent).toBe('soap:host.test:38443')
    expect(nodesTable.querySelector('.archive-analysis-id-secondary')?.textContent).toBe('CreateOrder_POST')

    const nodeSelectBtn = nodesTable.querySelector<HTMLButtonElement>('.archive-analysis-row-select-btn')!
    expect(nodeSelectBtn.getAttribute('aria-pressed')).toBe('false')
    await act(async () => {
      nodeSelectBtn.click()
    })
    expect(onSelectNode).toHaveBeenCalledWith(richAnalysis.graph.nodes[0])

    const edgesTable = container.querySelector('[data-testid="archive-analysis-edges"]')!
    expect(edgesTable.querySelector('thead th')?.getAttribute('scope')).toBe('col')
    const edgeSelectBtn = edgesTable.querySelector<HTMLButtonElement>('.archive-analysis-row-select-btn')!
    await act(async () => {
      edgeSelectBtn.click()
    })
    expect(onSelectEdge).toHaveBeenCalledWith(richAnalysis.graph.edges[0])

    // Action selector includes "All actions" option so group-filtered drilldown stays valid.
    await renderArchiveView('transactions', {
      ...archiveReport,
      by_action: {
        CreateOrder_POST: { transactions: 12, errors: 1, error_pct: 8.33, avg_response_ms: 140, min_response_ms: 80, max_response_ms: 240 },
      },
    }, test, vi.fn())
    const actionSelect = container.querySelector<HTMLSelectElement>('select.archive-action-select')!
    expect(Array.from(actionSelect.options).some(opt => opt.value === '' && opt.textContent === 'All actions')).toBe(true)
    await renderArchiveView('report-analysis', archiveReport, test, vi.fn(), undefined, {
      embedded: true,
      archiveAnalysis: richAnalysis,
      onSelectAnalysisNode: onSelectNode,
      onSelectAnalysisEdge: onSelectEdge,
    })

    const searchInput = container.querySelector<HTMLInputElement>('input[aria-label="Filter execution path nodes and links"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(searchInput, 'checkout_group')
      searchInput.dispatchEvent(new Event('input', { bubbles: true }))
      searchInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelectorAll('[data-testid="archive-analysis-nodes"] tbody tr')).toHaveLength(1)

    const linksToggle = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.startsWith('Links ('))!
    await act(async () => { linksToggle.click() })
    expect(container.querySelector('[data-testid="archive-analysis-nodes"]')).toBeNull()
    expect(container.querySelector('[data-testid="archive-analysis-edges"]')).not.toBeNull()
  })

  async function renderArchiveView(
    view: Parameters<typeof TestExecutionArchive>[0]['view'],
    report: RunArchiveReport = archiveReport,
    testRecord: TestSummary = test,
    onSelectAction: (action: string) => void = vi.fn(),
    manifest?: TestRunManifest | null,
    extraProps?: Partial<Parameters<typeof TestExecutionArchive>[0]>,
  ) {
    await act(async () => {
      root.render(
        <TestExecutionArchive
          view={view}
          hasArchive={true}
          test={testRecord}
          manifest={manifest}
          archiveError=""
          archiveLoading={false}
          archiveReport={report}
          archiveAnalysis={archiveAnalysis}
          archiveAnalysisLoading={false}
          archiveAnalysisError=""
          onDownloadBrowserDiagnostics={vi.fn()}
          onDownloadArchiveArtifact={vi.fn()}
          archiveActionEntries={Object.entries(report.by_action)}
          archiveSOAPOperationEntries={Object.entries(report.by_soap_operation || {})}
          selectedArchiveAction=""
          onSelectedArchiveActionChange={onSelectAction}
          selectedArchiveSOAPOperation=""
          onSelectedArchiveSOAPOperationChange={vi.fn()}
          archiveGroups={[]}
          selectedArchiveGroup=""
          onSelectedArchiveGroupChange={vi.fn()}
          archiveErrorsOnly={false}
          onArchiveErrorsOnlyChange={vi.fn()}
          archiveTransactionsLoading={false}
          archiveTransactionsTotal={0}
          archivePageStart={0}
          archivePageEnd={0}
          archiveTransactionsOffset={0}
          archivePageSize={50}
          onPageSizeChange={vi.fn()}
          onPreviousPage={vi.fn()}
          onNextPage={vi.fn()}
          archiveTransactions={[]}
          expandedArchiveEvent={null}
          onExpandedArchiveEventChange={vi.fn()}
          {...extraProps}
        />,
      )
    })
  }
})
